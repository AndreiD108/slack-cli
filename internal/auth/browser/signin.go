package browser

import (
	"context"
	"errors"
)

func signIn(parent context.Context, opts captureOptions, profile string) error {
	ctx, cancel := context.WithTimeout(parent, opts.timeout)
	defer cancel()
	process, err := startInteractive(opts.executable, profile, opts.startURL)
	if err != nil {
		return err
	}
	defer process.close()
	if opts.interactiveReady != nil {
		if err := opts.interactiveReady(ctx, profile, process.cmd.Process.Pid); err != nil {
			return err
		}
	}
	select {
	case <-ctx.Done():
		if errors.Is(parent.Err(), context.Canceled) {
			return parent.Err()
		}
		return errTimeout
	case <-process.done:
		if process.err != nil {
			return errBrowser
		}
		return nil
	}
}
