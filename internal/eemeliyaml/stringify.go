// Go-only (see parse.go): a port of the parts of eemeli `yaml` v2.9.1 (dist/stringify/*.js,
// nodes/YAMLMap.js, nodes/YAMLSeq.js, schema/core/*.js) that DSH's
// `Document.toString()` runs for the nodes this provider writes, so the bytes
// ZeoKeel renders for a new or replaced node are the bytes DSH renders.
//
// Ported with the default ToString options (lineWidth 80, minContentWidth 20,
// indent 2, indentSeq true, singleQuote null, blockQuote true,
// doubleQuotedMinMultiLineLength 40, flowCollectionPadding true, trailingComma
// false). String lengths and fold positions are counted in UTF-16 code units,
// as JavaScript counts them. Comments are modelled only on a scalar value
// (the inline comment of a ref the editor rewrites); see
// packages/credentials/credentials-local/yaml_edit.go.

package eemeliyaml

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Scalar styles (eemeli Scalar.type). The empty type is "unset".
const (
	typeBlockFolded  = "BLOCK_FOLDED"
	typeBlockLiteral = "BLOCK_LITERAL"
	typePlain        = "PLAIN"
	typeQuoteDouble  = "QUOTE_DOUBLE"
	typeQuoteSingle  = "QUOTE_SINGLE"
)

const (
	optLineWidth                      = 80
	optMinContentWidth                = 20
	optDoubleQuotedMinMultiLineLength = 40
	indentStep                        = "  "
)

// yNode is one node of the stringify model: *yScalar, *yMap, *ySeq, *yAlias.
type Node interface{ isYNode() }

// yScalar is an eemeli Scalar. value is nil, bool, string, float64 (a JS
// number), or *big.Int (a bigint: parsed integers and Go integers).
type Scalar struct {
	Value             any
	Type              string
	Source            string // original source text of a parsed null/bool
	HasSource         bool
	Format            string // "", "HEX", "OCT", "EXP"
	MinFractionDigits int
	Anchor            string
	Tag               string
	Comment           string // inline comment (text after '#'); "" = none
	HasComment        bool
}

type Pair struct {
	Key   Node
	Value Node
}

type Map struct {
	Items  []*Pair
	Flow   bool
	Anchor string
	Tag    string
}

type Seq struct {
	Items  []Node
	Flow   bool
	Anchor string
	Tag    string
}

type Alias struct{ Source string }

// Get is YAMLMap.get(key) (the value node, or nil).
func (m *Map) Get(key string) Node {
	for _, pair := range m.Items {
		if scalar, ok := pair.Key.(*Scalar); ok && scalar.Value == key {
			return pair.Value
		}
	}
	return nil
}

// Has is YAMLMap.has(key).
func (m *Map) Has(key string) bool {
	for _, pair := range m.Items {
		if scalar, ok := pair.Key.(*Scalar); ok && scalar.Value == key {
			return true
		}
	}
	return false
}

// Delete is YAMLMap.delete(key).
func (m *Map) Delete(key string) {
	for i, pair := range m.Items {
		if scalar, ok := pair.Key.(*Scalar); ok && scalar.Value == key {
			m.Items = append(m.Items[:i:i], m.Items[i+1:]...)
			return
		}
	}
}

// Set is YAMLMap.set(key, value): replace in place or append.
func (m *Map) Set(key string, value Node) {
	for _, pair := range m.Items {
		if scalar, ok := pair.Key.(*Scalar); ok && scalar.Value == key {
			pair.Value = value
			return
		}
	}
	m.Items = append(m.Items, &Pair{Key: &Scalar{Value: key}, Value: value})
}

func (*Scalar) isYNode() {}
func (*Map) isYNode()    {}
func (*Seq) isYNode()    {}
func (*Alias) isYNode()  {}

// sctx is eemeli's StringifyContext. Fields that JavaScript leaves undefined
// are pointers or explicit flags.
type Ctx struct {
	Indent string
	// LineWidth is the ToString `lineWidth` option: 0 keeps the default (80),
	// a negative width disables folding (DSH `{ lineWidth: -1 }`).
	LineWidth int
	// SingleQuote is the ToString `singleQuote: true` option (false keeps
	// the default `null`): prefer single quotes when either style works.
	SingleQuote      bool
	inFlow           *bool
	implicitKey      bool
	allNullValues    bool
	indentAtStart    *int
	forceBlockIndent bool
	actualString     bool
}

func (c *Ctx) copy() *Ctx {
	out := *c
	return &out
}

func (c *Ctx) lineWidth() int {
	if c.LineWidth == 0 {
		return optLineWidth
	}
	return c.LineWidth
}

