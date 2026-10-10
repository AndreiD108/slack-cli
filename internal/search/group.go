package search

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// unit is one padded chunk span, or overlapping or touching spans merged,
// on its container sequence: a thread's messages (parent first), or the
// top-level messages of the run's days. members are the chunks' messages;
// the rest of the span is padding.
type unit struct {
	conv     string
	kind     string
	threadTS string
	seq      []string
	i, j     int // padded span, inclusive
	of       int // container length: the thread, or the run's days through its last
	members  map[string]bool
	score    float64 // the best score among its chunks
	pos      int     // the best fused position among its chunks
}

// scored is a hit chunk's members with its score and fused position.
type scored struct {
	thread  string // thread ts; "" for a timeline chunk
	members []string
	score   float64
	pos     int
}

// byRank orders units best first: higher score, then earlier fused position.
func byRank(a, b unit) int { return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.pos, b.pos)) }

func (u unit) anchor() string {
	if u.kind == wire.UnitThread {
		return u.threadTS
	}
	return u.seq[u.i]
}

// pad is the context shown on each side of n chunk members.
func pad(n int) int { return min(max(n/3, 2), 8) }

// Text of a padding message or a parent prelude this long (runes) or
// longer is cut from the middle, keeping cutKeep runes on each side.
const (
	cutAt   = 400
	cutKeep = 150
)

func cut(text string) string {
	r := []rune(text)
	if len(r) < cutAt {
		return text
	}
	return string(r[:cutKeep]) + fmt.Sprintf(" [… %d chars omitted …] ", len(r)-2*cutKeep) + string(r[len(r)-cutKeep:])
}

// group builds the hits' units, keeps the best limit of them (0: all), and
// lays them out as conversations (ordered by their best kept unit), then
// weeks, days, and units, oldest first. left counts the units left out.
func (s *Searcher) group(ctx context.Context, sc reads.Scope, hits []Hit, chunks map[int64]chunk,
	convs map[string]store.Conversation, limit int,
) (out []wire.SearchConversation, left int, err error) {
	byConv := map[string][]scored{}
	for pos, h := range hits {
		c := chunks[h.ChunkID]
		hit := scored{members: c.Members, score: h.Score, pos: pos}
		if c.Container == "thread" {
			hit.thread = c.ThreadTS
		}
		byConv[c.Conversation] = append(byConv[c.Conversation], hit)
	}
	var all []unit
	for id, hit := range byConv {
		units, err := s.units(ctx, sc.TeamID, id, hit)
		if err != nil {
			return nil, 0, err
		}
		all = append(all, units...)
	}
	slices.SortFunc(all, byRank)
	if limit > 0 && len(all) > limit {
		left, all = len(all)-limit, all[:limit]
	}
	var order []string
	kept := map[string][]unit{}
	for _, u := range all {
		if _, ok := kept[u.conv]; !ok {
			order = append(order, u.conv)
		}
		kept[u.conv] = append(kept[u.conv], u)
	}
	rows := make([]store.Conversation, len(order))
	for i, id := range order {
		rows[i] = convs[id]
	}
	recs, err := s.Reads.ConversationRecords(ctx, sc, rows)
	if err != nil {
		return nil, 0, err
	}
	for i, id := range order {
		weeks, err := s.layout(ctx, sc, id, kept[id])
		if err != nil {
			return nil, 0, err
		}
		if len(weeks) > 0 {
			out = append(out, wire.SearchConversation{
				Conversation: id, Kind: recs[i].Kind, Name: recs[i].Name, Members: recs[i].Members, Weeks: weeks,
			})
		}
	}
	return out, left, nil
}

// units lays a conversation's hit chunks on their containers: threads, and
// runs grouped by the day their first member is on.
func (s *Searcher) units(ctx context.Context, team, conv string, hit []scored) ([]unit, error) {
	threads := map[string][]scored{}
	runDays := map[string][]scored{}
	for _, c := range hit {
		if c.thread != "" {
			threads[c.thread] = append(threads[c.thread], c)
			continue
		}
		day := dayOf(c.members[0])
		runDays[day] = append(runDays[day], c)
	}
	var out []unit
	for _, thread := range slices.Sorted(maps.Keys(threads)) {
		seq, err := s.Reads.Store.ThreadTS(ctx, team, conv, thread)
		if err != nil {
			return nil, err
		}
		last := func(int) int { return len(seq) - 1 }
		out = append(out, spans(unit{conv: conv, kind: wire.UnitThread, threadTS: thread, seq: seq}, threads[thread], last)...)
	}
	for _, day := range slices.Sorted(maps.Keys(runDays)) {
		end := ""
		for _, c := range runDays[day] {
			end = max(end, dayEnd(dayOf(c.members[len(c.members)-1])))
		}
		seq, err := s.Reads.Store.TopLevelTS(ctx, team, conv, dayStart(day), end)
		if err != nil {
			return nil, err
		}
		// A run can end on a later day; its after padding stays within the
		// day it ends on.
		dayLast := func(j int) int { return sort.SearchStrings(seq, dayEnd(dayOf(seq[j]))+"\x00") - 1 }
		out = append(out, spans(unit{conv: conv, kind: wire.UnitRun, seq: seq}, runDays[day], dayLast)...)
	}
	return out, nil
}

