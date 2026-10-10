// Package embed is the client of an embedding service over its
// Unix socket. It reports readiness transitions, so callers can re-check
// the embedder after every outage.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Supported vector sizes. The upper bound is the halfvec HNSW index limit.
const (
	MinDimensions = 64
	MaxDimensions = 4000
)

// Request deadlines.
const (
	QueryTimeout = 10 * time.Second
	BatchTimeout = 60 * time.Second
)

// QueryInstruction is the task sentence sent with search queries; chunks
// send none.
const QueryInstruction = "Given a Slack search query, retrieve relevant messages and threads"

var (
	// ErrUnavailable means the embedder could not answer: socket down,
	// timeout, or a 5xx reply.
	ErrUnavailable = errors.New("embedder unavailable")
	// ErrInvalid means a reply had the wrong count, nonfinite values, a
	// zero-norm vector, or a 4xx status.
	ErrInvalid = errors.New("embedder reply invalid")
	// ErrDimension means vector sizes are unsupported or inconsistent.
	// It wraps ErrInvalid.
	ErrDimension = fmt.Errorf("%w: wrong dimension", ErrInvalid)
)

const (
	dialTimeout  = 500 * time.Millisecond
	readyTimeout = 2 * time.Second
	retryPause   = 200 * time.Millisecond
	errorBody    = 4096
)

// Client calls one embedder socket. Safe for concurrent use.
type Client struct {
	http *http.Client

	mu    sync.Mutex
	ready bool
	epoch uint64
}

// New returns a client for the embedder listening on socket.
func New(socket string) *Client {
	dialer := &net.Dialer{Timeout: dialTimeout}
	return &Client{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:    1,
		IdleConnTimeout: 30 * time.Second,
	}}}
}

// State returns whether the last call reached the embedder, and the
// epoch: a counter that moves on every change of that answer. Equal epochs
// mean no outage or recovery happened in between.
func (c *Client) State() (epoch uint64, ready bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch, c.ready
}

func (c *Client) mark(ready bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ready != ready || c.epoch == 0 {
		c.ready = ready
		c.epoch++
	}
}

// Ready probes GET /v1/ready.
func (c *Client) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/ready", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.mark(false)
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.mark(false)
		return fmt.Errorf("%w: ready answered %d", ErrUnavailable, resp.StatusCode)
	}
	c.mark(true)
	return nil
}

// Query embeds one search query with QueryInstruction.
func (c *Client) Query(ctx context.Context, text string) ([]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	v, err := c.Embed(ctx, []string{text}, QueryInstruction)
	if err != nil {
		return nil, err
	}
	return v[0], nil
}

// Chunks embeds chunk texts, with no instruction.
func (c *Client) Chunks(ctx context.Context, texts []string) ([][]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, BatchTimeout)
	defer cancel()
	return c.Embed(ctx, texts, "")
}

type request struct {
	Texts       []string `json:"texts"`
	Instruction string   `json:"instruction,omitempty"`
}

type reply struct {
	Embeddings [][]float64 `json:"embeddings"`
}

// Embed returns one vector per text, in order. An invalid reply is retried
// once; an unavailable embedder is not retried here.
func (c *Client) Embed(ctx context.Context, texts []string, instruction string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(request{Texts: texts, Instruction: instruction})
	if err != nil {
		return nil, err
	}
	var last error
	for attempt := range 2 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
			case <-time.After(retryPause):
			}
		}
		vecs, err := c.embedOnce(ctx, body, len(texts))
		if err == nil || !errors.Is(err, ErrInvalid) {
			return vecs, err
		}
		last = err
	}
	return nil, last
}

func (c *Client) embedOnce(ctx context.Context, body []byte, n int) ([][]float32, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/v1/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		c.mark(false)
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 500:
		c.mark(false)
		return nil, fmt.Errorf("%w: embed answered %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		c.mark(true)
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, errorBody))
		if resp.StatusCode == http.StatusUnprocessableEntity && strings.Contains(string(msg), "dim") {
			return nil, fmt.Errorf("%w: embed answered %d", ErrDimension, resp.StatusCode)
		}
		return nil, fmt.Errorf("%w: embed answered %d", ErrInvalid, resp.StatusCode)
	}
	var r reply
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		if ctx.Err() != nil {
			c.mark(false)
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		c.mark(true)
		return nil, fmt.Errorf("%w: decode: %w", ErrInvalid, err)
	}
	c.mark(true)
	return convert(r.Embeddings, n)
}

func convert(in [][]float64, n int) ([][]float32, error) {
	if len(in) != n {
		return nil, fmt.Errorf("%w: %d vectors for %d texts", ErrInvalid, len(in), n)
	}
	dimensions := len(in[0])
	if dimensions < MinDimensions || dimensions > MaxDimensions {
		return nil, fmt.Errorf("%w: %d values, supported range %d–%d", ErrDimension, dimensions, MinDimensions, MaxDimensions)
	}
	out := make([][]float32, n)
	for i, v := range in {
		if len(v) != dimensions {
			return nil, fmt.Errorf("%w: vector %d has %d values, want %d", ErrDimension, i, len(v), dimensions)
		}
		row := make([]float32, dimensions)
		nonzero := false
		for j, f := range v {
			if math.IsNaN(f) || math.Abs(f) > 65504 {
				return nil, fmt.Errorf("%w: vector %d value %d is not a finite halfvec value", ErrInvalid, i, j)
			}
			row[j] = float32(f)
			// Binary16 rounds magnitudes at or below half its smallest subnormal to zero.
			nonzero = nonzero || math.Abs(float64(row[j])) > 0x1p-25
		}
		if !nonzero {
			return nil, fmt.Errorf("%w: vector %d has zero norm", ErrInvalid, i)
		}
		out[i] = row
	}
	return out, nil
}