func (c *Ctx) inFlowTrue() bool { return c.inFlow != nil && *c.inFlow }

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }

// len16 is a JavaScript string's length.
func len16(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// stringifyNode is eemeli stringify().
func StringifyNode(node Node, ctx *Ctx, onComment, onChompKeep func()) string {
	if alias, ok := node.(*Alias); ok {
		src := "*" + alias.Source
		if ctx.implicitKey {
			return src + " "
		}
		return src
	}
	props := nodeProps(node)
	if props != "" {
		start := 0
		if ctx.indentAtStart != nil {
			start = *ctx.indentAtStart
		}
		ctx.indentAtStart = intPtr(start + len16(props) + 1)
	}
	var str string
	switch n := node.(type) {
	case *Scalar:
		str = stringifyScalar(n, ctx, onComment, onChompKeep)
	case *Map:
		str = stringifyCollection(true, n.Items, nil, n.Flow, ctx, "", "{", "}", ctx.Indent, onChompKeep)
	case *Seq:
		str = stringifyCollection(false, nil, n.Items, n.Flow, ctx, "- ", "[", "]", ctx.Indent+"  ", onChompKeep)
	}
	if props == "" {
		return str
	}
	if _, ok := node.(*Scalar); ok || strings.HasPrefix(str, "{") || strings.HasPrefix(str, "[") {
		return props + " " + str
	}
	return props + "\n" + ctx.Indent + str
}

func nodeProps(node Node) string {
	var anchor, tag string
	switch n := node.(type) {
	case *Scalar:
		anchor, tag = n.Anchor, n.Tag
	case *Map:
		anchor, tag = n.Anchor, n.Tag
	case *Seq:
		anchor, tag = n.Anchor, n.Tag
	}
	var props []string
	if anchor != "" {
		props = append(props, "&"+anchor)
	}
	if tag != "" {
		props = append(props, tag)
	}
	return strings.Join(props, " ")
}

// stringifyScalar dispatches on the core-schema tag the value resolves to.
func stringifyScalar(n *Scalar, ctx *Ctx, onComment, onChompKeep func()) string {
	switch v := n.Value.(type) {
	case nil:
		if n.HasSource && nullTest.MatchString(n.Source) {
			return n.Source
		}
		return "null"
	case bool:
		if n.HasSource && boolTest.MatchString(n.Source) {
			sv := n.Source[0] == 't' || n.Source[0] == 'T'
			if v == sv {
				return n.Source
			}
		}
		if v {
			return "true"
		}
		return "false"
	case string:
		c := ctx.copy()
		// The core `str` tag sets actualString; the Include `!!js` tag's own
		// stringify calls stringifyString without it.
		c.actualString = n.Tag != "!!js"
		return stringifyString(n, v, c, onComment, onChompKeep)
	case *big.Int:
		if v.Sign() >= 0 {
			switch n.Format {
			case "OCT":
				return "0o" + v.Text(8)
			case "HEX":
				return "0x" + v.Text(16)
			}
		}
		return v.String()
	case float64:
		if n.Format == "EXP" && !math.IsInf(v, 0) && !math.IsNaN(v) {
			return jsToExponential(v)
		}
		if v == math.Trunc(v) && v >= 0 && !math.IsInf(v, 0) {
			switch n.Format {
			case "OCT":
				return "0o" + strconv.FormatFloat(v, 'f', 0, 64) // unreachable for parsed nodes
			case "HEX":
				return "0x" + strconv.FormatFloat(v, 'f', 0, 64)
			}
		}
		return stringifyNumber(v, n.MinFractionDigits, n.Format)
	}
	return ""
}

// stringifyNumber is eemeli stringifyNumber for a JS number.
func stringifyNumber(v float64, minFractionDigits int, format string) string {
	if math.IsNaN(v) {
		return ".nan"
	}
	if math.IsInf(v, 1) {
		return ".inf"
	}
	if math.IsInf(v, -1) {
		return "-.inf"
	}
	n := jsNumberString(v)
	if v == 0 && math.Signbit(v) {
		n = "-0"
	}
	if format == "" && minFractionDigits > 0 && leadingDigit.MatchString(n) && !strings.Contains(n, "e") {
		i := strings.IndexByte(n, '.')
		if i < 0 {
			i = len(n)
			n += "."
		}
		for d := minFractionDigits - (len(n) - i - 1); d > 0; d-- {
			n += "0"
		}
	}
	return n
}

var leadingDigit = regexp.MustCompile(`^-?\d`)

// jsDigits returns the shortest round-trip decimal digits of |v| and the
// exponent n such that |v| = 0.digits × 10^n (ECMAScript Number::toString).
func jsDigits(v float64) (string, int) {
	s := strconv.FormatFloat(math.Abs(v), 'e', -1, 64)
	mantissa, exp, _ := strings.Cut(s, "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	e, _ := strconv.Atoi(exp)
	return digits, e + 1
}

// jsNumberString is ECMAScript Number.prototype.toString() for finite values.
func jsNumberString(v float64) string {
	if v == 0 {
		return "0"
	}
	sign := ""
	if v < 0 {
		sign = "-"
	}
	digits, n := jsDigits(v)
	k := len(digits)
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	return sign + jsExponent(digits, n-1)
}

// jsToExponential is ECMAScript Number.prototype.toExponential() with no
// fraction digits argument.
func jsToExponential(v float64) string {
	if v == 0 {
		return "0e+0"
	}
	sign := ""
	if v < 0 {
		sign = "-"
	}
	digits, n := jsDigits(v)
	return sign + jsExponent(digits, n-1)
}

func jsExponent(digits string, e int) string {
	mantissa := digits[:1]
	if len(digits) > 1 {
		mantissa += "." + digits[1:]
	}
	if e >= 0 {
		return mantissa + "e+" + strconv.Itoa(e)
	}
	return mantissa + "e-" + strconv.Itoa(-e)
}

// stringifyCollection is eemeli stringifyCollection for a map (pairs) or a
// sequence (items).
func stringifyCollection(isMap bool, pairs []*Pair, items []Node, collectionFlow bool, ctx *Ctx, blockItemPrefix, start, end, itemIndent string, onChompKeep func()) string {
	flow := collectionFlow
	if ctx.inFlow != nil {
		flow = *ctx.inFlow
	}
	count := len(items)
	if isMap {
		count = len(pairs)
	}
	render := func(i int, c *Ctx, chompKeep func()) string {
		if isMap {
			return StringifyPair(pairs[i], c, chompKeep)
		}
		return StringifyNode(items[i], c, nil, chompKeep)
	}
	if flow {
		return stringifyFlowCollection(count, render, ctx, start, end, itemIndent)
	}
	return stringifyBlockCollection(count, render, ctx, blockItemPrefix, start, end, itemIndent, onChompKeep)
}

func stringifyBlockCollection(count int, render func(int, *Ctx, func()) string, ctx *Ctx, blockItemPrefix, start, end, itemIndent string, onChompKeep func()) string {
	indent := ctx.Indent
	itemCtx := ctx.copy()
	itemCtx.Indent = itemIndent
	chompKeep := false
	lines := make([]string, 0, count)
	for i := range count {
		chompKeep = false
		str := render(i, itemCtx, func() { chompKeep = true })
		lines = append(lines, blockItemPrefix+str)
	}
	var str string
	if len(lines) == 0 {
		str = start + end
	} else {
		str = lines[0]
		for _, line := range lines[1:] {
			if line != "" {
				str += "\n" + indent + line
			} else {
				str += "\n"
			}
		}
	}
	if chompKeep && onChompKeep != nil {
		onChompKeep()
	}
	return str
}

func stringifyFlowCollection(count int, render func(int, *Ctx, func()) string, ctx *Ctx, start, end, itemIndent string) string {
	indent := ctx.Indent
	itemIndent += indentStep
	itemCtx := ctx.copy()
	itemCtx.Indent = itemIndent
	itemCtx.inFlow = boolPtr(true)
	reqNewline := false
	lines := make([]string, 0, count)
	for i := range count {
		str := render(i, itemCtx, nil)
		reqNewline = reqNewline || strings.Contains(str, "\n")
		if i < count-1 {
			str += ","
		}
		lines = append(lines, str)
	}
	if len(lines) == 0 {
		return start + end
	}
	if !reqNewline {
		total := 2
		for _, line := range lines {
			total += len16(line) + 2
		}
		reqNewline = ctx.lineWidth() > 0 && total > ctx.lineWidth()
	}
	if reqNewline {
		str := start
		for _, line := range lines {
			if line != "" {
				str += "\n" + indentStep + indent + line
			} else {
				str += "\n"
			}
		}
		return str + "\n" + indent + end
	}
	return start + " " + strings.Join(lines, " ") + " " + end
}

func isCollection(node Node) bool {
	switch node.(type) {
	case *Map, *Seq:
		return true
	}
	return false
}

// stringifyPair is eemeli stringifyPair (no key comments; value comments on
// scalars only).
func StringifyPair(pair *Pair, ctx *Ctx, onChompKeep func()) string {
	indent := ctx.Indent
	key, value := pair.Key, pair.Value
	explicitKey := key == nil || isCollection(key)
	if ks, ok := key.(*Scalar); ok && (ks.Type == typeBlockFolded || ks.Type == typeBlockLiteral) {
		explicitKey = true
	}
	c := ctx.copy()
	c.allNullValues = false
	c.implicitKey = !explicitKey && !ctx.allNullValues
	c.Indent = indent + indentStep
	keyChompKeep := false
	str := ""
	if key != nil {
		str = StringifyNode(key, c, nil, func() { keyChompKeep = true })
	}
	if !explicitKey && !c.inFlowTrue() && len16(str) > 1024 {
		explicitKey = true
	}
	if c.inFlowTrue() {
		if ctx.allNullValues || value == nil {
			switch {
			case str == "":
				return "?"
			case explicitKey:
				return "? " + str
			}
			return str
		}
	} else if ctx.allNullValues || (value == nil && explicitKey) {
		str = "? " + str
		if keyChompKeep && onChompKeep != nil {
			onChompKeep()
		}
		return str
	}
	if explicitKey {
		str = "? " + str + "\n" + indent + ":"
	} else {
		str += ":"
	}
	if value == nil {
		value = &Scalar{Value: nil}
	}
	var valueComment string
	hasValueComment := false
	if vs, ok := value.(*Scalar); ok && vs.HasComment {
		valueComment, hasValueComment = vs.Comment, true
	}
	c.implicitKey = false
	if _, ok := value.(*Scalar); ok && !explicitKey {
		c.indentAtStart = intPtr(len16(str) + 1)
	}
	chompKeep := false
	valueCommentDone := false
	valueStr := StringifyNode(value, c, func() { valueCommentDone = true }, func() { chompKeep = true })
	ws := " "
	if !explicitKey && isCollection(value) {
		vs0 := byte(0)
		if valueStr != "" {
			vs0 = valueStr[0]
		}
		nl0 := strings.IndexByte(valueStr, '\n')
		hasNewline := nl0 != -1
		var flow bool
		var items int
		var valueFlow bool
		switch v := value.(type) {
		case *Map:
			items, valueFlow = len(v.Items), v.Flow
		case *Seq:
			items, valueFlow = len(v.Items), v.Flow
		}
		if c.inFlow != nil {
			flow = *c.inFlow
		} else {
			flow = valueFlow || items == 0
		}
		if hasNewline || !flow {
			hasPropsLine := false
			if hasNewline && (vs0 == '&' || vs0 == '!') {
				sp0 := strings.IndexByte(valueStr, ' ')
				if vs0 == '&' && sp0 != -1 && sp0 < nl0 && valueStr[sp0+1] == '!' {
					next := strings.IndexByte(valueStr[sp0+1:], ' ')
					if next == -1 {
						sp0 = -1
					} else {
						sp0 += 1 + next
					}
				}
				if sp0 == -1 || nl0 < sp0 {
					hasPropsLine = true
				}
			}
			if !hasPropsLine {
				ws = "\n" + c.Indent
			}
		}
	} else if valueStr == "" || valueStr[0] == '\n' {
		ws = ""
	}
	str += ws + valueStr
	if c.inFlowTrue() {
		return str
	}
	if hasValueComment && !valueCommentDone {
		str += lineComment(str, c.Indent, CommentString(valueComment))
	} else if chompKeep && onChompKeep != nil {
		onChompKeep()
	}
	return str
}

// lineComment is eemeli lineComment for a single-line comment.
func lineComment(str, indent, comment string) string {
	if strings.HasSuffix(str, "\n") {
		return indent + comment
	}
	if strings.HasSuffix(str, " ") {
		return comment
	}
	return " " + comment
}

// Core schema tag tests (schema/core/*.js and common/null.js).
var (
	nullTest     = regexp.MustCompile(`^(?:~|[Nn]ull|NULL)?$`)
	boolTest     = regexp.MustCompile(`^(?:[Tt]rue|TRUE|[Ff]alse|FALSE)$`)
	intOctTest   = regexp.MustCompile(`^0o[0-7]+$`)
	intTest      = regexp.MustCompile(`^[-+]?[0-9]+$`)
	intHexTest   = regexp.MustCompile(`^0x[0-9a-fA-F]+$`)
	floatNaNTest = regexp.MustCompile(`^(?:[-+]?\.(?:inf|Inf|INF)|\.nan|\.NaN|\.NAN)$`)
	floatExpTest = regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)[eE][-+]?[0-9]+$`)
	floatTest    = regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+\.[0-9]*)$`)
	coreTests    = []*regexp.Regexp{nullTest, boolTest, intOctTest, intTest, intHexTest, floatNaNTest, floatExpTest, floatTest}

	documentMarker  = regexp.MustCompile(`(?m)^(%|---|\.\.\.)`)
	controlChars    = regexp.MustCompile(`[\x00-\x08\x0b-\x1f\x{7f}-\x{9f}]`)
	plainForbidden  = regexp.MustCompile("^[\\n\\t ,\\[\\]{}#&*!|>'\"%@`]|^[?-]$|^[?-][ \\t]|[\\n:][ \\t]|[ \\t]\\n|[\\n\\t ]#|[\\n\\t :]$")
	flowIndicators  = regexp.MustCompile(`[\[\]{},]`)
	spaceAroundNl   = regexp.MustCompile(`[ \t]\n|\n[ \t]`)
	trailingBlankWs = regexp.MustCompile(`\n[\t ]+$`)
	newlineRuns     = regexp.MustCompile(`\n+`)
)

