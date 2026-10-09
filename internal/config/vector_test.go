package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVectorSettings(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

	off := vectorSettings(env(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1"}))
	assert.False(t, off.Enabled())
	assert.Empty(t, off.Problem)

	def := vectorSettings(env(map[string]string{EnvVectorDSN: "postgres://x/slackcli", "XDG_RUNTIME_DIR": "/run/user/1"}))
	assert.Equal(t, Vector{DSN: "postgres://x/slackcli", EmbedSocket: "/run/user/1/waysearch/embed.sock"}, def)

	set := vectorSettings(env(map[string]string{EnvVectorDSN: "postgres://x", EnvEmbedSocket: "/tmp/e.sock"}))
	assert.Equal(t, Vector{DSN: "postgres://x", EmbedSocket: "/tmp/e.sock"}, set)

	for name, kv := range map[string]map[string]string{
		"socket without dsn":   {EnvEmbedSocket: "/tmp/e.sock"},
		"no runtime dir":       {EnvVectorDSN: "postgres://x"},
		"relative socket":      {EnvVectorDSN: "postgres://x", EnvEmbedSocket: "e.sock"},
		"relative runtime dir": {EnvVectorDSN: "postgres://x", "XDG_RUNTIME_DIR": "run"},
	} {
		v := vectorSettings(env(kv))
		assert.True(t, v.Enabled(), name)
		assert.NotEmpty(t, v.Problem, name)
	}
}
