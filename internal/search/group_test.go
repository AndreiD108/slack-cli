package search

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// only returns the single unit of a one-unit result.
func only(t *testing.T, r wire.SearchResult) (wire.SearchWeek, wire.SearchDay, wire.SearchUnit) {
	t.Helper()
	require.Len(t, r.Results, 1)
	require.Len(t, r.Results[0].Weeks, 1)
	w := r.Results[0].Weeks[0]
	require.Len(t, w.Days, 1)
	require.Len(t, w.Days[0].Units, 1)
	return w, w.Days[0], w.Days[0].Units[0]
}

func TestGroupThreadAcrossDays(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", "incident in the cluster"),
		reply("C1", at(0, 10), at(0, 20), "U2", "looking"),
		reply("C1", at(0, 10), at(1, 5), "U2", "resolved now"))
	f.drain()

	w, d, u := only(t, f.search(wire.SearchQuery{Query: "resolved"}))
	assert.Equal(t, "2026-W41", w.Week)
	assert.Equal(t, "2026-10-05", d.Date, "a thread sits under the day it started")
	assert.Equal(t, wire.UnitThread, u.Kind)
	assert.Equal(t, at(0, 10), u.ThreadTS)
	assert.Equal(t, []string{at(0, 10), at(0, 20), at(1, 5)}, tsOf(u.Messages))
	assert.Equal(t, wire.SearchPosition{From: 1, To: 3, Of: 3}, u.Position)
	assert.Nil(t, u.Parent, "the span holds the parent")
	assert.Equal(t, wire.MemberRef{ID: "U1", Name: "Ana"}, u.Messages[0].Author)
	assert.Contains(t, u.Messages[0].Permalink, "https://acme.slack.com/archives/C1/p")
}

// longThread is a parent and n long replies, each its own chunk; replies
// at the needle positions carry the word needle.
func longThread(f *fixture, n int, needles ...int) {
	msgs := []store.Message{post("C1", at(0, 0), "U1", long("opener"))}
	for i := 1; i <= n; i++ {
		text := long("reply")
		if slices.Contains(needles, i) {
			text = long("needle")
		}
		msgs = append(msgs, reply("C1", at(0, 0), at(0, i), "U2", text))
	}
	f.add(msgs...)
	f.drain()
}

func TestGroupThreadHitsFarApart(t *testing.T) {
	f := newFixture(t)
	longThread(f, 25, 8, 22)

	r := f.search(wire.SearchQuery{Query: "needle"})
	require.Len(t, r.Results, 1)
	units := r.Results[0].Weeks[0].Days[0].Units
	require.Len(t, units, 2, "no bridging between two passages of one thread")
	for _, u := range units {
		assert.Equal(t, wire.UnitThread, u.Kind)
		assert.Equal(t, 26, u.Position.Of, "the thread's messages, parent included")
		assert.Len(t, u.Messages, u.Position.To-u.Position.From+1)
	}
	assert.Less(t, units[0].Position.To, units[1].Position.From)
	assert.Contains(t, tsOf(units[0].Messages), at(0, 8))
	assert.Contains(t, tsOf(units[1].Messages), at(0, 22))
	assert.Equal(t, at(0, units[0].Position.From-1), units[0].Messages[0].TS, "the parent is message 1")

	require.NotNil(t, units[0].Parent, "no span holds the parent: a prelude")
	assert.Equal(t, at(0, 0), units[0].Parent.TS)
	assert.Contains(t, units[0].Parent.Text, " chars omitted …] ", "a long parent is cut")
	assert.Nil(t, units[1].Parent, "once per thread")
	for _, u := range units {
		assert.Equal(t, cut(long("reply")), u.Messages[0].Text, "the span opens with padding, cut when long")
		for _, m := range u.Messages {
			if strings.HasPrefix(m.Text, "needle") {
				assert.Equal(t, long("needle"), m.Text, "members are never cut")
			}
		}
	}
}

func TestGroupThreadParentInSpan(t *testing.T) {
	f := newFixture(t)
	longThread(f, 12, 2)

	_, _, u := only(t, f.search(wire.SearchQuery{Query: "needle"}))
	assert.Nil(t, u.Parent)
	assert.Equal(t, 1, u.Position.From)
	assert.Equal(t, at(0, 0), u.Messages[0].TS)
	assert.Equal(t, long("opener"), u.Messages[0].Text, "the thread's first chunk holds the parent: a member, whole")
}

