// Port of DSH packages/boot/app-boot/src/config-schema/pattern.ts:
// conservative compatibility checks between native RegExp validation and
// Unicode JSON Schema patterns.
//
// DSH parses the pattern with `@eslint-community/regexpp` twice (Unicode and
// legacy mode), requires the two ASTs to be equal, and then accepts only
// alternatives that either are one lone broad set or touch only BMP characters
// with at most one unbounded broad repetition. Go has no regexpp, so this file
// carries a small ECMAScript-pattern parser producing exactly the node kinds
// the check inspects. A construct it does not model is answered "not
// portable", which only ever withholds a constraint and reports a limitation.
//
// Go deviation (PARITY.md): `\p{…}`, `\u{…}` and named groups are parsed only
// where the two modes agree; a source using them cannot be proven portable.

package appboot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// regexNode is one parsed ECMAScript pattern node.
type regexNode struct {
	// kind is character, class, range, set, quantifier, assertion, group,
	// backref or look.
	kind   string
	value  float64
	negate bool
	// setKind names the set for "set" (any, digit, space, word, property), the
	// group form for "group" (capture, noncapture), the look form for "look",
	// and the assertion for "assertion" (start, end, word).
	setKind string
	// min/max bound a quantifier; infinite means `max` is unbounded.
	min, max float64
	infinite bool
	element  *regexNode
	elements []*regexNode
}

func regexCharacter(value float64) *regexNode {
	return &regexNode{kind: "character", value: value}
}

func regexSet(kind string, negate bool) *regexNode {
	return &regexNode{kind: "set", setKind: kind, negate: negate}
}

func regexAssertion(kind string) *regexNode {
	return &regexNode{kind: "assertion", setKind: kind}
}

// regexBMPOnly reports whether every accepted code unit is in the BMP (and
// outside the surrogate range) so that native and Unicode semantics agree.
func regexBMPOnly(node *regexNode) bool {
	if node == nil {
		return false
	}
	switch node.kind {
	case "character":
		return node.value <= 0xffff && (node.value < 0xd800 || node.value > 0xdfff)
	case "range":
		return regexBMPOnly(node.elements[0]) && regexBMPOnly(node.elements[1]) &&
			(node.elements[1].value < 0xd800 || node.elements[0].value > 0xdfff)
	case "class":
		if node.negate {
			return false
		}
		for _, element := range node.elements {
			if !regexBMPOnly(element) {
				return false
			}
		}
		return true
	case "set":
		return (node.setKind == "digit" || node.setKind == "space" || node.setKind == "word") && !node.negate
	case "quantifier":
		return regexBMPOnly(node.element)
	case "assertion":
		return node.setKind == "start" || node.setKind == "end" || node.setKind == "word"
	}
	return false
}

// regexBroadSet reports a set that matches one character out of a very wide
// range (`.`; `\D`, `\S`, `\W`).
func regexBroadSet(node *regexNode) bool {
	if node == nil || node.kind != "set" {
		return false
	}
	if node.setKind == "any" {
		return true
	}
	return (node.setKind == "digit" || node.setKind == "space" || node.setKind == "word") && node.negate
}

// patternPortableAlternative reports whether one alternative keeps native
// acceptance under Unicode semantics.
func patternPortableAlternative(alternative []*regexNode) bool {
	// A lone, unanchored broad set asks only whether a matching character exists.
	if len(alternative) == 1 && regexBroadSet(alternative[0]) {
		return true
	}
	wordAssertion := false
	for _, element := range alternative {
		if element.kind == "assertion" && element.setKind == "word" {
			wordAssertion = true
		}
	}
	broadRepetitions := 0
	for _, element := range alternative {
		if element.kind == "quantifier" && element.infinite && element.min <= 1 && regexBroadSet(element.element) {
			// Word assertions and multiple broad groups can observe a surrogate
			// pair's midpoint.
			broadRepetitions++
			if wordAssertion || broadRepetitions != 1 {
				return false
			}
			continue
		}
		if !regexBMPOnly(element) {
			return false
		}
	}
	return true
}

