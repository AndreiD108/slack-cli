// Package tokens counts o200k_base tokens: the embedded vocabulary from
// openai/tiktoken, the encoding's pre-tokenizer, and byte-pair merging.
package tokens

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed" // vocabulary
	"encoding/base64"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
)

// o200k_base.tiktoken from openaipublic, gzipped; sha256 of the plain file
// is 446a9538cb6c348e3516120d7c08b09f57c36495e2acfffe59a5bf8b0cfb1a2d.
//
//go:embed o200k_base.tiktoken.gz
var vocabulary []byte

// maxMerge bounds one byte-pair merge (quadratic); longer pre-tokens are
// merged in slices, so their count can differ slightly from tiktoken's.
const maxMerge = 1024

var (
	once    sync.Once
	ranks   map[string]int
	loadErr error
)

func load() map[string]int {
	once.Do(func() {
		ranks, loadErr = parse(vocabulary)
		if loadErr != nil {
			slog.Error("token vocabulary unavailable; chunks are emitted unsplit", "error", loadErr)
		}
	})
	return ranks
}

func parse(gz []byte) (map[string]int, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, fmt.Errorf("open vocabulary: %w", err)
	}
	out := make(map[string]int, 200_000)
	lines := bufio.NewScanner(zr)
	for lines.Scan() {
		token, rank, ok := bytes.Cut(lines.Bytes(), []byte{' '})
		if !ok {
			return nil, fmt.Errorf("vocabulary line %d has no rank", len(out)+1)
		}
		raw, err := base64.StdEncoding.DecodeString(string(token))
		if err != nil {
			return nil, fmt.Errorf("vocabulary line %d: %w", len(out)+1, err)
		}
		n, err := strconv.Atoi(string(rank))
		if err != nil {
			return nil, fmt.Errorf("vocabulary line %d: %w", len(out)+1, err)
		}
		out[string(raw)] = n
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read vocabulary: %w", err)
	}
	return out, nil
}

// Available reports whether the vocabulary loaded.
func Available() bool { return load() != nil }

// Count returns the number of tokens in text, or -1 when the vocabulary is
// unavailable.
func Count(text string) int {
	n := 0
	if !encode(text, func(int) { n++ }) {
		return -1
	}
	return n
}

// Ends returns the byte offset just past each token of text, in order; nil
// when the vocabulary is unavailable.
func Ends(text string) []int {
	var out []int
	if !encode(text, func(end int) { out = append(out, end) }) {
		return nil
	}
	return out
}

func encode(text string, emit func(end int)) bool {
	r := load()
	if r == nil {
		return false
	}
	newScanner(text).pieces(func(from, to int) {
		for from < to {
			end := min(from+maxMerge, to)
			for end < to && !runeStart(text[end]) {
				end++
			}
			merge(r, text[from:end], from, emit)
			from = end
		}
	})
	return true
}

func runeStart(b byte) bool { return b&0xC0 != 0x80 }

// merge byte-pair merges piece (tiktoken's algorithm): repeatedly join the
// adjacent pair whose concatenation has the lowest rank.
func merge(r map[string]int, piece string, offset int, emit func(end int)) {
	if _, ok := r[piece]; ok {
		emit(offset + len(piece))
		return
	}
	bounds := make([]int, len(piece)+1)
	for i := range bounds {
		bounds[i] = i
	}
	for len(bounds) > 2 {
		best, at := -1, -1
		for i := 0; i+2 < len(bounds); i++ {
			if rank, ok := r[piece[bounds[i]:bounds[i+2]]]; ok && (best < 0 || rank < best) {
				best, at = rank, i
			}
		}
		if at < 0 {
			break
		}
		bounds = append(bounds[:at+1], bounds[at+2:]...)
	}
	for _, b := range bounds[1:] {
		emit(offset + b)
	}
}
