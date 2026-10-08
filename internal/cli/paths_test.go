package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestPathsDocument(t *testing.T) {
	deps := Dependencies{Paths: func() (config.Paths, error) {
		return config.Paths{Socket: "/run/s.sock", DataDir: "/d", ConfigDir: "/c"}, nil
	}}
	r := run(t, deps, []string{"paths"})
	assert.Equal(t, 0, r.code)
	assert.JSONEq(t, `{"schema":"slack-cli/v1","kind":"paths","socket":"/run/s.sock","data_dir":"/d","config_dir":"/c"}`, r.stdout)
	assert.Equal(t, 1, strings.Count(r.stdout, "\n"))
	assert.Empty(t, r.stderr)
}

func TestPathsReportsResolutionFailure(t *testing.T) {
	deps := Dependencies{Paths: func() (config.Paths, error) {
		return config.Paths{}, failure.New(failure.Usage, "SLACK_CLI_SOCKET must be an absolute path", "set it absolute")
	}}
	r := run(t, deps, []string{"paths"})
	assert.Equal(t, 2, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "usage", decodeError(t, r.stderr)["class"])
}
