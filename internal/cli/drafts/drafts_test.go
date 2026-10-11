package drafts_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDraftUsageBeforeDaemon(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{
		{"create", "C1"},
		{"create", "C1", "--text", "x", "--broadcast"},
		{"create", "C1", "--text", "x", "--blocks", "-"},
		{"create", "C1", "--file-title", "orphan"},
		{"edit", "Df1", "--text", "x"},
		{"edit", "Df1", "--version", "1700000000.000001"},
		{"delete", "Df1"},
		{"delete", "Df1", "--version", "1700000000.0000010"},
		{"list", "--limit", "0"},
		{"create", "C1", "--text", "x", "--consent-code", "code"},
	} {
		r := e.run(append([]string{"drafts"}, args...)...)
		assert.Equal(t, "usage", r.failure(t)["class"], "%v", args)
	}
	for _, args := range [][]string{
		{"list"},
		{"get", "Df1"},
		{"create", "C1", "--text", "x"},
		{"edit", "Df1", "--version", "1700000000.000001", "--remove-file", "F1"},
		{"delete", "Df1", "--version", "1700000000.000001"},
	} {
		assert.Equal(t, "daemon", e.run(append([]string{"drafts"}, args...)...).failure(t)["class"])
	}
}

func TestDraftScheduleRequiresExplicitInstant(t *testing.T) {
	e := newEnv(t)
	for _, at := range []string{"", "tomorrow", "2027-01-15", "2027-01-15T09:30:00", "2027-01-15T09:30:00.001Z", "2027-01-15T09:30:00.000Z"} {
		assert.Equal(t, "usage", e.run("drafts", "schedule", "Dr1", "--version", "1800000000.000001", "--at", at).failure(t)["class"], at)
	}
	for _, at := range []string{"2027-01-15T09:30:00Z", "2027-01-15T09:30:00+02:00", "2027-01-15T09:30:00-05:00"} {
		assert.Equal(t, "daemon", e.run("drafts", "schedule", "Dr1", "--version", "1800000000.000001", "--at", at).failure(t)["class"], at)
	}
}

func TestDraftNativeBlocksWithFilesAndBroadcast(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(t.TempDir(), "blocks.json")
	for _, raw := range []string{`null`, `[]`, `[null]`, `[{"type":"section","text":{"type":"mrkdwn","text":"x"}}]`, `{}`} {
		require.NoError(t, os.WriteFile(path, []byte(raw), 0o600))
		assert.Equal(t, "usage", e.run("drafts", "create", "C1", "--blocks", path).failure(t)["class"])
	}
	require.NoError(t, os.WriteFile(path, []byte(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"x"}]}]}]`), 0o600))
	assert.Equal(t, "daemon", e.run("drafts", "create", "C1", "--blocks", path, "--file", path, "--thread-ts", "1700000000.000001", "--broadcast").failure(t)["class"])
}
