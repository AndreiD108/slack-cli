package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name string
		goos string
		vars map[string]string
		want Paths
	}{
		{
			name: "linux xdg",
			goos: "linux",
			vars: map[string]string{
				"HOME": "/home/u", "XDG_RUNTIME_DIR": "/run/user/1000",
				"XDG_DATA_HOME": "/xd", "XDG_CONFIG_HOME": "/xc",
			},
			want: Paths{Socket: "/run/user/1000/slack-cli/daemon.sock", DataDir: "/xd/slack-cli", ConfigDir: "/xc/slack-cli"},
		},
		{
			name: "linux defaults without xdg",
			goos: "linux",
			vars: map[string]string{"HOME": "/home/u"},
			want: Paths{Socket: "/tmp/slack-cli-1000/daemon.sock", DataDir: "/home/u/.local/share/slack-cli", ConfigDir: "/home/u/.config/slack-cli"},
		},
		{
			name: "relative xdg values are ignored",
			goos: "linux",
			vars: map[string]string{"HOME": "/home/u", "XDG_RUNTIME_DIR": "run", "XDG_DATA_HOME": "d", "XDG_CONFIG_HOME": "c"},
			want: Paths{Socket: "/tmp/slack-cli-1000/daemon.sock", DataDir: "/home/u/.local/share/slack-cli", ConfigDir: "/home/u/.config/slack-cli"},
		},
		{
			name: "darwin defaults",
			goos: "darwin",
			vars: map[string]string{"HOME": "/Users/u"},
			want: Paths{
				Socket:    "/Users/u/Library/Application Support/slack-cli/daemon.sock",
				DataDir:   "/Users/u/Library/Application Support/slack-cli/data",
				ConfigDir: "/Users/u/Library/Application Support/slack-cli/config",
			},
		},
		{
			name: "darwin honors xdg runtime dir when set",
			goos: "darwin",
			vars: map[string]string{"HOME": "/Users/u", "XDG_RUNTIME_DIR": "/r"},
			want: Paths{
				Socket:    "/r/slack-cli/daemon.sock",
				DataDir:   "/Users/u/Library/Application Support/slack-cli/data",
				ConfigDir: "/Users/u/Library/Application Support/slack-cli/config",
			},
		},
		{
			name: "overrides win",
			goos: "linux",
			vars: map[string]string{
				"HOME": "/home/u", "XDG_RUNTIME_DIR": "/run/user/1000", "XDG_DATA_HOME": "/xd", "XDG_CONFIG_HOME": "/xc",
				EnvSocket: "/s/d.sock", EnvDataDir: "/data/", EnvConfigDir: "/conf",
			},
			want: Paths{Socket: "/s/d.sock", DataDir: "/data", ConfigDir: "/conf"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolve(env(tt.vars), tt.goos, 1000)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestResolveRejects(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		vars    map[string]string
		message string
	}{
		{"relative socket override", "linux", map[string]string{"HOME": "/h", EnvSocket: "d.sock"}, EnvSocket},
		{"relative data override", "linux", map[string]string{"HOME": "/h", EnvDataDir: "data"}, EnvDataDir},
		{"relative config override", "linux", map[string]string{"HOME": "/h", EnvConfigDir: "conf"}, EnvConfigDir},
		{"no home", "linux", map[string]string{}, "HOME"},
		{"socket too long on linux", "linux", map[string]string{"HOME": "/h", EnvSocket: "/" + strings.Repeat("a", 107)}, "at most 107"},
		{"socket too long on darwin", "darwin", map[string]string{"HOME": "/h", EnvSocket: "/" + strings.Repeat("a", 103)}, "at most 103"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := resolve(env(tt.vars), tt.goos, 1000)
			f := failure.From(err)
			assert.Equal(t, failure.Usage, f.Class)
			assert.Contains(t, f.Message, tt.message)
			assert.NotEmpty(t, f.NextStep)
		})
	}
}

func TestResolveAcceptsLongestSocketPath(t *testing.T) {
	path := "/" + strings.Repeat("a", 106)
	got, err := resolve(env(map[string]string{"HOME": "/h", EnvSocket: path}), "linux", 1000)
	require.NoError(t, err)
	assert.Equal(t, path, got.Socket)
}