func containsDocumentMarker(s string) bool { return documentMarker.MatchString(s) }

// replaceNewlineRuns is `str.replace(/\n+/g, fn(run))`.
func replaceNewlineRuns(s string, fn func(run string) string) string {
	return newlineRuns.ReplaceAllStringFunc(s, fn)
}

// stringifyString is eemeli stringifyString for a string value.
func stringifyString(item *Scalar, value string, ctx *Ctx, onComment, onChompKeep func()) string {
	typ := item.Type
	if typ != typeQuoteDouble && controlChars.MatchString(value) {
		typ = typeQuoteDouble
	}
	render := func(t string) (string, bool) {
		switch t {
		case typeBlockFolded, typeBlockLiteral:
			if ctx.implicitKey || ctx.inFlowTrue() {
				return quotedString(value, ctx), true
			}
			return blockString(item.Type, value, item, ctx, onComment, onChompKeep), true
		case typeQuoteDouble:
			return doubleQuotedString(value, ctx), true
		case typeQuoteSingle:
			return singleQuotedString(value, ctx), true
		case typePlain:
			return plainString(item.Type, value, item, ctx, onComment, onChompKeep), true
		}
		return "", false
	}
	if res, ok := render(typ); ok {
		return res
	}
	res, _ := render(typePlain)
	return res
}

