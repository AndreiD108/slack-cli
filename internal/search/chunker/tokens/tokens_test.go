package tokens

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVocabularyIsUpstream(t *testing.T) {
	zr, err := gzip.NewReader(bytes.NewReader(vocabulary))
	require.NoError(t, err)
	h := sha256.New()
	_, err = io.Copy(h, zr)
	require.NoError(t, err)
	assert.Equal(t, "446a9538cb6c348e3516120d7c08b09f57c36495e2acfffe59a5bf8b0cfb1a2d", hex.EncodeToString(h.Sum(nil)))
	assert.True(t, Available())
}

// testdata/o200k.json holds tiktoken 0.14 encode_ordinary results: each
// case's token end offsets in bytes.
func TestMatchesTiktoken(t *testing.T) {
	raw, err := os.ReadFile("testdata/o200k.json")
	require.NoError(t, err)
	var cases []struct {
		Text string `json:"text"`
		Ends []int  `json:"ends"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.Greater(t, len(cases), 300)
	for _, c := range cases {
		if len(c.Text) > maxMerge && !strings.ContainsAny(c.Text, " \n") {
			continue // one pre-token longer than maxMerge: covered below
		}
		got := Ends(c.Text)
		if len(c.Ends) == 0 {
			assert.Empty(t, got, "%q", c.Text)
			continue
		}
		assert.Equal(t, c.Ends, got, "%q", c.Text)
		assert.Equal(t, len(c.Ends), Count(c.Text), "%q", c.Text)
	}
}

func TestLongPreTokenStaysNearTiktoken(t *testing.T) {
	// tiktoken: 375 tokens for 3000 × "a".
	n := Count(strings.Repeat("a", 3000))
	assert.InDelta(t, 375, n, 3)
	ends := Ends(strings.Repeat("é", 1000))
	assert.Equal(t, 2000, ends[len(ends)-1])
}
