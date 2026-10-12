package wire

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// PathSearch is the search route; it acts for the X-Slack-CLI-Login login.
const PathSearch = "/v1/search" // SearchQuery

// DefaultSearchLimit caps result units and, for relevance sorting, the per-leg
// candidate count and fused chunks entering the cut; internal, not what Limit sets.
const DefaultSearchLimit = 100

// SearchQuery is one search. Entries within a list are alternatives; lists
// combine with AND. Channels and DMs are resolved by the daemon: Channels
// name conversations (id, name, #name, @member), DMs name members whose DM
// and group DM conversations qualify. Since and Until are Slack ts bounds.
// Results are always cut where relevance drops sharply; Limit, when set,
// keeps the best Limit units of what remains (at most 100). Sort biases relevance
// toward matching dates; empty means relevance alone. Monitoring searches its tier alone, by
// keyword only; it excludes IncludeUnjoined. Mode picks the retrieval legs
// ("" is hybrid); All requires every query term in a chunk.
type SearchQuery struct {
	Query           string
	Channels        []string
	DMs             []string
	Users           []string
	Kinds           []string
	Since           string
	Until           string
	IncludeUnjoined bool
	Monitoring      bool
	Limit           int
	Mode            string
	Sort            string // empty means relevance
	All             bool
}

// Search modes.
const (
	SearchHybrid   = "hybrid"   // keyword and dense legs, fused
	SearchKeyword  = "keyword"  // the lexical leg alone
	SearchSemantic = "semantic" // the dense leg alone
)

// SearchModes lists the modes in help order.
var SearchModes = []string{SearchHybrid, SearchKeyword, SearchSemantic}

// Search sort preferences; dates bias relevance rather than impose time order.
const (
	SearchRelevance = "relevance"
	SearchNewest    = "newest"
	SearchOldest    = "oldest"
)

// SearchSorts lists sort preferences in help order.
var SearchSorts = []string{SearchRelevance, SearchNewest, SearchOldest}

// Values encodes q as query parameters.
func (q SearchQuery) Values() url.Values {
	v := url.Values{"q": {q.Query}}
	for key, list := range map[string][]string{"channel": q.Channels, "dm": q.DMs, "user": q.Users, "kind": q.Kinds} {
		if len(list) > 0 {
			v[key] = list
		}
	}
	setNonEmpty(v, "since", q.Since)
	setNonEmpty(v, "until", q.Until)
	if q.IncludeUnjoined {
		v.Set("include_unjoined", "true")
	}
	if q.Monitoring {
		v.Set("monitoring", "true")
	}
	setLimit(v, q.Limit)
	setNonEmpty(v, "mode", q.Mode)
	setNonEmpty(v, "sort", q.Sort)
	if q.All {
		v.Set("all", "true")
	}
	return v
}

// ParseSearchQuery decodes Values; a bad value is a usage failure.
func ParseSearchQuery(v url.Values) (SearchQuery, error) {
	q := SearchQuery{
		Query: v.Get("q"), Channels: v["channel"], DMs: v["dm"], Users: v["user"], Kinds: v["kind"],
		Since: v.Get("since"), Until: v.Get("until"),
	}
	if q.Query == "" {
		return q, failure.New(failure.Usage, "the search query is empty", "run `slack-cli search --help`")
	}
	unjoined, err := parseBool(v, "include_unjoined")
	if err != nil {
		return q, err
	}
	q.IncludeUnjoined = unjoined != nil && *unjoined
	monitoring, err := parseBool(v, "monitoring")
	if err != nil {
		return q, err
	}
	q.Monitoring = monitoring != nil && *monitoring
	if q.Monitoring && q.IncludeUnjoined {
		return q, failure.New(failure.Usage, "--monitoring and --include-unjoined do not combine",
			"the monitoring tier spans joined and unjoined conversations; drop --include-unjoined")
	}
	if s := v.Get("limit"); s != "" {
		if q.Limit, err = strconv.Atoi(s); err != nil || q.Limit < 1 {
			return q, failure.New(failure.Usage, fmt.Sprintf("limit %q is not a positive number", s),
				"pass --limit 1 or more, or leave it out for every result past the relevance cut")
		}
	}
	if q.Mode = v.Get("mode"); q.Mode != "" && !slices.Contains(SearchModes, q.Mode) {
		return q, failure.New(failure.Usage, fmt.Sprintf("--mode %q is not a search mode", q.Mode),
			"pass --mode hybrid, keyword, or semantic")
	}
	if q.Sort = v.Get("sort"); q.Sort != "" && !slices.Contains(SearchSorts, q.Sort) {
		return q, failure.New(failure.Usage, fmt.Sprintf("--sort %q is not a search sort", q.Sort),
			"pass --sort relevance, newest, or oldest")
	}
	all, err := parseBool(v, "all")
	if err != nil {
		return q, err
	}
	q.All = all != nil && *all
	return q, nil
}

