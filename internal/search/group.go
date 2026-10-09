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

// unit is a thread or run laid out on its container sequence: a thread's
// messages, or the top-level messages of the run's days.
type unit struct {
	kind     string
	threadTS string
	seq      []string
	opener   bool // a thread whose seq[0] is its opener, shown first
	i, j     int  // matched span, inclusive
	hi       int  // last index the after padding may reach
}

func (u unit) anchor() string {
	if u.kind == wire.UnitThread {
		return u.threadTS
	}
	return u.seq[u.i]
}

func (u unit) pad() int { return min(max((u.j-u.i+1)/3, 2), 8) }

// span lists the unit's messages and padding as ts.
func (u unit) span() (msgs, before, after []string) {
	lo := 0
	if u.opener {
		lo = 1
		if u.i > 0 {
			msgs = append(msgs, u.seq[0])
		}
	}
	msgs = append(msgs, u.seq[u.i:u.j+1]...)
	if u.i > lo {
		before = u.seq[max(lo, u.i-u.pad()):u.i]
	}
	after = u.seq[u.j+1 : min(u.hi, u.j+u.pad())+1]
	return msgs, before, after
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

// units merges a conversation's hit chunks into thread and run units.
func (s *Searcher) units(ctx context.Context, team, conv string, hit []chunk) ([]unit, error) {
	threads := map[string][]string{}
	runDays := map[string][][2]string{}
	for _, c := range hit {
		if c.Container == "thread" {
			threads[c.ThreadTS] = append(threads[c.ThreadTS], c.Members...)
			continue
		}
		r := [2]string{c.Members[0], c.Members[len(c.Members)-1]}
		day := dayOf(r[0])
		runDays[day] = append(runDays[day], r)
	}
	var out []unit
	for _, thread := range slices.Sorted(maps.Keys(threads)) {
		seq, err := s.Reads.Store.ThreadTS(ctx, team, conv, thread)
		if err != nil {
			return nil, err
		}
		members := threads[thread]
		u := unit{kind: wire.UnitThread, threadTS: thread, seq: seq, hi: len(seq) - 1}
		u.opener = len(seq) > 0 && seq[0] == thread
		u.i, u.j = locate(seq, slices.Min(members), slices.Max(members))
		if u.i <= u.j {
			out = append(out, u)
		}
	}
	for _, day := range slices.Sorted(maps.Keys(runDays)) {
		units, err := s.runs(ctx, team, conv, day, runDays[day])
		if err != nil {
			return nil, err
		}
		out = append(out, units...)
	}
	return out, nil
}

// runs lays one day's timeline hits on the day's top-level messages and
// merges those whose padded spans touch or overlap. A run can end on a
// later day; its after padding stays within the day it ends on.
func (s *Searcher) runs(ctx context.Context, team, conv, day string, ranges [][2]string) ([]unit, error) {
	end := ""
	for _, r := range ranges {
		end = max(end, dayEnd(dayOf(r[1])))
	}
	seq, err := s.Reads.Store.TopLevelTS(ctx, team, conv, dayStart(day), end)
	if err != nil {
		return nil, err
	}
	var spans []unit
	for _, r := range ranges {
		u := unit{kind: wire.UnitRun, seq: seq}
		if u.i, u.j = locate(seq, r[0], r[1]); u.i <= u.j {
			spans = append(spans, u)
		}
	}
	slices.SortFunc(spans, func(a, b unit) int { return cmp.Or(cmp.Compare(a.i, b.i), cmp.Compare(a.j, b.j)) })
	var out []unit
	for _, u := range spans {
		if n := len(out); n > 0 && u.i-u.pad() <= out[n-1].j+out[n-1].pad()+1 {
			out[n-1].j = max(out[n-1].j, u.j)
			continue
		}
		out = append(out, u)
	}
	for k := range out {
		last := dayEnd(dayOf(seq[out[k].j]))
		out[k].hi = sort.SearchStrings(seq, last+"\x00") - 1
	}
	return out, nil
}

// locate returns the inclusive index span of seq within [from, to]; i > j
// when none of it is stored.
func locate(seq []string, from, to string) (int, int) {
	return sort.SearchStrings(seq, from), sort.SearchStrings(seq, to+"\x00") - 1
}

// layout loads the units' messages and nests them by ISO week and day.
func (s *Searcher) layout(ctx context.Context, sc reads.Scope, conv string, units []unit) ([]wire.SearchWeek, error) {
	var all []string
	for _, u := range units {
		m, b, a := u.span()
		all = append(append(append(all, m...), b...), a...)
	}
	slices.Sort(all)
	rows, err := s.Reads.Store.MessagesAt(ctx, sc.TeamID, conv, slices.Compact(all))
	if err != nil {
		return nil, err
	}
	recs, err := s.Reads.MessageRecords(ctx, sc, conv, rows)
	if err != nil {
		return nil, err
	}
	byTS := make(map[string]wire.SearchMessage, len(recs))
	for _, m := range recs {
		byTS[m.TS] = wire.SearchMessage{
			TS: m.TS, ThreadTS: m.ThreadTS, ReplyCount: m.ReplyCount, Author: m.Author, Text: m.Text,
			Files: m.Files, Permalink: m.Permalink,
		}
	}
	pick := func(tss []string) []wire.SearchMessage {
		var out []wire.SearchMessage
		for _, ts := range tss {
			if m, ok := byTS[ts]; ok {
				out = append(out, m)
			}
		}
		return out
	}
	slices.SortStableFunc(units, func(a, b unit) int { return cmp.Compare(a.anchor(), b.anchor()) })
	var weeks []wire.SearchWeek
	for _, u := range units {
		m, b, a := u.span()
		wu := wire.SearchUnit{Kind: u.kind, ThreadTS: u.threadTS, Messages: pick(m)}
		if len(wu.Messages) == 0 {
			continue
		}
		if before, after := pick(b), pick(a); len(before)+len(after) > 0 {
			wu.Padding = &wire.SearchPadding{Before: before, After: after}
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
