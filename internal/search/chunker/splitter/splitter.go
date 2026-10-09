// Package splitter is the one place a message's text is cut: delimiter runs
// from coarse to fine, then token cuts.
package splitter

import (
	"math"
	"regexp"

	"github.com/AndreiD108/slack-cli/internal/search/chunker/tokens"
)

// Limits are the token sizes a split works to.
type Limits struct {
	Min        int // a delimiter partition with a piece below this is rejected
	Target     int // the piece count is round(total / Target), at least 2
	SplitAbove int // text at or below this stays whole
}

// Piece is one part of the split text; the pieces concatenate to the input.
type Piece struct {
	Text   string
	Tokens int // sum of its segments' counts; -1 when the encoder is unavailable
}

// Blank-line runs, newline runs, then space and tab runs; delimiters stay
// on the left piece.
var chain = []*regexp.Regexp{
	regexp.MustCompile(`(\r\n|\n){2,}`),
	regexp.MustCompile(`(\r\n|\n)+`),
	regexp.MustCompile(`[ \t]+`),
}

// Split cuts text into pieces. Text the encoder cannot count, or text at or
// below SplitAbove, comes back as one piece.
func Split(text string, l Limits) []Piece {
	total := tokens.Count(text)
	if total < 0 || total <= l.SplitAbove {
		return []Piece{{Text: text, Tokens: total}}
	}
	n := max(int(math.Round(float64(total)/float64(l.Target))), 2)
	for _, re := range chain {
		if pieces := byDelimiter(text, re, total, n, l.Min); pieces != nil {
			return pieces
		}
	}
	return byTokens(text, n)
}

func segments(text string, re *regexp.Regexp) []string {
	var out []string
	cursor := 0
	for _, m := range re.FindAllStringIndex(text, -1) {
		if m[1] <= cursor {
			continue
		}
		out = append(out, text[cursor:m[1]])
		cursor = m[1]
	}
	if cursor < len(text) {
		out = append(out, text[cursor:])
	}
	return out
}

// byDelimiter places cut i at the segment boundary nearest the cumulative
// count round(i × total / n), earlier on ties, leaving each later cut a
// boundary. Nil when there are too few segments or a piece is under min.
func byDelimiter(text string, re *regexp.Regexp, total, n, minTokens int) []Piece {
	segs := segments(text, re)
	if len(segs) < n {
		return nil
	}
	cum := make([]int, len(segs)+1)
	offset := make([]int, len(segs)+1)
	for i, s := range segs {
		cum[i+1] = cum[i] + tokens.Count(s)
		offset[i+1] = offset[i] + len(s)
	}
	cuts := Nearest(cum, total, n)
	pieces := make([]Piece, 0, n)
	prev := 0
	for _, b := range append(cuts, len(segs)) {
		p := Piece{Text: text[offset[prev]:offset[b]], Tokens: cum[b] - cum[prev]}
		if p.Tokens < minTokens {
			return nil
		}
		pieces = append(pieces, p)
		prev = b
	}
	return pieces
}

// Nearest returns n-1 increasing boundaries into cum (cumulative counts,
// cum[0] = 0, one entry per boundary) for n pieces, each the boundary
// nearest round(i × total / n), earlier on ties. len(cum)-1 must be ≥ n.
func Nearest(cum []int, total, n int) []int {
	k := len(cum) - 1
	cuts := make([]int, 0, n-1)
	prev := 0
	for i := 1; i < n; i++ {
		target := int(math.Round(float64(i) * float64(total) / float64(n)))
		best, bestDiff := prev+1, math.MaxInt
		for b := prev + 1; b <= k-n+i; b++ {
			if d := abs(cum[b] - target); d < bestDiff {
				best, bestDiff = b, d
			}
		}
		cuts = append(cuts, best)
		prev = best
	}
	return cuts
}

// byTokens cuts at i × len / n tokens, moved right to a rune start. Min is
// not enforced; empty pieces are dropped.
func byTokens(text string, n int) []Piece {
	ends := tokens.Ends(text)
	var pieces []Piece
	prev := 0
	for i := 1; i <= n; i++ {
		idx := len(ends)
		if i < n {
			idx = max(i*len(ends)/n, prev+1)
			for idx < len(ends) && !runeStart(text[ends[idx-1]]) {
				idx++
			}
		}
		if idx <= prev {
			continue
		}
		from := 0
		if prev > 0 {
			from = ends[prev-1]
		}
		pieces = append(pieces, Piece{Text: text[from:ends[idx-1]], Tokens: idx - prev})
		prev = idx
	}
	return pieces
}

func runeStart(b byte) bool { return b&0xC0 != 0x80 }

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
