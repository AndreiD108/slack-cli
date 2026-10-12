// Package httpapi holds the daemon's HTTP routes and the middleware every
// request passes through. Route types live in internal/ipc/wire.
package httpapi

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Handler wraps routes with panic recovery, the protocol check, and the
// maintenance window (nil admits every request), and answers unknown
// endpoints with a structured error.
func Handler(routes *http.ServeMux, version string, window *Window) http.Handler {
	routes.HandleFunc("/", notFound)
	var next http.Handler = routes
	if window != nil {
		next = window.Admit(routes)
	}
	return recoverPanics(protocol(version, next))
}

func protocol(version string, next http.Handler) http.Handler {
	want := strconv.Itoa(ipc.Protocol)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(ipc.ProtocolHeader, want)
		got := r.Header.Get(ipc.ProtocolHeader)
		if got == want {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Upgrade", "slack-cli-protocol/"+want)
		wire.WriteErrorStatus(w, http.StatusUpgradeRequired, failure.New(failure.Daemon,
			fmt.Sprintf("daemon speaks IPC protocol %s; the request carries %q", want, got),
			config.RestartStep()).
			WithDetails(map[string]any{wire.DetailDaemonVersion: version}))
	})
}

// recoverPanics turns a panic into an internal error reply. Once the reply
// has started, as in a stream, it aborts the connection instead, so the
// client sees a broken reply rather than a clean end.
func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &commitWriter{ResponseWriter: w}
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler || cw.committed { //nolint:errorlint // sentinel panic value, compared as net/http does
				panic(http.ErrAbortHandler)
			}
			wire.WriteError(w, failure.New(failure.Internal, "daemon panicked while serving the request",
				"rerun once; if it repeats, report it with the command line and this error").
				WithDetails(map[string]any{"panic": fmt.Sprint(rec)}))
		}()
		next.ServeHTTP(cw, r)
	})
}

// commitWriter records whether the status line was sent. Unwrap keeps
// http.ResponseController flushing through it.
type commitWriter struct {
	http.ResponseWriter
	committed bool
}

func (c *commitWriter) WriteHeader(status int) {
	c.committed = true
	c.ResponseWriter.WriteHeader(status)
}

func (c *commitWriter) Write(b []byte) (int, error) {
	c.committed = true
	return c.ResponseWriter.Write(b)
}

func (c *commitWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func notFound(w http.ResponseWriter, r *http.Request) {
	wire.WriteErrorStatus(w, http.StatusNotFound, failure.New(failure.Daemon,
		fmt.Sprintf("daemon has no endpoint %s %s", r.Method, r.URL.Path),
		"the CLI and daemon builds differ; "+config.RestartStep()))
}
