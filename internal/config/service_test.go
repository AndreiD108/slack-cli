package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceSteps(t *testing.T) {
	assert.Contains(t, startStep("linux"), "`systemctl --user start slack-cli.service`")
	assert.Contains(t, restartStep("linux"), "`systemctl --user restart slack-cli.service`")
	assert.Contains(t, startStep("darwin"), "`launchctl kickstart gui/$(id -u)/com.slack-cli.daemon`")
	assert.Contains(t, restartStep("darwin"), "`launchctl kickstart -k gui/$(id -u)/com.slack-cli.daemon`")
	for _, step := range []string{startStep("linux"), restartStep("darwin")} {
		assert.Contains(t, step, "scripts/install/install.sh")
	}
	assert.Contains(t, vacuumStep("linux"), "`systemctl --user stop slack-cli.service`, run `slack-cli vacuum`, then start it with `systemctl --user start slack-cli.service`")
	assert.Contains(t, vacuumStep("darwin"), "`launchctl bootout gui/$(id -u)/com.slack-cli.daemon`, run `slack-cli vacuum`, then start it with `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.slack-cli.daemon.plist`")
}

// The install script and its templates must name the service the steps name.
func TestServiceNamesMatchInstallScript(t *testing.T) {
	root := filepath.Join("..", "..", "scripts", "install")
	script, err := os.ReadFile(filepath.Join(root, "install.sh"))
	require.NoError(t, err)
	assert.Contains(t, string(script), "\nSYSTEMD_UNIT="+SystemdUnit+"\n")
	assert.Contains(t, string(script), "\nLAUNCHD_LABEL="+LaunchdLabel+"\n")
	assert.FileExists(t, filepath.Join(root, "units", SystemdUnit+".tmpl"))
	plist, err := os.ReadFile(filepath.Join(root, "units", LaunchdLabel+".plist.tmpl"))
	require.NoError(t, err)
	assert.Contains(t, string(plist), "<string>"+LaunchdLabel+"</string>")
}
