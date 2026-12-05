// Port of DSH packages/experimental/client-ui-forge/src/wildmatch.ts:
// `.gitattributes` patterns matched as Git's wildmatch matches them. DSH
// translates a pattern into a JavaScript regular expression; Go has no
// lookahead, so the same rules drive a direct matcher (see PARITY.md).

package clientuiforge

// posixClasses are the ASCII members of each POSIX class wildmatch accepts, as
// inclusive ranges.
var posixClasses = map[string][][2]rune{
	"alnum":  {{'a', 'z'}, {'A', 'Z'}, {'0', '9'}},
	"alpha":  {{'a', 'z'}, {'A', 'Z'}},
	"blank":  {{' ', ' '}, {'\t', '\t'}},
	"cntrl":  {{0x00, 0x1f}, {0x7f, 0x7f}},
	"digit":  {{'0', '9'}},
	"graph":  {{0x21, 0x7e}},
	"lower":  {{'a', 'z'}},
	"print":  {{0x20, 0x7e}},
	"punct":  {{0x21, 0x2f}, {0x3a, 0x40}, {0x5b, 0x60}, {0x7b, 0x7e}},
	"space":  {{'\t', '\r'}, {' ', ' '}},
	"upper":  {{'A', 'Z'}},
	"xdigit": {{'0', '9'}, {'a', 'f'}, {'A', 'F'}},
}

// wildToken is one compiled element of a pattern.
type wildToken struct {
	kind  byte // 'l' literal, '?' any, '*' segment star, 'S' crossing star, '/' crossing star with slash, '[' class
	char  rune
	neg   bool
	items []wildClassItem
}

// wildClassItem is one member of a bracket expression.
type wildClassItem struct {
	lo, hi rune
}

// wildmatchPattern is a compiled `.gitattributes` pattern.
type wildmatchPattern struct {
	tokens []wildToken
}

type wildBracketResult struct {
	token wildToken
	end   int
	ok    bool
}

// bracket translates the bracket expression starting at pattern[start], which
// is `[`.
func bracket(pattern []rune, start int) wildBracketResult {
	index := start + 1
	negated := index < len(pattern) && (pattern[index] == '!' || pattern[index] == '^')
	if negated {
		index++
	}
	var items []wildClassItem
	// The first character, even `]`, is a member, so the set closes at a later `]`.
	for first := true; first || (index < len(pattern) && pattern[index] != ']'); first = false {
		if index >= len(pattern) {
			return wildBracketResult{}
		}
		char := pattern[index]
		if char == '[' && index+1 < len(pattern) && pattern[index+1] == ':' {
			close := indexOfRune(pattern, ']', index+2)
			if close == -1 {
				return wildBracketResult{}
			}
			if close > index+2 && pattern[close-1] == ':' {
				ranges, known := posixClasses[string(pattern[index+2:close-1])]
				if !known {
					return wildBracketResult{}
				}
				for _, span := range ranges {
					items = append(items, wildClassItem{lo: span[0], hi: span[1]})
				}
				index = close + 1
				continue
			}
		}
		if char == '\\' {
			index++
			if index >= len(pattern) {
				return wildBracketResult{}
			}
			char = pattern[index]
		}
		var to rune
		hasTo := index+2 < len(pattern)
		if hasTo {
			to = pattern[index+2]
		}
		if index+1 < len(pattern) && pattern[index+1] == '-' && hasTo && to != ']' {
			index += 2
			end := to
			if end == '\\' {
				index++
				if index >= len(pattern) {
					return wildBracketResult{}
				}
				end = pattern[index]
			}
			// A range whose end precedes its start matches only its start.
			if char <= end {
				items = append(items, wildClassItem{lo: char, hi: end})
			} else {
				items = append(items, wildClassItem{lo: char, hi: char})
			}
			index++
			continue
		}
		items = append(items, wildClassItem{lo: char, hi: char})
		index++
	}
	if index >= len(pattern) || pattern[index] != ']' {
		return wildBracketResult{}
	}
	return wildBracketResult{token: wildToken{kind: '[', neg: negated, items: items}, end: index, ok: true}
}

