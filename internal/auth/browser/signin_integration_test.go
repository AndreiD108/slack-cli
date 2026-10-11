//go:build integration && (linux || darwin)

package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUncontrolledSignInThenCapture(t *testing.T) {
	executable, err := discover("")
	require.NoError(t, err)
	for _, mode := range []string{"persistent", "session", "empty", "cancel", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			t.Chdir(root)
			t.Setenv("TMPDIR", ".")
			loaded := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					if mode == "persistent" || mode == "session" {
						cookie := &http.Cookie{Name: "d", Value: "xoxd-synthetic-browser-session", Path: "/", HttpOnly: true}
						if mode == "persistent" {
							cookie.MaxAge = 3600
						}
						http.SetCookie(w, cookie)
					}
					_, _ = w.Write([]byte(`<html><body>Signed in<img src="/ready"></body></html>`))
				} else if r.URL.Path == "/ready" {
					select {
					case loaded <- struct{}{}:
					default:
					}
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var pid int
			opts := captureOptions{executable: executable, startURL: server.URL, cookieURLs: []string{server.URL}, timeout: 10 * time.Second, interactive: true}
			opts.interactiveReady = func(ctx context.Context, profile string, processID int) error {
				pid = processID
				if mode == "timeout" {
					return nil
				}
				select {
				case <-loaded:
				case <-ctx.Done():
					return ctx.Err()
				}
				if mode == "cancel" {
					cancel()
					return nil
				}
				return syscall.Kill(pid, syscall.SIGTERM)
			}
			if mode == "timeout" {
				opts.timeout = 2 * time.Second
			}
			cookie, err := capture(ctx, opts)
			files, listErr := os.ReadDir(root)
			require.NoError(t, listErr)
			assert.Empty(t, files)
			require.NotZero(t, pid)
			assert.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH)
			switch mode {
			case "persistent":
				require.NoError(t, err)
				assert.Equal(t, "xoxd-synthetic-browser-session", cookie)
			case "cancel":
				require.ErrorIs(t, err, context.Canceled)
			case "timeout":
				require.ErrorIs(t, err, errTimeout)
			default:
				require.ErrorIs(t, err, errBrowser)
				assert.Empty(t, cookie)
			}
		})
	}
}