// regexPatternSignature renders a parsed pattern canonically; the Unicode and
// legacy parses are equivalent exactly when their signatures match.
func regexPatternSignature(alternatives [][]*regexNode) string {
	var b strings.Builder
	b.WriteByte('(')
	for index, alternative := range alternatives {
		if index > 0 {
			b.WriteByte('|')
		}
		b.WriteByte('[')
		for _, node := range alternative {
			writeRegexSignature(&b, node)
		}
		b.WriteByte(']')
	}
	b.WriteByte(')')
	return b.String()
}

func writeRegexSignature(b *strings.Builder, node *regexNode) {
	if node == nil {
		b.WriteString("<nil>")
		return
	}
	b.WriteString(node.kind)
	b.WriteByte(':')
	b.WriteString(node.setKind)
	if node.negate {
		b.WriteByte('n')
	}
	if node.kind == "character" || node.kind == "range" {
		b.WriteString(strconv.FormatFloat(node.value, 'g', -1, 64))
	}
	if node.kind == "quantifier" {
		fmt.Fprintf(b, "{%v,%v,%t;", node.min, node.max, node.infinite)
	}
	b.WriteByte('{')
	writeRegexSignature(b, node.element)
	for _, element := range node.elements {
		writeRegexSignature(b, element)
	}
	b.WriteByte('}')
}

// errPatternSyntax is a pattern the parser rejects (a JavaScript SyntaxError
// for the same source).
var errPatternSyntax = errors.New("invalid pattern")

type regexParser struct {
	source  []rune
	pos     int
	unicode bool
}

// parseECMAScriptPattern parses one ECMAScript pattern in Unicode or legacy
// mode.
func parseECMAScriptPattern(source string, unicode bool) ([][]*regexNode, error) {
	parser := &regexParser{source: []rune(source), unicode: unicode}
	alternatives, err := parser.parseDisjunction()
	if err != nil {
		return nil, err
	}
	if parser.pos != len(parser.source) {
		return nil, errPatternSyntax
	}
	return alternatives, nil
}

func (p *regexParser) peek() (rune, bool) {
	if p.pos >= len(p.source) {
		return 0, false
	}
	return p.source[p.pos], true
}

func (p *regexParser) next() (rune, bool) {
	value, ok := p.peek()
	if ok {
		p.pos++
	}
	return value, ok
}

func (p *regexParser) peekAt(offset int) (rune, bool) {
	if p.pos+offset >= len(p.source) {
		return 0, false
	}
	return p.source[p.pos+offset], true
}

func (p *regexParser) parseDisjunction() ([][]*regexNode, error) {
	var alternatives [][]*regexNode
	alternative, err := p.parseAlternative()
	if err != nil {
		return nil, err
	}
	alternatives = append(alternatives, alternative)
	for {
		value, ok := p.peek()
		if !ok || value != '|' {
			return alternatives, nil
		}
		p.pos++
		alternative, err = p.parseAlternative()
		if err != nil {
			return nil, err
		}
		alternatives = append(alternatives, alternative)
	}
}

// parseAlternative parses terms until `|`, `)` or the end of the pattern.
func (p *regexParser) parseAlternative() ([]*regexNode, error) {
	var terms []*regexNode
	for {
		value, ok := p.peek()
		if !ok || value == '|' || value == ')' {
			return terms, nil
		}
		term, err := p.parseTerm()
		if err != nil {
			return nil, err
		}
		terms = append(terms, term)
	}
}

func (p *regexParser) parseTerm() (*regexNode, error) {
	value, _ := p.peek()
	// Assertions take no quantifier.
	switch value {
	case '^':
		p.pos++
		return regexAssertion("start"), nil
	case '$':
		p.pos++
		return regexAssertion("end"), nil
	}
	if value == '\\' {
		if escaped, ok := p.peekAt(1); ok && (escaped == 'b' || escaped == 'B') {
			negate := escaped == 'B'
			p.pos += 2
			node := regexAssertion("word")
			node.negate = negate
			return node, nil
		}
	}
	var atom *regexNode
	var err error
	if value == '(' && func() bool { next, ok := p.peekAt(1); return ok && next == '?' }() {
		atom, err = p.parseGroupOrLook()
	} else {
		atom, err = p.parseAtom()
	}
	if err != nil {
		return nil, err
	}
	return p.parseQuantifier(atom)
}

