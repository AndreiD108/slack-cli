package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// installLayout writes lib/slack-cli, lib/assets with the given installer body, and
// a bin/slack-cli link like the installer's; version "" leaves out assets/VERSION.
func installLayout(t *testing.T, installer, version string) (link, lib string) {
	t.Helper()
	root := t.TempDir()
	lib = filepath.Join(root, "lib")
	scripts := filepath.Join(lib, "assets", "scripts", "install")
	require.NoError(t, os.MkdirAll(scripts, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(lib, "slack-cli"), nil, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(scripts, "install.sh"), []byte(installer), 0o644))
	if version != "" {
		require.NoError(t, os.WriteFile(filepath.Join(lib, "assets", "VERSION"), []byte(version+"\n"), 0o644))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "bin"), 0o755))
	link = filepath.Join(root, "bin", "slack-cli")
	require.NoError(t, os.Symlink(filepath.Join(lib, "slack-cli"), link))
	return link, lib
}

func failureClass(t *testing.T, err error) failure.Class {
	t.Helper()
	var f *failure.Error
	require.ErrorAs(t, err, &f)
	return f.Class
}

func TestUpdateRunsInstallerBesideLinkedBinary(t *testing.T) {
	link, lib := installLayout(t, `printf 'v1.3.0\n' >"$(dirname "$0")/../../VERSION"`, "v1.2.0")
	doc, err := update(t.Context(), link, "v1.2.0")
	require.NoError(t, err)
	assert.Equal(t, updateDoc{Previous: "v1.2.0", Version: "v1.3.0", Updated: true}, doc)
	got, err := os.ReadFile(filepath.Join(lib, "assets", "VERSION"))
	require.NoError(t, err)
	assert.Equal(t, "v1.3.0\n", string(got))
}

func TestUpdateAlreadyLatest(t *testing.T) {
	link, _ := installLayout(t, `true`, "v1.2.0")
	doc, err := update(t.Context(), link, "v1.2.0")
	require.NoError(t, err)
	assert.False(t, doc.Updated)
	assert.Equal(t, "v1.2.0", doc.Version)
}

func TestUpdateRefusesSourceInstallWithoutRunningInstaller(t *testing.T) {
	link, lib := installLayout(t, `touch "$(dirname "$0")/ran"`, "")
	_, err := update(t.Context(), link, "dcc4466")
	assert.Equal(t, failure.Conflict, failureClass(t, err))
	assert.NoFileExists(t, filepath.Join(lib, "assets", "scripts", "install", "ran"))
}

func TestUpdateRefusesBinaryWithoutInstaller(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "slack-cli")
	require.NoError(t, os.WriteFile(exe, nil, 0o755))
	_, err := update(t.Context(), exe, "dev")
	assert.Equal(t, failure.NotFound, failureClass(t, err))
}

func TestUpdateReportsInstallerError(t *testing.T) {
	link, _ := installLayout(t, `echo '[install] downloading'; echo '[install] ERROR: download failed; installation unchanged' >&2; exit 1`, "v1.2.0")
	_, err := update(t.Context(), link, "v1.2.0")
	var f *failure.Error
	require.ErrorAs(t, err, &f)
	assert.Equal(t, failure.Internal, f.Class)
	assert.Equal(t, "the installer failed: download failed; installation unchanged", f.Message)
}
