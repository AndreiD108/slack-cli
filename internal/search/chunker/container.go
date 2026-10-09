package chunker

import (
	"math"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/search/chunker/splitter"
)

var limits = splitter.Limits{Min: Min, Target: Target, SplitAbove: SplitAbove}

// Thread chunks one thread, parent first, in ts order. At or below
// SplitAbove it is one chunk: the whole-unit rule (400) and the band above
// it give the same result here. Above, it splits on message boundaries; a
// message above SplitAbove alone goes through the splitter. Split pieces get
// overlap.
func Thread(msgs []Message) []Chunk {
	if len(msgs) == 0 {
		return nil
	}
	if total, ok := sum(msgs, 0, len(msgs)); !ok || total <= SplitAbove {
		return []Chunk{whole(msgs, 0, len(msgs))}
	}
	var spans []span
	for i := 0; i < len(msgs); {
		if msgs[i].Tokens > SplitAbove {
			spans = append(spans, fragments(msgs, i)...)
			i++
			continue
		}
		j := i
		for j < len(msgs) && msgs[j].Tokens <= SplitAbove {
			j++
		}
		spans = append(spans, boundaries(msgs, i, j)...)
		i = j
	}
	return number(withOverlap(msgs, spans))
}

// Seed chunks the timeline message msgs[i] with its neighbours as context:
// a message under Min grows by whole neighbours, one above SplitAbove is
// split with overlap, any other is its own chunk.
func Seed(msgs []Message, i int) []Chunk {
	t := msgs[i].Tokens
	switch {
	case t > SplitAbove:
		return number(withOverlap(msgs, fragments(msgs, i)))
	case t < 0 || t >= Min:
		return []Chunk{whole(msgs, i, i+1)}
	}
	lo, hi := grow(msgs, i)
	return []Chunk{whole(msgs, lo, hi)}
}

// grow adds whole neighbours, before then after in turn, while the chunk is
// under Min; a side whose next message would pass GrowthCap stops for good.
func grow(msgs []Message, i int) (int, int) {
	lo, hi, budget := i, i+1, msgs[i].Tokens
	before, after := true, true
	for budget < Min && (before || after) {
		added := false
		if before {
			if lo > 0 && msgs[lo-1].Tokens >= 0 && budget+msgs[lo-1].Tokens <= GrowthCap {
				lo--
				budget += msgs[lo].Tokens
				added = true
			} else {
				before = false
			}
		}
		if after {
			if hi < len(msgs) && msgs[hi].Tokens >= 0 && budget+msgs[hi].Tokens <= GrowthCap {
				budget += msgs[hi].Tokens
				hi++
				added = true
			} else {
				after = false
			}
		}
		if !added {
			break
		}
	}
	return lo, hi
}

func sum(msgs []Message, from, to int) (int, bool) {
	total := 0
	for _, m := range msgs[from:to] {
		if m.Tokens < 0 {
			return 0, false
		}
		total += m.Tokens
	}
	return total, true
}

func whole(msgs []Message, from, to int) Chunk {
	lines := make([]string, 0, to-from)
	members := make([]int, 0, to-from)
	for i := from; i < to; i++ {
		lines = append(lines, msgs[i].Text)
		members = append(members, i)
	}
	return finish(msgs, strings.Join(lines, "\n"), members)
}

// boundaries partitions messages from..to (none above SplitAbove) into
// round(total / Target) pieces, at least 2, cut at the message boundaries
// nearest the cumulative targets. The partition stands even when a piece is
// under Min: a message is never cut to fix that.
func boundaries(msgs []Message, from, to int) []span {
	total, _ := sum(msgs, from, to)
	if total <= SplitAbove {
		return []span{{from: from, to: to}}
	}
	n := min(max(int(math.Round(float64(total)/Target)), 2), to-from)
	cum := make([]int, to-from+1)
	for i := from; i < to; i++ {
		cum[i-from+1] = cum[i-from] + msgs[i].Tokens
	}
	spans := make([]span, 0, n)
	prev := from
	for _, b := range append(splitter.Nearest(cum, total, n), to-from) {
		spans = append(spans, span{from: prev, to: from + b})
		prev = from + b
	}
	return spans
}

// fragments splits the oversized message msgs[i].
func fragments(msgs []Message, i int) []span {
	pieces := splitter.Split(msgs[i].Text, limits)
	if len(pieces) < 2 {
		return []span{{from: i, to: i + 1}}
	}
	out := make([]span, len(pieces))
	for k, p := range pieces {
		out[k] = span{from: i, to: i + 1, frag: p.Text, first: k == 0, last: k == len(pieces)-1}
	}
	return out
}

func number(chunks []Chunk) []Chunk {
	for i := range chunks {
		chunks[i].Ordinal = i
	}
	return chunks
}
