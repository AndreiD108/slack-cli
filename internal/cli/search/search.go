// Package search is the search command: keyword search over the daemon's
// local archive, grouped by conversation, week, day, and thread or run.
package search

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Deps are the services the command uses; called only inside its body.
type Deps struct {
	Daemon func() (*client.Client, error)
}

const long = `Search the local archive for messages with any of the query's words.
Words are lowercased; common English words (the, of, to, ...) are dropped
unless the query has nothing else; punctuation separates words and is never
query syntax. Text matching more of the words, or rarer ones, ranks
higher. Matching is on whole words: "deploy" does not match "deployed".
When the daemon has the vector addon, results also include messages close
in meaning that share no word with the query, merged into one ranking; a
footer says when that semantic part did not run.

Retrieval: --mode hybrid (default) merges both; --mode keyword searches
words only (exact terms, names); --mode semantic searches meaning only,
nearest first, and fails usage without the vector addon or with
--monitoring. Author names are part of the searched text, so a person's
name also matches every message they wrote: narrow a name search with
--dm, --channel, or --all and a second word. --all keeps only passages
holding every word; semantic matches are filtered after candidate
retrieval, so fewer may return. --mode keyword --all
is the exact search.

Scope: by default every joined channel, private channel (left ones too),
DM, and group DM, except monitoring conversations. --include-unjoined adds
public channels the login is not in; a --channel that names one searches it
without the flag.

Monitoring conversations (alert feeds, deploy and CI notifications: nearly
every stored message is a bot post; ` + "`conversations get`" + ` shows
monitoring true, ` + "`conversations monitoring`" + ` overrides it) are
searched only by --monitoring, which searches them alone, by keyword only
(no semantic part), with the same filters. Attachment cards are indexed:
an alert's title, text, and fields match. Use it for "did X alert fire",
"which build failed", "when did the deploy run". --monitoring with
--include-unjoined is a usage error: the monitoring tier already covers
channels the login is not in; so is a --channel naming a conversation that
is not monitoring. A --channel naming a monitoring conversation searches it
without the flag.

Filters (repeat a flag for alternatives; different flags must all hold):
  --channel <conversation>  an id, name, #name, or @member (that member's DM),
                            matched exactly
  --dm <member>             DMs and group DMs that include this member
                            (all direct conversations: --kind dm --kind group_dm)
  --user <member>           messages written by this member
  --kind <kind>             channel, private, dm, or group_dm
  --since, --until          a Slack ts, unix seconds, RFC 3339, or a date
                            (YYYY-MM-DD, UTC; --until covers the whole day)
Members are an id, handle, display name, real name, or email, matched
exactly; an unknown name fails not_found, an ambiguous one fails usage with
details.candidates.

Ranking: --sort relevance (default) uses relevance alone. --sort newest or
oldest favors that end of the matching dates, while keeping relevance first.
These are date preferences, not strict time sorts: after the relevance cut,
a match gets up to a 20% score bonus by its position among distinct matching
timestamps, not its age today. The newest/oldest eligible message in each
passage supplies the date; keyword matches use messages holding a query word,
semantic-only matches use passage members. Author and date filters still
apply. Thread parents and context do not supply the date unless they match.

Date preferences search a broader pool: up to 5000 candidates per keyword
tier and 5000 semantic candidates, versus 100 each for relevance. Retrieval
is bounded, so these do not find the absolute newest or oldest archive match.
Conversations rank by their best match; messages inside remain chronological.

Result count: results are cut where relevance drops sharply, then kept to at
most 100 units. --limit N keeps fewer units after overlapping passages merge.
dropped tells you matches were removed; narrow the query (a channel, a user,
dates) to see them.

Reply:
  status            ok; degraded: results, but a match may be missing right
                    now (footers say where); no_match: no results
  tiers             the index tiers searched: joined, unjoined, monitoring;
                    a no_match with tiers [joined] may be a monitoring hit
  results[]         conversations, best match first: conversation, kind,
                    name, members (DM and group DM participants), weeks[]
    weeks[]         ISO week (UTC): week (2026-W41), from, to, days[]
    days[]          date (UTC), units[] in time order; a thread's units
                    sit under its parent's day
    units[]         a retrieved passage with its neighbours: kind thread
                    (thread_ts; a span of the thread's messages) or run (a
                    span of top-level messages, starting on that day); two
                    passages far apart in one thread are two units
      position      {from, to, of}: where the span sits, 1-based. Thread:
                    among the thread's messages, the parent is 1, of is the
                    thread's message count. Run: among the top-level
                    messages from the span's first day through its last
      parent        the thread's parent message, once per thread, on its
                    first unit; absent when a unit of the thread holds it
      messages[]    the span, oldest first, as the message records
                    ` + "`messages history`" + ` returns (its --help lists the fields:
                    ts, thread_ts, author, text, files, attachments, ...).
                    A neighbour's text (or the parent's) of 400 or more
                    characters is cut from the middle with
                    "[… N chars omitted …]"; ` + "`messages get`" + ` has it whole.
                    Search locates; read a whole thread with
                    ` + "`threads replies <conversation> <thread_ts>`" + `
                    (results[].conversation is the conversation id)
  footers[]         {kind, count, conversations}: hydrating (history still
                    being fetched, feed down, or index work still queued;
                    matches there may be missing;
                    count is how many conversations, conversations lists at
                    most 10 of them);
                    semantic_unavailable (vector addon
                    configured but not usable now: keyword results only;
                    reason and message say why; reason validating clears
                    within seconds, the others need a human to fix the
                    daemon's Postgres or embedder); embedder_changed (the
                    semantic index is being rebuilt: semantic matches may be
                    missing). The last two have empty conversations: they
                    concern every one
  truncated         true when dropped > 0 or retrieval_capped is not empty
  dropped           matches left out by a candidate/result cap or the
                    relevance cut, units past --limit, and matches where no
                    single message meets every filter (--user, --since,
                    --until) and, for a keyword match, holds a query word
  retrieval_capped  "lexical", "dense": legs that reached their candidate
                    count: more matches may exist; rerun with a tighter
                    filter
  freshness         a conversation block per result conversation. The
                    conversations a filter named without a result (with no
                    results, every conversation searched, so "no match" and
                    "not stored yet" stay distinguishable) share one block
                    with count and no conversation: each field holds for
                    all count of them (worst state, latest oldest_ts); a
                    single one keeps its own block. Recovery gaps do not
                    appear in search: no gap_pending, and state is omitted
                    when recovery is the only coverage warning. An omitted
                    state does not mean current. Use sync status for recovery
                    progress; search never waits for it
  query_duration_ms

To reply to a hit: ` + "`messages reply <conversation> <thread_ts>`" + `, with the
unit's thread_ts for a thread, or the message's own ts for a top-level
message.

--format prose renders the same reply as text.` + command.ReadsHelp

