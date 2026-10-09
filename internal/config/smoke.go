package config

import (
	"os"
	"path/filepath"
)

// Smoke harness environment. The cookie and consent variables are read only
// under a smoke root.
const (
	EnvSmoke        = "SLACK_CLI_SMOKE"
	EnvSmokeXOXD    = "SLACK_CLI_SMOKE_XOXD"
	EnvSmokeConsent = "SLACK_CLI_SMOKE_CONSENT"
)

// SmokeMarker is the file the smoke harness creates in its configuration
// root; without it the smoke overrides stay off.
const SmokeMarker = ".smoke-root"

// SmokeRoot reports whether p is a smoke root: SLACK_CLI_SMOKE=1, the
// configuration directory set through SLACK_CLI_CONFIG_DIR, and the marker
// file present in it. A user's real registry never qualifies.
func SmokeRoot(p Paths, getenv func(string) string) bool {
	if getenv(EnvSmoke) != "1" {
		return false
	}
	override := getenv(EnvConfigDir)
	if override == "" || filepath.Clean(override) != p.ConfigDir {
		return false
	}
	info, err := os.Lstat(filepath.Join(p.ConfigDir, SmokeMarker))
	return err == nil && info.Mode().IsRegular()
}
