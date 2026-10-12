package search

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// render writes a search reply as text: per conversation, week, day, and
// unit, a unit header, then one line per message. The footer repeats
// status, footers, truncation, and freshness.
func render(w io.Writer, r wire.SearchResult) error {
	var b strings.Builder
	for _, c := range r.Results {
		fmt.Fprintf(&b, "# %s\n", conversationTitle(c))
		for _, wk := range c.Weeks {
			fmt.Fprintf(&b, "## %s (%s to %s)\n", wk.Week, wk.From, wk.To)
			for _, d := range wk.Days {
				fmt.Fprintf(&b, "### %s\n", d.Date)
				for _, u := range d.Units {
					writeUnit(&b, d.Date, u)
				}
			}
		}
		b.WriteString("\n")
	}
	if len(r.Results) == 0 {
		b.WriteString("0 results\n\n")
	}
	b.WriteString("---\n")
	fmt.Fprintf(&b, "status: %s\n", r.Status)
	fmt.Fprintf(&b, "tiers: %s\n", strings.Join(r.Tiers, ", "))
	for _, f := range r.Footers {
		switch f.Kind {
		case wire.FooterHydrating:
			fmt.Fprintf(&b, "hydrating: %s (not current or still being indexed; matches there may be missing)\n",
				strings.Join(f.Conversations, ", "))
		case wire.FooterSemanticUnavailable:
			fmt.Fprintf(&b, "semantic_unavailable: %s (keyword results only; %s)\n", f.Reason, f.Message)
		case wire.FooterEmbedderChanged:
			b.WriteString("embedder_changed (semantic index rebuilding; semantic matches may be missing)\n")
		default:
			fmt.Fprintf(&b, "%s: %s\n", f.Kind, strings.Join(f.Conversations, ", "))
		}
	}
	if r.Truncated {
		fmt.Fprintf(&b, "truncated: dropped %d", r.Dropped)
		if len(r.RetrievalCapped) > 0 {
			fmt.Fprintf(&b, "; retrieval capped: %s (more matches may exist: narrow with a filter)",
				strings.Join(r.RetrievalCapped, ", "))
		}
		b.WriteString("\n")
	}
	for _, f := range r.Freshness {
		writeFreshness(&b, f)
	}
	fmt.Fprintf(&b, "query: %d ms\n", r.QueryDurationMS)
	_, err := io.WriteString(w, b.String())
	return err
}

func conversationTitle(c wire.SearchConversation) string {
	var names []string
	for _, m := range c.Members {
		names = append(names, nameOr(m.Name, m.ID))
	}
	switch {
	case c.Kind == "dm" || (c.Kind == "group_dm" && len(names) > 0):
		return fmt.Sprintf("%s with %s (%s)", c.Kind, strings.Join(names, ", "), c.Conversation)
	default:
		return fmt.Sprintf("%s (%s, %s)", c.Name, c.Conversation, c.Kind)
	}
}

func writeUnit(b *strings.Builder, date string, u wire.SearchUnit) {
	p := u.Position
	if u.Kind == wire.UnitThread {
		fmt.Fprintf(b, "thread %s · messages %d–%d of %d\n", u.ThreadTS, p.From, p.To, p.Of)
	} else {
		fmt.Fprintf(b, "run %s · top-level %d–%d of %d\n", date, p.From, p.To, p.Of)
	}
	if u.Parent != nil {
		writeMessage(b, "parent: ", *u.Parent)
	}
	for _, m := range u.Messages {
		writeMessage(b, "", m)
	}
}

func writeMessage(b *strings.Builder, prefix string, m wire.Message) {
	fmt.Fprintf(b, "%s%s %s (%s):", prefix, m.TS, nameOr(m.Author.Name, m.Author.ID), m.Author.ID)
	for i, line := range strings.Split(m.Text, "\n") {
		if i == 0 {
			b.WriteString(" " + line + "\n")
		} else {
			b.WriteString("    " + line + "\n")
		}
	}
	if m.ReplyCount > 0 && m.ThreadTS == m.TS {
		fmt.Fprintf(b, "    [thread: %d replies]\n", m.ReplyCount)
	}
	for _, f := range m.Files {
		fmt.Fprintf(b, "    [file %s: %s]\n", f.ID, f.Name)
	}
	for _, a := range m.Attachments {
		writeAttachment(b, a)
	}
}

// writeAttachment renders one attachment indented under its message: a
// header line with kind, title, and url, then the text and fields.
func writeAttachment(b *strings.Builder, a wire.Attachment) {
	head := "    [" + a.Kind
	if a.Service != "" {
		head += " " + a.Service
	}
	if a.Author != "" {
		head += " by " + a.Author
	}
	if a.Title != "" {
		head += ": " + a.Title
	}
	if a.URL != "" {
		head += " <" + a.URL + ">"
	}
	b.WriteString(head + "]\n")
	for _, line := range strings.Split(a.Text, "\n") {
		if line != "" {
			b.WriteString("      " + line + "\n")
		}
	}
	for _, f := range a.Fields {
		if f.Label != "" {
			fmt.Fprintf(b, "      %s: %s\n", f.Label, f.Value)
		} else {
			b.WriteString("      " + f.Value + "\n")
		}
	}
	if a.Footer != "" {
		b.WriteString("      -- " + a.Footer + "\n")
	}
}

func writeFreshness(b *strings.Builder, f wire.Freshness) {
	if f.Count > 0 {
		fmt.Fprintf(b, "freshness: %d other conversations", f.Count)
		if f.State != "" {
			fmt.Fprintf(b, ": %s", f.State)
		}
		if f.Reason != "" {
			fmt.Fprintf(b, " (%s)", f.Reason)
		}
		if f.OldestTS != "" {
			sec, _ := strconv.ParseInt(strings.SplitN(f.OldestTS, ".", 2)[0], 10, 64)
			fmt.Fprintf(b, ", stored since %s", time.Unix(sec, 0).UTC().Format(time.DateOnly))
		}
		b.WriteString("\n")
		return
	}
	fmt.Fprintf(b, "freshness: %s", f.Conversation)
	if f.State != "" {
		fmt.Fprintf(b, " %s", f.State)
	}
	if f.Reason != "" {
		fmt.Fprintf(b, " (%s)", f.Reason)
	}
	if f.OldestTS != "" {
		fmt.Fprintf(b, " oldest_ts=%s", f.OldestTS)
	}
	if f.OlderRemaining != nil {
		fmt.Fprintf(b, " older_remaining=%t", *f.OlderRemaining)
	}
	if f.NewestTS != "" {
		fmt.Fprintf(b, " newest_ts=%s", f.NewestTS)
	}
	if f.PartialByDesign {
		b.WriteString(" unjoined")
	}
	b.WriteString("\n")
}

func nameOr(name, id string) string {
	if name != "" {
		return name
	}
	return id
}