// spans pads each chunk's members on base's sequence, then merges spans
// that overlap or touch; a merged span ranks as its best chunk. last(j) is
// the furthest index padding after j may reach; last of a span's end is its
// container's last index.
func spans(base unit, chunks []scored, last func(j int) int) []unit {
	var out []unit
	for _, c := range chunks {
		members := c.members
		i, j := locate(base.seq, members[0], members[len(members)-1])
		set := map[string]bool{}
		for _, ts := range members {
			if k := sort.SearchStrings(base.seq, ts); k < len(base.seq) && base.seq[k] == ts {
				set[ts] = true
			}
		}
		if i > j || len(set) == 0 {
			continue
		}
		u := base
		u.i, u.j, u.members = max(0, i-pad(len(set))), min(last(j), j+pad(len(set))), set
		u.score, u.pos = c.score, c.pos
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b unit) int { return cmp.Or(cmp.Compare(a.i, b.i), cmp.Compare(a.j, b.j)) })
	var merged []unit
	for _, u := range out {
		if n := len(merged); n > 0 && u.i <= merged[n-1].j+1 {
			prev := &merged[n-1]
			prev.j = max(prev.j, u.j)
			maps.Copy(prev.members, u.members)
			if byRank(u, *prev) < 0 {
				prev.score, prev.pos = u.score, u.pos
			}
			continue
		}
		merged = append(merged, u)
	}
	for k := range merged {
		merged[k].of = last(merged[k].j) + 1
	}
	return merged
}

// locate returns the inclusive index span of seq within [from, to]; i > j
// when none of it is stored.
func locate(seq []string, from, to string) (int, int) {
	return sort.SearchStrings(seq, from), sort.SearchStrings(seq, to+"\x00") - 1
}

// layout loads the units' messages and nests them by ISO week and day. A
// thread no unit of which holds its parent gets the parent as a prelude on
// its first unit.
func (s *Searcher) layout(ctx context.Context, sc reads.Scope, conv string, units []unit) ([]wire.SearchWeek, error) {
	holds := map[string]bool{}
	var all []string
	for _, u := range units {
		if u.kind == wire.UnitThread && len(u.seq) > 0 && u.seq[0] == u.threadTS {
			holds[u.threadTS] = holds[u.threadTS] || u.i == 0
			all = append(all, u.threadTS)
		}
		all = append(all, u.seq[u.i:u.j+1]...)
	}
	slices.Sort(all)
	rows, err := s.Reads.Store.MessagesAt(ctx, sc.TeamID, conv, slices.Compact(all))
	if err != nil {
		return nil, err
	}
	recs, err := s.Reads.MessageRecords(ctx, sc, conv, rows, false)
	if err != nil {
		return nil, err
	}
	byTS := make(map[string]wire.Message, len(recs))
	for _, m := range recs {
		byTS[m.TS] = m
	}
	// A thread's units sit together under its parent's day, in span order.
	slices.SortStableFunc(units, func(a, b unit) int {
		return cmp.Or(cmp.Compare(a.anchor(), b.anchor()), cmp.Compare(a.kind, b.kind), cmp.Compare(a.seq[a.i], b.seq[b.i]))
	})
	parented := map[string]bool{}
	var weeks []wire.SearchWeek
	for _, u := range units {
		wu := wire.SearchUnit{
			Kind: u.kind, ThreadTS: u.threadTS, Position: wire.SearchPosition{From: u.i + 1, To: u.j + 1, Of: u.of},
			Messages: []wire.Message{},
		}
		for _, ts := range u.seq[u.i : u.j+1] {
			if m, ok := byTS[ts]; ok {
				if !u.members[ts] {
					m.Text = cut(m.Text)
				}
				wu.Messages = append(wu.Messages, m)
			}
		}
		if len(wu.Messages) == 0 {
			continue
		}
		if held, ok := holds[u.threadTS]; ok && !held && !parented[u.threadTS] {
			parented[u.threadTS] = true
			if m, ok := byTS[u.threadTS]; ok {
				m.Text = cut(m.Text)
				wu.Parent = &m
			}
		}
		date := dayOf(u.anchor())
		week, from, to := isoWeek(date)
		if n := len(weeks); n == 0 || weeks[n-1].Week != week {
			weeks = append(weeks, wire.SearchWeek{Week: week, From: from, To: to})
		}
		w := &weeks[len(weeks)-1]
		if n := len(w.Days); n == 0 || w.Days[n-1].Date != date {
			w.Days = append(w.Days, wire.SearchDay{Date: date})
		}
		d := &w.Days[len(w.Days)-1]
		d.Units = append(d.Units, wu)
	}
	return weeks, nil
}

func tsTime(ts string) time.Time {
	sec, _ := strconv.ParseInt(strings.SplitN(ts, ".", 2)[0], 10, 64)
	return time.Unix(sec, 0).UTC()
}

func dayOf(ts string) string { return tsTime(ts).Format(time.DateOnly) }

func dayStart(day string) string {
	t, _ := time.Parse(time.DateOnly, day)
	return fmt.Sprintf("%d.000000", t.Unix())
}

func dayEnd(day string) string {
	t, _ := time.Parse(time.DateOnly, day)
	return fmt.Sprintf("%d.999999", t.Unix()+86399)
}

// isoWeek names a day's ISO week and its Monday and Sunday.
func isoWeek(day string) (week, from, to string) {
	t, _ := time.Parse(time.DateOnly, day)
	y, w := t.ISOWeek()
	monday := t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7))
	return fmt.Sprintf("%d-W%02d", y, w), monday.Format(time.DateOnly), monday.AddDate(0, 0, 6).Format(time.DateOnly)
}