// parseGroupOrLook parses `(?:…)`, `(?>…)`-style forms, lookaround and named
// groups.
func (p *regexParser) parseGroupOrLook() (*regexNode, error) {
	kind, _ := p.peekAt(2)
	switch kind {
	case '=':
		return p.parseLook("lookahead", false)
	case '!':
		return p.parseLook("lookahead", true)
	case '<':
		if next, ok := p.peekAt(3); ok && (next == '=' || next == '!') {
			return p.parseLook("lookbehind", next == '!')
		}
	}
	return p.parseGroup()
}

// parseLook parses one lookaround assertion.
func (p *regexParser) parseLook(form string, negate bool) (*regexNode, error) {
	p.pos += 3 // `(?=` or `(?!`
	if form == "lookbehind" {
		p.pos++ // `(?<=` or `(?<!`
	}
	body, err := p.parseDisjunction()
	if err != nil {
		return nil, err
	}
	if value, ok := p.next(); !ok || value != ')' {
		return nil, errPatternSyntax
	}
	node := &regexNode{kind: "look", setKind: form, negate: negate}
	for _, alternative := range body {
		node.elements = append(node.elements, alternative...)
	}
	return node, nil
}

func (p *regexParser) parseQuantifier(atom *regexNode) (*regexNode, error) {
	value, ok := p.peek()
	if !ok {
		return atom, nil
	}
	quantified := &regexNode{kind: "quantifier", element: atom, min: 1, max: 1}
	switch value {
	case '*':
		quantified.min, quantified.infinite = 0, true
		p.pos++
	case '+':
		quantified.min, quantified.infinite = 1, true
		p.pos++
	case '?':
		quantified.min, quantified.max = 0, 1
		p.pos++
	case '{':
		minimum, maximum, infinite, length, ok := parseBraceQuantifier(p.source[p.pos:])
		if !ok {
			if p.unicode {
				return nil, errPatternSyntax
			}
			// Legacy mode: `{` is a literal PatternCharacter here.
			return atom, nil
		}
		quantified.min, quantified.max, quantified.infinite = minimum, maximum, infinite
		p.pos += length
	default:
		return atom, nil
	}
	// A lazy marker does not change what can be matched.
	if lazy, ok := p.peek(); ok && lazy == '?' {
		p.pos++
	}
	return quantified, nil
}

// parseBraceQuantifier reads `{n}`, `{n,}` or `{n,m}` at the head of source.
func parseBraceQuantifier(source []rune) (minimum, maximum float64, infinite bool, length int, ok bool) {
	if len(source) < 2 || source[0] != '{' {
		return 0, 0, false, 0, false
	}
	index := 1
	readNumber := func() (float64, bool) {
		start := index
		for index < len(source) && source[index] >= '0' && source[index] <= '9' {
			index++
		}
		if start == index {
			return 0, false
		}
		value, err := strconv.ParseFloat(string(source[start:index]), 64)
		return value, err == nil
	}
	if minimum, ok = readNumber(); !ok {
		return 0, 0, false, 0, false
	}
	if index < len(source) && source[index] == '}' {
		return minimum, minimum, false, index + 1, true
	}
	if index >= len(source) || source[index] != ',' {
		return 0, 0, false, 0, false
	}
	index++
	if index < len(source) && source[index] == '}' {
		return minimum, 0, true, index + 1, true
	}
	if maximum, ok = readNumber(); !ok {
		return 0, 0, false, 0, false
	}
	if index >= len(source) || source[index] != '}' {
		return 0, 0, false, 0, false
	}
	return minimum, maximum, false, index + 1, true
}

// parseAtom parses one atom: a character, set, class, group or backreference.
func (p *regexParser) parseAtom() (*regexNode, error) {
	value, ok := p.peek()
	if !ok {
		return nil, errPatternSyntax
	}
	switch value {
	case '.':
		p.pos++
		return regexSet("any", false), nil
	case '[':
		return p.parseClass()
	case '(':
		return p.parseGroup()
	case ')', ']', '|', '*', '+', '?':
		return nil, errPatternSyntax
	case '\\':
		return p.parseAtomEscape()
	case '{':
		if p.unicode {
			return nil, errPatternSyntax
		}
		p.pos++
		return regexCharacter(float64(value)), nil
	}
	p.pos++
	return regexCharacter(float64(value)), nil
}

