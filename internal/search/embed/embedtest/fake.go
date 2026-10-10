// Package embedtest serves a fake embedder on a temp Unix socket.
// Vectors are bags of words hashed into configurable buckets, so texts that
// share words are similar; Seed permutes the buckets, which looks like a
// different model.
package embedtest

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode"
)

// Fake is a running fake embedder.
type Fake struct {
	Socket string

	mu       sync.Mutex
	seed     uint32
	noise    float64
	dim      int
	queryDim int
	mixed    bool
	value    *float64
	down     bool
	stall    bool
	failNext int
	calls    int
	texts    int
	server   *http.Server
	listener net.Listener
}

// Start serves a fake embedder until the test ends.
func Start(t testing.TB) *Fake {
	t.Helper()
	dir, err := os.MkdirTemp("", "embed")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &Fake{Socket: filepath.Join(dir, "embed.sock"), dim: 1024}
	f.listen(t)
	t.Cleanup(f.stop)
	return f
}

func (f *Fake) listen(t testing.TB) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "unix", f.Socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ready", f.ready)
	mux.HandleFunc("POST /v1/embed", f.embed)
	srv := &http.Server{Handler: mux}
	f.mu.Lock()
	f.server, f.listener = srv, ln
	f.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
}

func (f *Fake) stop() {
	f.mu.Lock()
	srv := f.server
	f.server = nil
	f.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	_ = os.Remove(f.Socket)
}

// Stop closes the socket; Restart serves it again.
func (f *Fake) Stop() { f.stop() }

// Restart serves the socket again after Stop.
func (f *Fake) Restart(t testing.TB) { f.listen(t) }

// SetSeed switches the fake to another "model".
func (f *Fake) SetSeed(seed uint32) { f.with(func() { f.seed = seed }) }

// SetNoise adds a small deterministic perturbation of this size per value.
func (f *Fake) SetNoise(n float64) { f.with(func() { f.noise = n }) }

// SetDim makes replies carry vectors of another size.
func (f *Fake) SetDim(d int) { f.with(func() { f.dim = d }) }

// SetQueryDim overrides the size in query mode; zero uses the shared size.
func (f *Fake) SetQueryDim(d int) { f.with(func() { f.queryDim = d }) }

// SetMixed makes the last vector one value shorter.
func (f *Fake) SetMixed(mixed bool) { f.with(func() { f.mixed = mixed }) }

// SetValue fills every vector with v to test invalid replies.
func (f *Fake) SetValue(v float64) { f.with(func() { f.value = &v }) }

// SetDown makes every request answer 503.
func (f *Fake) SetDown(down bool) { f.with(func() { f.down = down }) }

// SetStall makes every request hang until the client gives up.
func (f *Fake) SetStall(stall bool) { f.with(func() { f.stall = stall }) }

// FailNext makes the next n embed requests answer 503.
func (f *Fake) FailNext(n int) { f.with(func() { f.failNext = n }) }

// Calls is the number of embed requests answered, and texts embedded.
func (f *Fake) Calls() (requests, texts int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.texts
}

func (f *Fake) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *Fake) ready(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	down, stall := f.down, f.stall
	f.mu.Unlock()
	if stall {
		<-r.Context().Done()
		return
	}
	if down {
		http.Error(w, `{"error":"down"}`, http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte(`{"status":"ready"}`))
}

func (f *Fake) embed(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Texts       []string `json:"texts"`
		Instruction string   `json:"instruction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"detail":"bad request"}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	if f.stall {
		f.mu.Unlock()
		<-r.Context().Done()
		return
	}
	down := f.down || f.failNext > 0
	if f.failNext > 0 {
		f.failNext--
	}
	seed, noise, dim, value, mixed := f.seed, f.noise, f.dim, f.value, f.mixed
	if req.Instruction != "" && f.queryDim > 0 {
		dim = f.queryDim
	}
	if !down {
		f.calls++
		f.texts += len(req.Texts)
	}
	f.mu.Unlock()
	if down {
		http.Error(w, `{"detail":"embed failed: down"}`, http.StatusServiceUnavailable)
		return
	}
	out := make([][]float64, len(req.Texts))
	for i, t := range req.Texts {
		out[i] = Vector(t, req.Instruction, seed, noise, dim)
		if value != nil {
			for j := range out[i] {
				out[i][j] = *value
			}
		}
	}
	if mixed && len(out) > 0 {
		out[len(out)-1] = out[len(out)-1][:dim-1]
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
}

// Vector is the fake's embedding of text: its words hashed into buckets,
// the instruction adding one more bucket, normalized.
func Vector(text, instruction string, seed uint32, noise float64, dim int) []float64 {
	v := make([]float64, dim)
	if dim == 0 {
		return v
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if instruction != "" {
		words = append(words, "\x00instruction")
	}
	for _, w := range words {
		v[bucket(w, seed, dim)]++
	}
	for i := range v {
		v[i] += noise * math.Sin(float64(i+1)*1.7)
	}
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	if norm == 0 {
		v[0], norm = 1, 1
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	return v
}

func bucket(word string, seed uint32, dim int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte{byte(seed), byte(seed >> 8), byte(seed >> 16), byte(seed >> 24)})
	_, _ = h.Write([]byte(word))
	return int(h.Sum32() % uint32(dim))
}
