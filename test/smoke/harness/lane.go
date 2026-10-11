package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Lane is one smoke workflow. Lanes run one at a time; fixtures a lane
// creates are removed when it ends, newest first, pass or fail.
type Lane struct {
	*Harness
	T       *testing.T
	cleanup Stack
}

// NewLane sets up the run if needed and holds the serial lock until the
// lane and its cleanups finish. A cleanup failure fails the lane after its
// own result.
func NewLane(t *testing.T) *Lane {
	t.Helper()
	h := Setup(t)
	h.serial.Lock()
	t.Cleanup(h.serial.Unlock)
	l := &Lane{Harness: h, T: t}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for _, err := range l.cleanup.Run(ctx) {
			t.Errorf("%s", h.Redact(err.Error()))
		}
		if t.Failed() {
			t.Logf("daemon log, last %d lines (redacted):\n%s", logTail, tail(h.DaemonLog(), logTail))
		}
	})
	return l
}

// logTail is how many daemon log lines a failed lane prints.
const logTail = 60

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// Cleanup registers fn to remove a fixture; call it right after creating
// the fixture, before checking it.
func (l *Lane) Cleanup(name string, fn func(context.Context) error) { l.cleanup.Add(name, fn) }

// Exec runs the CLI with the run's environment. Cleanup steps use it with
// their own context; lane bodies use Run, Doc, and Mutate.
func (l *Lane) Exec(ctx context.Context, args ...string) (Result, error) {
	res, err := runCLI(ctx, l.bin, l.Roots.Env(), args...)
	if err == nil && res.Exit != 0 {
		err = errors.New(l.describe(res, nil))
	}
	if err != nil {
		return res, fmt.Errorf("%s: %s", l.command(args), l.Redact(err.Error()))
	}
	return res, nil
}

// ExecMutation runs a command that changes Slack: it re-checks the pinned
// team, then adds the run's consent code. Mutations reach the consent code
// only through it.
func (l *Lane) ExecMutation(ctx context.Context, args ...string) (Result, error) {
	if err := l.RequireTeam(ctx); err != nil {
		return Result{Args: args}, err
	}
	return l.Exec(ctx, append(args, "--consent-code", l.consent)...)
}

// SlackCall sends one Slack method through the daemon's smoke route, for
// fixtures no command makes yet. Like ExecMutation it re-checks the pinned
// team and carries the consent code; the route allows only the methods in
// httpapi's smoke allow-list. It returns Slack's raw reply.
func (l *Lane) SlackCall(ctx context.Context, method string, params map[string]string) (json.RawMessage, error) {
	raw, err := l.slackCall(ctx, method, params)
	if err != nil {
		return nil, fmt.Errorf("smoke call %s: %s", method, l.Redact(err.Error()))
	}
	return raw, nil
}

func (l *Lane) slackCall(ctx context.Context, method string, params map[string]string) (json.RawMessage, error) {
	if err := l.RequireTeam(ctx); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	call := client.Call{
		Method: http.MethodPost, Path: wire.PathSmokeCall, ConsentCode: l.consent,
		Body: wire.SmokeCall{Method: method, Params: params},
	}
	if err := l.Daemon().Do(ctx, call, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ArchiveChannel removes a channel fixture: the login leaves it, then
// archives it. An archived channel the login still belongs to stays a member
// conversation forever (Slack refuses to leave an archived channel), and
// every one of them is crawled at the start of each run; the leave keeps the
// smoke login's conversation list small. Use it for every channel a lane
// creates, in the cleanup or in the lane body.
func (l *Lane) ArchiveChannel(ctx context.Context, id string) error {
	if _, err := l.slackCall(ctx, "conversations.leave", map[string]string{"channel": id}); err != nil && !slackCode(err, "not_in_channel") {
		return fmt.Errorf("smoke call conversations.leave: %s", l.Redact(err.Error()))
	}
	_, err := l.SlackCall(ctx, "conversations.archive", map[string]string{"channel": id})
	return err
}

// DeleteFile removes a fixture file, accepting Slack's already-deleted state.
func (l *Lane) DeleteFile(ctx context.Context, id string) error {
	_, err := l.slackCall(ctx, "files.delete", map[string]string{"file": id})
	if err != nil && !slackCode(err, "file_deleted") {
		return fmt.Errorf("smoke call files.delete: %s", l.Redact(err.Error()))
	}
	return nil
}

// slackCode reports whether err is the daemon's relay of a Slack ok:false
// reply with the given error code.
func slackCode(err error, code string) bool {
	f, ok := errors.AsType[*failure.Error](err)
	if !ok || f.Class != failure.Remote {
		return false
	}
	return f.Details["slack_code"] == code
}

// DropFeed ends the daemon's live feed connection for the lane's login, as a
// network failure would. It reports false when the feed was not live.
func (l *Lane) DropFeed(ctx context.Context) (bool, error) {
	var reply wire.SmokeFeedDrop
	if err := l.Daemon().Do(ctx, client.Call{Method: http.MethodPost, Path: wire.PathSmokeFeedDrop}, &reply); err != nil {
		return false, fmt.Errorf("drop feed: %s", l.Redact(err.Error()))
	}
	return reply.Dropped, nil
}

// FeedFrames returns the raw websocket frames the daemon's feed kept for the
// lane's login, oldest first. They hold message text: never print them.
func (l *Lane) FeedFrames(ctx context.Context) ([]json.RawMessage, error) {
	var reply wire.SmokeFeedFrames
	if err := l.Daemon().Do(ctx, client.Call{Method: http.MethodGet, Path: wire.PathSmokeFeedFrames}, &reply); err != nil {
		return nil, fmt.Errorf("feed frames: %s", l.Redact(err.Error()))
	}
	return reply.Frames, nil
}

// Run runs the CLI and fails the lane only if it could not start; the
// caller checks Exit.
func (l *Lane) Run(args ...string) Result {
	l.T.Helper()
	res, err := runCLI(l.T.Context(), l.bin, l.Roots.Env(), args...)
	if err != nil {
		l.T.Fatalf("%s: %s", l.command(args), l.describe(res, err))
	}
	return res
}

// Doc runs a finite command, requires exit 0, and decodes its document.
func (l *Lane) Doc(args ...string) map[string]any {
	l.T.Helper()
	res, err := l.Exec(l.T.Context(), args...)
	if err != nil {
		l.T.Fatalf("%v", err)
	}
	return l.decode(res)
}

// Mutate is ExecMutation for a lane body, decoding the document.
func (l *Lane) Mutate(args ...string) map[string]any {
	l.T.Helper()
	res, err := l.ExecMutation(l.T.Context(), args...)
	if err != nil {
		l.T.Fatalf("%v", err)
	}
	return l.decode(res)
}

// Unsupported fails the lane for a capability the free plan lacks; such a
// lane never skips.
func (l *Lane) Unsupported(capability string) {
	l.T.Helper()
	l.T.Fatalf("unsupported on free plan: %s", capability)
}

func (l *Lane) decode(res Result) map[string]any {
	l.T.Helper()
	var doc map[string]any
	if err := json.Unmarshal(res.Stdout, &doc); err != nil {
		l.T.Fatalf("%s: stdout is not one JSON document: %v", l.command(res.Args), err)
	}
	return doc
}

func (l *Lane) command(args []string) string {
	return l.Redact("slack-cli " + strings.Join(args, " "))
}
