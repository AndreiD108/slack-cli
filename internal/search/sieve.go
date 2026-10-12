package search

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/AndreiD108/slack-cli/internal/search/index"
)

// sieve holds validated chunks to the filters at message level: a chunk is
// kept only when one member message meets every message filter (author,
// ts bounds) and, for a lexical hit, holds a query term as a whole word.
// The chunk's own columns (author set, span) let in chunks where no single
// message does. Members are read once per chunk across legs.
type sieve struct {
	reader   index.MemberReader
	members  map[int64][]index.Member
	rejected map[int64]bool
}

func newSieve() *sieve {
	return &sieve{members: map[int64][]index.Member{}, rejected: map[int64]bool{}}
}

// keep returns the hits that pass; terms marks a lexical list. With no
// message filter every hit passes: a lexical match is in some member's text
// by construction.
func (sv *sieve) keep(ctx context.Context, db index.Querier, team string, p plan, hits []Hit, terms bool) ([]Hit, error) {
	if len(p.authors) == 0 && p.since == "" && p.until == "" {
		return hits, nil
	}
	if err := sv.load(ctx, db, team, p, hits); err != nil {
		return nil, err
	}
	var want map[string]bool
	if terms {
		want = map[string]bool{}
		for _, t := range p.terms {
			want[fold(t)] = true
		}
	}
	var out []Hit
	for _, h := range hits {
		if slices.ContainsFunc(sv.members[h.ChunkID], func(m index.Member) bool { return p.admits(m, want) }) {
			out = append(out, h)
			continue
		}
		sv.rejected[h.ChunkID] = true
	}
	return out, nil
}

func (sv *sieve) load(ctx context.Context, db index.Querier, team string, p plan, hits []Hit) error {
	var missing []int64
	for _, h := range hits {
		if _, ok := sv.members[h.ChunkID]; !ok {
			missing = append(missing, h.ChunkID)
		}
	}
	got, err := sv.reader.Members(ctx, db, team, missing, func(m index.Member) bool { return p.admits(m, nil) })
	if err != nil {
		return err
	}
	for _, id := range missing {
		sv.members[id] = got[id]
	}
	return nil
}

// dropped counts the rejected chunks no leg kept.
func (sv *sieve) dropped(fused []Hit) int {
	n := len(sv.rejected)
	for _, h := range fused {
		if sv.rejected[h.ChunkID] {
			n--
		}
	}
	return n
}

// admits reports whether m meets the plan's message filters and, when want
// is set, holds one of its folded terms as a whole word.
func (p plan) admits(m index.Member, want map[string]bool) bool {
	if len(p.authors) > 0 && !slices.Contains(p.authors, m.Author) ||
		p.since != "" && m.TS < p.since || p.until != "" && m.TS > p.until {
		return false
	}
	if want == nil {
		return true
	}
	return slices.ContainsFunc(words(m.Text), func(w string) bool { return want[w] })
}

// words splits text into the whole words the full-text index matches:
// lowercased runs of letters and digits, diacritics stripped.
func words(text string) []string {
	return strings.FieldsFunc(fold(strings.ToLower(text)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// holdingAll keeps the hits whose chunk text holds every term: --all on
// the dense leg.
func holdingAll(ctx context.Context, db index.Querier, team string, terms []string, hits []Hit) ([]Hit, error) {
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.ChunkID
	}
	held, err := index.HoldingAll(ctx, db, team, ids, terms)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(hits, func(h Hit) bool { return !held[h.ChunkID] }), nil
}

// fold strips diacritics, as the full-text tokenizer does before matching.
func fold(s string) string {
	if !slices.ContainsFunc([]byte(s), func(b byte) bool { return b >= utf8.RuneSelf }) {
		return s
	}
	out, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), s)
	if err != nil {
		return s
	}
	return out
}
