// Port of DSH packages/util/output-retention/src/index.ts.
//
// A dependency-light retention library: bounded model-facing output for tools
// that must cap how much context they return. A caller feeds items or text
// chunks into a bounded object, then gets the retained content plus exact
// omission metadata (RetainedItems / RetainedText).
//
// The library owns ONLY the mechanical question "what did we keep, what did we
// omit?". Tool-specific code still owns business semantics: file grouping,
// line numbering, exit codes, provider error states, per-line preview
// truncation, spill files, and the model-facing prose. In particular
// RetainedText.Truncated / RetainedItems.Truncated means "the retainer omitted
// otherwise-available content because of a budget" — NOT "the upstream was
// incomplete".
//
// This is deliberately a library, not a cordis service or plugin: it takes no
// ctx, registers nothing, and emits no events. The two retainers are the only
// stateful pieces and their state is per-instance (one accumulation).
//
//   - ItemRetainer bounds ordered logical units (paths, grep matches, search
//     sources). `head` retention only in v1.
//   - TextRetainer bounds byte-oriented text streams (bash stdout/stderr, web
//     bodies). `head` / `tail` / `headTail`, preserving UTF-8 boundaries at
//     Finish.

package outputretention

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// OmittedKind discriminates Omitted.
type OmittedKind string

// Omitted kinds.
const (
	OmittedNone    OmittedKind = "none"
	OmittedExact   OmittedKind = "exact"
	OmittedUnknown OmittedKind = "unknown"
)

// Omitted is how much content the retainer omitted.
//
// `exact` is the normal retainer shape: every unit/byte was observed, so the
// omitted count is precise. `unknown` is reserved for a caller that omits
// without a count; the retainers themselves never return it. Count is
// meaningful only for `exact`.
type Omitted struct {
	Kind  OmittedKind
	Count int
}

// MarshalJSON writes DSH's union shape: `{kind}` or `{kind:'exact',count}`.
func (o Omitted) MarshalJSON() ([]byte, error) {
	if o.Kind == OmittedExact {
		return json.Marshal(struct {
			Kind  OmittedKind `json:"kind"`
			Count int         `json:"count"`
		}{o.Kind, o.Count})
	}
	return json.Marshal(struct {
		Kind OmittedKind `json:"kind"`
	}{o.Kind})
}

