package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// Vector addon settings; without a DSN or socket the addon is off.
const (
	EnvVectorDSN   = "SLACK_CLI_VECTOR_DSN"
	EnvEmbedSocket = "SLACK_CLI_EMBED_SOCKET"
)

// Vector is the vector addon's configuration. Problem, when set, says why a
// configured addon cannot run; the daemon reports it instead of failing.
type Vector struct {
	DSN         string
	EmbedSocket string
	Problem     string
}

// Enabled reports whether the addon was configured at all.
func (v Vector) Enabled() bool { return v.DSN != "" || v.EmbedSocket != "" }

// VectorSettings reads the addon settings from this process's environment.
func VectorSettings() Vector { return vectorSettings(os.Getenv) }

func vectorSettings(getenv func(string) string) Vector {
	v := Vector{DSN: getenv(EnvVectorDSN), EmbedSocket: getenv(EnvEmbedSocket)}
	if !v.Enabled() {
		return v
	}
	if v.EmbedSocket == "" && filepath.IsAbs(getenv("XDG_RUNTIME_DIR")) {
		v.EmbedSocket = filepath.Join(getenv("XDG_RUNTIME_DIR"), "waysearch", "embed.sock")
	}
	switch {
	case v.DSN == "":
		v.Problem = fmt.Sprintf("%s is not set; set it to the Postgres DSN of the vector database, "+
			"or unset %s to turn the vector addon off, then restart the daemon", EnvVectorDSN, EnvEmbedSocket)
	case v.EmbedSocket == "":
		v.Problem = fmt.Sprintf("%s is not set and XDG_RUNTIME_DIR is not an absolute path; "+
			"set %s to the embedder's socket path, then restart the daemon", EnvEmbedSocket, EnvEmbedSocket)
	case !filepath.IsAbs(v.EmbedSocket):
		v.Problem = fmt.Sprintf("%s=%q is not an absolute path; set it to the embedder's socket path, "+
			"then restart the daemon", EnvEmbedSocket, v.EmbedSocket)
	}
	return v
}
