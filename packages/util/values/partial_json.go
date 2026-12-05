// Port of DSH packages/util/values/src/partial-json.ts.
//
// Lazily scanned view of one JSON object's top-level fields, built from text
// that may still be streaming or from an already parsed object. Nothing is
// scanned until a reader asks; the view remembers every question it answered
// and reports changed answers when the owner refreshes for publication. Used
// for model tool-call arguments: a row reads the fields it cares about at
// whatever granularity it displays, at every stage of the call.
//
// Positions and lengths are UTF-16 code units, exactly as in DSH: every
// appended fragment is held as UTF-16 so lengths, bounded prefixes, and split
// `\uXXXX` escapes behave identically. Returned strings are converted back to
// UTF-8; a lone surrogate (which JS strings can hold) becomes U+FFFD.

package values

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"unicode/utf16"
)

// LengthReadOptions sets the granularity of a length read; a change is
// reported only when the rounded-up step moves.
type LengthReadOptions struct {
	// Step is characters per step; values below 1 (including the zero value)
	// mean 1, and fractions are floored.
	Step float64
	// Offset is completed characters included in the displayed total; it
	// affects change detection only.
	Offset float64
}

type mode int

const (
	modeRoot mode = iota
	modeKeyOrEnd
	modeKeyOnly
	modeKey
	modeColon
	modeValue
	modeString
	modeScalar
	modeNested
	modeCommaOrEnd
	modeClosed
	modeInvalid
)

// stringRead is one content reader; it advances independently of the
// boundary scanner.
type stringRead struct {
	at     int
	length int
	units  []uint16
}

// entry is one located field. Raw ranges exclude string quotes and include a
// non-string value's own brackets. end is -1 while open; invalidAt is -1 when
// no content error is known.
type entry struct {
	isString bool
	start    int
	end      int
	// string fields
	needsDecoding bool
	invalidAt     int
	length        *stringRead
	text          *stringRead
	prefixes      map[int]*stringRead
	// value fields
	parsed  *any
	invalid bool
}

// read is one answered question, kept to detect whether later text changes
// the answer. answer returns a comparable key.
type read struct {
	completion bool
	answer     func() any
	last       any
}

var simpleEscapes = map[uint16]uint16{
	'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t',
}

// parseJSONValue is JSON.parse for a non-string field's raw text. A variable
// so tests can count parses (DSH spies on JSON.parse).
var parseJSONValue = func(text string) (any, error) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return nil, err
	}
	return value, nil
}

func isWhitespace(c uint16) bool { return c == ' ' || c == '\n' || c == '\r' || c == '\t' }

func isHex(c uint16) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isContentEscape(c uint16) bool { return c == '\\' || c < 0x20 }

func indexContentEscape(units []uint16) int {
	for index, c := range units {
		if isContentEscape(c) {
			return index
		}
	}
	return -1
}

func unitsToString(units []uint16) string { return string(utf16.Decode(units)) }

// unitsKey is an exact comparison key for a UTF-16 sequence (lone surrogates
// included), so change detection matches JS string identity.
func unitsKey(units []uint16) string {
	buffer := make([]byte, 2*len(units))
	for index, c := range units {
		buffer[2*index] = byte(c >> 8)
		buffer[2*index+1] = byte(c)
	}
	return string(buffer)
}

// decodeJSONStringUnits is JSON.parse(`"${raw}"`) over UTF-16 units: control
// characters and malformed escapes fail; lone surrogates are kept.
func decodeJSONStringUnits(raw []uint16) ([]uint16, bool) {
	out := make([]uint16, 0, len(raw))
	for index := 0; index < len(raw); index++ {
		c := raw[index]
		if c < 0x20 || c == '"' {
			return nil, false
		}
		if c != '\\' {
			out = append(out, c)
			continue
		}
		if index+1 >= len(raw) {
			return nil, false
		}
		kind := raw[index+1]
		if kind == 'u' {
			if index+6 > len(raw) {
				return nil, false
			}
			var code uint16
			for _, h := range raw[index+2 : index+6] {
				if !isHex(h) {
					return nil, false
				}
				code = code<<4 | uint16(hexValue(h))
			}
			out = append(out, code)
			index += 5
			continue
		}
		decoded, ok := simpleEscapes[kind]
		if !ok {
			return nil, false
		}
		out = append(out, decoded)
		index++
	}
	return out, true
}

