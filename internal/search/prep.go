// Package search answers `slack-cli search` from the local index: query
// preparation, the lexical leg, candidate validation, fusion, knee
// trimming, and grouping into the search envelope.
package search

import (
	"strings"
	"unicode"
)

var stopwords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true, "by": true,
	"can": true, "do": true, "does": true, "for": true, "from": true, "how": true, "i": true, "if": true,
	"in": true, "is": true, "it": true, "its": true, "of": true, "on": true, "or": true, "should": true,
	"that": true, "the": true, "this": true, "to": true, "was": true, "we": true, "were": true, "what": true,
	"when": true, "where": true, "which": true, "with": true, "would": true, "you": true,
}

// Terms prepares a query for the lexical leg: lowercased runs of letters
// and digits, stopwords and repeats removed, first occurrence order. A query
// of stopwords only keeps them. Every other character separates terms, so
// FTS5 syntax in the query is never syntax.
func Terms(query string) []string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if out := dedup(words, true); len(out) > 0 {
		return out
	}
	return dedup(words, false)
}

func dedup(words []string, dropStopwords bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range words {
		if seen[w] || (dropStopwords && stopwords[w]) {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}
