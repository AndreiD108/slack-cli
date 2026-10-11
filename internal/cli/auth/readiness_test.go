package auth

import (
	"testing"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/stretchr/testify/assert"
)

func TestArchiveConditionRequiresCoverageNotJustIdle(t *testing.T) {
	assert.Equal(t, "unknown", archiveCondition(nil))
	for _, state := range []string{wire.SyncDisabled, wire.SyncExpired, wire.SyncBlocked, wire.SyncStarting, wire.SyncSyncing} {
		assert.Equal(t, state, archiveCondition(&wire.SyncLogin{State: state, Feed: wire.SyncFeed{State: wire.FeedLive}}))
	}
	s := &wire.SyncLogin{State: wire.SyncIdle, Feed: wire.SyncFeed{State: wire.FeedConnecting}}
	assert.Equal(t, "waiting", archiveCondition(s))
	s.Feed.State = wire.FeedLive
	s.Feed.Reconciling = 1
	assert.Equal(t, "waiting", archiveCondition(s))
	s.Feed.Reconciling = 0
	assert.Equal(t, "caught_up", archiveCondition(s))
	s.LastError = &wire.SyncLastError{}
	assert.Equal(t, "waiting", archiveCondition(s))
}