func hexValue(c uint16) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return int(c-'A') + 10
	}
}

// PartialArguments is the view. A streaming instance grows through Append;
// PartialArgumentsFromText and PartialArgumentsFromObject build sealed
// instances over a finished call. Every reader is total: an absent or
// differently typed field answers absence (ok=false) or false, never panics.
//
// Not safe for concurrent use.
type PartialArguments struct {
	// The source: text so far or a parsed object, plus whether it can still
	// grow. Equal compares only these.
	chunks [][]uint16
	object map[string]any
	// objectKeys is the key order of object (sorted; see PARITY.md).
	objectKeys []string
	sealed     bool

	// Scan progress, located fields, and remembered reads are caches.
	ends         []int
	size         int
	consumed     int
	mode         mode
	escape       bool
	keyStart     int
	keyEscaped   bool
	key          string
	current      *entry
	nestedEnds   []uint16
	nestedInStr  bool
	invalidAt    int
	invalidValue bool
	entries      map[string]*entry
	order        []string
	reads        map[string]*read
	readOrder    []string
	objectBacked bool
}

// EmptyPartialArguments is the view of a call with no arguments available
// (DSH PartialArguments.EMPTY).
var EmptyPartialArguments = PartialArgumentsFromObject(map[string]any{})

// NewPartialArguments returns an empty streaming view.
func NewPartialArguments() *PartialArguments {
	return &PartialArguments{
		invalidAt: -1,
		entries:   map[string]*entry{},
		reads:     map[string]*read{},
	}
}

// PartialArgumentsFromText views finished argument text without scanning it
// until a reader asks; the view is sealed.
func PartialArgumentsFromText(text string) *PartialArguments {
	view := NewPartialArguments()
	view.Append(text)
	view.sealed = true
	return view
}

// PartialArgumentsFromObject views an already parsed argument payload, such as
// a PTC dispatch object. The view is sealed; a payload that is not a
// map[string]any has no fields. Keys list in sorted order (Go maps carry no
// insertion order; see PARITY.md).
func PartialArgumentsFromObject(value any) *PartialArguments {
	view := NewPartialArguments()
	object, ok := value.(map[string]any)
	if !ok || object == nil {
		object = map[string]any{}
	}
	view.object = object
	view.objectBacked = true
	view.objectKeys = make([]string, 0, len(object))
	for key := range object {
		view.objectKeys = append(view.objectKeys, key)
	}
	sort.Strings(view.objectKeys)
	view.sealed = true
	return view
}

// IsSealed reports whether this view rejects further appends; it does not scan
// text or register reads.
func (p *PartialArguments) IsSealed() bool { return p.sealed }

// Invalid reports whether indexing or a content read found invalid JSON;
// unread value contents are not validated.
func (p *PartialArguments) Invalid() bool {
	p.scan()
	return p.mode == modeInvalid || p.invalidValue
}

// ErrSealed is the panic value Append raises on a sealed view.
var ErrSealed = errors.New("PartialArguments: cannot append to a sealed view")

// Append retains streamed argument text without scanning or comparing
// observed answers. It panics with ErrSealed on a sealed view (DSH throws).
func (p *PartialArguments) Append(fragment string) {
	if p.sealed {
		panic(ErrSealed)
	}
	if len(fragment) == 0 {
		return
	}
	units := utf16.Encode([]rune(fragment))
	p.chunks = append(p.chunks, units)
	p.size += len(units)
	p.ends = append(p.ends, p.size)
}

