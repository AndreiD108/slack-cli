//go:build smoke

package smoke

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/search"
	"github.com/AndreiD108/slack-cli/internal/search/embed"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Vector lane settings, from the smoke credentials file.
const (
	envVectorDSN   = "SLACK_CLI_SMOKE_VECTOR_DSN"
	envEmbedSocket = "SLACK_CLI_SMOKE_EMBED_SOCKET" // default $XDG_RUNTIME_DIR/waysearch/embed.sock
)

// TestVector runs the vector addon in-process against the real embedder
// and Postgres; the shared smoke daemon keeps it off, so the keyword lanes
// stay exact. It checks that the sentinels embed stably above the gate's
// threshold, and that a query sharing no keyword with its answer finds it.
func TestVector(t *testing.T) {
	dsn := os.Getenv(envVectorDSN)
	socket := os.Getenv(envEmbedSocket)
	if socket == "" && os.Getenv("XDG_RUNTIME_DIR") != "" {
		socket = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "waysearch", "embed.sock")
	}
	if dsn == "" || socket == "" {
		t.Fatalf("vector lane unsupported here: export %s (a Postgres DSN with pgvector >= 0.8) and run "+
			"an embedding service (socket %s, or set %s) in ~/.config/slack-cli-smoke/env",
			envVectorDSN, socket, envEmbedSocket)
	}
	client := embed.New(socket)
	require.NoError(t, client.Ready(t.Context()), "embedder at %s", socket)

	t.Run("sentinels stable", func(t *testing.T) {
		low := 1.0
		for _, instruction := range []string{embed.QueryInstruction, ""} {
			first, err := client.Embed(t.Context(), vector.Sentinels(), instruction)
			require.NoError(t, err)
			second, err := client.Embed(t.Context(), vector.Sentinels(), instruction)
			require.NoError(t, err)
			for i := range first {
				low = math.Min(low, vector.Cosine(first[i], second[i]))
			}
			// Every embed request carries the first sentinel as a check, so it
			// must embed alike inside a batch of other texts.
			batch, err := client.Embed(t.Context(), []string{
				"Standup notes: the API migration slipped a week.", "ok", vector.Sentinels()[0],
			}, instruction)
			require.NoError(t, err)
			low = math.Min(low, vector.Cosine(first[0], batch[2]))
		}
		t.Logf("lowest sentinel similarity across two embeddings: %.6f (threshold %.2f)", low, vector.SentinelThreshold)
		assert.GreaterOrEqual(t, low, vector.SentinelThreshold)
	})

	t.Run("semantic query", func(t *testing.T) {
		semanticQuery(t, config.Vector{DSN: dsn, EmbedSocket: socket})
	})
}

func semanticQuery(t *testing.T, cfg config.Vector) {
	const team = "T0SMOKEVEC"
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	archive, err := st.ArchiveID(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { dropArchive(t, cfg.DSN, archive) })

	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "vector.smoke", Login: "v", UserID: "U1", Generation: 1}))
	ts := func(minute int) string {
		return strconv.FormatInt(time.Date(2026, 10, 5, 9, minute, 0, 0, time.UTC).Unix(), 10) + ".000100"
	}
	texts := map[string]string{
		"C1": "The quarterly budget review moved to Thursday afternoon",
		"C2": "Our cat knocked the coffee mug off the desk again",
		"C3": "Production database failover completed without data loss",
		"C4": "Release notes for version two ship next week",
		"C5": "Lunch order for the whole team arrives at noon",
		"C6": "Security audit findings are due on Friday",
		"C7": "The puppy chewed my slipper while I was away",
	}
	require.NoError(t, st.WriteTeam(t.Context(), store.Scope{TeamID: team, Generation: 1}, func(tx *store.TeamTx) error {
		if err := tx.UpsertUser(store.User{ID: "U1", Name: "ana"}); err != nil {
			return err
		}
		for i, conv := range slices.Sorted(maps.Keys(texts)) {
			if err := tx.UpsertConversation(store.Conversation{ID: conv, Kind: store.KindChannel, Name: "c" + conv, Joined: true}); err != nil {
				return err
			}
			if _, err := tx.WriteMessage(store.Message{Conversation: conv, TS: ts(i), User: "U1", Text: texts[conv]}, nil, nil); err != nil {
				return err
			}
		}
		_, err := tx.SQL().ExecContext(tx.Context(), "UPDATE coverage SET state = 'current', history_exhausted = 1 WHERE team_id = ?", team)
		return err
	}))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	require.NoError(t, index.New(st, log).Drain(t.Context()))

	addon := vector.New(cfg, st, log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		addon.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	var health wire.VectorHealth
	require.Eventually(t, func() bool {
		health = addon.Health(t.Context())
		return health.State == wire.VectorReady
	}, 2*time.Minute, 200*time.Millisecond, "vector addon not ready: %+v", &health)

	s := &search.Searcher{Reads: &reads.Reader{Store: st}, Dense: addon}
	sc := reads.Scope{TeamID: team, Workspace: "vector.smoke", FeedLive: true}
	keyword, err := (&search.Searcher{Reads: s.Reads}).Search(t.Context(), sc, wire.SearchQuery{Query: "kitten broke a cup"})
	require.NoError(t, err)
	require.Equal(t, wire.SearchNoMatch, keyword.Status, "the query shares no keyword with any message")

	res, err := s.Search(t.Context(), sc, wire.SearchQuery{Query: "kitten broke a cup", Limit: 1})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "C2", res.Results[0].Conversation, "the semantic neighbor is found by meaning alone")
	assert.Empty(t, res.Footers)

	dense, err := addon.Dense(t.Context(), vector.Query{TeamID: team, Text: "kitten broke a cup", Tiers: []string{"joined"}, Limit: 100})
	require.NoError(t, err)
	var nearest []string
	var scores []float64
	for _, h := range dense.Hits {
		if 1-h.Distance > 0 {
			var conv string
			require.NoError(t, st.Reader().QueryRow("SELECT conversation_id FROM chunks WHERE id = ?", h.ChunkID).Scan(&conv))
			nearest = append(nearest, conv)
			scores = append(scores, (1-h.Distance)/(1-dense.Hits[0].Distance))
		}
	}
	var want []string
	for _, i := range search.Trim(scores, search.DenseKnee) {
		want = append(want, nearest[i])
	}
	res, err = s.Search(t.Context(), sc, wire.SearchQuery{Query: "kitten broke a cup", Mode: wire.SearchSemantic})
	require.NoError(t, err)
	var got []string
	for _, c := range res.Results {
		got = append(got, c.Conversation)
	}
	require.NotEmpty(t, got)
	assert.Equal(t, "C2", got[0])
	assert.Equal(t, want, got, "--mode semantic: nearest first, cut by the dense knee")
	assert.Equal(t, len(nearest)-len(got), res.Dropped)
	t.Logf("--mode semantic: kept %v of %v (scores %.3f)", got, nearest, scores)
}

// dropArchive deletes the lane's rows from the shared vector database.
func dropArchive(t *testing.T, dsn, archive string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Errorf("clean vector rows: %v", err)
		return
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, table := range []string{"chunk_vectors", "sentinels", "generations"} {
		if _, err := conn.Exec(ctx, "DELETE FROM "+table+" WHERE archive = $1", archive); err != nil {
			t.Errorf("clean %s: %v", table, err)
		}
	}
}
