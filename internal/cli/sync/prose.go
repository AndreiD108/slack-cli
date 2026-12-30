package sync

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// render writes a sync status as text: one paragraph per login, a sentence
// per line, blank line between logins.
func render(w io.Writer, s wire.SyncStatus) error {
	var b strings.Builder
	for i, l := range s.Logins {
		if i > 0 {
			b.WriteString("\n")
		}
		writeLogin(&b, l)
	}
	if len(s.Logins) == 0 {
		b.WriteString("no login\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeLogin(b *strings.Builder, l wire.SyncLogin) {
	fmt.Fprintf(b, "%s (%s, %s): %s", l.Login, l.Workspace, l.TeamID, l.State)
	if l.Phase != "" {
		fmt.Fprintf(b, ", phase %s", l.Phase)
	}
	if l.NextStep != "" {
		fmt.Fprintf(b, "; %s", l.NextStep)
	}
	b.WriteString(".\n")
	writePurge(b, l.Purge)
	if l.State == wire.SyncBlocked || l.State == wire.SyncPurging {
		return
	}
	fmt.Fprintf(b, "Feed %s", l.Feed.State)
	if l.Feed.Since != "" {
		fmt.Fprintf(b, " since %s", l.Feed.Since)
	}
	fmt.Fprintf(b, ": %d conversations current, %d reconciling.\n", l.Feed.Current, l.Feed.Reconciling)
	t := l.Tiers
	for i, s := range t.Segments {
		if i < len(t.Segments)-1 {
			fmt.Fprintf(b, "History back %d days: %s.\n", s.UntilDays, progress(s.SyncProgress))
			continue
		}
		fmt.Fprintf(b, "History back to the floor: %s%s.\n", progress(s.SyncProgress), frozenNote(t.Partial))
	}
	if r := t.Repair; r != nil {
		fmt.Fprintf(b, "Repair after a feed outage: %d of %d conversations re-read.\n", r.Done, r.Done+r.Remaining)
	}
	u := t.Unjoined
	fmt.Fprintf(b, "Unjoined public channels: %s, %d not readable as a non-member", progress(u.History), u.NotMember)
	if u.NotFound > 0 {
		fmt.Fprintf(b, ", %d no longer on Slack", u.NotFound)
	}
	fmt.Fprintf(b, "; rescanned every %s", u.RescanEvery)
	if u.OldestRescanAt != "" {
		fmt.Fprintf(b, ", oldest rescan %s", u.OldestRescanAt)
	}
	b.WriteString(".\n")
	fmt.Fprintf(b, "%d messages stored", l.Messages)
	if l.OldestTS != "" {
		fmt.Fprintf(b, ", oldest %s", day(l.OldestTS))
	}
	fmt.Fprintf(b, "; %d days of history", l.HistoryDays)
	if l.HistoryFloorTS != "" {
		fmt.Fprintf(b, " (floor %s)", day(l.HistoryFloorTS))
	}
	switch d := l.UnjoinedHistoryDays; {
	case d == nil:
	case *d == 0:
		b.WriteString("; unjoined channels are not read")
	default:
		fmt.Fprintf(b, "; %d days for unjoined channels", *d)
	}
	b.WriteString(".\n")
	if e := l.LastError; e != nil {
		fmt.Fprintf(b, "Last error at %s in %s: %s.\n", e.At, e.Unit, e.Message)
	}
}

// writePurge writes a running or finished archive purge's line.
func writePurge(b *strings.Builder, p *wire.SyncPurge) {
	switch {
	case p == nil:
	case p.State == wire.PurgeRunning:
		b.WriteString("Archive purge running.\n")
	case p.Error != nil:
		fmt.Fprintf(b, "Archive purge failed: %s; %s.\n", p.Error.Message, p.Error.NextStep)
	default:
		fmt.Fprintf(b, "Archive purge done: %d messages deleted, %d threads kept whole, %d bytes reclaimed.\n",
			p.MessagesDeleted, p.ThreadsKept, p.BytesReclaimed)
	}
}

// frozenNote lists frozen member conversations by reason; "" for none.
func frozenNote(partial map[string]int) string {
	if len(partial) == 0 {
		return ""
	}
	reasons := make([]string, 0, len(partial))
	for r := range partial {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		parts[i] = fmt.Sprintf("%d %s", partial[r], r)
	}
	return "; frozen: " + strings.Join(parts, ", ")
}

// progress is a stage's done and remaining; a history stage with
// conversations stopped at the floor splits done by where each stopped.
func progress(p wire.SyncProgress) string {
	if p.Capped > 0 {
		return fmt.Sprintf("%d done (%d to the oldest message, %d to the history floor), %d remaining",
			p.Done, p.Exhausted, p.Capped, p.Remaining)
	}
	return fmt.Sprintf("%d done, %d remaining", p.Done, p.Remaining)
}

// day is a Slack timestamp's UTC date.
func day(ts string) string {
	sec, _, _ := strings.Cut(ts, ".")
	n, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return ts
	}
	return time.Unix(n, 0).UTC().Format(time.DateOnly)
}