// Settle reconciles a streamed prefix with authoritative complete text without
// joining the fragments. It returns this view sealed with its caches retained
// when every character matches; otherwise a new sealed view of text.
func (p *PartialArguments) Settle(text string) *PartialArguments {
	units := utf16.Encode([]rune(text))
	if p.objectBacked || len(units) != p.size {
		return PartialArgumentsFromText(text)
	}
	offset := 0
	for _, chunk := range p.chunks {
		if !slices.Equal(units[offset:offset+len(chunk)], chunk) {
			return PartialArgumentsFromText(text)
		}
		offset += len(chunk)
	}
	if len(units) == 0 {
		p.chunks = nil
		p.ends = nil
	} else {
		p.chunks = [][]uint16{units}
		p.ends = []int{len(units)}
	}
	p.sealed = true
	return p
}

// Equal compares two views by their source alone (chunks, parsed object, and
// sealing), however far each has been read — DSH's structural equality.
func (p *PartialArguments) Equal(other *PartialArguments) bool {
	if p.sealed != other.sealed || p.objectBacked != other.objectBacked || len(p.chunks) != len(other.chunks) {
		return false
	}
	for index := range p.chunks {
		if !slices.Equal(p.chunks[index], other.chunks[index]) {
			return false
		}
	}
	if p.objectBacked {
		return DeepEqualJson(p.object, other.object)
	}
	return true
}

// Refresh compares observed answers and advances their publication baseline;
// unread views remain unscanned. It reports whether any observed answer
// changed since its first read or the preceding refresh.
func (p *PartialArguments) Refresh() bool {
	if len(p.reads) == 0 {
		return false
	}
	p.scan()
	changed := false
	completions := false
	for _, id := range p.readOrder {
		r := p.reads[id]
		if r.completion {
			completions = true
			continue
		}
		changed = refreshRead(r) || changed
	}
	// Content reads can discover errors that change a field's completion answer.
	if completions {
		for _, id := range p.readOrder {
			if r := p.reads[id]; r.completion {
				changed = refreshRead(r) || changed
			}
		}
	}
	if p.sealed {
		p.reads = map[string]*read{}
		p.readOrder = nil
	}
	return changed
}

func refreshRead(r *read) bool {
	now := r.answer()
	if now == r.last {
		return false
	}
	r.last = now
	return true
}

// remember answers a question and, on a streaming view, remembers it for
// change detection. compare maps the answer to a comparable key.
func remember[T any](p *PartialArguments, kind, key string, answer func() T, compare func(T) any) T {
	p.scan()
	result := answer()
	if !p.sealed {
		id := kind + "/" + key
		if _, ok := p.reads[id]; !ok {
			p.reads[id] = &read{
				completion: kind == "complete",
				answer:     func() any { return compare(answer()) },
				last:       compare(result),
			}
			p.readOrder = append(p.readOrder, id)
		}
	}
	return result
}

func same[T comparable](value T) any { return value }

// Closed reports whether no further fields can arrive: the outer object
// closed, indexing failed, or the view is sealed. Unread values are not
// validated.
func (p *PartialArguments) Closed() bool {
	return remember(p, "closed", "", p.closedNow, same[bool])
}

// Keys lists discovered top-level keys in first-appearance order.
func (p *PartialArguments) Keys() []string {
	keys := remember(p, "keys", "", p.keysNow, func(keys []string) any { return len(keys) })
	out := make([]string, len(keys))
	copy(out, keys)
	return out
}

// Has reports whether a top-level field has appeared (a string opened or
// another value began).
func (p *PartialArguments) Has(key string) bool {
	return remember(p, "has", key, func() bool { return p.hasNow(key) }, same[bool])
}

// Complete reports whether a field's closing delimiter arrived and no content
// reader has reported an error for this value, without validating contents.
func (p *PartialArguments) Complete(key string) bool {
	return remember(p, "complete", key, func() bool { return p.completeNow(key) }, same[bool])
}

type optInt struct {
	value int
	ok    bool
}

type optFloat struct {
	value float64
	ok    bool
}

// StringLength reads the decoded UTF-16 length of a string field so far
// without materializing its text; ok is false when absent or not a string.
// A nil options means the default step of 1.
func (p *PartialArguments) StringLength(key string, options *LengthReadOptions) (int, bool) {
	step, offset := 1.0, 0.0
	if options != nil {
		step = math.Max(1, math.Floor(options.Step))
		offset = options.Offset
	}
	kind := "length:" + strconv.FormatFloat(step, 'g', -1, 64) + ":" + strconv.FormatFloat(offset, 'g', -1, 64)
	result := remember(p, kind, key, func() optInt {
		length, ok := p.lengthNow(key, math.MaxInt)
		return optInt{length, ok}
	}, func(length optInt) any {
		if !length.ok {
			return optFloat{}
		}
		return optFloat{math.Ceil((float64(length.value) + offset) / step), true}
	})
	return result.value, result.ok
}

