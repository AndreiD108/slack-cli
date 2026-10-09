package search

import (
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
	assert.Nil(t, u.Padding)
	assert.Equal(t, wire.MemberRef{ID: "U1", Name: "Ana"}, u.Messages[0].Author)
	assert.Contains(t, u.Messages[0].Permalink, "https://acme.slack.com/archives/C1/p")
}

func TestGroupTwoHitsInOneThread(t *testing.T) {
	f := newFixture(t)
	msgs := []store.Message{post("C1", at(0, 0), "U1", long("opener"))}
	for i := 1; i <= 12; i++ {
		text := long("reply")
		switch i {
		case 4:
			text = long("needle first")
		case 6:
			text = long("needle second")
		}
		msgs = append(msgs, reply("C1", at(0, 0), at(0, i), "U2", text))
	}
	f.add(msgs...)
	f.drain()

	_, _, u := only(t, f.search(wire.SearchQuery{Query: "needle"}))
	assert.Equal(t, wire.UnitThread, u.Kind)
	got := tsOf(u.Messages)
	assert.Equal(t, at(0, 0), got[0], "the opener comes first")
	assert.Contains(t, got, at(0, 4))
	assert.Contains(t, got, at(0, 6))
	require.NotNil(t, u.Padding)
	if len(u.Padding.Before) > 0 {
		assert.Greater(t, u.Padding.Before[0].TS, at(0, 0), "before padding follows the opener")
	}
	all := append(append(append([]string{}, got[1:]...), tsOf(u.Padding.Before)...), tsOf(u.Padding.After)...)
	assert.NotContains(t, all, at(0, 0), "the opener appears once")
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
	assert.Equal(t, []string{at(0, 5)}, tsOf(units[0].Messages))
	assert.Equal(t, []string{at(0, 3), at(0, 4)}, tsOf(units[0].Padding.Before), "clamp(1/3, 2, 8) = 2 per side")
	assert.Equal(t, []string{at(0, 6), at(0, 7)}, tsOf(units[0].Padding.After))
	assert.Equal(t, []string{at(0, 1439)}, tsOf(units[1].Messages))
	assert.Equal(t, []string{at(0, 13), at(0, 14)}, tsOf(units[1].Padding.Before))
	assert.Empty(t, units[1].Padding.After, "padding stays within the day")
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
	assert.Equal(t, []string{at(0, 5), at(0, 6), at(0, 7), at(0, 8)}, tsOf(u.Messages), "padded spans touch: one run")
	assert.Equal(t, []string{at(0, 3), at(0, 4)}, tsOf(u.Padding.Before))
	assert.Equal(t, []string{at(0, 9), at(0, 10)}, tsOf(u.Padding.After))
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
