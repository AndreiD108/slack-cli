package output

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingWriter struct {
	bytes.Buffer
	writes  int
	flushes int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

func (w *countingWriter) Flush() error {
	w.flushes++
	return nil
}

// assertExact compares bytes: key order, escaping, and the trailing newline
// are part of the contract, which JSONEq would ignore.
func assertExact(t *testing.T, want, got string) {
	t.Helper()
	assert.Equal(t, []byte(want), []byte(got))
}

func TestWriteDocument(t *testing.T) {
	var w countingWriter
	payload := struct {
		Text string `json:"text"`
		N    int    `json:"n"`
	}{Text: "a<b>&c", N: 2}
	require.NoError(t, WriteDocument(&w, "message", payload))
	assertExact(t, `{"schema":"slack-cli/v1","kind":"message","text":"a<b>&c","n":2}`+"\n", w.String())
	assert.Equal(t, 1, w.writes, "one write per document")
}

func TestWriteDocumentEmptyPayloads(t *testing.T) {
	for _, payload := range []any{nil, struct{}{}, map[string]any{}} {
		var buf bytes.Buffer
		require.NoError(t, WriteDocument(&buf, "empty", payload))
		assertExact(t, `{"schema":"slack-cli/v1","kind":"empty"}`+"\n", buf.String())
	}
}

func TestWriteDocumentRejectsBadPayloadAndWritesNothing(t *testing.T) {
	for name, payload := range map[string]any{
		"schema key":  map[string]any{"schema": "x"},
		"kind key":    map[string]any{"kind": "x"},
		"array":       []int{1},
		"string":      "text",
		"unencodable": map[string]any{"f": func() {}},
	} {
		var buf bytes.Buffer
		require.Error(t, WriteDocument(&buf, "k", payload), name)
		assert.Empty(t, buf.String(), name)
	}
}

func TestStreamWriterFlushesEachLine(t *testing.T) {
	var w countingWriter
	s := NewStreamWriter(&w)
	assert.False(t, s.Started())
	require.NoError(t, s.Write("message", map[string]string{"ts": "1.0"}))
	require.NoError(t, s.Write("reaction", nil))
	assert.True(t, s.Started())
	assertExact(t, `{"kind":"message","ts":"1.0"}`+"\n"+`{"kind":"reaction"}`+"\n", w.String())
	assert.Equal(t, 2, w.writes)
	assert.Equal(t, 2, w.flushes)
}

func TestStreamWriterForward(t *testing.T) {
	var w countingWriter
	s := NewStreamWriter(&w)
	require.NoError(t, s.Forward([]byte(`{"kind":"event","ts":"1.0"}`+"\n")))
	assertExact(t, `{"kind":"event","ts":"1.0"}`+"\n", w.String())
	assert.Equal(t, 1, w.flushes)
	for _, bad := range []string{`{"ts":"1.0"}`, `[1]`, `{"kind":"x"`} {
		require.Error(t, s.Forward([]byte(bad)), bad)
	}
	assert.Equal(t, 1, w.writes)
}

func TestStreamWriterRejectsBadRecord(t *testing.T) {
	var buf bytes.Buffer
	s := NewStreamWriter(&buf)
	require.Error(t, s.Write("message", map[string]string{"kind": "x"}))
	assert.False(t, s.Started())
	assert.Empty(t, buf.String())
}

func TestFormatFlagValues(t *testing.T) {
	var f Format
	require.NoError(t, f.Set("prose"))
	assert.Equal(t, FormatProse, f)
	require.Error(t, f.Set("yaml"))
	assert.Equal(t, FormatProse, f, "rejected value leaves the flag unchanged")
}
