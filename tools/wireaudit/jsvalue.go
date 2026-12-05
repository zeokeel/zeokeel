// JavaScript literal reader for the generated Typert descriptor files.
//
// The npm artifacts carry their descriptors as a JavaScript call
// `createTypertRemoteInfo({ ... }, z)`. The object argument is a plain literal
// (strings, numbers, booleans, identifiers, arrays, objects), so it can be read
// exactly instead of being scraped with regular expressions. Keys keep their
// declaration order, which is also the parameter order on the wire.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

type jsKind int

const (
	jsString jsKind = iota
	jsNumber
	jsBool
	jsNull
	jsIdent
	jsArray
	jsObject
)

// jsValue is one literal value. For objects Vals[i] belongs to Keys[i] and
// KeyLines[i] is the source line the key was written on.
type jsValue struct {
	Kind     jsKind
	Str      string
	Bool     bool
	Items    []*jsValue
	Keys     []string
	Vals     []*jsValue
	KeyLines []int
	Line     int
}

// get returns the value of an object member, or nil.
func (v *jsValue) get(key string) *jsValue {
	if v == nil || v.Kind != jsObject {
		return nil
	}
	for i, k := range v.Keys {
		if k == key {
			return v.Vals[i]
		}
	}
	return nil
}

// lineOf returns the source line of an object member key, or the object line.
func (v *jsValue) lineOf(key string) int {
	if v == nil || v.Kind != jsObject {
		return 0
	}
	for i, k := range v.Keys {
		if k == key {
			return v.KeyLines[i]
		}
	}
	return v.Line
}

// str returns an object member as a string, or "".
func (v *jsValue) str(key string) string {
	m := v.get(key)
	if m == nil || m.Kind != jsString {
		return ""
	}
	return m.Str
}

// obj returns an object member as an object, or nil.
func (v *jsValue) obj(key string) *jsValue {
	m := v.get(key)
	if m == nil || m.Kind != jsObject {
		return nil
	}
	return m
}

// arr returns an object member as an array, or nil.
func (v *jsValue) arr(key string) *jsValue {
	m := v.get(key)
	if m == nil || m.Kind != jsArray {
		return nil
	}
	return m
}

type jsToken struct {
	punct bool
	ident bool
	text  string
	line  int
}

// tokenizeJS splits JavaScript source into the tokens the literal reader
// needs. Comments and whitespace are dropped; strings are decoded.
func tokenizeJS(src []byte) ([]jsToken, error) {
	var toks []jsToken
	line := 1
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r' || c == '\v' || c == '\f':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					line++
				}
				i++
			}
			i += 2
		case c == '\'' || c == '"' || c == '`':
			s, next, newlines, err := scanJSString(src, i)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", line, err)
			}
			toks = append(toks, jsToken{text: s, line: line})
			line += newlines
			i = next
		case c == '_' || c == '$' || c == '\\' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			start := i
			for i < len(src) && isJSIdentByte(src[i]) {
				i++
			}
			toks = append(toks, jsToken{ident: true, text: string(src[start:i]), line: line})
		case c >= '0' && c <= '9':
			start := i
			for i < len(src) && (src[i] >= '0' && src[i] <= '9' || src[i] == '.' || src[i] == 'e' || src[i] == 'E' || src[i] == '+' || src[i] == '-' || src[i] == 'x' || src[i] == 'X' || src[i] >= 'a' && src[i] <= 'f') {
				i++
			}
			toks = append(toks, jsToken{text: string(src[start:i]), line: line})
		default:
			if op, n := jsOperator(src[i:]); n > 0 {
				toks = append(toks, jsToken{punct: true, text: op, line: line})
				i += n
				continue
			}
			toks = append(toks, jsToken{punct: true, text: string(c), line: line})
			i++
		}
	}
	return toks, nil
}