// StringExceeds checks a string against a decoded UTF-16 length limit (floored
// to at least zero) without materializing it; false when absent or not a
// string.
func (p *PartialArguments) StringExceeds(key string, maxLength float64) bool {
	limit := int(math.Max(0, math.Floor(maxLength)))
	return remember(p, "exceeds:"+strconv.Itoa(limit), key, func() bool {
		length, _ := p.lengthNow(key, limit+1)
		return length > limit
	}, same[bool])
}

type optUnits struct {
	units []uint16
	ok    bool
}

func optUnitsKey(value optUnits) any {
	if !value.ok {
		return optInt{}
	}
	return unitsKey(value.units)
}

func (value optUnits) result() (string, bool) {
	if !value.ok {
		return "", false
	}
	return unitsToString(value.units), true
}

// Text reads a string field's decoded text so far, including a streaming
// prefix; ok is false when absent or not a string.
func (p *PartialArguments) Text(key string) (string, bool) {
	return remember(p, "text", key, func() optUnits { return p.textNow(key) }, optUnitsKey).result()
}

// TextPrefix reads at most the first maxLength decoded UTF-16 units (floored
// to at least one) of a string field; ok is false when absent or not a string.
func (p *PartialArguments) TextPrefix(key string, maxLength float64) (string, bool) {
	limit := int(math.Max(1, math.Floor(maxLength)))
	return remember(p, "prefix:"+strconv.Itoa(limit), key, func() optUnits { return p.textPrefixNow(key, limit) }, optUnitsKey).result()
}

type valueAnswer struct {
	value any
	box   *any
	ok    bool
}

// Value reads a completed non-string argument; ok is false while open,
// absent, malformed, or a string. A JSON null answers (nil, true).
func (p *PartialArguments) Value(key string) (JsonValue, bool) {
	result := remember(p, "value", key, func() valueAnswer { return p.valueNow(key) }, func(answer valueAnswer) any {
		if !answer.ok {
			return optInt{}
		}
		switch answer.value.(type) {
		case map[string]any, []any:
			// Containers compare by identity, as DSH's Object.is.
			return answer.box
		}
		return valueAnswer{value: answer.value, ok: true}
	})
	return result.value, result.ok
}

func (p *PartialArguments) closedNow() bool {
	return p.sealed || p.mode == modeClosed || p.mode == modeInvalid
}

func (p *PartialArguments) keysNow() []string {
	if p.objectBacked {
		return p.objectKeys
	}
	return p.order
}

func (p *PartialArguments) hasNow(key string) bool {
	if p.objectBacked {
		_, ok := p.object[key]
		return ok
	}
	_, ok := p.entries[key]
	return ok
}

func (p *PartialArguments) completeNow(key string) bool {
	if p.objectBacked {
		_, ok := p.object[key]
		return ok
	}
	e := p.entries[key]
	if e == nil || e.end < 0 {
		return false
	}
	if e.isString {
		return e.invalidAt < 0
	}
	return !e.invalid
}

func utf16Length(text string) int {
	length := 0
	for _, r := range text {
		length += utf16.RuneLen(r)
	}
	return length
}

func (p *PartialArguments) lengthNow(key string, limit int) (int, bool) {
	if p.objectBacked {
		text, ok := p.object[key].(string)
		if !ok {
			return 0, false
		}
		return utf16Length(text), true
	}
	e := p.entries[key]
	if e == nil || !e.isString {
		return 0, false
	}
	if e.text != nil && e.text.at == e.end {
		return e.text.length, true
	}
	if e.length == nil {
		e.length = &stringRead{at: e.start}
	}
	p.readString(e, e.length, limit, false)
	return e.length.length, true
}

