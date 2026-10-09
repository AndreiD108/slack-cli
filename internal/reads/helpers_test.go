package reads

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

const team = "T1"

// seeded is a bound temp store holding a small workspace:
//
//	users    U1 ana (self), U2 bob, U3 "Bob" by display name, U4 deactivated
//	C1       #general, joined, 8 top-level messages, a thread on the newest
//	C2       #random, unjoined, archived
//	D1       DM with U2; G1 group DM mpdm-ana--bob-1
func seeded(t *testing.T) (*Reader, Scope) {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "acme.slack.com", Login: "a", UserID: "U1", Generation: 1}))
	write(t, st, func(tx *store.TeamTx) error {
		for _, u := range []store.User{
			{
				ID: "U1", Name: "ana", DisplayName: "Ana", RealName: "Ana Pop",
				Raw: json.RawMessage(`{"tz":"Europe/Bucharest","profile":{"email":"ana@acme.test","title":"Engineer"}}`),
			},
			{ID: "U2", Name: "bob", DisplayName: "Bob", RealName: "Robert"},
			{ID: "U3", Name: "rob", DisplayName: "bob"},
			{ID: "U4", Name: "gone", Deleted: true},
		} {
			if err := tx.UpsertUser(u); err != nil {
				return err
			}
		}
		for _, c := range []store.Conversation{
			{
				ID: "C1", Kind: store.KindChannel, Name: "general", Joined: true, Created: 1700000000,
				Raw: json.RawMessage(`{"num_members":3}`),
			},
			{ID: "C2", Kind: store.KindChannel, Name: "random", Archived: true},
			{ID: "D1", Kind: store.KindDM, DMUserID: "U2", Joined: true},
			{ID: "G1", Kind: store.KindGroupDM, Name: "mpdm-ana--bob-1", Joined: true},
		} {
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		if err := tx.SetMembers("D1", []string{"U1", "U2"}); err != nil {
			return err
		}
		for i := 1; i <= 8; i++ {
			if _, err := tx.WriteMessage(store.Message{Conversation: "C1", TS: ts(i), User: "U2", Text: fmt.Sprintf("message %d", i)}, nil, nil); err != nil {
				return err
			}
		}
		return nil
	})
	return &Reader{Store: st}, Scope{TeamID: team, Workspace: "acme.slack.com", FeedLive: true, ListedAt: time.Unix(1700000000, 0), UsersListedAt: time.Unix(1700000000, 0)}
}

func write(t *testing.T, st *store.Store, fn func(*store.TeamTx) error) {
	t.Helper()
	require.NoError(t, st.WriteTeam(t.Context(), store.Scope{TeamID: team, Generation: 1}, fn))
}

func ts(i int) string { return fmt.Sprintf("17000000%02d.000100", i) }
