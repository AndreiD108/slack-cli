// Package config resolves every filesystem location slack-cli uses and the
// daemon settings. The daemon, the CLI, the smoke harness, and the install
// script all take paths from here; nothing else derives them.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// Environment overrides.
const (
	EnvSocket    = "SLACK_CLI_SOCKET"
	EnvDataDir   = "SLACK_CLI_DATA_DIR"
	EnvConfigDir = "SLACK_CLI_CONFIG_DIR"
)

const appDir = "slack-cli"

// Unix socket paths must fit sun_path including its terminating NUL.
var socketPathLimit = map[string]int{"linux": 108, "darwin": 104}

// Paths are the resolved locations for one process.
type Paths struct {
	Socket    string `json:"socket"`
	DataDir   string `json:"data_dir"`
	ConfigDir string `json:"config_dir"`
}

// Resolve applies the resolution rules to this process's environment.
func Resolve() (Paths, error) {
	return resolve(os.Getenv, runtime.GOOS, os.Getuid())
}

func resolve(getenv func(string) string, goos string, uid int) (Paths, error) {
	home := getenv("HOME")
	socket, err := socketPath(getenv, goos, uid, home)
	if err != nil {
		return Paths{}, err
	}
	data, err := dir(getenv, EnvDataDir, "XDG_DATA_HOME", home, goos, ".local/share")
	if err != nil {
		return Paths{}, err
	}
	conf, err := dir(getenv, EnvConfigDir, "XDG_CONFIG_HOME", home, goos, ".config")
	if err != nil {
		return Paths{}, err
	}
	return Paths{Socket: socket, DataDir: data, ConfigDir: conf}, nil
}

func socketPath(getenv func(string) string, goos string, uid int, home string) (string, error) {
	var path string
	switch {
	case getenv(EnvSocket) != "":
		path = getenv(EnvSocket)
		if !filepath.IsAbs(path) {
			return "", notAbsolute(EnvSocket, path)
		}
	case filepath.IsAbs(getenv("XDG_RUNTIME_DIR")):
		path = filepath.Join(getenv("XDG_RUNTIME_DIR"), appDir, "daemon.sock")
	case goos == "darwin" && filepath.IsAbs(home):
		path = filepath.Join(home, "Library", "Application Support", appDir, "daemon.sock")
	default:
		path = filepath.Join("/tmp", fmt.Sprintf("%s-%d", appDir, uid), "daemon.sock")
	}
	if limit, ok := socketPathLimit[goos]; ok && len(path) >= limit {
		return "", failure.New(failure.Usage,
			fmt.Sprintf("daemon socket path is %d bytes; Unix sockets on %s allow at most %d", len(path), goos, limit-1),
			fmt.Sprintf("set %s to a shorter absolute path for both the daemon and the CLI", EnvSocket)).
			WithDetails(map[string]any{"socket": path})
	}
	return path, nil
}

// dir resolves a data or configuration directory: the slack-cli override,
// then the XDG variable, then the platform default under home.
func dir(getenv func(string) string, override, xdg, home, goos, linuxDefault string) (string, error) {
	if v := getenv(override); v != "" {
		if !filepath.IsAbs(v) {
			return "", notAbsolute(override, v)
		}
		return filepath.Clean(v), nil
	}
	if v := getenv(xdg); filepath.IsAbs(v) {
		return filepath.Join(v, appDir), nil
	}
	if !filepath.IsAbs(home) {
		return "", failure.New(failure.Usage, "HOME is not set to an absolute path, so slack-cli cannot place its files",
			fmt.Sprintf("set HOME, or set %s and %s to absolute paths", EnvDataDir, EnvConfigDir))
	}
	if goos == "darwin" {
		sub := "data"
		if override == EnvConfigDir {
			sub = "config"
		}
		return filepath.Join(home, "Library", "Application Support", appDir, sub), nil
	}
	return filepath.Join(home, linuxDefault, appDir), nil
}

func notAbsolute(name, value string) error {
	return failure.New(failure.Usage, fmt.Sprintf("%s must be an absolute path, got %q", name, value),
		fmt.Sprintf("set %s to an absolute path or unset it", name))
}
