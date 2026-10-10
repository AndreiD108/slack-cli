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
	kind     string
	threadTS string
	seq      []string
	i, j     int // padded span, inclusive
	of       int // container length: the thread, or the run's days through its last
	members  map[string]bool
}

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

// group lays the kept hits out as conversations (ordered by their best
// hit), then weeks, days, and units, oldest first.
func (s *Searcher) group(ctx context.Context, sc reads.Scope, hits []Hit, chunks map[int64]chunk,
	convs map[string]store.Conversation,
) ([]wire.SearchConversation, error) {
	var order []string
	byConv := map[string][]chunk{}
	for _, h := range hits {
		c := chunks[h.ChunkID]
		if _, ok := byConv[c.Conversation]; !ok {
			order = append(order, c.Conversation)
		}
		byConv[c.Conversation] = append(byConv[c.Conversation], c)
	}
	rows := make([]store.Conversation, len(order))
	for i, id := range order {
		rows[i] = convs[id]
	}
	recs, err := s.Reads.ConversationRecords(ctx, sc, rows)
	if err != nil {
		return nil, err
	}
	var out []wire.SearchConversation
	for i, id := range order {
		units, err := s.units(ctx, sc.TeamID, id, byConv[id])
		if err != nil {
			return nil, err
		}
		weeks, err := s.layout(ctx, sc, id, units)
		if err != nil {
			return nil, err
		}
		if len(weeks) > 0 {
			out = append(out, wire.SearchConversation{
				Conversation: id, Kind: recs[i].Kind, Name: recs[i].Name, Members: recs[i].Members, Weeks: weeks,
			})
		}
	}
	return out, nil
}

// units lays a conversation's hit chunks on their containers: threads, and
// runs grouped by the day their first member is on.
func (s *Searcher) units(ctx context.Context, team, conv string, hit []chunk) ([]unit, error) {
	threads := map[string][][]string{}
	runDays := map[string][][]string{}
	for _, c := range hit {
		if c.Container == "thread" {
			threads[c.ThreadTS] = append(threads[c.ThreadTS], c.Members)
			continue
		}
		day := dayOf(c.Members[0])
		runDays[day] = append(runDays[day], c.Members)
	}
	var out []unit
	for _, thread := range slices.Sorted(maps.Keys(threads)) {
		seq, err := s.Reads.Store.ThreadTS(ctx, team, conv, thread)
		if err != nil {
			return nil, err
		}
		last := func(int) int { return len(seq) - 1 }
		out = append(out, spans(unit{kind: wire.UnitThread, threadTS: thread, seq: seq}, threads[thread], last)...)
	}
	for _, day := range slices.Sorted(maps.Keys(runDays)) {
		end := ""
		for _, members := range runDays[day] {
			end = max(end, dayEnd(dayOf(members[len(members)-1])))
		}
		seq, err := s.Reads.Store.TopLevelTS(ctx, team, conv, dayStart(day), end)
		if err != nil {
			return nil, err
		}
		// A run can end on a later day; its after padding stays within the
		// day it ends on.
		dayLast := func(j int) int { return sort.SearchStrings(seq, dayEnd(dayOf(seq[j]))+"\x00") - 1 }
		out = append(out, spans(unit{kind: wire.UnitRun, seq: seq}, runDays[day], dayLast)...)
	}
	return out, nil
}

// spans pads each chunk's members on base's sequence, then merges spans
// that overlap or touch. last(j) is the furthest index padding after j may
// reach; last of a span's end is its container's last index.
func spans(base unit, chunks [][]string, last func(j int) int) []unit {
	var out []unit
	for _, members := range chunks {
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
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b unit) int { return cmp.Or(cmp.Compare(a.i, b.i), cmp.Compare(a.j, b.j)) })
	var merged []unit
	for _, u := range out {
		if n := len(merged); n > 0 && u.i <= merged[n-1].j+1 {
			prev := &merged[n-1]
			prev.j = max(prev.j, u.j)
			maps.Copy(prev.members, u.members)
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
