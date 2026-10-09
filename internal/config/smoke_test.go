package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSmokeRoot(t *testing.T) {
	root := t.TempDir()
	marked := Paths{ConfigDir: root}
	require.NoError(t, os.WriteFile(filepath.Join(root, SmokeMarker), nil, 0o600))

	t.Setenv(EnvSmoke, "1")
	t.Setenv(EnvConfigDir, root)
	assert.True(t, SmokeRoot(marked, os.Getenv))

	t.Run("flag off", func(t *testing.T) {
		t.Setenv(EnvSmoke, "")
		assert.False(t, SmokeRoot(marked, os.Getenv))
	})
	t.Run("default config dir", func(t *testing.T) {
		t.Setenv(EnvConfigDir, "")
		assert.False(t, SmokeRoot(marked, os.Getenv))
	})
	t.Run("other dir", func(t *testing.T) {
		assert.False(t, SmokeRoot(Paths{ConfigDir: t.TempDir()}, os.Getenv))
	})
	t.Run("no marker", func(t *testing.T) {
		bare := t.TempDir()
		t.Setenv(EnvConfigDir, bare)
		assert.False(t, SmokeRoot(Paths{ConfigDir: bare}, os.Getenv))
	})
}