// NewCommand builds the search command.
func NewCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search <words>...",
		Short: "Search stored messages by keyword",
		Long:  long,
		Args:  cobra.MinimumNArgs(1),
	}
	var q wire.SearchQuery
	var since, until string
	cmd.Flags().StringArrayVar(&q.Channels, "channel", nil, "conversation id or name; repeatable")
	cmd.Flags().StringArrayVar(&q.DMs, "dm", nil, "member whose DMs and group DMs to search; repeatable")
	cmd.Flags().StringArrayVar(&q.Users, "user", nil, "author; repeatable")
	cmd.Flags().StringSliceVar(&q.Kinds, "kind", nil, "channel, private, dm, or group_dm; repeatable")
	cmd.Flags().StringVar(&since, "since", "", "oldest message: Slack ts, unix seconds, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().StringVar(&until, "until", "", "newest message: Slack ts, unix seconds, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().BoolVar(&q.IncludeUnjoined, "include-unjoined", false, "also search public channels the login is not in")
	cmd.Flags().BoolVar(&q.Monitoring, "monitoring", false, "search only monitoring conversations (alert feeds), keyword only")
	cmd.Flags().IntVar(&q.Limit, "limit", 0, "keep the best N result units (at most 100)")
	cmd.Flags().StringVar(&q.Mode, "mode", wire.SearchHybrid, "hybrid, keyword (words only), or semantic (meaning only)")
	cmd.Flags().StringVar(&q.Sort, "sort", wire.SearchRelevance, "relevance, newest, or oldest (date-biased relevance)")
	cmd.Flags().BoolVar(&q.All, "all", false, "require every query word in a match")
	command.FiniteProse(cmd, "search", func(cmd *cobra.Command, args []string) (wire.SearchResult, error) {
		var zero wire.SearchResult
		q.Query = strings.TrimSpace(strings.Join(args, " "))
		if q.Query == "" {
			return zero, command.UsageError(cmd, "the search query is empty")
		}
		if q.Monitoring && q.IncludeUnjoined {
			return zero, command.UsageError(cmd, "--monitoring already covers channels the login is not in; drop --include-unjoined")
		}
		if !slices.Contains(wire.SearchModes, q.Mode) {
			return zero, command.UsageError(cmd, fmt.Sprintf("--mode %q is not hybrid, keyword, or semantic", q.Mode))
		}
		if !slices.Contains(wire.SearchSorts, q.Sort) {
			return zero, command.UsageError(cmd, fmt.Sprintf("--sort %q is not relevance, newest, or oldest", q.Sort))
		}
		if cmd.Flags().Changed("limit") && q.Limit < 1 {
			return zero, command.UsageError(cmd, fmt.Sprintf("--limit %d is not 1 or more", q.Limit))
		}
		var err error
		if q.Since, err = command.ParseTime(cmd, "since", since, false); err != nil {
			return zero, err
		}
		if q.Until, err = command.ParseTime(cmd, "until", until, true); err != nil {
			return zero, err
		}
		var reply wire.SearchResult
		err = command.Get(cmd, deps.Daemon, wire.PathSearch, q.Values(), &reply)
		return reply, err
	}, render)
	return cmd
}