func (p *PartialArguments) textNow(key string) optUnits {
	if p.objectBacked {
		text, ok := p.object[key].(string)
		if !ok {
			return optUnits{}
		}
		return optUnits{utf16.Encode([]rune(text)), true}
	}
	e := p.entries[key]
	if e == nil || !e.isString {
		return optUnits{}
	}
	if e.text == nil && e.end >= 0 && e.needsDecoding && e.invalidAt < 0 {
		// The incremental reader retains the valid prefix when complete text
		// contains an invalid escape.
		if units, ok := decodeJSONStringUnits(p.slice(e.start, e.end)); ok {
			e.text = &stringRead{at: e.end, length: len(units), units: units}
		}
	}
	if e.text == nil {
		e.text = &stringRead{at: e.start}
	}
	p.readString(e, e.text, math.MaxInt, true)
	return optUnits{e.text.units, true}
}

func (p *PartialArguments) textPrefixNow(key string, maxLength int) optUnits {
	if p.objectBacked {
		text, ok := p.object[key].(string)
		if !ok {
			return optUnits{}
		}
		units := utf16.Encode([]rune(text))
		return optUnits{units[:min(len(units), maxLength)], true}
	}
	e := p.entries[key]
	if e == nil || !e.isString {
		return optUnits{}
	}
	if e.prefixes == nil {
		e.prefixes = map[int]*stringRead{}
	}
	r := e.prefixes[maxLength]
	if r == nil {
		r = &stringRead{at: e.start}
		e.prefixes[maxLength] = r
	}
	p.readString(e, r, maxLength, true)
	return optUnits{r.units, true}
}

func (p *PartialArguments) valueNow(key string) valueAnswer {
	if p.objectBacked {
		value, ok := p.object[key]
		if !ok {
			return valueAnswer{}
		}
		if _, isString := value.(string); isString {
			return valueAnswer{}
		}
		return valueAnswer{value: value, box: &value, ok: true}
	}
	e := p.entries[key]
	if e == nil || e.isString || e.end < 0 || e.invalid {
		return valueAnswer{}
	}
	if e.parsed == nil {
		parsed, err := parseJSONValue(unitsToString(p.slice(e.start, e.end)))
		if err != nil {
			// Unread values retain only their ranges; a requested malformed
			// value has no parsed result.
			e.invalid = true
			p.invalidValue = true
			return valueAnswer{}
		}
		e.parsed = &parsed
	}
	return valueAnswer{value: *e.parsed, box: e.parsed, ok: true}
}

func (p *PartialArguments) chunkAt(at int) int {
	return sort.Search(len(p.ends), func(index int) bool { return p.ends[index] > at })
}

func (p *PartialArguments) chunkBase(index int) int {
	if index == 0 {
		return 0
	}
	return p.ends[index-1]
}

// slice materializes only a requested range, never the cumulative source.
func (p *PartialArguments) slice(start, end int) []uint16 {
	if start >= end {
		return nil
	}
	first := p.chunkAt(start)
	last := p.chunkAt(end - 1)
	base := p.chunkBase(first)
	if first == last {
		return p.chunks[first][start-base : end-base]
	}
	out := append([]uint16(nil), p.chunks[first][start-base:]...)
	for index := first + 1; index < last; index++ {
		out = append(out, p.chunks[index]...)
	}
	return append(out, p.chunks[last][:end-p.ends[last-1]]...)
}

