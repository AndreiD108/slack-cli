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
		{args: []string{"sync", "status", "--format", "prose"}, class: "usage", code: 2},
		{args: []string{"sync", "status"}, class: "daemon", code: 8},
	} {
		r := e.run(tc.args...)
		f := r.failure(t)
		assert.Equal(t, tc.class, f["class"], tc.args)
		assert.Equal(t, tc.code, r.code, tc.args)
		assert.NotEmpty(t, f["next_step"], tc.args)
	}
}
