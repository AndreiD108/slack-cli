// Package chunker turns Slack messages into search chunks: threads are
// containers, messages are never cut unless one alone is too big, and short
// timeline messages grow by their neighbours. Pure functions; no storage.
package chunker

import (
	"encoding/hex"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/search/chunker/blake3"
	"github.com/AndreiD108/slack-cli/internal/search/chunker/tokens"
)

// Version is stored per workspace; a different stored value rebuilds that
// workspace's chunks. Bump it on any change to the emitted chunks.
const Version = 1

// Tunables, in o200k_base tokens.
const (
	Min        = 100 // a timeline chunk under this grows
	Target     = 300 // split pieces aim for this size
	SplitAbove = 450 // a container or message above this splits
	Overlap    = 30  // overlap budget per side of a split piece
	OverlapCap = 3 * Overlap
	GrowthCap  = Min * 3 / 2 // growth refuses a message past this
)

// Message is one rendered message. Tokens is its count (Measure), -1 when
// the encoder is unavailable.
type Message struct {
	TS     string
	Author string // user id; "" when none
	Text   string // Render output
	Tokens int
}

// Measure fills each message's token count.
func Measure(msgs []Message) {
	for i := range msgs {
		msgs[i].Tokens = tokens.Count(msgs[i].Text)
	}
}

// Chunk is one emitted chunk. Members index the input messages, ascending.
type Chunk struct {
	Ordinal int
	Text    string
	Hash    string // BLAKE3-256 of Text, hex
	Tokens  int    // count of Text; -1 when the encoder is unavailable
	Members []int
	TSMin   string
	TSMax   string
	Authors []string // distinct, in first-seen order
}

// span is a piece before assembly: whole messages from..to (exclusive), or
// one fragment of message from when frag is set.
type span struct {
	from, to    int
	frag        string
	first, last bool // fragment is its message's first / last piece
}

func (s span) leadOpen() bool  { return s.frag == "" || s.first }
func (s span) trailOpen() bool { return s.frag == "" || s.last }

// assemble builds a chunk from a span plus the overlap message ranges.
func assemble(msgs []Message, s span, lead, trail int) Chunk {
	var lines []string
	var members []int
	add := func(i int, text string) {
		lines = append(lines, text)
		members = append(members, i)
	}
	for i := s.from - lead; i < s.from; i++ {
		add(i, msgs[i].Text)
	}
	end := s.to
	if s.frag != "" {
		add(s.from, s.frag)
		end = s.from + 1
	} else {
		for i := s.from; i < s.to; i++ {
			add(i, msgs[i].Text)
		}
	}
	for i := end; i < end+trail; i++ {
		add(i, msgs[i].Text)
	}
	return finish(msgs, strings.Join(lines, "\n"), members)
}

func finish(msgs []Message, text string, members []int) Chunk {
	sum := blake3.Sum256([]byte(text))
	c := Chunk{Text: text, Hash: hex.EncodeToString(sum[:]), Tokens: tokens.Count(text), Members: members}
	seen := map[string]bool{}
	for _, i := range members {
		m := msgs[i]
		if c.TSMin == "" || m.TS < c.TSMin {
			c.TSMin = m.TS
		}
		if m.TS > c.TSMax {
			c.TSMax = m.TS
		}
		if m.Author != "" && !seen[m.Author] {
			seen[m.Author] = true
			c.Authors = append(c.Authors, m.Author)
		}
	}
	return c
}

// overlap counts the whole messages a split piece takes on one side: up to
// the Overlap budget, never past OverlapCap in total, so a neighbour above
// the cap gives that side none. Messages are never cut for overlap.
func overlap(msgs []Message, from, step, limit int) int {
	taken, budget := 0, 0
	for i := from; i != limit && budget < Overlap; i += step {
		t := msgs[i].Tokens
		if t < 0 || budget+t > OverlapCap {
			break
		}
		budget += t
		taken++
	}
	return taken
}

// withOverlap assembles split pieces: the first piece gets no leading
// overlap and the last no trailing overlap.
func withOverlap(msgs []Message, spans []span) []Chunk {
	out := make([]Chunk, 0, len(spans))
	for _, s := range spans {
		lead, trail := 0, 0
		if s.leadOpen() {
			lead = overlap(msgs, s.from-1, -1, -1)
		}
		end := s.to
		if s.frag != "" {
			end = s.from + 1
		}
		if s.trailOpen() {
			trail = overlap(msgs, end, 1, len(msgs))
		}
		out = append(out, assemble(msgs, s, lead, trail))
	}
	return out
}
