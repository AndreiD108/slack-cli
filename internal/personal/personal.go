// Package personal keeps the login's own organization resources in the
// archive: saved items (Slack's Later list, reminders included), read
// markers, and sidebar sections. It maps Slack's objects to store rows,
// applies their websocket events, and re-reads each resource whole.
package personal

import (
	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Resources, named as their freshness scopes.
const (
	Saved    = wire.ScopeSaved
	Markers  = wire.ScopeReadMarkers
	Sections = wire.ScopeSections
	Drafts   = wire.ScopeDrafts
)

// Resources lists every resource in refresh order.
var Resources = []string{Saved, Markers, Sections, Drafts}

// Event kinds Slack sends for the resources.
const (
	KindSavedAdded              = "saved_added"
	KindSavedUpdated            = "saved_updated"
	KindSavedDeleted            = "saved_deleted"
	KindChannelMarked           = "channel_marked"
	KindGroupMarked             = "group_marked"
	KindIMMarked                = "im_marked"
	KindMPIMMarked              = "mpim_marked"
	KindThreadMarked            = "thread_marked"
	KindSectionUpserted         = "channel_section_upserted"
	KindSectionDeleted          = "channel_section_deleted"
	KindSectionChannelsUpserted = "channel_sections_channels_upserted"
	KindSectionChannelsRemoved  = "channel_sections_channels_removed"
)

var resourceOf = map[string]string{
	"draft_create": Drafts, "draft_update": Drafts, "draft_delete": Drafts, "draft_send": Drafts,
	KindSavedAdded: Saved, KindSavedUpdated: Saved, KindSavedDeleted: Saved,
	KindChannelMarked: Markers, KindGroupMarked: Markers, KindIMMarked: Markers, KindMPIMMarked: Markers,
	KindThreadMarked:    Markers,
	KindSectionUpserted: Sections, KindSectionDeleted: Sections,
	KindSectionChannelsUpserted: Sections, KindSectionChannelsRemoved: Sections,
}

// ResourceOf is the resource an event kind changes; "" for other kinds.
func ResourceOf(kind string) string { return resourceOf[kind] }

// Register adds a handler for every resource event kind. The handlers
// publish nothing: these resources are not watchable.
func Register(r *apply.Registry) {
	r.Register(KindDraftObserved, draftObserved)
	for _, kind := range []string{"draft_create", "draft_update", "draft_delete", "draft_send"} {
		r.Register(kind, draftChanged)
	}
	for _, k := range []string{KindSavedAdded, KindSavedUpdated, KindSavedDeleted} {
		r.Register(k, savedEvent)
	}
	for _, k := range []string{KindChannelMarked, KindGroupMarked, KindIMMarked, KindMPIMMarked} {
		r.Register(k, marked)
	}
	r.Register(KindThreadMarked, threadMarked)
	r.Register(KindSectionUpserted, sectionUpserted)
	r.Register(KindSectionDeleted, sectionDeleted)
	r.Register(KindSectionChannelsUpserted, func(env apply.Env, ev apply.Event) (apply.Result, error) {
		return sectionChannels(env, ev, true)
	})
	r.Register(KindSectionChannelsRemoved, func(env apply.Env, ev apply.Event) (apply.Result, error) {
		return sectionChannels(env, ev, false)
	})
}