func (p *regexParser) parseGroup() (*regexNode, error) {
	p.pos++ // '('
	form := "capture"
	if value, ok := p.peek(); ok && value == '?' {
		p.pos++
		kind, _ := p.next()
		switch kind {
		case ':':
			form = "noncapture"
		case '<':
			// Named group `(?<name>…)`; the name does not change matching.
			for {
				value, ok := p.next()
				if !ok {
					return nil, errPatternSyntax
				}
				if value == '>' {
					break
				}
			}
		default:
			return nil, errPatternSyntax
		}
	}
	body, err := p.parseDisjunction()
	if err != nil {
		return nil, err
	}
	if value, ok := p.next(); !ok || value != ')' {
		return nil, errPatternSyntax
	}
	node := &regexNode{kind: "group", setKind: form}
	for _, alternative := range body {
		node.elements = append(node.elements, alternative...)
	}
	return node, nil
}

// parseAtomEscape parses one escape outside a character class.
func (p *regexParser) parseAtomEscape() (*regexNode, error) {
	p.pos++ // '\'
	value, ok := p.next()
	if !ok {
		return nil, errPatternSyntax
	}
	switch value {
	case 'd', 'D', 's', 'S', 'w', 'W':
		return regexSet(regexSetKindOf(value), value == 'D' || value == 'S' || value == 'W'), nil
	case 'p', 'P':
		if !p.unicode {
			// Legacy mode: an identity escape of 'p'.
			return regexCharacter(float64(value)), nil
		}
		return p.parsePropertySet(value == 'P')
	case '0':
		return regexCharacter(0), nil
	case 'k':
		if p.unicode {
			if next, ok := p.peek(); ok && next == '<' {
				for {
					value, ok := p.next()
					if !ok {
						return nil, errPatternSyntax
					}
					if value == '>' {
						break
					}
				}
				return &regexNode{kind: "backref"}, nil
			}
		}
		return regexCharacter(float64(value)), nil
	}
	if value >= '1' && value <= '9' {
		return &regexNode{kind: "backref"}, nil
	}
	return p.characterEscape(value)
}

// parsePropertySet consumes a Unicode property escape's braces.
func (p *regexParser) parsePropertySet(negate bool) (*regexNode, error) {
	if next, ok := p.peek(); !ok || next != '{' {
		return nil, errPatternSyntax
	}
	for {
		value, ok := p.next()
		if !ok {
			return nil, errPatternSyntax
		}
		if value == '}' {
			return regexSet("property", negate), nil
		}
	}
}

// characterEscape resolves a character escape to the code point it denotes.
func (p *regexParser) characterEscape(value rune) (*regexNode, error) {
	switch value {
	case 'f':
		return regexCharacter(0x0c), nil
	case 'n':
		return regexCharacter(0x0a), nil
	case 'r':
		return regexCharacter(0x0d), nil
	case 't':
		return regexCharacter(0x09), nil
	case 'v':
		return regexCharacter(0x0b), nil
	case 'c':
		letter, ok := p.next()
		if !ok || !regexIsLetter(letter) {
			return nil, errPatternSyntax
		}
		return regexCharacter(float64(letter % 32)), nil
	case 'x':
		digits, ok := p.takeHex(2)
		if !ok {
			if p.unicode {
				return nil, errPatternSyntax
			}
			return regexCharacter(float64(value)), nil
		}
		return regexCharacter(float64(digits)), nil
	case 'u':
		digits, ok := p.takeHex(4)
		if !ok {
			if p.unicode {
				return nil, errPatternSyntax
			}
			return regexCharacter(float64(value)), nil
		}
		return regexCharacter(float64(digits)), nil
	}
	if regexIsLetter(value) && p.unicode {
		// Only the syntax characters may be identity-escaped in Unicode mode.
		if !strings.ContainsRune("^$\\.*+?()[]{}|/", value) {
			return nil, errPatternSyntax
		}
	}
	return regexCharacter(float64(value)), nil
}