func foldOptions(ctx *Ctx, isBlock bool, indent string) *int {
	if isBlock {
		return intPtr(len16(indent))
	}
	return ctx.indentAtStart
}

// jsonStringify is JSON.stringify for a string.
func JSONStringify(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				b.WriteString(hex2(byte(r)))
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func hex2(v byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[v>>4], digits[v&15]})
}

func doubleQuotedString(value string, ctx *Ctx) string {
	json := JSONStringify(value)
	implicitKey := ctx.implicitKey
	indent := ctx.Indent
	if indent == "" && containsDocumentMarker(value) {
		indent = "  "
	}
	at := func(i int) byte {
		if i >= 0 && i < len(json) {
			return json[i]
		}
		return 0
	}
	var str strings.Builder
	start := 0
	for i := 0; i < len(json); i++ {
		ch := json[i]
		if ch == ' ' && at(i+1) == '\\' && at(i+2) == 'n' {
			// space before newline needs to be escaped to not be folded
			str.WriteString(json[start:i])
			str.WriteString(`\ `)
			i++
			start = i
			ch = '\\'
		}
		if ch != '\\' {
			continue
		}
		switch at(i + 1) {
		case 'u':
			str.WriteString(json[start:i])
			code := json[i+2 : i+6]
			switch code {
			case "0000":
				str.WriteString(`\0`)
			case "0007":
				str.WriteString(`\a`)
			case "000b":
				str.WriteString(`\v`)
			case "001b":
				str.WriteString(`\e`)
			case "0085":
				str.WriteString(`\N`)
			case "00a0":
				str.WriteString(`\_`)
			case "2028":
				str.WriteString(`\L`)
			case "2029":
				str.WriteString(`\P`)
			default:
				if code[:2] == "00" {
					str.WriteString(`\x` + code[2:])
				} else {
					str.WriteString(json[i : i+6])
				}
			}
			i += 5
			start = i + 1
		case 'n':
			if implicitKey || at(i+2) == '"' || len16(json) < optDoubleQuotedMinMultiLineLength {
				i++
			} else {
				// folding will eat first newline
				str.WriteString(json[start:i])
				str.WriteString("\n\n")
				for at(i+2) == '\\' && at(i+3) == 'n' && at(i+4) != '"' {
					str.WriteString("\n")
					i += 2
				}
				str.WriteString(indent)
				// space after newline needs to be escaped to not be folded
				if at(i+2) == ' ' {
					str.WriteString(`\`)
				}
				i++
				start = i + 1
			}
		default:
			i++
		}
	}
	out := json
	if start != 0 {
		out = str.String() + json[start:]
	}
	if implicitKey {
		return out
	}
	return foldFlowLines(out, indent, foldQuoted, foldOptions(ctx, false, indent), nil, ctx.lineWidth())
}

func singleQuotedString(value string, ctx *Ctx) string {
	if (ctx.implicitKey && strings.Contains(value, "\n")) || spaceAroundNl.MatchString(value) {
		return doubleQuotedString(value, ctx)
	}
	indent := ctx.Indent
	if indent == "" && containsDocumentMarker(value) {
		indent = "  "
	}
	res := "'" + replaceNewlineRuns(strings.ReplaceAll(value, "'", "''"), func(run string) string { return run + "\n" + indent }) + "'"
	if ctx.implicitKey {
		return res
	}
	return foldFlowLines(res, indent, foldFlow, foldOptions(ctx, false, indent), nil, ctx.lineWidth())
}

func quotedString(value string, ctx *Ctx) string {
	hasDouble := strings.Contains(value, `"`)
	hasSingle := strings.Contains(value, "'")
	if hasDouble && !hasSingle {
		return singleQuotedString(value, ctx)
	}
	if ctx.SingleQuote && !(hasSingle && !hasDouble) {
		return singleQuotedString(value, ctx)
	}
	return doubleQuotedString(value, ctx)
}

// lineLengthOverLimit counts in UTF-16 code units.
func lineLengthOverLimit(str string, lineWidth, indentLength int) bool {
	if lineWidth <= 0 {
		return false
	}
	limit := lineWidth - indentLength
	text := utf16.Encode([]rune(str))
	strLen := len(text)
	if strLen <= limit {
		return false
	}
	for i, start := 0, 0; i < strLen; i++ {
		if text[i] == '\n' {
			if i-start > limit {
				return true
			}
			start = i + 1
			if strLen-start <= limit {
				return false
			}
		}
	}
	return true
}

// blockEndNewlines is `end.replace(/(^|(?<!\n))\n+(?!\n|$)/g, '$&' + indent)`:
// every maximal newline run not at the end of the string gets the indent.
func blockEndNewlines(end, indent string) string {
	var b strings.Builder
	for i := 0; i < len(end); {
		if end[i] != '\n' {
			b.WriteByte(end[i])
			i++
			continue
		}
		j := i
		for j < len(end) && end[j] == '\n' {
			j++
		}
		b.WriteString(end[i:j])
		if j < len(end) {
			b.WriteString(indent)
		}
		i = j
	}
	return b.String()
}

// unfoldMoreIndented is
// `.replace(/(?:^|\n)([\t ].*)(?:([\n\t ]*)\n(?![\n\t ]))?/g, '$1$2')`.
func unfoldMoreIndented(s string) string {
	var b strings.Builder
	isWS := func(c byte) bool { return c == '\n' || c == '\t' || c == ' ' }
	for p := 0; p < len(s); {
		q := -1
		if p == 0 && (s[0] == '\t' || s[0] == ' ') {
			q = 0
		} else if s[p] == '\n' && p+1 < len(s) && (s[p+1] == '\t' || s[p+1] == ' ') {
			q = p + 1
		}
		if q < 0 {
			b.WriteByte(s[p])
			p++
			continue
		}
		lineEnd := q
		for lineEnd < len(s) && s[lineEnd] != '\n' {
			lineEnd++
		}
		b.WriteString(s[q:lineEnd])
		w := lineEnd
		for w < len(s) && isWS(s[w]) {
			w++
		}
		if w > lineEnd && s[w-1] == '\n' {
			b.WriteString(s[lineEnd : w-1])
			p = w
		} else {
			p = lineEnd
		}
	}
	return b.String()
}

func blockString(typ, value string, item *Scalar, ctx *Ctx, onComment, onChompKeep func()) string {
	// 1. Block can't end in whitespace unless the last line is non-empty.
	// 2. Strings consisting of only whitespace are best rendered explicitly.
	if trailingBlankWs.MatchString(value) {
		return quotedString(value, ctx)
	}
	indent := ctx.Indent
	if indent == "" && (ctx.forceBlockIndent || containsDocumentMarker(value)) {
		indent = "  "
	}
	var literal bool
	switch typ {
	case typeBlockFolded:
		literal = false
	case typeBlockLiteral:
		literal = true
	default:
		literal = !lineLengthOverLimit(value, ctx.lineWidth(), len16(indent))
	}
	if value == "" {
		if literal {
			return "|\n"
		}
		return ">\n"
	}
	// determine chomping from whitespace at value end
	endStart := len(value)
	for ; endStart > 0; endStart-- {
		ch := value[endStart-1]
		if ch != '\n' && ch != '\t' && ch != ' ' {
			break
		}
	}
	end := value[endStart:]
	var chomp string
	endNlPos := strings.IndexByte(end, '\n')
	switch {
	case endNlPos == -1:
		chomp = "-"
	case value == end || endNlPos != len(end)-1:
		chomp = "+"
		if onChompKeep != nil {
			onChompKeep()
		}
	default:
		chomp = ""
	}
	if end != "" {
		value = value[:len(value)-len(end)]
		end = strings.TrimSuffix(end, "\n")
		end = blockEndNewlines(end, indent)
	}
	// determine indent indicator from whitespace at value start
	startWithSpace := false
	startNlPos := -1
	for startEnd := 0; startEnd < len(value); startEnd++ {
		ch := value[startEnd]
		if ch == ' ' {
			startWithSpace = true
		} else if ch == '\n' {
			startNlPos = startEnd
		} else {
			break
		}
	}
	start := value[:startNlPos+1]
	if start != "" {
		value = value[len(start):]
		start = replaceNewlineRuns(start, func(run string) string { return run + indent })
	}
	indentSize := "1"
	if indent != "" {
		indentSize = "2"
	}
	header := chomp
	if startWithSpace {
		header = indentSize + chomp
	}
	if item != nil && item.HasComment {
		header += " " + CommentString(commentBody(item.Comment))
		if onComment != nil {
			onComment()
		}
	}
	if !literal {
		folded := replaceNewlineRuns(value, func(run string) string { return "\n" + run })
		folded = unfoldMoreIndented(folded)
		folded = replaceNewlineRuns(folded, func(run string) string { return run + indent })
		literalFallback := false
		var onOverflow func()
		if typ != typeBlockFolded {
			onOverflow = func() { literalFallback = true }
		}
		body := foldFlowLines(start+folded+end, indent, foldBlock, intPtr(len16(indent)), onOverflow, ctx.lineWidth())
		if !literalFallback {
			return ">" + header + "\n" + indent + body
		}
	}
	value = replaceNewlineRuns(value, func(run string) string { return run + indent })
	return "|" + header + "\n" + indent + start + value + end
}

var commentNewlines = regexp.MustCompile(` ?[\r\n]+`)

// commentBody is `comment.replace(/ ?[\r\n]+/g, ' ')`.
func commentBody(comment string) string { return commentNewlines.ReplaceAllString(comment, " ") }

// commentString is eemeli stringifyComment for a single-line comment: an
// empty line stays empty, a single space becomes `#`, anything else gets a
// `#` prefix.
func CommentString(comment string) string {
	switch comment {
	case "":
		return ""
	case " ":
		return "#"
	}
	return "#" + comment
}

func plainString(typ, value string, item *Scalar, ctx *Ctx, onComment, onChompKeep func()) string {
	implicitKey := ctx.implicitKey
	indent := ctx.Indent
	inFlow := ctx.inFlowTrue()
	if (implicitKey && strings.Contains(value, "\n")) || (inFlow && flowIndicators.MatchString(value)) {
		return quotedString(value, ctx)
	}
	if plainForbidden.MatchString(value) {
		if implicitKey || inFlow || !strings.Contains(value, "\n") {
			return quotedString(value, ctx)
		}
		return blockString(typ, value, item, ctx, onComment, onChompKeep)
	}
	if !implicitKey && !inFlow && typ != typePlain && strings.Contains(value, "\n") {
		// Where allowed & type not set explicitly, prefer block style for multiline strings
		return blockString(typ, value, item, ctx, onComment, onChompKeep)
	}
	if containsDocumentMarker(value) {
		if indent == "" {
			ctx.forceBlockIndent = true
			return blockString(typ, value, item, ctx, onComment, onChompKeep)
		} else if implicitKey && indent == indentStep {
			return quotedString(value, ctx)
		}
	}
	str := replaceNewlineRuns(value, func(run string) string { return run + "\n" + indent })
	// Verify that output will be parsed as a string, as e.g. plain numbers and
	// booleans get parsed with those types in v1.2.
	if ctx.actualString {
		for _, test := range coreTests {
			if test.MatchString(str) {
				return quotedString(value, ctx)
			}
		}
	}
	if implicitKey {
		return str
	}
	return foldFlowLines(str, indent, foldFlow, foldOptions(ctx, false, indent), nil, ctx.lineWidth())
}

// Fold modes (foldFlowLines.js).
const (
	foldFlow   = "flow"
	foldBlock  = "block"
	foldQuoted = "quoted"
)

// foldFlowLines is eemeli foldFlowLines over UTF-16 code units: it keeps
// text within lineWidth, splitting only on spaces not followed by newlines or
// spaces unless mode is quoted. Lines are terminated with \n and started with
// indent.
func foldFlowLines(text, indent, mode string, indentAtStart *int, onOverflow func(), lineWidth int) string {
	if lineWidth <= 0 {
		return text
	}
	minContentWidth := optMinContentWidth
	t := utf16.Encode([]rune(text))
	n := len(t)
	ind := len16(indent)
	endStep := max(1+minContentWidth, 1+lineWidth-ind)
	if n <= endStep {
		return text
	}
	at := func(i int) int {
		if i >= 0 && i < n {
			return int(t[i])
		}
		return -1
	}
	var folds []int
	escapedFolds := map[int]bool{}
	end := lineWidth - ind
	if indentAtStart != nil {
		if *indentAtStart > lineWidth-max(2, minContentWidth) {
			folds = append(folds, 0)
		} else {
			end = lineWidth - *indentAtStart
		}
	}
	split := -1
	prev := -1
	overflow := false
	i := -1
	escStart, escEnd := -1, -1
	if mode == foldBlock {
		i = consumeMoreIndentedLines(at, i, ind)
		if i != -1 {
			end = i + endStep
		}
	}
	for {
		i++
		ch := at(i)
		if ch == -1 {
			break
		}
		if mode == foldQuoted && ch == '\\' {
			escStart = i
			switch at(i + 1) {
			case 'x':
				i += 3
			case 'u':
				i += 5
			case 'U':
				i += 9
			default:
				i++
			}
			escEnd = i
		}
		if ch == '\n' {
			if mode == foldBlock {
				i = consumeMoreIndentedLines(at, i, ind)
			}
			end = i + ind + endStep
			split = -1
		} else {
			if ch == ' ' && prev != -1 && prev != ' ' && prev != '\n' && prev != '\t' {
				// space surrounded by non-space can be replaced with newline + indent
				next := at(i + 1)
				if next != -1 && next != ' ' && next != '\n' && next != '\t' {
					split = i
				}
			}
			if i >= end {
				if split > 0 {
					folds = append(folds, split)
					end = split + endStep
					split = -1
				} else if mode == foldQuoted {
					// white-space collected at end may stretch past lineWidth
					for prev == ' ' || prev == '\t' {
						prev = ch
						i++
						ch = at(i)
						overflow = true
					}
					// Account for newline escape, but don't break preceding escape
					j := escStart - 1
					if i > escEnd+1 {
						j = i - 2
					}
					// Bail out if lineWidth & minContentWidth are shorter than an escape string
					if escapedFolds[j] {
						return text
					}
					folds = append(folds, j)
					escapedFolds[j] = true
					end = j + endStep
					split = -1
				} else {
					overflow = true
				}
			}
		}
		prev = ch
	}
	if overflow && onOverflow != nil {
		onOverflow()
	}
	if len(folds) == 0 {
		return text
	}
	slice := func(from, to int) string {
		from = min(max(from, 0), n)
		to = min(max(to, from), n)
		return string(utf16.Decode(t[from:to]))
	}
	res := slice(0, folds[0])
	for k, fold := range folds {
		foldEnd := n
		if k+1 < len(folds) && folds[k+1] != 0 {
			foldEnd = folds[k+1]
		}
		if fold == 0 {
			res = "\n" + indent + slice(0, foldEnd)
		} else {
			if mode == foldQuoted && escapedFolds[fold] {
				res += slice(fold, fold+1) + "\\"
			}
			res += "\n" + indent + slice(fold+1, foldEnd)
		}
	}
	return res
}

// consumeMoreIndentedLines presumes i+1 is at the start of a line and returns
// the index of the last newline in a more-indented block.
func consumeMoreIndentedLines(at func(int) int, i, indent int) int {
	end := i
	start := i + 1
	ch := at(start)
	for ch == ' ' || ch == '\t' {
		if i < start+indent {
			i++
			ch = at(i)
		} else {
			for {
				i++
				ch = at(i)
				if ch == -1 || ch == '\n' {
					break
				}
			}
			end = i
			start = i + 1
			ch = at(start)
		}
	}
	return end
}
