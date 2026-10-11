package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type waitingDense struct {
	started, finish chan struct{}
	err             error
}

func (d *waitingDense) Dense(ctx context.Context, _ vector.Query) (vector.Result, error) {
	close(d.started)
	select {
	case <-ctx.Done():
		return vector.Result{}, ctx.Err()
	case <-d.finish:
		return vector.Result{}, d.err
	}
}

func TestSearchHoldsPriorityAndReleasesOnEveryExit(t *testing.T) {
	for _, exit := range []string{"success", "error", "cancel"} {
		t.Run(exit, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				g := new(foreground.Gate)
				f.s.Priority = g
				d := &waitingDense{started: make(chan struct{}), finish: make(chan struct{})}
				if exit == "error" {
					d.err = errors.New("unavailable")
				}
				f.s.Dense = d
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					_, err := f.s.Search(ctx, f.sc, wire.SearchQuery{Query: "lantern", Mode: wire.SearchSemantic})
					done <- err
				}()
				<-d.started
				bg := g.Background(t.Context())
				require.NotNil(t, foreground.Paused(bg))
				resumed := make(chan error, 1)
				go func() { resumed <- foreground.Wait(bg) }()
				synctest.Wait()
				require.Empty(t, resumed)
				f.add(post("C1", at(0, 10), "U1", "live update"))
				if exit == "cancel" {
					cancel()
				} else {
					close(d.finish)
				}
				err := <-done
				if exit == "success" {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
				require.NoError(t, <-resumed)
				assert.Nil(t, foreground.Paused(bg))
			})
		})
	}
	f := newFixture(t)
	g := new(foreground.Gate)
	f.s.Priority = g
	_, err := f.s.Search(t.Context(), f.sc, wire.SearchQuery{Query: "lantern", Mode: wire.SearchSemantic})
	require.Error(t, err)
	assert.Nil(t, foreground.Paused(g.Background(t.Context())))
}

func TestSearchTimingOmitsContentAndReportsFailureStage(t *testing.T) {
	f := newFixture(t)
	var buf bytes.Buffer
	f.s.Log = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	_, err := f.s.Search(t.Context(), f.sc, wire.SearchQuery{Query: "private diagnostic text", Mode: wire.SearchKeyword})
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &fields))
	for _, key := range []string{"plan_ms", "lexical_ms", "dense_ms", "group_ms", "freshness_ms", "duration_ms"} {
		assert.Contains(t, fields, key)
	}
	assert.Equal(t, false, fields["failed"])
	assert.NotContains(t, buf.String(), "private diagnostic text")
	assert.NotContains(t, fields, "team")
	buf.Reset()
	_, err = f.s.Search(t.Context(), f.sc, wire.SearchQuery{Query: "private diagnostic text", Mode: wire.SearchSemantic})
	require.Error(t, err)
	require.NoError(t, json.Unmarshal(buf.Bytes(), &fields))
	assert.Equal(t, true, fields["failed"])
	assert.Equal(t, "plan", fields["stage"])
}