// UnmarshalJSON reads DSH's union shape.
func (o *Omitted) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind  OmittedKind `json:"kind"`
		Count int         `json:"count"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch raw.Kind {
	case OmittedNone, OmittedUnknown:
		*o = Omitted{Kind: raw.Kind}
	case OmittedExact:
		*o = Omitted{Kind: raw.Kind, Count: raw.Count}
	default:
		return fmt.Errorf("invalid omitted kind %q", raw.Kind)
	}
	return nil
}

// PushDecision is what the caller receives after each Push.
type PushDecision struct {
	// Kept: was this whole unit / all of this chunk's bytes retained?
	Kept bool `json:"kept"`
	// Truncated: cumulative — has the retainer omitted anything yet?
	Truncated bool `json:"truncated"`
}

// RetainedItems is the final result for ordered logical units.
//
// Seen means units OBSERVED by the retainer, not necessarily the total in the
// upstream source. Kept is len(Items).
type RetainedItems[T any] struct {
	Items     []T     `json:"items"`
	Truncated bool    `json:"truncated"`
	Seen      int     `json:"seen"`
	Kept      int     `json:"kept"`
	Omitted   Omitted `json:"omitted"`
}

// RetainedText is the final result for text streams.
//
// Text carries no tool-specific framing, and OmittedBytes counts BYTES. UTF-8
// boundaries at each cut are preserved, so Text never carries a replacement
// char introduced by the cut itself.
type RetainedText struct {
	Text         string  `json:"text"`
	Truncated    bool    `json:"truncated"`
	OmittedBytes Omitted `json:"omittedBytes"`
}

// ItemRetentionStrategy is the item retention strategy. Only `head` in v1:
// keep the first MaxItems units.
type ItemRetentionStrategy struct {
	Kind     string `json:"kind"`
	MaxItems int    `json:"maxItems"`
}

// TextRetentionKind names a TextRetentionStrategy variant.
type TextRetentionKind string

// Text retention strategy kinds.
const (
	// TextHead keeps the first MaxBytes bytes.
	TextHead TextRetentionKind = "head"
	// TextTail keeps the final MaxBytes bytes. Requires reading to the end.
	TextTail TextRetentionKind = "tail"
	// TextHeadTail keeps a stable prefix (HeadBytes) and suffix (TailBytes),
	// omitting the middle. Requires reading to the end.
	TextHeadTail TextRetentionKind = "headTail"
)

// TextRetentionStrategy keeps a prefix, a suffix, or both, counted in bytes.
// `head`/`tail` read MaxBytes; `headTail` reads HeadBytes and TailBytes.
type TextRetentionStrategy struct {
	Kind      TextRetentionKind `json:"kind"`
	MaxBytes  int               `json:"maxBytes,omitempty"`
	HeadBytes int               `json:"headBytes,omitempty"`
	TailBytes int               `json:"tailBytes,omitempty"`
}

// NoticeUnit is the noun for an omitted quantity.
type NoticeUnit string

// Notice units.
const (
	UnitItems NoticeUnit = "items"
	UnitBytes NoticeUnit = "bytes"
	UnitChars NoticeUnit = "chars"
	UnitLines NoticeUnit = "lines"
)

// HeadTailLimit is a `{ head, tail }` notice limit.
type HeadTailLimit struct {
	Head int `json:"head"`
	Tail int `json:"tail"`
}

// RetentionLimit is DSH's `number | { head: number; tail: number }`: when
// HeadTail is non-nil it is the pair, otherwise Count.
type RetentionLimit struct {
	Count    int
	HeadTail *HeadTailLimit
}

// MarshalJSON writes the number or the pair.
func (l RetentionLimit) MarshalJSON() ([]byte, error) {
	if l.HeadTail != nil {
		return json.Marshal(l.HeadTail)
	}
	return json.Marshal(l.Count)
}

// RetentionNotice is a neutral, tool-agnostic description of one retention
// outcome — the input to FormatRetentionNotice. The tool supplies the recovery
// words.
type RetentionNotice struct {
	// Scope is the tool/scope label, e.g. `grep`, `web_fetch`, `bash stdout`.
	Scope    string         `json:"scope"`
	Strategy string         `json:"strategy"` // 'head' | 'tail' | 'headTail'
	Unit     NoticeUnit     `json:"unit"`
	Limit    RetentionLimit `json:"limit"`
	Kept     int            `json:"kept"`
	Omitted  Omitted        `json:"omitted"`
}

// assertBudget asserts a budget field is a non-negative integer.
func assertBudget(value int, name string) error {
	if value < 0 {
		return errors.New(name + " must be a non-negative integer")
	}
	return nil
}

// ItemRetainer bounds an ordered stream of logical units, keeping the first
// MaxItems. Grouping, sorting, path mapping and any `incomplete` state stay
// OUTSIDE the retainer.
type ItemRetainer[T any] struct {
	maxItems     int
	items        []T
	seen         int
	omittedCount int
}

// NewItemRetainer builds a head retainer; MaxItems must be non-negative.
func NewItemRetainer[T any](strategy ItemRetentionStrategy) (*ItemRetainer[T], error) {
	if err := assertBudget(strategy.MaxItems, "maxItems"); err != nil {
		return nil, err
	}
	return &ItemRetainer[T]{maxItems: strategy.MaxItems, items: []T{}}, nil
}

// Push offers one unit. Kept when the retainer is below MaxItems; otherwise
// dropped and counted as omitted. Callers keep pushing all observed units, so
// the final Omitted count is exact.
func (r *ItemRetainer[T]) Push(item T) PushDecision {
	r.seen++
	if len(r.items) < r.maxItems {
		// Reached only below the cap, before any omission: truncated is false.
		r.items = append(r.items, item)
		return PushDecision{Kept: true, Truncated: false}
	}
	r.omittedCount++
	return PushDecision{Kept: false, Truncated: true}
}

// Finish reports what was kept and omitted.
func (r *ItemRetainer[T]) Finish() RetainedItems[T] {
	truncated := r.omittedCount > 0
	omitted := Omitted{Kind: OmittedNone}
	if truncated {
		omitted = Omitted{Kind: OmittedExact, Count: r.omittedCount}
	}
	return RetainedItems[T]{
		Items:     r.items,
		Truncated: truncated,
		Seen:      r.seen,
		Kept:      len(r.items),
		Omitted:   omitted,
	}
}

// trimTrailingPartialUTF8 drops a trailing incomplete UTF-8 sequence so a
// prefix cut never emits a replacement char at the boundary.
func trimTrailingPartialUTF8(b []byte) []byte {
	i := len(b) - 1
	// Continuation bytes are 0b10xxxxxx; scan back at most 3.
	for i >= 0 && b[i]&0xc0 == 0x80 && len(b)-i <= 3 {
		i--
	}
	if i < 0 {
		return b
	}
	lead := b[i]
	expected := 0
	switch {
	case lead < 0x80:
		expected = 1
	case lead < 0xe0:
		expected = 2
	case lead < 0xf0:
		expected = 3
	case lead < 0xf8:
		expected = 4
	}
	// expected 0 → not a lead byte (stray continuation / invalid): leave it.
	if expected == 0 {
		return b
	}
	if len(b)-i < expected {
		return b[:i]
	}
	return b
}

// trimLeadingContinuationUTF8 drops leading continuation bytes so a suffix cut
// starts on a lead/ASCII byte.
func trimLeadingContinuationUTF8(b []byte) []byte {
	i := 0
	for i < len(b) && b[i]&0xc0 == 0x80 {
		i++
	}
	return b[i:]
}

// TextRetainer bounds a byte-oriented text stream, keeping a prefix, a
// suffix, or both. It holds at most `prefixCap + tailBytes + one chunk` in
// memory.
type TextRetainer struct {
	prefixCap    int
	suffixCap    int
	prefixChunks [][]byte
	prefixHeld   int
	suffixChunks [][]byte
	suffixHeld   int
	total        int
}

// NewTextRetainer builds a retainer for one strategy; byte budgets must be
// non-negative.
func NewTextRetainer(strategy TextRetentionStrategy) (*TextRetainer, error) {
	r := &TextRetainer{}
	switch strategy.Kind {
	case TextHead:
		if err := assertBudget(strategy.MaxBytes, "maxBytes"); err != nil {
			return nil, err
		}
		r.prefixCap = strategy.MaxBytes
	case TextTail:
		if err := assertBudget(strategy.MaxBytes, "maxBytes"); err != nil {
			return nil, err
		}
		r.suffixCap = strategy.MaxBytes
	case TextHeadTail:
		if err := assertBudget(strategy.HeadBytes, "headBytes"); err != nil {
			return nil, err
		}
		if err := assertBudget(strategy.TailBytes, "tailBytes"); err != nil {
			return nil, err
		}
		r.prefixCap = strategy.HeadBytes
		r.suffixCap = strategy.TailBytes
	default:
		return nil, fmt.Errorf("unknown text retention strategy %q", strategy.Kind)
	}
	return r, nil
}

// PushString offers one chunk encoded as UTF-8 (DSH push(string)).
func (r *TextRetainer) PushString(chunk string) PushDecision {
	return r.Push([]byte(chunk))
}

// Push offers one chunk. Prefix bytes fill up to the prefix cap then stop;
// suffix bytes roll so only the last suffixCap bytes are retained. Kept is
// true only when no byte of this chunk was dropped. The retainer keeps
// references to chunk; callers must not mutate it afterwards.
func (r *TextRetainer) Push(chunk []byte) PushDecision {
	before := r.total
	r.total += len(chunk)

	room := r.prefixCap - r.prefixHeld
	take := max(0, min(room, len(chunk)))
	if take > 0 {
		r.prefixChunks = append(r.prefixChunks, chunk[:take])
		r.prefixHeld += take
	}

	if r.suffixCap > 0 {
		r.suffixChunks = append(r.suffixChunks, chunk)
		r.suffixHeld += len(chunk)
		for len(r.suffixChunks) > 0 && r.suffixHeld-len(r.suffixChunks[0]) >= r.suffixCap {
			r.suffixHeld -= len(r.suffixChunks[0])
			r.suffixChunks = r.suffixChunks[1:]
		}
		// A single chunk larger than the window is retained whole by the loop
		// above; trim its leading bytes so memory stays bounded by suffixCap.
		if len(r.suffixChunks) > 0 && r.suffixHeld > r.suffixCap {
			excess := r.suffixHeld - r.suffixCap
			r.suffixChunks[0] = r.suffixChunks[0][excess:]
			r.suffixHeld -= excess
		}
	}

	dropped := r.omittedAt(r.total) > r.omittedAt(before)
	return PushDecision{Kept: !dropped, Truncated: r.omittedAt(r.total) > 0}
}

// omittedAt is the bytes omitted once total bytes have been seen.
func (r *TextRetainer) omittedAt(total int) int {
	prefixLen := min(total, r.prefixCap)
	suffixLen := min(total-prefixLen, r.suffixCap)
	return total - prefixLen - suffixLen
}

// Finish decodes the retained prefix and suffix (each trimmed to a UTF-8
// boundary at its cut) and reports the exact omitted byte count.
func (r *TextRetainer) Finish() RetainedText {
	prefixLen := min(r.total, r.prefixCap)
	suffixLen := min(r.total-prefixLen, r.suffixCap)

	prefix := concat(r.prefixChunks)
	suffix := concat(r.suffixChunks)[r.suffixHeld-suffixLen:]

	// With nothing omitted by budget, prefix and suffix are adjacent slices of
	// one stream: decode the contiguous whole. Only a real omitted gap makes
	// each side a true cut.
	budgetOmitted := r.omittedAt(r.total)
	keptPrefix, keptSuffix := prefix, suffix
	var text string
	if budgetOmitted > 0 {
		keptPrefix = trimTrailingPartialUTF8(prefix)
		keptSuffix = trimLeadingContinuationUTF8(suffix)
		text = decodeUTF8(keptPrefix) + decodeUTF8(keptSuffix)
	} else {
		text = decodeUTF8(concat([][]byte{prefix, suffix}))
	}

	// Report omission against the bytes ACTUALLY returned.
	omitted := r.total - len(keptPrefix) - len(keptSuffix)
	truncated := omitted > 0
	omittedBytes := Omitted{Kind: OmittedNone}
	if truncated {
		omittedBytes = Omitted{Kind: OmittedExact, Count: omitted}
	}
	return RetainedText{Text: text, Truncated: truncated, OmittedBytes: omittedBytes}
}

// concat concatenates chunks into one contiguous buffer.
func concat(chunks [][]byte) []byte {
	length := 0
	for _, chunk := range chunks {
		length += len(chunk)
	}
	out := make([]byte, 0, length)
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	return out
}

// decodeUTF8 is WHATWG `new TextDecoder().decode(bytes)` (utf-8, non-fatal,
// BOM stripped): each maximal ill-formed subpart becomes one U+FFFD.
func decodeUTF8(b []byte) string {
	if len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		b = b[3:]
	}
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b))
	i := 0
	for i < len(b) {
		c := b[i]
		if c < 0x80 {
			sb.WriteByte(c)
			i++
			continue
		}
		need := 0
		lower, upper := byte(0x80), byte(0xbf)
		switch {
		case c >= 0xc2 && c <= 0xdf:
			need = 1
		case c >= 0xe0 && c <= 0xef:
			need = 2
			if c == 0xe0 {
				lower = 0xa0
			}
			if c == 0xed {
				upper = 0x9f
			}
		case c >= 0xf0 && c <= 0xf4:
			need = 3
			if c == 0xf0 {
				lower = 0x90
			}
			if c == 0xf4 {
				upper = 0x8f
			}
		default:
			sb.WriteRune(utf8.RuneError)
			i++
			continue
		}
		j := i + 1
		ok := true
		for k := 0; k < need; k++ {
			if j >= len(b) {
				ok = false
				break
			}
			lo, hi := byte(0x80), byte(0xbf)
			if k == 0 {
				lo, hi = lower, upper
			}
			if b[j] < lo || b[j] > hi {
				ok = false
				break
			}
			j++
		}
		if !ok {
			// The offending byte (if any) is reprocessed.
			sb.WriteRune(utf8.RuneError)
			i = j
			continue
		}
		sb.Write(b[i:j])
		i = j
	}
	return sb.String()
}

// DescribeOmitted is the standardized, false-precision-safe wording for one
// Omitted value. `exact` prints the count (`Omitted 3 items.`); `unknown`
// prints NO count; `none` is the empty string.
func DescribeOmitted(omitted Omitted, unit NoticeUnit) string {
	switch omitted.Kind {
	case OmittedExact:
		return fmt.Sprintf("Omitted %d %s.", omitted.Count, unit)
	case OmittedUnknown:
		return fmt.Sprintf("More %s were omitted.", unit)
	default:
		return ""
	}
}

// FormatRetentionNotice turns a RetentionNotice into a one-line footer: the
// standardized omission clause followed by the tool's own recovery guidance.
// Either half may be empty; the two are joined with a single space.
func FormatRetentionNotice(notice RetentionNotice, recovery func(RetentionNotice) string) string {
	parts := make([]string, 0, 2)
	for _, part := range []string{DescribeOmitted(notice.Omitted, notice.Unit), recovery(notice)} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, " ")
}

// TruncateWithoutSplittingSurrogatePair caps text at maxChars UTF-16 code
// units without introducing a lone high surrogate: a cut that lands inside a
// surrogate pair drops the whole character, so the result is one code unit
// shorter than the cap. Lengths are measured in UTF-16 code units as in DSH;
// a Go string cannot hold a lone surrogate, so the cut always lands on a rune
// boundary.
func TruncateWithoutSplittingSurrogatePair(text string, maxChars int) string {
	units := 0
	for index, r := range text {
		width := 1
		if r >= 0x10000 {
			width = 2
		}
		if units+width > maxChars {
			return text[:index]
		}
		units += width
	}
	return text
}