func TestGroupRunPadding(t *testing.T) {
	f := newFixture(t)
	for m := 1; m <= 14; m++ {
		text := long("noise")
		if m == 5 {
			text = long("needle")
		}
		f.add(post("C1", at(0, m), "U1", text))
	}
	f.add(post("C1", at(0, 1439), "U1", long("needle late")), post("C1", at(1, 0), "U1", long("next day")))
	f.drain()

	r := f.search(wire.SearchQuery{Query: "needle"})
	require.Len(t, r.Results, 1)
	units := r.Results[0].Weeks[0].Days[0].Units
	require.Len(t, units, 2)
	assert.Equal(t, wire.UnitRun, units[0].Kind)
	assert.Equal(t, []string{at(0, 3), at(0, 4), at(0, 5), at(0, 6), at(0, 7)}, tsOf(units[0].Messages),
		"clamp(1/3, 2, 8) = 2 per side")
	assert.Equal(t, wire.SearchPosition{From: 3, To: 7, Of: 15}, units[0].Position, "of: the day's top-level messages")
	assert.Equal(t, long("needle"), units[0].Messages[2].Text)
	assert.Equal(t, cut(long("noise")), units[0].Messages[0].Text)
	assert.Equal(t, []string{at(0, 13), at(0, 14), at(0, 1439)}, tsOf(units[1].Messages), "padding stays within the day")
	assert.Equal(t, wire.SearchPosition{From: 13, To: 15, Of: 15}, units[1].Position)
	assert.Nil(t, units[0].Parent)
}

func TestGroupRunsMerge(t *testing.T) {
	f := newFixture(t)
	for m := 1; m <= 12; m++ {
		text := long("noise")
		if m == 5 || m == 8 {
			text = long("needle")
		}
		f.add(post("C1", at(0, m), "U1", text))
	}
	f.drain()

	_, _, u := only(t, f.search(wire.SearchQuery{Query: "needle"}))
	var want []string
	for m := 3; m <= 10; m++ {
		want = append(want, at(0, m))
	}
	assert.Equal(t, want, tsOf(u.Messages), "padded spans overlap: one run")
	assert.Equal(t, wire.SearchPosition{From: 3, To: 10, Of: 12}, u.Position)
	assert.Equal(t, long("needle"), u.Messages[5].Text)
	assert.Equal(t, cut(long("noise")), u.Messages[3].Text, "between two members, held by no chunk: padding")
}

func TestSpans(t *testing.T) {
	seq := make([]string, 30)
	for i := range seq {
		seq[i] = at(0, i)
	}
	members := func(idx ...int) []string {
		out := make([]string, len(idx))
		for k, i := range idx {
			out[k] = seq[i]
		}
		return out
	}
	rng := func(lo, hi int) []string {
		var out []int
		for i := lo; i <= hi; i++ {
			out = append(out, i)
		}
		return members(out...)
	}
	last := func(int) int { return len(seq) - 1 }
	hits := func(chunks [][]string) []scored {
		out := make([]scored, len(chunks))
		for k, m := range chunks {
			out[k] = scored{members: m, score: 1 / float64(k+1), pos: k}
		}
		return out
	}
	span := func(chunks [][]string, last func(int) int) [][3]int {
		var out [][3]int
		for _, u := range spans(unit{kind: wire.UnitThread, seq: seq}, hits(chunks), last) {
			out = append(out, [3]int{u.i, u.j, u.of})
		}
		return out
	}
	assert.Equal(t, [][3]int{{8, 12, 30}}, span([][]string{members(10)}, last), "n=1: 2 a side")
	assert.Equal(t, [][3]int{{7, 21, 30}}, span([][]string{rng(10, 18)}, last), "n=9: 3 a side")
	assert.Equal(t, [][3]int{{0, 29, 30}}, span([][]string{rng(2, 28)}, last), "n=27: clamped to 8, stops at the edges")
	assert.Equal(t, [][3]int{{1, 5, 30}, {23, 27, 30}}, span([][]string{members(25), members(3)}, last),
		"far apart: two spans, sorted")
	assert.Equal(t, [][3]int{{3, 7, 30}, {9, 13, 30}}, span([][]string{members(5), members(11)}, last), "a gap of one")
	got := spans(unit{kind: wire.UnitThread, seq: seq}, hits([][]string{members(10), members(5)}), last)
	require.Len(t, got, 1, "touching spans merge")
	assert.Equal(t, [2]int{3, 12}, [2]int{got[0].i, got[0].j})
	assert.Equal(t, map[string]bool{seq[5]: true, seq[10]: true}, got[0].members, "the member union")
	assert.Equal(t, [2]float64{1, 0}, [2]float64{got[0].score, float64(got[0].pos)},
		"a merged span ranks as its best chunk, here the later one")
	assert.Empty(t, span([][]string{{at(5, 0)}}, last), "members no longer stored")

	// Two days: 0..9 and 10..29; padding after stays within the end day.
	day := func(j int) int {
		if j <= 9 {
			return 9
		}
		return 29
	}
	assert.Equal(t, [][3]int{{6, 9, 10}}, span([][]string{members(8)}, day), "after padding stops at the day's end")
	assert.Equal(t, [][3]int{{6, 13, 30}}, span([][]string{rng(8, 11)}, day), "across midnight: of counts both days")
}