func (p *PartialArguments) readString(e *entry, r *stringRead, limit int, materialize bool) {
	end := e.end
	if end < 0 {
		end = p.consumed
	}
	if e.invalidAt >= 0 {
		end = min(end, e.invalidAt)
	}
	if p.invalidAt >= 0 {
		end = min(end, p.invalidAt)
	}
	if !e.needsDecoding {
		length := min(end-r.at, limit-r.length)
		if length <= 0 {
			return
		}
		if materialize {
			r.units = append(r.units, p.slice(r.at, r.at+length)...)
		}
		r.at += length
		r.length += length
		return
	}
	chunkIndex := p.chunkAt(r.at)
	for r.at < end && r.length < limit {
		base := p.chunkBase(chunkIndex)
		chunk := p.chunks[chunkIndex]
		remaining := chunk[r.at-base : min(len(chunk), end-base)]
		boundary := indexContentEscape(remaining)
		if boundary < 0 {
			boundary = len(remaining)
		}
		length := min(boundary, limit-r.length)
		if length > 0 {
			if materialize {
				r.units = append(r.units, remaining[:length]...)
			}
			r.at += length
			r.length += length
			if r.at == base+len(chunk) {
				chunkIndex++
			}
			continue
		}
		kind, hasKind := uint16(0), false
		if len(remaining) > 1 {
			kind, hasKind = remaining[1], true
		} else if r.at+1 < end {
			kind, hasKind = p.chunks[chunkIndex+1][0], true
		}
		var decoded uint16
		hasDecoded := false
		width := 2
		if remaining[0] == '\\' && !hasKind && e.end < 0 {
			return
		}
		if remaining[0] == '\\' && hasKind && kind == 'u' {
			hex := p.slice(r.at+2, min(end, r.at+6))
			valid := true
			for _, c := range hex {
				if !isHex(c) {
					valid = false
				}
			}
			if valid {
				if len(hex) < 4 && e.end < 0 {
					return
				}
				if len(hex) == 4 {
					var code uint16
					for _, c := range hex {
						code = code<<4 | uint16(hexValue(c))
					}
					decoded, hasDecoded = code, true
				}
			}
			width = 6
		} else if remaining[0] == '\\' && hasKind {
			decoded, hasDecoded = simpleEscapes[kind]
		}
		if !hasDecoded {
			e.invalidAt = r.at
			p.invalidValue = true
			return
		}
		if materialize {
			r.units = append(r.units, decoded)
		}
		r.length++
		r.at += width
		for chunkIndex < len(p.chunks) && r.at >= p.ends[chunkIndex] {
			chunkIndex++
		}
	}
}

// scan locates new field ranges without decoding or parsing their contents.
func (p *PartialArguments) scan() {
	if p.objectBacked || p.consumed == p.size {
		return
	}
	for index := p.chunkAt(p.consumed); index < len(p.chunks) && p.invalidAt < 0; index++ {
		pending := p.chunks[index]
		base := p.chunkBase(index)
		for at := p.consumed - base; at < len(pending) && p.mode != modeInvalid; at++ {
			if p.mode == modeString || (p.mode == modeNested && p.nestedInStr) {
				end := p.stringBoundary(pending, at)
				p.consumed += end - at
				at = end
				if at == len(pending) {
					break
				}
			}
			p.step(pending[at], p.consumed)
			p.consumed++
		}
	}
}

// stringBoundary finds the closing quote: only raw quotes and their preceding
// backslash runs can terminate a string.
func (p *PartialArguments) stringBoundary(fragment []uint16, start int) int {
	at := start
	for {
		quote := -1
		for index := at; index < len(fragment); index++ {
			if fragment[index] == '"' {
				quote = index
				break
			}
		}
		end := quote
		if quote < 0 {
			end = len(fragment)
		}
		if p.mode == modeString {
			if e := p.current; !e.needsDecoding && indexContentEscape(fragment[at:end]) >= 0 {
				e.needsDecoding = true
			}
		}
		slashStart := end
		for slashStart > at && fragment[slashStart-1] == '\\' {
			slashStart--
		}
		escaped := ((end-slashStart)%2 == 1) != (slashStart == at && p.escape)
		p.escape = quote < 0 && escaped
		if quote < 0 || !escaped {
			return end
		}
		at = quote + 1
	}
}

