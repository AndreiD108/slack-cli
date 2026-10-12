package mutate

import (
	"fmt"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"
	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func (f *fixture) sidebar() []userstate.Section {
	f.t.Helper()
	rows, err := userstate.Sections(f.st, f.t.Context(), team)
	require.NoError(f.t, err)
	return rows
}

func sectionIDs(rows []userstate.Section) []string {
	out := make([]string, len(rows))
	for i, s := range rows {
		out[i] = s.ID
	}
	return out
}

func TestSectionLifecycle(t *testing.T) {
	f := newFixture(t)
	a := decode[wire.SectionWritten](t)(f.m.SectionCreate(t.Context(), f.login,
		wire.SectionCreateRequest{AttemptID: "attempt-sec-1", Name: " Projects ", Emoji: "rocket"}))
	assert.Equal(t, wire.Section{ID: a.Section.ID, Name: "Projects", Type: "standard", Emoji: "rocket", Conversations: []string{}}, a.Section)
	b := decode[wire.SectionWritten](t)(f.m.SectionCreate(t.Context(), f.login,
		wire.SectionCreateRequest{AttemptID: "attempt-sec-2", Name: "Later"}))
	assert.Equal(t, []string{a.Section.ID, b.Section.ID}, sectionIDs(f.sidebar()))

	renamed := decode[wire.SectionWritten](t)(f.m.SectionRename(t.Context(), f.login,
		wire.SectionRenameRequest{AttemptID: "attempt-sec-3", Section: a.Section.ID, Name: "Work"}))
	assert.Equal(t, "Work", renamed.Section.Name)
	assert.Equal(t, "rocket", renamed.Section.Emoji, "rename keeps the emoji")
	set := f.srv.RequestsFor("users.channelSections.set")[0].Form
	assert.Equal(t, b.Section.ID, set.Get("next_channel_section_id"), "rename keeps the place")

	decode[wire.SectionWritten](t)(f.m.SectionMove(t.Context(), f.login,
		wire.SectionMoveRequest{AttemptID: "attempt-sec-4", Section: a.Section.ID, After: b.Section.ID}))
	assert.Equal(t, []string{b.Section.ID, a.Section.ID}, sectionIDs(f.sidebar()))
	decode[wire.SectionWritten](t)(f.m.SectionMove(t.Context(), f.login,
		wire.SectionMoveRequest{AttemptID: "attempt-sec-5", Section: a.Section.ID, After: "Lstars"}))
	assert.Equal(t, []string{a.Section.ID, b.Section.ID}, sectionIDs(f.sidebar()), "moved before the built-in channels section")

	added := decode[wire.SectionWritten](t)(f.m.SectionChannels(t.Context(), f.login,
		wire.SectionChannelsRequest{AttemptID: "attempt-sec-6", Section: a.Section.ID, Conversations: []string{"#general", "C1", "P1"}}, true))
	assert.Equal(t, []string{"C1", "P1"}, added.Section.Conversations)
	assert.Equal(t, []string{"C1", "P1"}, f.sidebar()[0].Channels)

	removed := decode[wire.SectionWritten](t)(f.m.SectionChannels(t.Context(), f.login,
		wire.SectionChannelsRequest{AttemptID: "attempt-sec-7", Section: a.Section.ID, Conversations: []string{"C1"}}, false))
	assert.Equal(t, []string{"P1"}, removed.Section.Conversations)
	assert.Equal(t, []string{"P1"}, f.sidebar()[0].Channels)

	deleted := decode[wire.SectionDeleted](t)(f.m.SectionDelete(t.Context(), f.login,
		wire.SectionTarget{AttemptID: "attempt-sec-8", Section: a.Section.ID}))
	assert.Equal(t, a.Section.ID, deleted.Section)
	assert.Equal(t, []string{b.Section.ID}, sectionIDs(f.sidebar()))
}

func TestBuiltInSectionsAreNotChanged(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.SectionRename(t.Context(), f.login, wire.SectionRenameRequest{AttemptID: "attempt-bi-1", Section: "Lchannels", Name: "x"})
	fe := failed(t, err)
	assert.Equal(t, failure.Usage, fe.Class)
	assert.Contains(t, fe.Message, "built-in channels")
	_, err = f.m.SectionDelete(t.Context(), f.login, wire.SectionTarget{AttemptID: "attempt-bi-2", Section: "Lstars"})
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Empty(t, f.srv.RequestsFor("users.channelSections.set"))
	assert.Empty(t, f.srv.RequestsFor("users.channelSections.delete"))
}

func TestSectionRefusals(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.SectionDelete(t.Context(), f.login, wire.SectionTarget{AttemptID: "attempt-sr-1", Section: "Snope"})
	fe := failed(t, err)
	assert.Equal(t, failure.NotFound, fe.Class)
	assert.Contains(t, fe.NextStep, "sections list")
	assert.Empty(t, f.srv.RequestsFor("users.channelSections.delete"))

	for _, call := range []func() (any, error){
		func() (any, error) {
			return f.m.SectionCreate(t.Context(), f.login, wire.SectionCreateRequest{AttemptID: "attempt-sr-2", Name: " "})
		},
		func() (any, error) {
			return f.m.SectionMove(t.Context(), f.login, wire.SectionMoveRequest{AttemptID: "attempt-sr-3", Section: "S1", After: "S1"})
		},
		func() (any, error) {
			return f.m.SectionChannels(t.Context(), f.login, wire.SectionChannelsRequest{AttemptID: "attempt-sr-4", Section: "S1"}, true)
		},
		func() (any, error) {
			return f.m.SectionRename(t.Context(), f.login, wire.SectionRenameRequest{AttemptID: "attempt-sr-5", Name: "x"})
		},
	} {
		_, err := call()
		assert.Equal(t, failure.Usage, failed(t, err).Class)
	}
}

func TestSectionChannelsMismatchIsConflict(t *testing.T) {
	f := newFixture(t)
	s := decode[wire.SectionWritten](t)(f.m.SectionCreate(t.Context(), f.login,
		wire.SectionCreateRequest{AttemptID: "attempt-sm-1", Name: "Ignored"}))
	f.srv.Reply("users.channelSections.channels.bulkUpdate", []byte(`{"ok":true}`))
	_, err := f.m.SectionChannels(t.Context(), f.login,
		wire.SectionChannelsRequest{AttemptID: "attempt-sm-2", Section: s.Section.ID, Conversations: []string{"C1"}}, true)
	fe := failed(t, err)
	assert.Equal(t, failure.Conflict, fe.Class)
	assert.Equal(t, 1, f.waits, "rechecked once")
	assert.Equal(t, attempts.AttemptFailed, f.attempt("attempt-sm-2").State)
}

func TestSectionRemoveOnTruncatedPageIsUnchecked(t *testing.T) {
	f := newFixture(t)
	s := decode[wire.SectionWritten](t)(f.m.SectionCreate(t.Context(), f.login,
		wire.SectionCreateRequest{AttemptID: "attempt-st-1", Name: "Big"}))
	f.srv.Reply("users.channelSections.get", fmt.Appendf(nil, `{"ok":true,"channel_section":{"channel_section_id":%q,
		"type":"standard","name":"Big","channel_ids_page":{"channel_ids":["C9"],"count":2,"cursor":"more"}}}`, s.Section.ID))
	_, err := f.m.SectionChannels(t.Context(), f.login,
		wire.SectionChannelsRequest{AttemptID: "attempt-st-2", Section: s.Section.ID, Conversations: []string{"C1"}}, false)
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, string(attempts.AttemptUncertain), fe.Details[wire.DetailAttemptState], "absence from a truncated page is not proof")
}
