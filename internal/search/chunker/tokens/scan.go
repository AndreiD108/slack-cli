package tokens

import "unicode"

// The o200k_base pre-tokenizer, hand-written because Go's regexp has no
// lookahead. Alternatives, tried in order at each position:
//
//	1  [^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}]*[\p{Ll}\p{Lm}\p{Lo}\p{M}]+(?i:'s|'t|'re|'ve|'m|'ll|'d)?
//	2  [^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}]+[\p{Ll}\p{Lm}\p{Lo}\p{M}]*(?i:'s|'t|'re|'ve|'m|'ll|'d)?
//	3  \p{N}{1,3}
//	4   ?[^\s\p{L}\p{N}]+[\r\n/]*
//	5  \s*[\r\n]+
//	6  \s+(?!\S)
//	7  \s+

func isUpperish(r rune) bool {
	return unicode.In(r, unicode.Lu, unicode.Lt, unicode.Lm, unicode.Lo, unicode.M)
}

func isLowerish(r rune) bool {
	return unicode.In(r, unicode.Ll, unicode.Lm, unicode.Lo, unicode.M)
}

func isPrefix(r rune) bool {
	return r != '\r' && r != '\n' && !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func isSymbol(r rune) bool {
	return !unicode.IsSpace(r) && !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func isNewline(r rune) bool { return r == '\r' || r == '\n' }

// scanner walks runes; ends[i] is the byte offset just past rune i.
type scanner struct {
	runes []rune
	ends  []int
}

func newScanner(text string) *scanner {
	s := &scanner{runes: make([]rune, 0, len(text)), ends: make([]int, 0, len(text))}
	for i, r := range text {
		if len(s.ends) > 0 {
			s.ends[len(s.ends)-1] = i
		}
		s.runes = append(s.runes, r)
		s.ends = append(s.ends, len(text))
	}
	return s
}

// pieces calls yield with the byte range of each pre-token.
func (s *scanner) pieces(yield func(from, to int)) {
	start := 0
	for i := 0; i < len(s.runes); {
		end := s.match(i)
		if end <= i {
			end = i + 1
		}
		to := s.ends[end-1]
		yield(start, to)
		start = to
		i = end
	}
}

func (s *scanner) at(i int, class func(rune) bool) bool {
	return i < len(s.runes) && class(s.runes[i])
}

func (s *scanner) run(i int, class func(rune) bool) int {
	for s.at(i, class) {
		i++
	}
	return i
}

// match returns the rune index just past the pre-token starting at i.
func (s *scanner) match(i int) int {
	for _, letters := range []func(int) int{s.lowerTail, s.upperHead} {
		if s.at(i, isPrefix) {
			if end := letters(i + 1); end >= 0 {
				return s.contraction(end)
			}
		}
		if end := letters(i); end >= 0 {
			return s.contraction(end)
		}
	}
	if s.at(i, unicode.IsNumber) {
		end := i + 1
		for end < i+3 && s.at(end, unicode.IsNumber) {
			end++
		}
		return end
	}
	j := i
	if s.at(i, func(r rune) bool { return r == ' ' }) && s.at(i+1, isSymbol) {
		j = i + 1
	}
	if s.at(j, isSymbol) {
		end := s.run(j, isSymbol)
		return s.run(end, func(r rune) bool { return isNewline(r) || r == '/' })
	}
	space := s.run(i, unicode.IsSpace)
	if space == i {
		return -1
	}
	for p := space - 1; p >= i; p-- {
		if isNewline(s.runes[p]) {
			return p + 1
		}
	}
	if space == len(s.runes) || space-1 == i {
		return space
	}
	return space - 1
}

// lowerTail matches upperish* lowerish+ with backtracking: the upperish run
// gives back runes until a lowerish run can start.
func (s *scanner) lowerTail(j int) int {
	for p := s.run(j, isUpperish); p >= j; p-- {
		if s.at(p, isLowerish) {
			return s.run(p, isLowerish)
		}
	}
	return -1
}

// upperHead matches upperish+ lowerish*.
func (s *scanner) upperHead(j int) int {
	k := s.run(j, isUpperish)
	if k == j {
		return -1
	}
	return s.run(k, isLowerish)
}

var contractions = []string{"s", "t", "re", "ve", "m", "ll", "d"}

func (s *scanner) contraction(i int) int {
	if !s.at(i, func(r rune) bool { return r == '\'' }) {
		return i
	}
	for _, c := range contractions {
		k := i + 1
		ok := true
		for _, want := range c {
			if !s.at(k, func(r rune) bool { return unicode.ToLower(r) == want && r < unicode.MaxASCII }) {
				ok = false
				break
			}
			k++
		}
		if ok {
			return k
		}
	}
	return i
}
