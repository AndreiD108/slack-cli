//go:build integration

package search_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-search"
	fakeXOXD = "xoxd-Search/Cookie=="
)

type daemonEnv struct {
	t        *testing.T
	paths    config.Paths
	manager  *authreg.Manager
	slackURL string
	stop     func() // stops the running daemon; a no-op once stopped
}

// startDaemon runs the real daemon on temp paths with Slack clients pointed
// at slackURL until the test ends; restart stops it and starts it again on
// the same paths.
func startDaemon(t *testing.T, slackURL string) *daemonEnv {
	t.Helper()
	dir := t.TempDir()
	sockDir, err := os.MkdirTemp("", "ss")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	e := &daemonEnv{t: t, paths: config.Paths{
		Socket: filepath.Join(sockDir, "d.sock"), DataDir: filepath.Join(dir, "data"), ConfigDir: filepath.Join(dir, "conf"),
	}, slackURL: slackURL}
	e.manager = authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: e.paths.ConfigDir}))
	t.Setenv(config.EnvSocket, e.paths.Socket)
	t.Setenv(config.EnvConfigDir, e.paths.ConfigDir)
	t.Setenv(config.EnvDataDir, e.paths.DataDir)
	e.start()
	t.Cleanup(func() { e.stop() })
	return e
}

func (e *daemonEnv) start() {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Options{
			Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			NewClient: func(o slackapi.Options) *slackapi.Client {
				o.BaseURL, o.Interval = e.slackURL, time.Millisecond
				return slackapi.New(o)
			},
		})
	}()
	e.stop = func() {
		cancel()
		select {
		case err := <-done:
			assert.NoError(e.t, err)
		case <-time.After(5 * time.Second):
			e.t.Error("daemon did not stop")
		}
		e.stop = func() {}
	}
	require.Eventually(e.t, func() bool { _, err := os.Stat(e.paths.Socket); return err == nil }, 5*time.Second, 10*time.Millisecond)
}

type outcome struct {
	code           int
	stdout, stderr string
}

func (e *daemonEnv) run(args ...string) outcome {
	e.t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli.Execute(e.t.Context(), cli.Options{Args: args, Stdout: &stdout, Stderr: &stderr, Deps: cli.Dependencies{
		Paths:    func() (config.Paths, error) { return e.paths, nil },
		Getenv:   func(string) string { return "" },
		Registry: func() (*authreg.Manager, error) { return e.manager, nil },
		Daemon:   func() (*client.Client, error) { return client.New(e.paths.Socket), nil },
	}})
	return outcome{code, stdout.String(), stderr.String()}
}

func (e *daemonEnv) search(args ...string) wire.SearchResult {
	e.t.Helper()
	r := e.run(append([]string{"search"}, args...)...)
	require.Equal(e.t, 0, r.code, r.stderr)
	var out wire.SearchResult
	require.NoError(e.t, json.Unmarshal([]byte(r.stdout), &out), r.stdout)
	return out
}

// withoutBounds clears a block's ts and time fields, which vary per run.
func withoutBounds(f wire.Freshness) wire.Freshness {
	f.OldestTS, f.NewestTS, f.ReconciledAt, f.HistoryFloorTS, f.OlderRemaining = "", "", "", "", nil
	return f
}

func resultIDs(r wire.SearchResult) []string {
	out := []string{}
	for _, c := range r.Results {
		out = append(out, c.Conversation)
	}
	return out
}

func TestSearchThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0SRCH", "U0SELF")
	ws.Plan = "std"
	now := time.Now()
	ws.AddUser("U0SELF")
	ws.AddUser("U0PEER")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "elsewhere", Kind: "channel", Created: now.Add(-48 * time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U0PEER"})
	ws.AddUser("U0THIRD")
	for _, g := range []string{"G1", "G2", "G3"} {
		ws.AddConversation(fakeslack.SimConversation{
			ID: g, Name: "mpdm-self--peer--third-" + g, Kind: "mpim", Members: []string{"U0SELF", "U0PEER", "U0THIRD"},
			Created: now.Add(-48 * time.Hour).Unix(),
		})
	}
	base := now.Add(-time.Hour).Unix()
	at := func(i int) string { return fmt.Sprintf("%d.%06d", base+int64(i), 100) }
	ws.Post("C1", fakeslack.SimMessage{TS: at(0), User: "U0PEER", Text: "the deploy failed on stage"})
	ws.Post("C1", fakeslack.SimMessage{TS: at(1), User: "U0SELF", Text: "unrelated chat"})
	ws.Post("C1", fakeslack.SimMessage{TS: at(2), User: "U0PEER", Text: "incident review"})
	ws.Reply("C1", at(2), fakeslack.SimMessage{TS: at(3), User: "U0SELF", Text: "rollback of the deploy is done"})
	ws.Post("C2", fakeslack.SimMessage{TS: at(4), User: "U0PEER", Text: "deploy notes for elsewhere"})
	ws.Post("D1", fakeslack.SimMessage{TS: at(5), User: "U0PEER", Text: "can you deploy later"})
	ws.Post("G1", fakeslack.SimMessage{TS: at(6), User: "U0PEER", Text: "an osprey over the lake"})
	ws.Post("G2", fakeslack.SimMessage{TS: at(7), User: "U0THIRD", Text: "lunch at noon"})
	// A long thread with two hits far apart; each reply is long enough to
	// stand alone, so the passages are 14 replies apart.
	filler := strings.Repeat(" filler", 110)
	ws.Post("C1", fakeslack.SimMessage{TS: at(10), User: "U0PEER", Text: "postmortem" + filler})
	for i := 1; i <= 25; i++ {
		text := "reply" + filler
		if i == 8 || i == 22 {
			text = "kestrel" + filler
		}
		ws.Reply("C1", at(10), fakeslack.SimMessage{TS: at(10 + i), User: "U0SELF", Text: text})
	}
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	sock := srv.ServeSocket()

	e := startDaemon(t, srv.URL)
	consent, err := authreg.NewConsentVerifier(rand.Reader, "code-sim")
	require.NoError(t, err)
	_, err = e.manager.Put(t.Context(), authreg.NewLogin{
		Name: "sim", Workspace: "sim.slack.com", TeamID: "T0SRCH", UserID: "U0SELF",
		XOXC: fakeXOXC, XOXD: fakeXOXD, Consent: consent,
	})
	require.NoError(t, err)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))

	var r wire.SearchResult
	require.Eventually(t, func() bool {
		r = e.search("deploy")
		return r.Status == wire.SearchOK && len(r.Results) == 2
	}, 30*time.Second, 20*time.Millisecond, "C1 and D1 synced, current, and indexed")
	assert.ElementsMatch(t, []string{"C1", "D1"}, resultIDs(r), "the unjoined channel is outside the default scope")
	assert.False(t, r.Truncated)
	var thread *wire.SearchUnit
	for _, c := range r.Results {
		for _, w := range c.Weeks {
			for _, d := range w.Days {
				for i, u := range d.Units {
					if u.Kind == wire.UnitThread {
						thread = &d.Units[i]
					}
				}
			}
		}
	}
	require.NotNil(t, thread, "the reply matched inside its thread")
	assert.Equal(t, at(2), thread.ThreadTS)
	assert.Equal(t, at(2), thread.Messages[0].TS, "opener first")
	got := e.run("messages", "get", "C1", at(3))
	require.Equal(t, 0, got.code, got.stderr)
	var one wire.MessageReply
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &one))
	assert.Equal(t, one.Message, thread.Messages[1], "a search message is the compact record messages get returns")

	raw := e.run("search", "kestrel")
	require.Equal(t, 0, raw.code, raw.stderr)
	assert.NotContains(t, raw.stdout, `"padding"`)
	var far wire.SearchResult
	require.NoError(t, json.Unmarshal([]byte(raw.stdout), &far))
	require.Len(t, far.Results, 1)
	units := far.Results[0].Weeks[0].Days[0].Units
	require.Len(t, units, 2, "two passages of one thread, far apart: two units")
	for _, u := range units {
		assert.Equal(t, at(10), u.ThreadTS)
		assert.Equal(t, 26, u.Position.Of, "the thread's message count, parent included")
	}
	assert.Less(t, units[0].Position.To, units[1].Position.From)
	require.NotNil(t, units[0].Parent, "no unit holds the parent")
	assert.Equal(t, at(10), units[0].Parent.TS)
	assert.Nil(t, units[1].Parent)
	for order, want := range map[string]wire.SearchPosition{
		wire.SearchNewest: units[1].Position, wire.SearchOldest: units[0].Position,
	} {
		sorted := e.search("kestrel", "--sort", order, "--limit", "1")
		require.Len(t, sorted.Results, 1)
		chosen := sorted.Results[0].Weeks[0].Days[0].Units
		require.Len(t, chosen, 1)
		assert.Equal(t, want, chosen[0].Position, "sort survives CLI and IPC")
	}

	i := slices.IndexFunc(units[0].Messages, func(m wire.Message) bool { return strings.HasPrefix(m.Text, "kestrel") })
	require.GreaterOrEqual(t, i, 0)
	hit := units[0].Messages[i].TS
	ar := e.run("messages", "around", "C1", hit, "--before", "2", "--after", "1")
	require.Equal(t, 0, ar.code, ar.stderr)
	var around wire.AroundReply
	require.NoError(t, json.Unmarshal([]byte(ar.stdout), &around))
	assert.Equal(t, wire.ContainerThread, around.Container, "the hit is a reply: its thread is the container")
	assert.Equal(t, at(10), around.ThreadTS)
	require.Len(t, around.Items, 4)
	assert.Equal(t, []string{at(16), at(17), at(18), at(19)}, []string{around.Items[0].TS, around.Items[1].TS, around.Items[2].TS, around.Items[3].TS})
	assert.Equal(t, hit, around.Items[2].TS)
	assert.True(t, around.Items[2].Anchor)

	require.Eventually(t, func() bool {
		return slices.Contains(resultIDs(e.search("deploy", "--include-unjoined")), "C2")
	}, 30*time.Second, 20*time.Millisecond, "the unjoined channel is rescanned and indexed")

	none := e.search("zebra")
	assert.Equal(t, wire.SearchNoMatch, none.Status)
	require.Len(t, none.Freshness, 1, "no match still reports the searched scope's coverage, in one block")
	assert.Equal(t, 5, none.Freshness[0].Count, "C1, D1, G1, G2, G3")
	assert.Empty(t, none.Freshness[0].Conversation)

	var dm wire.SearchResult
	require.Eventually(t, func() bool {
		dm = e.search("osprey", "--dm", "U0PEER")
		return dm.Status == wire.SearchOK
	}, 30*time.Second, 20*time.Millisecond, "the group DMs synced and indexed")
	assert.Equal(t, []string{"G1"}, resultIDs(dm))
	require.Len(t, dm.Freshness, 2)
	assert.Equal(t, "G1", dm.Freshness[0].Conversation, "a result conversation keeps its block")
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeConversation, Count: 3, State: wire.FreshCurrent},
		withoutBounds(dm.Freshness[1]), "D1, G2, G3 in one block")
	assert.NotEmpty(t, dm.Freshness[1].OldestTS, "every member has stored history")

	only := e.search("deploy", "--channel", "#general", "--user", "U0PEER")
	assert.Equal(t, []string{"C1"}, resultIDs(only))

	keyword := e.search("deploy", "--mode", "keyword")
	assert.ElementsMatch(t, []string{"C1", "D1"}, resultIDs(keyword))
	either := e.search("deploy", "failed", "--mode", "keyword")
	assert.ElementsMatch(t, []string{"C1", "D1"}, resultIDs(either), "words are ORed")
	both := e.search("deploy", "failed", "--mode", "keyword", "--all")
	assert.Equal(t, []string{"C1"}, resultIDs(both), "--all drops the DM holding only deploy")
	for _, d := range both.Results[0].Weeks[0].Days {
		for _, u := range d.Units {
			assert.NotEqual(t, wire.UnitThread, u.Kind, "the thread reply holds deploy alone")
		}
	}
	semantic := e.run("search", "deploy", "--mode", "semantic")
	assert.Equal(t, 2, semantic.code, "no vector addon: usage")
	assert.Contains(t, semantic.stderr, "vector addon")

	prose := e.run("--format", "prose", "search", "deploy", "--channel", "general")
	require.Equal(t, 0, prose.code, prose.stderr)
	assert.Contains(t, prose.stdout, "# general (C1, channel)\n")
	assert.Contains(t, prose.stdout, "status: ok\n")

	missing := e.run("search", "deploy", "--channel", "#nope")
	assert.Equal(t, 5, missing.code, "unknown channel is not_found")

	require.Equal(t, 0, e.run("sync", "disable").code)
	r = e.search("deploy")
	assert.Equal(t, wire.SearchDegraded, r.Status, "without sync nothing keeps the archive current")
	require.NotEmpty(t, r.Footers)
	assert.Equal(t, wire.FooterHydrating, r.Footers[0].Kind)
	assert.Contains(t, r.Footers[0].Conversations, "C1")
}
