package config

import (
	"fmt"
	"runtime"
)

// Service names the install script gives the daemon; its templates must match.
const (
	SystemdUnit  = "slack-cli.service"
	LaunchdLabel = "com.slack-cli.daemon"
)

// StartStep is the next step for a CLI that finds no daemon: the platform's
// service start command from scripts/install/install.sh.
func StartStep() string { return startStep(runtime.GOOS) }

// RestartStep is the next step when the running daemon is unusable or of
// another protocol version.
func RestartStep() string { return restartStep(runtime.GOOS) }

func startStep(goos string) string {
	return fmt.Sprintf("ask the human to start the daemon with `%s`, or to install it with the slack-cli "+
		"README installation command; agents do not start it", serviceCommand(goos, false))
}

func restartStep(goos string) string {
	return fmt.Sprintf("ask the human to restart the daemon with `%s`; after an upgrade, rerunning the slack-cli "+
		"installed ~/.local/lib/slack-cli/assets/scripts/install/install.sh restarts it", serviceCommand(goos, true))
}

// VacuumStep is the human's step to return the space a migration freed:
// stop the daemon, vacuum the archive, start it again.
func VacuumStep() string { return vacuumStep(runtime.GOOS) }

func vacuumStep(goos string) string {
	stop, start := "systemctl --user stop "+SystemdUnit, serviceCommand(goos, false)
	if goos == "darwin" {
		// KeepAlive would restart a killed agent; unload it instead.
		stop = "launchctl bootout gui/$(id -u)/" + LaunchdLabel
		start = "launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/" + LaunchdLabel + ".plist"
	}
	return fmt.Sprintf("ask the human to stop the daemon with `%s`, run `slack-cli vacuum`, then start it with `%s`", stop, start)
}

func serviceCommand(goos string, restart bool) string {
	if goos == "darwin" {
		if restart {
			return "launchctl kickstart -k gui/$(id -u)/" + LaunchdLabel
		}
		return "launchctl kickstart gui/$(id -u)/" + LaunchdLabel
	}
	if restart {
		return "systemctl --user restart " + SystemdUnit
	}
	return "systemctl --user start " + SystemdUnit
}
