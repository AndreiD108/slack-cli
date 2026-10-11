// Package browser captures a Slack cookie from an owned, visible browser.
package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

var (
	errBrowser = errors.New("the browser could not complete sign-in; SSO or device policy may require manual login")
	errTimeout = errors.New("browser login timed out")
	errCleanup = errors.New("the temporary browser profile could not be removed; remove slack-cli-login-* from the system temporary directory")
)

// Capture opens a fresh profile and returns a d cookie scoped to Slack.
// Errors contain no browser output, profile paths, or debugging endpoints.
func Capture(ctx context.Context, host, executable string) (string, error) {
	path, err := discover(executable)
	if err != nil {
		return "", err
	}
	return capture(ctx, captureOptions{executable: path, startURL: "https://" + host, cookieURLs: []string{"https://" + host, "https://app.slack.com"}, timeout: 5 * time.Minute, interactive: true})
}

type captureOptions struct {
	executable, startURL, profileRoot string
	cookieURLs                        []string
	timeout                           time.Duration
	ready                             func(context.Context, string, int) error
	interactive                       bool
	interactiveReady                  func(context.Context, string, int) error
}

func capture(parent context.Context, opts captureOptions) (cookie string, err error) {
	if err := parent.Err(); err != nil {
		return "", err
	}
	root, err := os.MkdirTemp(opts.profileRoot, "slack-cli-login-")
	if err != nil {
		return "", errBrowser
	}
	defer func() {
		// Chromium helpers can finish profile writes after the browser process exits.
		for deadline := time.Now().Add(time.Second); ; {
			if os.RemoveAll(root) == nil {
				break
			}
			if time.Now().After(deadline) {
				cookie, err = "", errCleanup
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	profile := filepath.Join(root, "profile")
	if err := os.Mkdir(profile, 0o700); err != nil {
		return "", errBrowser
	}
	if opts.interactive {
		if err := signIn(parent, opts, profile); err != nil {
			return "", err
		}
		opts.startURL = "about:blank"
		opts.timeout = 15 * time.Second
	}
	process, err := startBrowser(opts.executable, profile)
	if err != nil {
		return "", err
	}
	defer process.close()
	bridge, err := newPipeBridge(context.Background(), process.reader, process.writer)
	if err != nil {
		return "", err
	}
	defer bridge.close()
	allocator, stop := chromedp.NewRemoteAllocator(context.Background(), bridge.url, chromedp.NoModifyURL)
	defer stop()
	quiet := func(string, ...any) {}
	tab, closeTab := chromedp.NewContext(allocator, chromedp.WithLogf(quiet), chromedp.WithErrorf(quiet))
	defer closeTab()
	ctx, timeout := context.WithTimeout(tab, opts.timeout)
	defer timeout()
	stopParent := context.AfterFunc(parent, timeout)
	defer stopParent()
	stopExit := make(chan struct{})
	defer close(stopExit)
	go func() {
		select {
		case <-process.done:
			timeout()
		case <-stopExit:
		}
	}()
	defer func() {
		b := chromedp.FromContext(tab).Browser
		if b == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = cdpbrowser.Close().Do(cdp.WithExecutor(cleanup, b))
	}()
	runErr := chromedp.Run(ctx, chromedp.Navigate(opts.startURL))
	if runErr == nil && opts.ready != nil {
		runErr = opts.ready(ctx, profile, process.cmd.Process.Pid)
	}
	if runErr == nil {
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		for {
			runErr = chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
				cookies, e := network.GetCookies().WithURLs(opts.cookieURLs).Do(ctx)
				if e != nil {
					return e
				}
				for _, c := range cookies {
					if c.Name == "d" {
						cookie = c.Value
						break
					}
				}
				return nil
			}))
			if runErr != nil || cookie != "" || opts.interactive {
				break
			}
			select {
			case <-ctx.Done():
				runErr = ctx.Err()
			case <-ticker.C:
				continue
			}
			break
		}
	}
	if parent.Err() != nil {
		return "", parent.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", errTimeout
	}
	if runErr != nil || cookie == "" {
		return "", errBrowser
	}
	return cookie, nil
}