// indexOfRune returns the index of char in runes at or after from, or -1.
func indexOfRune(runes []rune, char rune, from int) int {
	for index := from; index < len(runes); index++ {
		if runes[index] == char {
			return index
		}
	}
	return -1
}

// compileWildmatch compiles one `.gitattributes` pattern, without the leading
// `/` that anchors it. A nil result means the pattern can match nothing.
func compileWildmatch(pattern string) *wildmatchPattern {
	runes := []rune(pattern)
	compiled := &wildmatchPattern{}
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch {
		case char == '\\':
			if index+1 >= len(runes) {
				return nil
			}
			compiled.tokens = append(compiled.tokens, wildToken{kind: 'l', char: runes[index+1]})
			index++
		case char == '?':
			compiled.tokens = append(compiled.tokens, wildToken{kind: '?'})
		case char == '*':
			last := index
			for last+1 < len(runes) && runes[last+1] == '*' {
				last++
			}
			var after rune
			hasAfter := last+1 < len(runes)
			if hasAfter {
				after = runes[last+1]
			}
			crossing := last > index && (index == 0 || runes[index-1] == '/') && (!hasAfter || after == '/')
			switch {
			case crossing && hasAfter && after == '/':
				// `**/` also matches no directory at all.
				compiled.tokens = append(compiled.tokens, wildToken{kind: '/'})
				index = last + 1
			case crossing:
				compiled.tokens = append(compiled.tokens, wildToken{kind: 'S'})
				index = last
			default:
				compiled.tokens = append(compiled.tokens, wildToken{kind: '*'})
				index = last
			}
		case char == '[':
			result := bracket(runes, index)
			if !result.ok {
				return nil
			}
			compiled.tokens = append(compiled.tokens, result.token)
			index = result.end
		default:
			compiled.tokens = append(compiled.tokens, wildToken{kind: 'l', char: char})
		}
	}
	return compiled
}

// tokenMatcher is a compiled list of pattern elements.
type tokenMatcher struct {
	tokens []wildToken
}

// Match reports whether the whole text matches the pattern.
func (m tokenMatcher) Match(text string) bool {
	runes := []rune(text)
	cache := map[[2]int]bool{}
	var match func(ti, si int) bool
	match = func(ti, si int) bool {
		if ti == len(m.tokens) {
			return si == len(runes)
		}
		if cached, seen := cache[[2]int{ti, si}]; seen {
			return cached
		}
		result := false
		token := m.tokens[ti]
		switch token.kind {
		case 'l':
			result = si < len(runes) && runes[si] == token.char && match(ti+1, si+1)
		case '?':
			result = si < len(runes) && runes[si] != '/' && match(ti+1, si+1)
		case '*':
			for end := si; end <= len(runes); end++ {
				if end > si && runes[end-1] == '/' {
					break
				}
				if match(ti+1, end) {
					result = true
					break
				}
			}
		case 'S':
			for end := si; end <= len(runes); end++ {
				if match(ti+1, end) {
					result = true
					break
				}
			}
		case '/':
			if match(ti+1, si) {
				result = true
				break
			}
			for end := si; end < len(runes); end++ {
				if runes[end] == '/' && match(ti+1, end+1) {
					result = true
					break
				}
			}
		case '[':
			if si < len(runes) && runes[si] != '/' {
				member := false
				for _, item := range token.items {
					if runes[si] >= item.lo && runes[si] <= item.hi {
						member = true
						break
					}
				}
				if member != token.neg {
					result = match(ti+1, si+1)
				}
			}
		}
		cache[[2]int{ti, si}] = result
		return result
	}
	return match(0, 0)
}

// Wildmatch compiles one `.gitattributes` pattern into a test of the text the
// pattern applies to; ok is false for a pattern that can match nothing.
func Wildmatch(pattern string) (func(text string) bool, bool) {
	compiled := compileWildmatch(pattern)
	if compiled == nil {
		return nil, false
	}
	matcher := tokenMatcher{tokens: compiled.tokens}
	return func(text string) bool { return matcher.Match(text) }, true
}
