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

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVisibleBrowserCaptureAndCleanup(t *testing.T) {
	executable, err := discover("")
	require.NoError(t, err, "browser integration requires installed Chromium and a GUI; use Xvfb on Linux CI")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sign-in" {
			http.SetCookie(w, &http.Cookie{Name: "d", Value: "xoxd-synthetic-browser-session", Path: "/", HttpOnly: true})
			_, _ = w.Write([]byte("Signed in"))
			return
		}
		_, _ = w.Write([]byte(`<html><body><a id="sign-in" href="/sign-in">Sign in as fixture user</a></body></html>`))
	}))
	defer server.Close()
	for _, scenario := range []string{"capture", "capture-navigation", "cancel", "timeout", "closed"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var pid int
			t.Cleanup(func() {
				files, err := os.ReadDir(root)
				require.NoError(t, err)
				assert.Empty(t, files, "owned profile removed before returning")
				require.NotZero(t, pid, "real visible browser started")
				assert.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH, "owned browser exited")
			})
			opts := captureOptions{executable: executable, startURL: server.URL, cookieURLs: []string{server.URL}, profileRoot: root, timeout: 10 * time.Second}
			opts.ready = func(tab context.Context, profile string, processID int) error {
				info, e := os.Stat(profile)
				require.NoError(t, e)
				assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
				pid = processID
				switch scenario {
				case "capture":
					// Chrome drops input dispatched before the page's first frame.
					return chromedp.Run(tab,
						chromedp.Evaluate(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))`, nil, awaitPromise),
						chromedp.Click("#sign-in", chromedp.ByQuery))
				case "capture-navigation":
					return chromedp.Run(tab, chromedp.Navigate(server.URL+"/sign-in"))
				case "cancel":
					cancel()
				case "closed":
					return chromedp.Run(tab, cdpbrowser.Close())
				}
				return nil
			}
			if scenario == "timeout" {
				opts.timeout = 2 * time.Second
			}
			cookie, err := capture(ctx, opts)
			switch scenario {
			case "capture", "capture-navigation":
				require.NoError(t, err)
				assert.Equal(t, "xoxd-synthetic-browser-session", cookie)
			case "cancel":
				require.ErrorIs(t, err, context.Canceled)
			case "timeout":
				require.ErrorIs(t, err, errTimeout)
			case "closed":
				require.ErrorIs(t, err, errBrowser)
			}
			if scenario != "capture" && scenario != "capture-navigation" {
				assert.Empty(t, cookie)
			}
		})
	}
}

func awaitPromise(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) }

func TestBrowserLaunchFailureCleansProfile(t *testing.T) {
	root := t.TempDir()
	cookie, err := capture(t.Context(), captureOptions{executable: "/nonexistent/secret-browser-endpoint", profileRoot: root, timeout: time.Second})
	require.ErrorIs(t, err, errBrowser)
	assert.Empty(t, cookie)
	assert.NotContains(t, err.Error(), "secret-browser-endpoint")
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, files)
}