// Search statuses.
const (
	SearchOK       = "ok"       // results, nothing hydrating, sync on, no addon warning
	SearchDegraded = "degraded" // results, with footers saying what may be missing
	SearchNoMatch  = "no_match" // no results; freshness says how far the scope is stored
)

// Search footer kinds.
const (
	FooterHydrating = "hydrating" // history still being fetched, or index work still queued
	// FooterSyncOff: sync is off for the login; Reason is sync_disabled or
	// login_expired.
	FooterSyncOff = "sync_off"
	// FooterSemanticUnavailable: the vector addon is configured but its
	// leg did not run; results are keyword-only. Reason is a Semantic*.
	FooterSemanticUnavailable = "semantic_unavailable"
	// FooterEmbedderChanged: the vector index is being rebuilt for a new
	// embedder; semantic results cover only part of the archive.
	FooterEmbedderChanged = "embedder_changed"
)

// Search unit kinds.
const (
	UnitThread = "thread" // a span of one thread
	UnitRun    = "run"    // a span of top-level messages, starting on one day
)

// Search tiers, as SearchResult.Tiers names them.
const (
	TierJoined     = "joined"     // conversations the login is in, left private channels included
	TierUnjoined   = "unjoined"   // public channels the login is not in
	TierMonitoring = "monitoring" // conversations that are nearly all bot output; keyword only
)

// SearchResult is the search reply.
type SearchResult struct {
	Status string `json:"status"`
	// Tiers names the index tiers the search covered.
	Tiers   []string             `json:"tiers"`
	Results []SearchConversation `json:"results"`
	Footers []SearchFooter       `json:"footers"`
	// Truncated is true when Dropped > 0 or RetrievalCapped is not empty.
	Truncated bool `json:"truncated"`
	// Dropped counts matching chunks the cap, the knee, or the message filter
	// removed, plus units past Limit.
	Dropped int `json:"dropped"`
	// RetrievalCapped lists the legs (lexical, dense) that returned their
	// full candidate count: more matches may exist.
	RetrievalCapped []string `json:"retrieval_capped"`
	// Freshness has a block for each hydrating result conversation; the
	// hydrating conversations a filter named without a result (with no
	// results, the whole filtered scope) share one block with Count, or keep
	// their own when there is one. With sync off it is the login block alone.
	Freshness       []Freshness `json:"freshness,omitempty"`
	QueryDurationMS int64       `json:"query_duration_ms"`
}

// SearchConversation is one conversation's hits, chronological inside.
type SearchConversation struct {
	Conversation string       `json:"conversation"`
	Kind         string       `json:"kind"`
	Name         string       `json:"name,omitempty"`    // empty for DMs
	Members      []MemberRef  `json:"members,omitempty"` // DM and group DM participants
	Weeks        []SearchWeek `json:"weeks"`
}

// SearchWeek is one ISO week (UTC).
type SearchWeek struct {
	Week string      `json:"week"` // 2026-W41
	From string      `json:"from"` // Monday, YYYY-MM-DD
	To   string      `json:"to"`   // Sunday
	Days []SearchDay `json:"days"`
}

// SearchDay is one UTC day.
type SearchDay struct {
	Date  string       `json:"date"` // YYYY-MM-DD
	Units []SearchUnit `json:"units"`
}

// SearchUnit is a retrieved passage with its neighbours: a span of a
// thread or of a day's top-level messages, oldest first, as compact
// message records. A neighbour's text of 400 or more characters is cut
// from the middle with a "[… N chars omitted …]" marker.
type SearchUnit struct {
	Kind     string         `json:"kind"`
	ThreadTS string         `json:"thread_ts,omitempty"`
	Position SearchPosition `json:"position"`
	// Parent is the thread's parent, at most once per thread per reply, on
	// the thread's first unit; absent when a unit of the thread contains it.
	Parent   *Message  `json:"parent,omitempty"`
	Messages []Message `json:"messages"`
}

// SearchPosition places a unit's span in its container, 1-based: a
// thread's messages (the parent is 1), or the top-level messages of the
// days the span covers. Of is the container's message count.
type SearchPosition struct {
	From int `json:"from"`
	To   int `json:"to"`
	Of   int `json:"of"`
}

// FooterConversationsCap is how many conversation ids a footer lists.
const FooterConversationsCap = 10

// SearchFooter marks a degraded result and the conversations it concerns.
type SearchFooter struct {
	Kind string `json:"kind"`
	// Count is how many conversations the footer concerns; Conversations
	// lists at most FooterConversationsCap of them. Both are empty for
	// addon footers: they concern every conversation.
	Count         int      `json:"count,omitempty"`
	Conversations []string `json:"conversations,omitempty"`
	Reason        string   `json:"reason,omitempty"`  // semantic_unavailable and sync_off
	Message       string   `json:"message,omitempty"` // semantic_unavailable only: what is wrong and who fixes it
}