func isJSIdentByte(c byte) bool {
	return c == '_' || c == '$' || c == '\\' ||
		c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// scanJSString decodes the string literal starting at src[start] and returns
// its value, the index after the closing quote, and the newline count inside.
func scanJSString(src []byte, start int) (string, int, int, error) {
	quote := src[start]
	var b strings.Builder
	newlines := 0
	i := start + 1
	for i < len(src) {
		c := src[i]
		switch {
		case c == quote:
			return b.String(), i + 1, newlines, nil
		case c == '\n':
			newlines++
			b.WriteByte(c)
			i++
		case c == '\\' && i+1 < len(src):
			e := src[i+1]
			switch e {
			case 'n':
				b.WriteByte('\n')
				i += 2
			case 'r':
				b.WriteByte('\r')
				i += 2
			case 't':
				b.WriteByte('\t')
				i += 2
			case 'b':
				b.WriteByte('\b')
				i += 2
			case 'f':
				b.WriteByte('\f')
				i += 2
			case 'v':
				b.WriteByte('\v')
				i += 2
			case '0':
				b.WriteByte(0)
				i += 2
			case '\n':
				newlines++
				i += 2
			case 'x':
				if i+3 < len(src) {
					if v, err := strconv.ParseUint(string(src[i+2:i+4]), 16, 8); err == nil {
						b.WriteByte(byte(v))
						i += 4
						continue
					}
				}
				i += 2
			case 'u':
				r, next, ok := decodeJSUnicodeEscape(src, i)
				if ok {
					b.WriteRune(r)
					i = next
					continue
				}
				i += 2
			default:
				// Escaped quote, backslash, slash, or any other literal byte.
				b.WriteByte(e)
				i += 2
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return "", len(src), newlines, fmt.Errorf("unterminated string literal")
}

func decodeJSUnicodeEscape(src []byte, i int) (rune, int, bool) {
	// i points at the backslash; src[i+1] == 'u'.
	if i+5 < len(src) && src[i+2] == '{' {
		end := i + 3
		for end < len(src) && src[end] != '}' {
			end++
		}
		if end >= len(src) {
			return 0, i, false
		}
		v, err := strconv.ParseUint(string(src[i+3:end]), 16, 32)
		if err != nil || !utf8.ValidRune(rune(v)) {
			return 0, i, false
		}
		return rune(v), end + 1, true
	}
	if i+5 >= len(src) {
		return 0, i, false
	}
	v, err := strconv.ParseUint(string(src[i+2:i+6]), 16, 16)
	if err != nil {
		return 0, i, false
	}
	r := rune(v)
	// Join a surrogate pair, the way a JavaScript string does.
	if r >= 0xD800 && r <= 0xDBFF && i+11 < len(src) && src[i+6] == '\\' && src[i+7] == 'u' {
		if lo, err := strconv.ParseUint(string(src[i+8:i+12]), 16, 16); err == nil && lo >= 0xDC00 && lo <= 0xDFFF {
			r = 0x10000 + (r-0xD800)<<10 + (rune(lo) - 0xDC00)
			return r, i + 12, true
		}
	}
	return r, i + 6, true
}

type jsParser struct {
	toks []jsToken
	i    int
}

// parseJSValueAt reads one literal value starting at token index i.
func parseJSValueAt(toks []jsToken, i int) (*jsValue, int, error) {
	p := &jsParser{toks: toks, i: i}
	v, err := p.value()
	if err != nil {
		return nil, i, err
	}
	return v, p.i, nil
}

func (p *jsParser) peek() (jsToken, bool) {
	if p.i >= len(p.toks) {
		return jsToken{}, false
	}
	return p.toks[p.i], true
}

func (p *jsParser) value() (*jsValue, error) {
	t, ok := p.peek()
	if !ok {
		return nil, fmt.Errorf("unexpected end of input")
	}
	switch {
	case t.punct && t.text == "{":
		return p.object()
	case t.punct && t.text == "[":
		return p.array()
	case t.punct && t.text == "-" || t.punct && t.text == "+":
		p.i++
		n, err := p.value()
		if err != nil {
			return nil, err
		}
		if n.Kind == jsNumber && t.text == "-" {
			n.Str = "-" + n.Str
		}
		return n, nil
	case t.ident:
		p.i++
		switch t.text {
		case "true":
			return &jsValue{Kind: jsBool, Bool: true, Line: t.line}, nil
		case "false":
			return &jsValue{Kind: jsBool, Line: t.line}, nil
		case "null", "undefined":
			return &jsValue{Kind: jsNull, Line: t.line}, nil
		}
		return &jsValue{Kind: jsIdent, Str: t.text, Line: t.line}, nil
	case t.punct:
		// The host descriptors carry runtime JavaScript (arrow-function
		// codecs). Skip the balanced expression instead of failing the file.
		// An opening bracket is kept so the skip stays inside it.
		if t.text != "(" && t.text != "[" && t.text != "{" {
			p.i++
		}
		p.skipExpression()
		return &jsValue{Kind: jsIdent, Str: "<expr>", Line: t.line}, nil
	default:
		p.i++
		if looksLikeNumber(t.text) {
			return &jsValue{Kind: jsNumber, Str: t.text, Line: t.line}, nil
		}
		return &jsValue{Kind: jsString, Str: t.text, Line: t.line}, nil
	}
}

func looksLikeNumber(s string) bool {
	if s == "" {
		return false
	}
	c := s[0]
	return c >= '0' && c <= '9' || c == '-'
}

func (p *jsParser) array() (*jsValue, error) {
	open := p.toks[p.i].line
	p.i++ // [
	out := &jsValue{Kind: jsArray, Line: open}
	for {
		t, ok := p.peek()
		if !ok {
			return nil, fmt.Errorf("line %d: unterminated array", open)
		}
		if t.punct && t.text == "]" {
			p.i++
			return out, nil
		}
		if t.punct && t.text == "," {
			p.i++
			continue
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		if p.nextIsExpression() {
			p.skipExpression()
			v = &jsValue{Kind: jsIdent, Str: "<expr>", Line: v.Line}
		}
		out.Items = append(out.Items, v)
	}
}

func (p *jsParser) object() (*jsValue, error) {
	open := p.toks[p.i].line
	p.i++ // {
	out := &jsValue{Kind: jsObject, Line: open}
	for {
		t, ok := p.peek()
		if !ok {
			return nil, fmt.Errorf("line %d: unterminated object", open)
		}
		if t.punct && t.text == "}" {
			p.i++
			return out, nil
		}
		if t.punct && t.text == "," {
			p.i++
			continue
		}
		if t.punct {
			return nil, fmt.Errorf("line %d: unexpected %q in object", t.line, t.text)
		}
		key := t.text
		keyLine := t.line
		p.i++
		colon, ok := p.peek()
		if !ok || !colon.punct || colon.text != ":" {
			return nil, fmt.Errorf("line %d: expected %q after key %q", t.line, ":", key)
		}
		p.i++
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		if p.nextIsExpression() {
			p.skipExpression()
			v = &jsValue{Kind: jsIdent, Str: "<expr>", Line: v.Line}
		}
		out.Keys = append(out.Keys, key)
		out.Vals = append(out.Vals, v)
		out.KeyLines = append(out.KeyLines, keyLine)
	}
}

// relToRepo renders an absolute path relative to the process working directory,
// which main sets to the repository root.
func relToRepo(path string) string {
	wd, err := os.Getwd()
	if err != nil {
		return filepath.ToSlash(path)
	}
	rel, err := filepath.Rel(wd, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// skipExpression advances past a non-literal JavaScript expression, stopping at
// the comma or closing bracket that belongs to the enclosing literal.
func (p *jsParser) skipExpression() {
	depth := 0
	for p.i < len(p.toks) {
		t := p.toks[p.i]
		if t.punct {
			switch t.text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth == 0 {
					return
				}
				depth--
			case ",":
				if depth == 0 {
					return
				}
			}
			p.i++
			continue
		}
		p.i++
	}
}

// nextIsExpression reports whether the parser stopped in the middle of a
// JavaScript expression rather than at the end of a literal value (an arrow
// function body, a method call, an operator).
func (p *jsParser) nextIsExpression() bool {
	t, ok := p.peek()
	if !ok {
		return false
	}
	if !t.punct {
		return false
	}
	switch t.text {
	case ",", "}", "]", "":
		return false
	}
	return true
}

// jsOperators are the multi-character punctuation tokens the readers need.
var jsOperators = []string{"??=", "===", "!==", "...", "=>", "==", "!=", "<=", ">=", "&&", "||", "??", "+=", "-="}

func jsOperator(src []byte) (string, int) {
	for _, op := range jsOperators {
		if len(src) >= len(op) && string(src[:len(op)]) == op {
			return op, len(op)
		}
	}
	return "", 0
}