func (p *PartialArguments) step(c uint16, at int) {
	switch p.mode {
	case modeRoot:
		if isWhitespace(c) {
			return
		}
		if c == '{' {
			p.mode = modeKeyOrEnd
			return
		}
		p.fail()
	case modeKeyOrEnd:
		if isWhitespace(c) {
			return
		}
		if c == '}' {
			p.mode = modeClosed
			return
		}
		if c == '"' {
			p.beginKey(at)
			return
		}
		p.fail()
	case modeKeyOnly:
		if isWhitespace(c) {
			return
		}
		if c == '"' {
			p.beginKey(at)
			return
		}
		p.fail()
	case modeKey:
		p.stepKey(c, at)
	case modeColon:
		if isWhitespace(c) {
			return
		}
		if c == ':' {
			p.mode = modeValue
			return
		}
		p.fail()
	case modeValue:
		p.beginValue(c, at)
	case modeString:
		p.current.end = at
		p.current = nil
		p.mode = modeCommaOrEnd
	case modeScalar:
		p.stepScalar(c, at)
	case modeNested:
		p.stepNested(c, at)
	case modeCommaOrEnd:
		if isWhitespace(c) {
			return
		}
		if c == ',' {
			p.mode = modeKeyOnly
			return
		}
		if c == '}' {
			p.mode = modeClosed
			return
		}
		p.fail()
	case modeClosed:
		if isWhitespace(c) {
			return
		}
		p.fail()
	case modeInvalid:
		// scan() stops stepping once the view is invalid.
	default:
		AssertNever(p.mode, "")
	}
}

func (p *PartialArguments) fail() {
	p.invalidAt = p.consumed
	p.mode = modeInvalid
	p.current = nil
}

func (p *PartialArguments) beginKey(at int) {
	p.mode = modeKey
	p.keyStart = at + 1
	p.keyEscaped = false
	p.escape = false
}

func (p *PartialArguments) stepKey(c uint16, at int) {
	if c < ' ' {
		p.fail()
		return
	}
	if p.escape {
		p.escape = false
		return
	}
	if c == '\\' {
		p.escape = true
		p.keyEscaped = true
		return
	}
	if c != '"' {
		return
	}
	raw := p.slice(p.keyStart, at)
	if p.keyEscaped {
		decoded, ok := decodeJSONStringUnits(raw)
		if !ok {
			// Invalid key escapes prevent identifying subsequent fields.
			p.fail()
			return
		}
		p.key = unitsToString(decoded)
	} else {
		p.key = unitsToString(raw)
	}
	p.mode = modeColon
}

func (p *PartialArguments) open(e *entry) {
	if _, ok := p.entries[p.key]; !ok {
		p.order = append(p.order, p.key)
	}
	p.entries[p.key] = e
	p.current = e
}

func (p *PartialArguments) beginValue(c uint16, at int) {
	if isWhitespace(c) {
		return
	}
	if c == '"' {
		p.open(&entry{isString: true, start: at + 1, end: -1, invalidAt: -1})
		p.escape = false
		p.mode = modeString
		return
	}
	if c == '}' || c == ',' || c == ':' || c == ']' {
		p.fail()
		return
	}
	p.open(&entry{start: at, end: -1, invalidAt: -1})
	if c == '{' || c == '[' {
		p.mode = modeNested
		p.nestedEnds = []uint16{closerOf(c)}
		p.nestedInStr = false
		p.escape = false
		return
	}
	p.mode = modeScalar
}

func closerOf(c uint16) uint16 {
	if c == '{' {
		return '}'
	}
	return ']'
}

func (p *PartialArguments) stepScalar(c uint16, at int) {
	if c != ',' && c != '}' && !isWhitespace(c) {
		return
	}
	p.closeValue(at)
	switch c {
	case ',':
		p.mode = modeKeyOnly
	case '}':
		p.mode = modeClosed
	default:
		p.mode = modeCommaOrEnd
	}
}

func (p *PartialArguments) stepNested(c uint16, at int) {
	if p.nestedInStr {
		p.nestedInStr = false
		return
	}
	switch c {
	case '"':
		p.nestedInStr = true
	case '{', '[':
		p.nestedEnds = append(p.nestedEnds, closerOf(c))
	case '}', ']':
		last := len(p.nestedEnds) - 1
		if last < 0 || p.nestedEnds[last] != c {
			p.fail()
			return
		}
		p.nestedEnds = p.nestedEnds[:last]
		if len(p.nestedEnds) == 0 {
			p.closeValue(at + 1)
			p.mode = modeCommaOrEnd
		}
	}
}

func (p *PartialArguments) closeValue(end int) {
	p.current.end = end
	p.current = nil
}
