// Package daemon runs the long-lived slack-cli process that owns Slack
// communication and local state.
package daemon

import "context"

// Run serves until ctx is cancelled, then shuts down and returns nil.
func Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
