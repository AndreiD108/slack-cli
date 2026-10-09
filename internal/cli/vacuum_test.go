package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestVacuumDocumentAndRefusals(t *testing.T) {
	dir := t.TempDir()
	deps := Dependencies{Paths: func() (config.Paths, error) {
		return config.Paths{Socket: "/run/s.sock", DataDir: dir, ConfigDir: "/c"}, nil
	}}
	r := run(t, deps, []string{"vacuum"})
	assert.Equal(t, 5, r.code, "no archive yet")
	assert.Equal(t, "not_found", decodeError(t, r.stderr)["class"])

	s, err := store.Open(t.Context(), store.Options{Dir: dir})
	require.NoError(t, err)
	r = run(t, deps, []string{"vacuum"})
	assert.Equal(t, 8, r.code, "the daemon holds the archive")
	assert.Contains(t, decodeError(t, r.stderr)["next_step"], "`slack-cli vacuum`")
	require.NoError(t, s.Close())

	r = run(t, deps, []string{"vacuum"})
	assert.Equal(t, 0, r.code)
	assert.Empty(t, r.stderr)
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	assert.Equal(t, "vacuum", doc["kind"])
	assert.Equal(t, filepath.Join(dir, store.FileName), doc["path"])
	assert.Positive(t, doc["bytes_before"])
	assert.Positive(t, doc["bytes_after"])
	assert.Contains(t, doc, "seconds")

	r = run(t, deps, []string{"vacuum", "--consent-code", "1234"})
	assert.Equal(t, 2, r.code)
}
