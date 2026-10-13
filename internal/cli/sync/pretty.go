package sync

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// renderPretty writes a sync status for a human under `watch`: a block per
// login, a row per tier. Times are now's clock; nothing unknown is printed.
func renderPretty(w io.Writer, s wire.SyncStatus, now time.Time) error {
	var b strings.Builder
	for i, l := range s.Logins {
		if i > 0 {
			b.WriteString("\n")
		}
		prettyLogin(&b, l, now)
	}
	if len(s.Logins) == 0 {
		b.WriteString("no login\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func prettyLogin(b *strings.Builder, l wire.SyncLogin, now time.Time) {
	if l.State != wire.SyncSyncing && l.State != wire.SyncIdle {
		fmt.Fprintf(b, "%s  %s", l.Login, l.State)
		if l.NextStep != "" {
			fmt.Fprintf(b, ": %s", l.NextStep)
		}
		b.WriteString("\n")
		writePurge(b, l.Purge)
		return
	}
	fmt.Fprintf(b, "%s  %s", l.Login, l.State)
	if l.Phase != "" {
		fmt.Fprintf(b, ", phase %s", l.Phase)
	}
	fmt.Fprintf(b, ", feed %s", l.Feed.State)
	if at, err := time.Parse(time.RFC3339, l.Feed.Since); err == nil {
		fmt.Fprintf(b, " since %s", at.In(now.Location()).Format("15:04"))
	}
	if l.Feed.Reconciling > 0 {
		fmt.Fprintf(b, ", reconciling %d", l.Feed.Reconciling)
	}
	b.WriteString("\n")
	writePurge(b, l.Purge)
	t := l.Tiers
	if t.Repair != nil {
		row(b, "repair", tier(*t.Repair))
	}
	for i, s := range t.Segments {
		note := ""
		if i == len(t.Segments)-1 {
			note = frozen(t.Partial)
		} else if next := t.Segments[i+1]; s.Done == next.Done && s.Remaining == next.Remaining {
			continue
		}
		row(b, segmentLabel(s.UntilDays), tier(s.SyncProgress, note))
	}
	unjoined := tier(t.Unjoined.History)
	if t.Unjoined.History.Remaining == 0 {
		if next, ok := nextRescan(t.Unjoined, now); ok {
			unjoined += ", " + next
		}
	}
	row(b, "unjoined", unjoined)
	messages := strconv.FormatInt(l.Messages, 10)
	if sec, err := strconv.ParseFloat(l.OldestTS, 64); err == nil {
		messages += " (oldest " + time.Unix(int64(sec), 0).In(now.Location()).Format(time.DateOnly) + ")"
	}
	if n := l.MessagesPerMinute; n != nil {
		messages += fmt.Sprintf(", ~%d/min", *n)
	}
	row(b, "messages", messages)
}

// segmentLabel names a history segment row by its age; "all" for a last
// segment without a floor.
func segmentLabel(days int64) string {
	if days == 0 {
		return "all"
	}
	return fmt.Sprintf("%dd", days)
}

func row(b *strings.Builder, label, text string) {
	fmt.Fprintf(b, "  %-10s%s\n", label, text)
}

// tier is a tier's row: done, left, and the ETA while pending; notes, the
// conversations stopped at the floor first, follow the first part in one
// parenthesis.
func tier(p wire.SyncProgress, notes ...string) string {
	var parts []string
	if p.Done > 0 || p.Remaining == 0 {
		parts = append(parts, fmt.Sprintf("%d done", p.Done))
	}
	if p.Remaining > 0 {
		parts = append(parts, fmt.Sprintf("%d left", p.Remaining))
	}
	if p.Capped > 0 {
		notes = append([]string{fmt.Sprintf("%d at floor", p.Capped)}, notes...)
	}
	if notes = slices.DeleteFunc(notes, func(n string) bool { return n == "" }); len(notes) > 0 {
		parts[0] += " (" + strings.Join(notes, "; ") + ")"
	}
	if p.Remaining > 0 && p.ETASeconds > 0 {
		parts = append(parts, estimate(time.Duration(p.ETASeconds)*time.Second))
	}
	return strings.Join(parts, ", ")
}

// frozen is the last segment row's note: frozen conversations by reason.
func frozen(partial map[string]int) string {
	if len(partial) == 0 {
		return ""
	}
	reasons := make([]string, 0, len(partial))
	total := 0
	for r, n := range partial {
		reasons = append(reasons, r)
		total += n
	}
	sort.Strings(reasons)
	if len(reasons) == 1 {
		return fmt.Sprintf("%d frozen: %s", total, reasons[0])
	}
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		parts[i] = fmt.Sprintf("%d %s", partial[r], r)
	}
	return fmt.Sprintf("%d frozen: %s", total, strings.Join(parts, ", "))
}

// nextRescan says when the oldest-read unjoined channel is read again.
func nextRescan(u wire.SyncUnjoined, now time.Time) (string, bool) {
	at, err := time.Parse(time.RFC3339, u.OldestRescanAt)
	if err != nil {
		return "", false
	}
	every, err := time.ParseDuration(u.RescanEvery)
	if err != nil {
		return "", false
	}
	left := at.Add(every).Sub(now)
	if left <= 0 {
		return "rescan due", true
	}
	return "next rescan in " + span(left), true
}

// estimate is an ETA: rounded, never in seconds.
func estimate(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	return "~" + span(d)
}

// span is a duration rounded to the minute, or to the hour from a day up:
// 45m, 2h10m, 3d4h; under a minute below that.
func span(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	d = d.Round(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	default:
		d = d.Round(time.Hour)
		days, h := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour)
		if h == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd%dh", days, h)
	}
}
