package search

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// plan is a search query with its filters resolved to ids.
type plan struct {
	terms []string
	// conversations restricts the search when non-nil; an empty set matches
	// nothing.
	conversations map[string]bool
	// named are the conversations --channel and --dm selected; search
	// reports their freshness even when they have no hit.
	named   []store.Conversation
	kinds   map[store.Kind]bool // nil: every kind
	authors []string
	since   string
	until   string
	tiers   []store.Tier
}

var normalTS = regexp.MustCompile(`^\d{10}\.\d{6}$`)

func (s *Searcher) plan(ctx context.Context, sc reads.Scope, q wire.SearchQuery) (plan, error) {
	p := plan{terms: Terms(q.Query), since: q.Since, until: q.Until, tiers: []store.Tier{store.TierJoined}}
	if len(p.terms) == 0 {
		return p, failure.New(failure.Usage, fmt.Sprintf("the query %q has no letters or digits to search for", q.Query),
			"pass words to search for; see `slack-cli search --help`")
	}
	for _, b := range []struct{ flag, v string }{{"since", q.Since}, {"until", q.Until}} {
		if b.v != "" && !normalTS.MatchString(b.v) {
			return p, failure.New(failure.Usage, fmt.Sprintf("%s %q is not a normalized Slack ts", b.flag, b.v),
				"upgrade the CLI and daemon together, then rerun the command")
		}
	}
	for _, k := range q.Kinds {
		switch kind := store.Kind(k); kind {
		case store.KindChannel, store.KindPrivate, store.KindDM, store.KindGroupDM:
			if p.kinds == nil {
				p.kinds = map[store.Kind]bool{}
			}
			p.kinds[kind] = true
		default:
			return p, failure.New(failure.Usage, fmt.Sprintf("--kind %q is not a conversation kind", k),
				"pass --kind channel, private, dm, or group_dm")
		}
	}
	unjoined := q.IncludeUnjoined
	if len(q.Channels) > 0 {
		set := map[string]bool{}
		for _, name := range q.Channels {
			c, err := s.Reads.OneConversation(ctx, sc, name)
			if err != nil {
				return p, err
			}
			unjoined = unjoined || store.TierOf(c.Kind, c.Joined) == store.TierUnjoined
			p.add(set, c)
		}
		p.conversations = set
	}
	if len(q.DMs) > 0 {
		set, err := s.directWith(ctx, sc, &p, q.DMs)
		if err != nil {
			return p, err
		}
		if p.conversations == nil {
			p.conversations = set
		} else {
			maps.DeleteFunc(p.conversations, func(id string, _ bool) bool { return !set[id] })
		}
	}
	for _, name := range q.Users {
		u, err := s.Reads.OneMember(ctx, sc, name)
		if err != nil {
			return p, err
		}
		p.authors = append(p.authors, u.ID)
	}
	if unjoined {
		p.tiers = append(p.tiers, store.TierUnjoined)
	}
	return p, nil
}

func (p *plan) add(set map[string]bool, c store.Conversation) {
	if !set[c.ID] && !slices.ContainsFunc(p.named, func(n store.Conversation) bool { return n.ID == c.ID }) {
		p.named = append(p.named, c)
	}
	set[c.ID] = true
}

// directWith returns the DMs and group DMs that include any of the members.
func (s *Searcher) directWith(ctx context.Context, sc reads.Scope, p *plan, queries []string) (map[string]bool, error) {
	ids := map[string]bool{}
	for _, name := range queries {
		u, err := s.Reads.OneMember(ctx, sc, name)
		if err != nil {
			return nil, err
		}
		ids[u.ID] = true
	}
	st := s.Reads.Store
	direct, err := st.Conversations(ctx, sc.TeamID, store.ConversationFilter{
		Kinds: []store.Kind{store.KindDM}, DMUsers: slices.Collect(maps.Keys(ids)),
	})
	if err != nil {
		return nil, err
	}
	groups, err := st.Conversations(ctx, sc.TeamID, store.ConversationFilter{Kinds: []store.Kind{store.KindGroupDM}})
	if err != nil {
		return nil, err
	}
	groupIDs := make([]string, len(groups))
	for i, g := range groups {
		groupIDs[i] = g.ID
	}
	members, err := st.ConversationMembers(ctx, sc.TeamID, groupIDs)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if slices.ContainsFunc(members[g.ID], func(id string) bool { return ids[id] }) {
			direct = append(direct, g)
		}
	}
	if len(direct) == 0 {
		return nil, failure.New(failure.NotFound,
			fmt.Sprintf("the archive has no direct conversation with %s", strings.Join(queries, " or ")),
			"run `slack-cli conversations list --kind dm --kind group_dm` to see stored direct conversations")
	}
	set := map[string]bool{}
	for _, c := range direct {
		p.add(set, c)
	}
	return set, nil
}

// allows reports whether a conversation is in the plan's scope: its current
// tier is searched and it passes the conversation and kind filters.
func (p plan) allows(c store.Conversation) bool {
	return slices.Contains(p.tiers, store.TierOf(c.Kind, c.Joined)) &&
		(p.conversations == nil || p.conversations[c.ID]) && (p.kinds == nil || p.kinds[c.Kind])
}

func (p plan) kindList() []store.Kind {
	if p.kinds == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(p.kinds))
}