func TestCut(t *testing.T) {
	assert.Equal(t, strings.Repeat("é", 399), cut(strings.Repeat("é", 399)), "under 400: whole")
	text := strings.Repeat("a", 150) + strings.Repeat("é", 100) + strings.Repeat("b", 150)
	assert.Equal(t, strings.Repeat("a", 150)+" [… 100 chars omitted …] "+strings.Repeat("b", 150), cut(text))
	text = strings.Repeat("é", 400)
	assert.Equal(t, strings.Repeat("é", 150)+" [… 100 chars omitted …] "+strings.Repeat("é", 150), cut(text),
		"cut on rune boundaries")
}

func TestGroupWeeksAndOrder(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(6, 10), "U1", long("harbor")), post("C1", at(7, 10), "U1", long("harbor")),
		post("P1", at(0, 10), "U1", long("harbor harbor harbor")))
	f.drain()

	r := f.search(wire.SearchQuery{Query: "harbor"})
	assert.Equal(t, []string{"P1", "C1"}, convIDs(r), "conversations by their best hit")
	assert.Equal(t, "secret", r.Results[0].Name)
	weeks := r.Results[1].Weeks
	require.Len(t, weeks, 2)
	assert.Equal(t, wire.SearchWeek{Week: "2026-W41", From: "2026-10-05", To: "2026-10-11", Days: weeks[0].Days}, weeks[0])
	assert.Equal(t, "2026-10-11", weeks[0].Days[0].Date)
	assert.Equal(t, "2026-W42", weeks[1].Week)
	assert.Equal(t, "2026-10-12", weeks[1].Days[0].Date)
}

func TestGroupDirectParticipants(t *testing.T) {
	f := newFixture(t)
	f.add(post("G1", at(0, 10), "U3", long("picnic")))
	f.drain()
	r := f.search(wire.SearchQuery{Query: "picnic"})
	require.Len(t, r.Results, 1)
	assert.Equal(t, []wire.MemberRef{{ID: "U1", Name: "Ana"}, {ID: "U2", Name: "bob"}, {ID: "U3", Name: "Cy"}}, r.Results[0].Members)
}

// letters is n runes of one-letter words: about n/2 tokens, so a top-level
// message of it is a chunk of its own.
func letters(n int) string { return strings.Repeat("a ", n/2) + strings.Repeat("a", n%2) }

func TestGroupCutBoundaries(t *testing.T) {
	for n, cuts := range map[int]bool{399: false, 400: true} {
		want := letters(n)
		if cuts {
			want = cut(want)
			require.NotEqual(t, want, letters(n))
		}

		f := newFixture(t)
		for m := 1; m <= 9; m++ {
			text := long("noise")
			switch m {
			case 4:
				text = letters(n)
			case 5:
				text = long("needle")
			}
			f.add(post("C1", at(0, m), "U1", text))
		}
		f.drain()
		_, _, u := only(t, f.search(wire.SearchQuery{Query: "needle"}))
		require.Equal(t, at(0, 4), u.Messages[1].TS)
		assert.Equal(t, want, u.Messages[1].Text, "padding of %d runes", n)
		assert.Equal(t, long("needle"), u.Messages[2].Text, "the member is whole")

		f = newFixture(t)
		msgs := []store.Message{post("C1", at(0, 0), "U1", letters(n))}
		for i := 1; i <= 20; i++ {
			text := long("reply")
			if i == 18 {
				text = long("needle")
			}
			msgs = append(msgs, reply("C1", at(0, 0), at(0, i), "U2", text))
		}
		f.add(msgs...)
		f.drain()
		_, _, u = only(t, f.search(wire.SearchQuery{Query: "needle"}))
		require.NotNil(t, u.Parent)
		assert.Equal(t, want, u.Parent.Text, "parent of %d runes", n)
	}
}
