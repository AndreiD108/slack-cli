package sync_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisableWritesRegistryWithoutDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")

	doc := e.run("sync", "disable").doc(t)
	assert.Equal(t, "sync_setting", doc["kind"])
	login := doc["login"].(map[string]any)
	assert.Equal(t, "acme", login["name"])
	assert.Equal(t, false, login["sync_enabled"])
	daemon := doc["daemon"].(map[string]any)
	assert.Equal(t, false, daemon["reloaded"])
	assert.Contains(t, daemon["note"], "the registry is saved")
	assert.NotEmpty(t, daemon["next_step"])

	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.False(t, reg.Find("acme").SyncEnabled)

	doc = e.run("sync", "enable", "--login", "acme").doc(t)
	assert.Equal(t, true, doc["login"].(map[string]any)["sync_enabled"])
	assert.Equal(t, "24h", doc["login"].(map[string]any)["unjoined_rescan"])
}

func TestEnableSetsUnjoinedRescan(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")

	doc := e.run("sync", "enable", "--unjoined-rescan", "90m").doc(t)
	assert.Equal(t, "1h30m", doc["login"].(map[string]any)["unjoined_rescan"])
	doc = e.run("sync", "disable").doc(t)
	assert.Equal(t, "1h30m", doc["login"].(map[string]any)["unjoined_rescan"], "disable keeps the period")
	doc = e.run("sync", "enable").doc(t)
	assert.Equal(t, "1h30m", doc["login"].(map[string]any)["unjoined_rescan"], "enable without the flag keeps it")

	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(5400), reg.Find("acme").UnjoinedRescanSeconds)
}

func TestEnableSetsHistoryDays(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")

	doc := e.run("sync", "enable", "--history-days", "365").doc(t)
	login := doc["login"].(map[string]any)
	assert.InDelta(t, 365, login["history_days"], 0)
	assert.NotEmpty(t, login["history_floor_at"])
	doc = e.run("sync", "disable").doc(t)
	assert.InDelta(t, 365, doc["login"].(map[string]any)["history_days"], 0, "disable keeps the days")

	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	l := reg.Find("acme")
	assert.Equal(t, int64(365), l.HistoryDays)
	assert.Equal(t, l.LoggedInAt, l.HistoryAnchorAt, "the anchor is the first login")
}

func TestSyncFailures(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	for _, tc := range []struct {
		args  []string
		class string
		code  int
	}{
		{args: []string{"sync", "enable", "--login", "nope"}, class: "not_found", code: 5},
		{args: []string{"sync", "enable", "--consent-code", "x"}, class: "usage", code: 2},
		{args: []string{"sync", "enable", "--unjoined-rescan", "30m"}, class: "usage", code: 2},
		{args: []string{"sync", "enable", "--unjoined-rescan", "721h"}, class: "usage", code: 2},
		{args: []string{"sync", "disable", "--unjoined-rescan", "2h"}, class: "usage", code: 2},
		{args: []string{"sync", "enable", "--history-days", "59"}, class: "usage", code: 2},
		{args: []string{"sync", "enable", "--history-days", "10000"}, class: "usage", code: 2},
		{args: []string{"sync", "disable", "--history-days", "90"}, class: "usage", code: 2},
		{args: []string{"sync", "enable", "--format", "prose"}, class: "usage", code: 2},
		{args: []string{"sync", "status"}, class: "daemon", code: 8},
		{args: []string{"sync", "status", "--pretty"}, class: "daemon", code: 8},
		{args: []string{"sync", "status", "--pretty", "--format", "prose"}, class: "usage", code: 2},
		{args: []string{"sync", "enable", "--pretty"}, class: "usage", code: 2},
		{args: []string{"auth", "list", "--pretty"}, class: "usage", code: 2},
	} {
		r := e.run(tc.args...)
		f := r.failure(t)
		assert.Equal(t, tc.class, f["class"], tc.args)
		assert.Equal(t, tc.code, r.code, tc.args)
		assert.NotEmpty(t, f["next_step"], tc.args)
	}
}
