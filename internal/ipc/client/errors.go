package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"syscall"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const maxErrorBody = 1 << 20

// ErrUnanswered marks a failure after the request may have reached the
// daemon without a definite reply: a broken connection, a timeout, or a reply
// that does not decode. A mutation that fails so may have been applied.
var ErrUnanswered = errors.New("the daemon gave no definite answer")

const brokeStep = "the daemon may have stopped or restarted; rerun a read once. Before rerunning a command that " +
	"changes Slack, read Slack to check whether the change already applied"

// transportErr maps a failed round trip: no daemon, unreachable daemon,
// timeout, or the caller's own cancellation.
func (c *Client) transportErr(ctx context.Context, call Call, err error) error {
	if errors.Is(context.Cause(ctx), errTimeout) {
		return failure.Wrap(failure.Daemon,
			fmt.Sprintf("daemon did not answer %s %s within %s", call.Method, call.Path, c.timeoutOf(call)),
			config.RestartStep(), unanswered(err)).WithDetails(c.details(nil))
	}
	if ctx.Err() != nil {
		// A signal's cause does not wrap context.Canceled; keep both.
		if cause := context.Cause(ctx); !errors.Is(cause, ctx.Err()) {
			return fmt.Errorf("%w: %w", ctx.Err(), cause)
		}
		return ctx.Err()
	}
	if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Op == "dial" {
		switch {
		case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ECONNREFUSED):
			return failure.Wrap(failure.Daemon, "the slack-cli daemon is not running", config.StartStep(), err).
				WithDetails(c.details(nil))
		case errors.Is(err, syscall.EACCES):
			return failure.Wrap(failure.Daemon, "permission denied on the daemon socket",
				fmt.Sprintf("run as the user who runs the daemon, or set %s to your own daemon's socket", config.EnvSocket), err).
				WithDetails(c.details(map[string]any{"cause": err.Error()}))
		}
		return failure.Wrap(failure.Daemon, "cannot connect to the daemon socket", config.RestartStep(), err).
			WithDetails(c.details(map[string]any{"cause": err.Error()}))
	}
	return failure.Wrap(failure.Daemon, fmt.Sprintf("connection to the daemon broke during %s %s", call.Method, call.Path),
		brokeStep, unanswered(err)).WithDetails(c.details(map[string]any{"cause": err.Error()}))
}

// check turns a non-2xx reply into the failure it reports.
func (c *Client) check(ctx context.Context, call Call, resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return c.transportErr(ctx, call, err)
	}
	var env wire.ErrorEnvelope
	decoded := json.Unmarshal(raw, &env) == nil

	if resp.StatusCode == http.StatusUpgradeRequired {
		return c.mismatch(resp, env.Error.Details)
	}
	body := env.Error
	if !decoded || body.Message == "" || !slices.Contains(failure.Classes(), body.Class) {
		return failure.Wrap(failure.Daemon,
			fmt.Sprintf("daemon replied HTTP %d without a structured error", resp.StatusCode), config.RestartStep(), ErrUnanswered).
			WithDetails(c.details(map[string]any{"status": resp.StatusCode}))
	}
	next := body.NextStep
	if next == "" {
		next = "rerun once; if it repeats, report it with the command line and this error"
	}
	return failure.New(body.Class, body.Message, next).WithDetails(body.Details)
}

func (c *Client) mismatch(resp *http.Response, details map[string]any) error {
	theirs := resp.Header.Get(ipc.ProtocolHeader)
	next := config.RestartStep()
	if n, err := strconv.Atoi(theirs); err == nil && n > ipc.Protocol {
		next = "this slack-cli binary is older than the running daemon; ask the human to reinstall slack-cli so both match"
	}
	extra := map[string]any{"daemon_protocol": theirs, "client_protocol": ipc.Protocol}
	if v, ok := details[wire.DetailDaemonVersion]; ok {
		extra[wire.DetailDaemonVersion] = v
	}
	return failure.New(failure.Daemon,
		fmt.Sprintf("daemon speaks IPC protocol %s; this CLI speaks %d", theirs, ipc.Protocol), next).
		WithDetails(c.details(extra))
}

func (c *Client) details(extra map[string]any) map[string]any {
	d := map[string]any{"socket": c.socket}
	maps.Copy(d, extra)
	return d
}

func protocolErr(socket, message string) error {
	return failure.Wrap(failure.Daemon, message, "the CLI and daemon builds differ; "+config.RestartStep(), ErrUnanswered).
		WithDetails(map[string]any{"socket": socket})
}

func unanswered(err error) error { return fmt.Errorf("%w: %w", ErrUnanswered, err) }