func regexIsLetter(value rune) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z'
}

// takeHex reads exactly count hexadecimal digits.
func (p *regexParser) takeHex(count int) (int, bool) {
	result := 0
	for range count {
		value, ok := p.next()
		if !ok {
			return 0, false
		}
		digit, ok := regexHexDigit(value)
		if !ok {
			p.pos--
			return 0, false
		}
		result = result*16 + digit
	}
	return result, true
}

func regexHexDigit(value rune) (int, bool) {
	switch {
	case value >= '0' && value <= '9':
		return int(value - '0'), true
	case value >= 'a' && value <= 'f':
		return int(value-'a') + 10, true
	case value >= 'A' && value <= 'F':
		return int(value-'A') + 10, true
	}
	return 0, false
}

func regexSetKindOf(value rune) string {
	switch value {
	case 'd', 'D':
		return "digit"
	case 's', 'S':
		return "space"
	}
	return "word"
}

// parseClass parses one `[…]` character class.
func (p *regexParser) parseClass() (*regexNode, error) {
	p.pos++ // '['
	negate := false
	if value, ok := p.peek(); ok && value == '^' {
		negate = true
		p.pos++
	}
	node := &regexNode{kind: "class", negate: negate}
	for {
		value, ok := p.peek()
		if !ok {
			return nil, errPatternSyntax
		}
		if value == ']' {
			p.pos++
			if len(node.elements) == 0 {
				// `[]` matches nothing; `[^]` matches any character.
				node.setKind = "empty"
			}
			return node, nil
		}
		low, set, err := p.parseClassAtom()
		if err != nil {
			return nil, err
		}
		if set != nil {
			node.elements = append(node.elements, set)
			continue
		}
		// A range needs `-` between two class atoms.
		if dash, ok := p.peek(); ok && dash == '-' {
			if next, ok := p.peekAt(1); ok && next != ']' {
				p.pos++ // '-'
				high, highSet, err := p.parseClassAtom()
				if err != nil {
					return nil, err
				}
				if highSet != nil || low.value > high.value {
					return nil, errPatternSyntax
				}
				node.elements = append(node.elements, &regexNode{kind: "range", elements: []*regexNode{low, high}})
				continue
			}
		}
		node.elements = append(node.elements, low)
	}
}

// parseClassAtom parses one class atom: a character (returned as element) or a
// class escape (returned as set).
func (p *regexParser) parseClassAtom() (*regexNode, *regexNode, error) {
	value, ok := p.next()
	if !ok {
		return nil, nil, errPatternSyntax
	}
	if value == '\\' {
		escaped, ok := p.next()
		if !ok {
			return nil, nil, errPatternSyntax
		}
		switch escaped {
		case 'd', 'D', 's', 'S', 'w', 'W':
			return nil, regexSet(regexSetKindOf(escaped), escaped == 'D' || escaped == 'S' || escaped == 'W'), nil
		case 'p', 'P':
			if !p.unicode {
				return regexCharacter(float64(escaped)), nil, nil
			}
			set, err := p.parsePropertySet(escaped == 'P')
			return nil, set, err
		case 'b':
			// Inside a class `\b` is the backspace character.
			return regexCharacter(0x08), nil, nil
		}
		escapedNode, err := p.characterEscape(escaped)
		if err != nil {
			return nil, nil, err
		}
		return escapedNode, nil, nil
	}
	return regexCharacter(float64(value)), nil, nil
}

// createConfigPatternCheck builds the compatibility predicate: (source, flags)
// → whether a Unicode JSON Schema pattern can carry the native constraint.
func createConfigPatternCheck() func(source, flags string) bool {
	return func(source, flags string) bool {
		if flags != "" && flags != "u" {
			return false
		}
		unicode, err := parseECMAScriptPattern(source, true)
		if err != nil {
			return false
		}
		if flags == "u" {
			return true
		}
		native, err := parseECMAScriptPattern(source, false)
		if err != nil {
			return false
		}
		if regexPatternSignature(native) != regexPatternSignature(unicode) {
			return false
		}
		for _, alternative := range native {
			if !patternPortableAlternative(alternative) {
				return false
			}
		}
		return true
	}
}
