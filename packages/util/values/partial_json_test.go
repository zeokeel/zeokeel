// Port of DSH packages/util/values/tests/partial-json.spec.ts.

package values

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

// Complete, valid objects exercising strings, escapes, scalars, nested values, and whitespace.
var closedTexts = []string{
	`{"file_path":"src/a.ts","content":"line 1\nline \"2\"\t\u4e2d\ud83d\ude00","n":-1.5e3,"t":true}`,
	` { "skip" : "a\"}{b\\" , "todos" : [ { "content" : "x}" } , [ [ ] ] ] , "file_path" : "y" , "content" : "\u00E9" } `,
	`{"n":1 ,"content":"","m":null}`,
	`{"o":{"k":[1,2,{"s":"\u00e9]}"}]},"n":-0.5e1}`,
	`{"file\u005fpath":"x","content":"a\\b\/c"}`,
	`{"__proto__":{"polluted":true},"constructor":"c","a":1}`,
	`{}`,
}

// Invalid structure or value contents, inspected by the full-reader oracle.
var invalidTexts = []string{
	`{"file_path":"ab\q"}`,
	`{"file_path":"ab\u12G4"}`,
	"{\"file_path\":\"ab\nc\"}",
	"{\"file_path\":\"ab\tc\"}",
	`{"a":[1,{"b":tru}]}`,
	`{"n":1.}`,
	`{"a":"b" x`,
}

const undef = "<undefined>"

type undefinedValue struct{}

func s(text string, ok bool) string {
	if !ok {
		return undef
	}
	return text
}

func n(length int, ok bool) any {
	if !ok {
		return undefinedValue{}
	}
	return length
}

func v(value any, ok bool) any {
	if !ok {
		return undefinedValue{}
	}
	return value
}

func step(size float64) *LengthReadOptions { return &LengthReadOptions{Step: size} }

// slicesOf cuts text into consecutive slices whose sizes come from nextSize.
func slicesOf(text string, nextSize func() int) []string {
	var out []string
	for index := 0; index < len(text); {
		size := nextSize()
		out = append(out, text[index:min(len(text), index+size)])
		index += size
	}
	return out
}

// seededSizes yields deterministic slice sizes in 1..3 (mulberry32).
func seededSizes(seed uint32) func() int {
	state := seed
	return func() int {
		state += 0x6d2b79f5
		t := state
		t = (t ^ (t >> 15)) * (t | 1)
		t ^= t + (t^(t>>7))*(t|61)
		return int((t^(t>>14))%3) + 1
	}
}

type fieldView struct {
	Has, Complete bool
	Length        any
	Prefix        string
	Exceeds       bool
	Text          string
	Value         any
}

type viewSnapshot struct {
	Invalid, Closed bool
	Keys            []string
	Fields          []fieldView
}

func snapshotOf(view *PartialArguments, keys []string) viewSnapshot {
	if keys == nil {
		keys = view.Keys()
	}
	fields := make([]fieldView, 0, len(keys))
	for _, key := range keys {
		length := n(view.StringLength(key, nil))
		prefix := s(view.TextPrefix(key, 4))
		exceeds := view.StringExceeds(key, 4)
		text := s(view.Text(key))
		value := v(view.Value(key))
		fields = append(fields, fieldView{view.Has(key), view.Complete(key), length, prefix, exceeds, text, value})
	}
	return viewSnapshot{view.Invalid(), view.Closed(), view.Keys(), fields}
}

func streamed(chunks ...string) *PartialArguments {
	view := NewPartialArguments()
	for _, chunk := range chunks {
		view.Append(chunk)
	}
	return view
}

func appendAndRefresh(view *PartialArguments, fragment string) bool {
	view.Append(fragment)
	return view.Refresh()
}

func expectSealedPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		t.Helper()
		r := recover()
		err, ok := r.(error)
		if !ok || !errors.Is(err, ErrSealed) || !strings.Contains(err.Error(), "cannot append to a sealed view") {
			t.Fatalf("want sealed panic, got %v", r)
		}
	}()
	fn()
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func countParses(t *testing.T) *[]string {
	calls := &[]string{}
	original := parseJSONValue
	parseJSONValue = func(text string) (any, error) {
		*calls = append(*calls, text)
		return original(text)
	}
	t.Cleanup(func() { parseJSONValue = original })
	return calls
}

func jsonParse(t *testing.T, text string) any {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// --- sealed views ---

func TestSealingIndependentOfClosure(t *testing.T) {
	view := streamed(`{"a":"value"}`)
	eq(t, view.Closed(), true)
	eq(t, view.IsSealed(), false)
	view.Append(" ")
	if view.Settle(`{"a":"value"} `) != view {
		t.Fatal("settle should return the view")
	}
	eq(t, view.IsSealed(), true)
	expectSealedPanic(t, func() { view.Append("") })
	eq(t, EmptyPartialArguments.IsSealed(), true)
	eq(t, PartialArgumentsFromText(`{"a":"unfinished`).IsSealed(), true)
	partial := streamed(`{"a":"old`)
	eq(t, partial.Settle(`{"a":"new"}`).IsSealed(), true)
	eq(t, partial.IsSealed(), false)
}

func TestSealingReadDoesNotScan(t *testing.T) {
	view := streamed(`{"a":"value`)
	eq(t, view.IsSealed(), false)
	eq(t, view.consumed, 0)
	view.Append(` grows"}`)
	eq(t, view.Refresh(), false)
}

func TestEmptyAnswersAbsence(t *testing.T) {
	empty := EmptyPartialArguments
	eq(t, empty.Keys(), []string{})
	eq(t, empty.Has("x"), false)
	eq(t, empty.Complete("x"), false)
	eq(t, n(empty.StringLength("x", nil)), undefinedValue{})
	eq(t, s(empty.Text("x")), undef)
	eq(t, v(empty.Value("x")), undefinedValue{})
	eq(t, empty.Invalid(), false)
	expectSealedPanic(t, func() { empty.Append("{") })
}

func TestEverySealedViewClosed(t *testing.T) {
	eq(t, EmptyPartialArguments.Closed(), true)
	eq(t, PartialArgumentsFromObject(map[string]any{"a": 1.0}).Closed(), true)
	eq(t, PartialArgumentsFromObject(nil).Closed(), true)
	texts := append(append(append([]string{}, closedTexts...), invalidTexts...), "", `{"a":1`)
	for _, text := range texts {
		eq(t, PartialArgumentsFromText(text).Closed(), true)
	}
}

func TestNoInheritedMembers(t *testing.T) {
	for _, view := range []*PartialArguments{EmptyPartialArguments, PartialArgumentsFromObject(map[string]any{"a": 1.0})} {
		for _, key := range []string{"constructor", "__proto__", "toString", "hasOwnProperty"} {
			eq(t, view.Has(key), false)
			eq(t, view.Complete(key), false)
			eq(t, v(view.Value(key)), undefinedValue{})
			eq(t, s(view.Text(key)), undef)
			eq(t, n(view.StringLength(key, nil)), undefinedValue{})
		}
	}
}

func TestFromObjectReads(t *testing.T) {
	view := PartialArgumentsFromObject(map[string]any{
		"file_path": "src/a.ts", "empty": "", "n": 12.5, "z": nil,
		"o": map[string]any{"k": []any{1.0}}, "a": []any{1.0, "x"},
	})
	// Go maps carry no insertion order: keys list sorted (PARITY.md).
	eq(t, view.Keys(), []string{"a", "empty", "file_path", "n", "o", "z"})
	eq(t, n(view.StringLength("file_path", nil)), 8)
	eq(t, s(view.Text("file_path")), "src/a.ts")
	eq(t, v(view.Value("file_path")), undefinedValue{})
	eq(t, n(view.StringLength("empty", nil)), 0)
	eq(t, s(view.Text("empty")), "")
	eq(t, v(view.Value("n")), 12.5)
	eq(t, v(view.Value("z")), nil)
	eq(t, v(view.Value("o")), map[string]any{"k": []any{1.0}})
	eq(t, v(view.Value("a")), []any{1.0, "x"})
	eq(t, n(view.StringLength("n", nil)), undefinedValue{})
	eq(t, s(view.Text("n")), undef)
	for _, key := range view.Keys() {
		eq(t, view.Has(key), true)
		eq(t, view.Complete(key), true)
	}
	eq(t, view.Has("missing"), false)
	eq(t, view.Complete("missing"), false)
	eq(t, v(view.Value("missing")), undefinedValue{})
	eq(t, view.Invalid(), false)
	expectSealedPanic(t, func() { view.Append("{") })
}

func TestFromObjectNonObject(t *testing.T) {
	for _, input := range []any{nil, "str", 42.0, true, []any{1.0, 2.0}} {
		view := PartialArgumentsFromObject(input)
		eq(t, view.Keys(), []string{})
		eq(t, view.Has("0"), false)
		eq(t, v(view.Value("0")), undefinedValue{})
	}
}

func TestFromTextMatchesFromObject(t *testing.T) {
	for _, text := range closedTexts {
		fromText := PartialArgumentsFromText(text)
		keys := fromText.Keys()
		fromObject := PartialArgumentsFromObject(jsonParse(t, text))
		want := snapshotOf(fromObject, keys)
		got := snapshotOf(fromText, keys)
		// Keys compare as sets: the object view lists sorted keys.
		got.Keys, want.Keys = nil, nil
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s\n got %#v\nwant %#v", text, got, want)
		}
		expectSealedPanic(t, func() { fromText.Append(" ") })
	}
}

func TestFromTextInvalidContents(t *testing.T) {
	for _, text := range invalidTexts {
		eq(t, snapshotOf(PartialArgumentsFromText(text), nil).Invalid, true)
	}
	view := PartialArgumentsFromText(`{"n":1,"b":tru}`)
	eq(t, view.Invalid(), false)
	eq(t, v(view.Value("n")), 1.0)
	eq(t, view.Has("b"), true)
	eq(t, view.Complete("b"), true)
	eq(t, v(view.Value("b")), undefinedValue{})
	eq(t, view.Invalid(), true)
	eq(t, view.Complete("b"), false)
}

func TestScansNothingUntilAsked(t *testing.T) {
	parses := countParses(t)
	sealed := PartialArgumentsFromText(`{"todos":[1],"n":2}`)
	streaming := NewPartialArguments()
	eq(t, appendAndRefresh(streaming, `{"todos":[1],`), false)
	eq(t, appendAndRefresh(streaming, `"n":2}`), false)
	eq(t, len(*parses), 0)
	eq(t, streaming.consumed, 0)

	eq(t, sealed.Keys(), []string{"todos", "n"})
	eq(t, sealed.Has("todos"), true)
	eq(t, sealed.Complete("todos"), true)
	eq(t, sealed.Invalid(), false)
	eq(t, streaming.Keys(), []string{"todos", "n"})
	eq(t, streaming.Has("todos"), true)
	eq(t, streaming.Complete("todos"), true)
	eq(t, len(*parses), 0)

	eq(t, v(streaming.Value("todos")), []any{1.0})
	eq(t, *parses, []string{"[1]"})
	v(streaming.Value("todos"))
	eq(t, len(*parses), 1)
	eq(t, v(streaming.Value("n")), 2.0)
	eq(t, *parses, []string{"[1]", "2"})
}

// --- settlement ---

func TestSettleMatchingChunks(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"command":"a\u4e`)
	eq(t, s(view.Text("command")), "a")
	eq(t, n(view.StringLength("command", nil)), 1)
	eq(t, s(view.TextPrefix("command", 2)), "a")
	eq(t, view.Complete("command"), false)
	view.Append(`2d","todos":[1]}`)
	eq(t, v(view.Value("todos")), []any{1.0})
	todosBox := view.entries["todos"].parsed
	finalText := `{"command":"a\u4e2d","todos":[1]}`
	if view.Settle(finalText) != view {
		t.Fatal("settle should keep the view")
	}
	if !view.Equal(PartialArgumentsFromText(finalText)) {
		t.Fatal("settled view should equal fromText")
	}
	eq(t, s(view.Text("command")), "a中")
	eq(t, n(view.StringLength("command", nil)), 2)
	eq(t, s(view.TextPrefix("command", 2)), "a中")
	eq(t, view.Complete("command"), true)
	v(view.Value("todos"))
	if view.entries["todos"].parsed != todosBox {
		t.Fatal("parsed value should be retained")
	}
	eq(t, view.Closed(), true)
	eq(t, view.Invalid(), false)
	eq(t, view.Refresh(), true)
	eq(t, view.Refresh(), false)
	if view.Settle(finalText) != view {
		t.Fatal("re-settle")
	}
	expectSealedPanic(t, func() { view.Append(" ") })
}

func TestSettleLeavesContainersUnparsed(t *testing.T) {
	view := streamed(`{"items":`, `[1,2]}`)
	parses := countParses(t)
	if view.Settle(`{"items":[1,2]}`) != view {
		t.Fatal("settle")
	}
	eq(t, view.Keys(), []string{"items"})
	eq(t, view.Has("items"), true)
	eq(t, view.Complete("items"), true)
	eq(t, len(*parses), 0)
	eq(t, v(view.Value("items")), []any{1.0, 2.0})
	eq(t, *parses, []string{"[1,2]"})
}

func TestSettleUsesFinalText(t *testing.T) {
	for _, c := range []struct {
		label     string
		tail      []string
		finalText string
		before    string
		after     string
	}{
		{"same-length conflicting text", []string{`x"}`}, `{"a":"y"}`, "x", "y"},
		{"missing deltas", []string{"x"}, `{"a":"xy"}`, "x", "xy"},
		{"duplicate deltas", []string{"x", `x"}`}, `{"a":"x"}`, "xx", "x"},
	} {
		t.Run(c.label, func(t *testing.T) {
			view := NewPartialArguments()
			view.Append(`{"a":"`)
			eq(t, s(view.Text("a")), "")
			eq(t, s(view.TextPrefix("a", 1)), "")
			for _, chunk := range c.tail {
				view.Append(chunk)
			}
			eq(t, s(view.Text("a")), c.before)
			original := streamed(append([]string{`{"a":"`}, c.tail...)...)
			settled := view.Settle(c.finalText)
			if settled == view {
				t.Fatal("expected a new view")
			}
			if !settled.Equal(PartialArgumentsFromText(c.finalText)) {
				t.Fatal("settled != fromText")
			}
			eq(t, s(settled.Text("a")), c.after)
			eq(t, n(settled.StringLength("a", nil)), len(c.after))
			eq(t, settled.Closed(), true)
			eq(t, settled.Refresh(), false)
			if !view.Equal(original) {
				t.Fatal("view changed")
			}
			eq(t, s(view.Text("a")), c.before)
			eq(t, view.Refresh(), true)
			eq(t, view.Refresh(), false)
			view.Append(" ")
			expectSealedPanic(t, func() { settled.Append(" ") })
		})
	}
}

func TestSettleDropsInvalidReaderCache(t *testing.T) {
	view := streamed(`{"a":"ab\q"}`)
	eq(t, s(view.Text("a")), "ab")
	eq(t, view.Invalid(), true)
	settled := view.Settle(`{"a":"ab\n"}`)
	if settled == view {
		t.Fatal("expected a new view")
	}
	eq(t, s(settled.Text("a")), "ab\n")
	eq(t, settled.Complete("a"), true)
	eq(t, settled.Invalid(), false)
	eq(t, s(view.Text("a")), "ab")
	eq(t, view.Invalid(), true)
}

func TestSettleEmptyAndObjectBacked(t *testing.T) {
	empty := streamed("", "")
	if empty.Settle("") != empty {
		t.Fatal("settle empty")
	}
	eq(t, empty.Closed(), true)
	eq(t, empty.Keys(), []string{})
	if !empty.Equal(PartialArgumentsFromText("")) {
		t.Fatal("empty != fromText('')")
	}
	expectSealedPanic(t, func() { empty.Append("{}") })
	object := PartialArgumentsFromObject(map[string]any{"a": "old"})
	settled := object.Settle(`{"a":"new"}`)
	if settled == object {
		t.Fatal("expected new view")
	}
	eq(t, s(settled.Text("a")), "new")
	eq(t, s(object.Text("a")), "old")
}

// --- structural equality ---

func TestEqualBySourceAlone(t *testing.T) {
	for _, text := range append(append([]string{}, closedTexts...), invalidTexts...) {
		read := PartialArgumentsFromText(text)
		snapshotOf(read, nil)
		fresh := PartialArgumentsFromText(text)
		if !read.Equal(fresh) || !fresh.Equal(read) {
			t.Fatalf("read != fresh for %s", text)
		}
		eager := NewPartialArguments()
		snapshotOf(eager, fresh.Keys())
		eager.Append(text)
		untouched := NewPartialArguments()
		untouched.Append(text)
		if !eager.Equal(untouched) {
			t.Fatalf("eager != untouched for %s", text)
		}
	}
	object := map[string]any{"file_path": "src/a.ts", "n": 1.0}
	readObject := PartialArgumentsFromObject(object)
	snapshotOf(readObject, nil)
	if !readObject.Equal(PartialArgumentsFromObject(object)) {
		t.Fatal("object views differ")
	}
}

func TestStreamingDiffersFromSealed(t *testing.T) {
	text := `{"file_path":"src/a.ts","content":"a\nb","n":1,"todos":[{"content":"x"}]}`
	sealed := PartialArgumentsFromText(text)
	streaming := streamed(slicesOf(text, seededSizes(3))...)
	if streaming.Equal(sealed) {
		t.Fatal("streaming should differ")
	}
	answers := snapshotOf(streaming, nil)
	eq(t, answers.Closed, true)
	eq(t, answers, snapshotOf(sealed, nil))
}

func TestDifferentSources(t *testing.T) {
	if PartialArgumentsFromText(`{"a":1}`).Equal(PartialArgumentsFromText(`{"a":2}`)) ||
		PartialArgumentsFromText(`{"a":1}`).Equal(PartialArgumentsFromText(`{"a":1} `)) ||
		PartialArgumentsFromObject(map[string]any{"a": 1.0}).Equal(PartialArgumentsFromObject(map[string]any{"a": 2.0})) ||
		PartialArgumentsFromText(`{}`).Equal(EmptyPartialArguments) {
		t.Fatal("different sources compared equal")
	}
}

// --- streaming readers ---

func TestStreamingReaderStates(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"file_path":"ab`)
	eq(t, view.Keys(), []string{"file_path"})
	eq(t, view.Has("file_path"), true)
	eq(t, view.Complete("file_path"), false)
	eq(t, n(view.StringLength("file_path", nil)), 2)
	eq(t, s(view.Text("file_path")), "ab")
	eq(t, v(view.Value("file_path")), undefinedValue{})

	view.Append(`","content":"xy`)
	eq(t, view.Complete("file_path"), true)
	eq(t, s(view.Text("file_path")), "ab")
	eq(t, view.Complete("content"), false)
	eq(t, n(view.StringLength("content", nil)), 2)
	eq(t, s(view.Text("content")), "xy")

	view.Append(`","n":12`)
	eq(t, view.Keys(), []string{"file_path", "content", "n"})
	eq(t, view.Has("n"), true)
	eq(t, view.Complete("n"), false)
	eq(t, v(view.Value("n")), undefinedValue{})
	eq(t, n(view.StringLength("n", nil)), undefinedValue{})
	eq(t, s(view.Text("n")), undef)

	view.Append("}")
	eq(t, view.Complete("n"), true)
	eq(t, v(view.Value("n")), 12.0)
	eq(t, view.Has("missing"), false)
	eq(t, view.Complete("missing"), false)
	eq(t, n(view.StringLength("missing", nil)), undefinedValue{})
	eq(t, s(view.Text("missing")), undef)
	eq(t, v(view.Value("missing")), undefinedValue{})
	eq(t, view.Invalid(), false)
}

func TestFinishedObjectFields(t *testing.T) {
	view := streamed(`{"file_path":"src/a.ts","content":"hello","n":1,"o":{"file_path":"inner"},"a":[1,2]}`)
	eq(t, view.Keys(), []string{"file_path", "content", "n", "o", "a"})
	eq(t, s(view.Text("file_path")), "src/a.ts")
	eq(t, n(view.StringLength("file_path", nil)), 8)
	eq(t, n(view.StringLength("content", nil)), 5)
	eq(t, v(view.Value("n")), 1.0)
	eq(t, v(view.Value("o")), map[string]any{"file_path": "inner"})
	eq(t, v(view.Value("a")), []any{1.0, 2.0})
	eq(t, s(view.Text("o")), undef)
	eq(t, v(view.Value("file_path")), undefinedValue{})
	for _, key := range view.Keys() {
		eq(t, view.Complete(key), true)
	}
	eq(t, view.Invalid(), false)
}

func TestProtoKeysOrdinary(t *testing.T) {
	flat := streamed(`{"__proto__":"x","constructor":"c","a":1}`)
	eq(t, flat.Keys(), []string{"__proto__", "constructor", "a"})
	eq(t, flat.Has("__proto__"), true)
	eq(t, s(flat.Text("__proto__")), "x")
	eq(t, s(flat.Text("constructor")), "c")
	eq(t, v(flat.Value("a")), 1.0)
	nested := streamed(`{"__proto__":{"polluted":true}}`)
	eq(t, nested.Keys(), []string{"__proto__"})
	eq(t, v(nested.Value("__proto__")), map[string]any{"polluted": true})
}

func TestScalarDelimiters(t *testing.T) {
	byComma := streamed(`{"n":12.5,"b":true,"z":null,"file_path":"p"}`)
	eq(t, v(byComma.Value("n")), 12.5)
	eq(t, v(byComma.Value("b")), true)
	eq(t, v(byComma.Value("z")), nil)
	eq(t, byComma.Has("z"), true)
	eq(t, byComma.Complete("z"), true)
	eq(t, s(byComma.Text("file_path")), "p")

	byBrace := streamed(`{"file_path":"p","n":-1e3}`)
	eq(t, v(byBrace.Value("n")), -1000.0)
	eq(t, byBrace.Invalid(), false)

	byWhitespace := streamed("{\"n\":1 ,\"file_path\":\"p\",\"m\":false\n}")
	eq(t, v(byWhitespace.Value("n")), 1.0)
	eq(t, v(byWhitespace.Value("m")), false)
	eq(t, byWhitespace.Invalid(), false)
	eq(t, v(streamed(`{"n":1 }`).Value("n")), 1.0)
}

func TestScalarHeldOpen(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"n":12`)
	eq(t, view.Has("n"), true)
	eq(t, view.Complete("n"), false)
	eq(t, v(view.Value("n")), undefinedValue{})
	view.Append(".5")
	eq(t, v(view.Value("n")), undefinedValue{})
	view.Append(",")
	eq(t, view.Complete("n"), true)
	eq(t, v(view.Value("n")), 12.5)
	view.Append(`"t":tru`)
	eq(t, v(view.Value("t")), undefinedValue{})
	view.Append("e}")
	eq(t, v(view.Value("t")), true)
	eq(t, view.Invalid(), false)
}

func TestNestedValueBrackets(t *testing.T) {
	todos := jsonParse(t, `[{"content":"x}"},{"content":"]\"\\"},[[]],{"deep":{"a":[1,{"b":"}"}]}}]`)
	view := NewPartialArguments()
	view.Append(`{"todos":[{"content":"x}"},{"content":"]\"\\"},[[]],{"deep":{"a":[1,{"b":"}"}]}}`)
	eq(t, view.Has("todos"), true)
	eq(t, view.Complete("todos"), false)
	eq(t, v(view.Value("todos")), undefinedValue{})
	eq(t, view.Has("content"), false)
	view.Append("]")
	eq(t, view.Complete("todos"), true)
	eq(t, v(view.Value("todos")), todos)
	view.Append(`,"file_path":"y"}`)
	eq(t, view.Keys(), []string{"todos", "file_path"})
	eq(t, s(view.Text("file_path")), "y")
	eq(t, view.Invalid(), false)
}

func TestEscapedStringLengthAndText(t *testing.T) {
	view := streamed(`{"skip":"a\"}{b\\","file_path":"x"}`)
	eq(t, n(view.StringLength("skip", nil)), 6)
	eq(t, s(view.Text("skip")), `a"}{b\`)
	eq(t, s(view.Text("file_path")), "x")
	eq(t, view.Invalid(), false)
}

// --- escapes ---

func TestSplitEscapesStayInField(t *testing.T) {
	for _, c := range [][4]string{
		{"odd backslash run", `{"command":"a\\`, `\"b","later":"ok"}`, `a\"b`},
		{"even backslash run", `{"command":"a\\`, `\\","later":"ok"}`, `a\\`},
		{"Unicode quote", `{"command":"a\u00`, `22b","later":"ok"}`, `a"b`},
	} {
		t.Run(c[0], func(t *testing.T) {
			view := NewPartialArguments()
			view.Append(c[1])
			eq(t, view.Keys(), []string{"command"})
			eq(t, view.Complete("command"), false)
			eq(t, view.Has("later"), false)
			view.Text("command")
			view.StringLength("command", nil)
			view.Append(c[2])
			eq(t, view.Keys(), []string{"command", "later"})
			eq(t, view.Complete("command"), true)
			eq(t, s(view.Text("command")), c[3])
			eq(t, n(view.StringLength("command", nil)), len(c[3]))
			eq(t, s(view.Text("later")), "ok")
			eq(t, view.Invalid(), false)
		})
	}
}

func TestEscapedNestedQuotesOneCharChunks(t *testing.T) {
	text := `{"items":["a\\\"b","a\\\\","\u0022"],"later":"ok"}`
	view := NewPartialArguments()
	for _, r := range text {
		view.Append(string(r))
		view.Keys()
	}
	eq(t, view.Keys(), []string{"items", "later"})
	eq(t, view.Complete("items"), true)
	eq(t, s(view.Text("later")), "ok")
	eq(t, v(view.Value("items")), []any{`a\"b`, `a\\`, `"`})
	eq(t, view.Invalid(), false)
}

func TestSimpleEscapes(t *testing.T) {
	view := streamed(`{"file_path":"\"\\\/\b\f\n\r\t"}`)
	eq(t, n(view.StringLength("file_path", nil)), 8)
	eq(t, s(view.Text("file_path")), "\"\\/\b\f\n\r\t")
}

func TestUnicodeEscapesEitherCase(t *testing.T) {
	view := streamed(`{"file_path":"\u4E2D\u00e9"}`)
	eq(t, n(view.StringLength("file_path", nil)), 2)
	eq(t, s(view.Text("file_path")), "中é")
}

func TestUnicodeEscapeSplitAcrossAppends(t *testing.T) {
	for _, chunks := range [][]string{{`{"file_path":"\u4e`, `2d"}`}, {`{"file_path":"\`, "u", "4", "e2", `d"}`}} {
		lazy := streamed(chunks...)
		eq(t, s(lazy.Text("file_path")), "中")
		eq(t, n(lazy.StringLength("file_path", nil)), 1)

		eager := NewPartialArguments()
		eq(t, s(eager.Text("file_path")), undef)
		for _, chunk := range chunks {
			appendAndRefresh(eager, chunk)
		}
		eq(t, s(eager.Text("file_path")), "中")
		eq(t, n(eager.StringLength("file_path", nil)), 1)
	}
}

func TestSurrogatePairEscapes(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"file_path":"\ud83d`)
	// DSH returns the lone surrogate '\ud83d'; Go strings carry U+FFFD.
	eq(t, s(view.Text("file_path")), "\uFFFD")
	eq(t, n(view.StringLength("file_path", nil)), 1)
	view.Append(`\ude00"}`)
	eq(t, s(view.Text("file_path")), "😀")
	eq(t, n(view.StringLength("file_path", nil)), 2)
	eq(t, n(PartialArgumentsFromText(`{"content":"\u00e9\ud83d\ude00"}`).StringLength("content", nil)), 3)
}

// --- lazy text reads ---

func TestLazyTextStreamedPrefix(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"file_path":"a\n\u4e2d\"x`)
	eq(t, s(view.Text("file_path")), "a\n中\"x")
	eq(t, n(view.StringLength("file_path", nil)), 5)
	view.Append(`y"}`)
	eq(t, s(view.Text("file_path")), "a\n中\"xy")
	eq(t, view.Complete("file_path"), true)
}

func TestInFlightEscapeDropped(t *testing.T) {
	for _, c := range [][3]string{
		{`{"file_path":"a\`, `n"}`, "a\n"},
		{`{"file_path":"a\u`, `4e2d"}`, "a中"},
		{`{"file_path":"a\u4e`, `2d"}`, "a中"},
	} {
		view := NewPartialArguments()
		view.Append(c[0])
		eq(t, s(view.Text("file_path")), "a")
		eq(t, n(view.StringLength("file_path", nil)), 1)
		view.Append(c[1])
		eq(t, s(view.Text("file_path")), c[2])
		eq(t, n(view.StringLength("file_path", nil)), utf16Length(c[2]))
		eq(t, view.Complete("file_path"), true)
	}
}

func TestClosedStringOneStep(t *testing.T) {
	view := PartialArgumentsFromText(`{"file_path":"a\n\u4e2d\ud83d\ude00"}`)
	eq(t, s(view.Text("file_path")), "a\n中😀")
	eq(t, s(view.Text("file_path")), "a\n中😀")
	eq(t, n(view.StringLength("file_path", nil)), 5)
}

func TestInvalidSimpleEscapePrefix(t *testing.T) {
	text := `{"file_path":"ab\q"}`
	lazy := PartialArgumentsFromText(text)
	eq(t, s(lazy.Text("file_path")), "ab")
	eq(t, n(lazy.StringLength("file_path", nil)), 2)
	eq(t, lazy.Invalid(), true)
	eq(t, lazy.Complete("file_path"), false)

	readBeforeKey := NewPartialArguments()
	eq(t, s(readBeforeKey.Text("file_path")), undef)
	eq(t, appendAndRefresh(readBeforeKey, text), true)
	eq(t, s(readBeforeKey.Text("file_path")), "ab")
	eq(t, n(readBeforeKey.StringLength("file_path", nil)), 2)

	readMidString := NewPartialArguments()
	readMidString.Append(`{"file_path":"a`)
	eq(t, s(readMidString.Text("file_path")), "a")
	eq(t, appendAndRefresh(readMidString, `b\q"}`), true)
	eq(t, s(readMidString.Text("file_path")), "ab")
	eq(t, n(readMidString.StringLength("file_path", nil)), 2)
	eq(t, readMidString.Invalid(), true)
}

func TestInvalidUnicodeEscapePrefix(t *testing.T) {
	lazy := PartialArgumentsFromText(`{"file_path":"ab\u12G4"}`)
	eq(t, lazy.Invalid(), false)
	eq(t, s(lazy.Text("file_path")), "ab")
	eq(t, lazy.Invalid(), true)
	eq(t, n(lazy.StringLength("file_path", nil)), 2)
	eq(t, lazy.Complete("file_path"), false)

	eager := NewPartialArguments()
	eq(t, s(eager.Text("file_path")), undef)
	eager.Append(`{"file_path":"ab\u12G4"}`)
	eq(t, eager.Invalid(), false)
	eq(t, s(eager.Text("file_path")), "ab")
	eq(t, eager.Invalid(), true)
	eq(t, n(eager.StringLength("file_path", nil)), 2)
}

// --- keys and whitespace ---

func TestEscapedKeys(t *testing.T) {
	view := streamed(`{"file\u005fpath":"x","a\"b":"v"}`)
	eq(t, view.Keys(), []string{"file_path", `a"b`})
	eq(t, s(view.Text("file_path")), "x")
	eq(t, s(view.Text(`a"b`)), "v")
}

func TestWhitespaceAroundTokens(t *testing.T) {
	view := streamed(" \n{\t\"file_path\"\r:\n\"x\"\t,\r\"content\" : \"y\" ,\n\"n\" : 1 ,\t\"o\" : { \"k\" : [ 1 ] } \n}\r\n")
	eq(t, view.Keys(), []string{"file_path", "content", "n", "o"})
	eq(t, s(view.Text("file_path")), "x")
	eq(t, s(view.Text("content")), "y")
	eq(t, v(view.Value("n")), 1.0)
	eq(t, v(view.Value("o")), map[string]any{"k": []any{1.0}})
	eq(t, view.Invalid(), false)
}

func TestTrailingTextAfterClose(t *testing.T) {
	for _, text := range []string{"{}", "{ \n}", "{\"a\":1} \n\t\r", ""} {
		view := PartialArgumentsFromText(text)
		eq(t, view.Invalid(), false)
		eq(t, view.Has("b"), false)
	}
	eq(t, PartialArgumentsFromText("{} x").Invalid(), true)
	eq(t, PartialArgumentsFromText(`{"file_path":"x"}}`).Invalid(), true)
	eq(t, s(PartialArgumentsFromText(`{"file_path":"x"}}`).Text("file_path")), "x")
}

func TestStreamingClosed(t *testing.T) {
	view := NewPartialArguments()
	eq(t, view.Closed(), false)
	view.Append(`{"a":1,"b":"x`)
	eq(t, view.Closed(), false)
	view.Append(`"}`)
	eq(t, view.Closed(), true)
	view.Append(" \n")
	eq(t, view.Closed(), true)
	eq(t, view.Invalid(), false)
	eq(t, streamed("{}").Closed(), true)

	broken := NewPartialArguments()
	broken.Append(`{"a":tru`)
	eq(t, broken.Closed(), false)
	broken.Append("}")
	eq(t, broken.Closed(), true)
	eq(t, broken.Invalid(), false)
	eq(t, v(broken.Value("a")), undefinedValue{})
	eq(t, broken.Invalid(), true)
}

func TestRepeatedKeyReplaces(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"file_path":"a",`)
	eq(t, s(view.Text("file_path")), "a")
	view.Append(`"file_path":"`)
	eq(t, view.Keys(), []string{"file_path"})
	eq(t, s(view.Text("file_path")), "")
	eq(t, view.Complete("file_path"), false)
	view.Append(`bc",`)
	eq(t, s(view.Text("file_path")), "bc")
	view.Append(`"file_path":[1],`)
	eq(t, v(view.Value("file_path")), []any{1.0})
	eq(t, s(view.Text("file_path")), undef)
	eq(t, n(view.StringLength("file_path", nil)), undefinedValue{})
	view.Append(`"file_path":"d"}`)
	eq(t, s(view.Text("file_path")), "d")
	eq(t, v(view.Value("file_path")), undefinedValue{})
	eq(t, view.Keys(), []string{"file_path"})
	eq(t, view.Invalid(), false)
}

// --- fragmentation ---

func allTexts() []string {
	return append(append([]string{}, closedTexts...), invalidTexts...)
}

func TestFragmentationAnswersSame(t *testing.T) {
	for _, text := range allTexts() {
		expected := snapshotOf(PartialArgumentsFromText(text), nil)
		chunkings := [][]string{strings.Split(text, "")}
		for seed := uint32(1); seed <= 8; seed++ {
			chunkings = append(chunkings, slicesOf(text, seededSizes(seed)))
		}
		for _, chunks := range chunkings {
			eager := NewPartialArguments()
			snapshotOf(eager, expected.Keys)
			for _, chunk := range chunks {
				appendAndRefresh(eager, chunk)
			}
			eq(t, snapshotOf(eager, expected.Keys), expected)
			eq(t, snapshotOf(streamed(chunks...), nil), expected)
		}
	}
}

func TestFirstReadAtAnyBoundary(t *testing.T) {
	for _, text := range allTexts() {
		expected := snapshotOf(PartialArgumentsFromText(text), nil)
		for cut := 0; cut <= len(text); cut++ {
			view := NewPartialArguments()
			view.Append(text[:cut])
			midway := snapshotOf(view, expected.Keys)
			for _, field := range midway.Fields {
				if field.Text != undef {
					eq(t, field.Length, utf16Length(field.Text))
					units := utf16.Encode([]rune(field.Text))
					eq(t, field.Prefix, string(utf16.Decode(units[:min(4, len(units))])))
					eq(t, field.Exceeds, len(units) > 4)
				}
			}
			view.Append(text[cut:])
			eq(t, snapshotOf(view, expected.Keys), expected)
		}
	}
}

// --- change detection ---

func TestSealedRefreshPublishesCompletionError(t *testing.T) {
	view := streamed(`{"a":"ab"`)
	eq(t, view.Complete("a"), true)
	eq(t, s(view.Text("a")), "ab")
	view.Append(`,"a":"ab\q"}`)
	view.Settle(`{"a":"ab","a":"ab\q"}`)
	eq(t, view.Refresh(), true)
	eq(t, view.Complete("a"), false)
	eq(t, s(view.Text("a")), "ab")
	eq(t, view.Refresh(), false)
}

func TestNoChangeUntilRead(t *testing.T) {
	view := NewPartialArguments()
	eq(t, appendAndRefresh(view, `{"file_path":"src/a.ts","n":1,`), false)
	eq(t, appendAndRefresh(view, `"todos":[1]}`), false)
	eq(t, view.Keys(), []string{"file_path", "n", "todos"})
	eq(t, s(view.Text("file_path")), "src/a.ts")
	eq(t, v(view.Value("todos")), []any{1.0})
}

func TestLengthStepChanges(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"content":"`)
	eq(t, n(view.StringLength("content", step(1024))), 0)
	eq(t, appendAndRefresh(view, "a"), true)
	eq(t, appendAndRefresh(view, strings.Repeat("a", 1022)), false)
	eq(t, appendAndRefresh(view, "a"), false)
	eq(t, n(view.StringLength("content", step(1024))), 1024)
	eq(t, appendAndRefresh(view, "a"), true)
	eq(t, appendAndRefresh(view, strings.Repeat("a", 1023)), false)
	eq(t, appendAndRefresh(view, "a"), true)
	eq(t, n(view.StringLength("content", step(1024))), 2049)
	eq(t, appendAndRefresh(view, `"}`), false)
}

func TestStepFloor(t *testing.T) {
	perCharacter := NewPartialArguments()
	perCharacter.Append(`{"c":"`)
	perCharacter.StringLength("c", nil)
	perCharacter.StringLength("c", &LengthReadOptions{})
	perCharacter.StringLength("c", step(0))
	for _, c := range []string{"a", "b", "c"} {
		eq(t, appendAndRefresh(perCharacter, c), true)
	}
	byTwo := NewPartialArguments()
	byTwo.Append(`{"c":"`)
	byTwo.StringLength("c", step(2.9))
	eq(t, appendAndRefresh(byTwo, "a"), true)
	eq(t, appendAndRefresh(byTwo, "b"), false)
	eq(t, appendAndRefresh(byTwo, "c"), true)
	eq(t, appendAndRefresh(byTwo, "d"), false)
}

func TestTextReadEveryCharacter(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"description":"`)
	eq(t, s(view.Text("description")), "")
	for _, c := range []string{"h", "e", "l", "l", "o"} {
		eq(t, appendAndRefresh(view, c), true)
	}
	eq(t, appendAndRefresh(view, `\`), false)
	eq(t, appendAndRefresh(view, "n"), true)
	eq(t, appendAndRefresh(view, `"`), false)
	eq(t, appendAndRefresh(view, `,"n":1}`), false)
	eq(t, s(view.Text("description")), "hello\n")
}

func TestBoundedPrefixStops(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"command":"`)
	eq(t, s(view.TextPrefix("command", 4)), "")
	eq(t, appendAndRefresh(view, "ab"), true)
	eq(t, appendAndRefresh(view, "cd"), true)
	eq(t, s(view.TextPrefix("command", 4)), "abcd")
	eq(t, appendAndRefresh(view, "ef"), false)
	eq(t, s(view.TextPrefix("command", 4)), "abcd")
	eq(t, view.StringExceeds("command", 4), true)
	eq(t, s(view.Text("command")), "abcdef")
}

func TestDeferredFragmentsAtPublication(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"content":"`)
	eq(t, n(view.StringLength("content", step(4))), 0)
	view.Append("ab")
	view.Append("cd")
	eq(t, view.Refresh(), true)
	eq(t, n(view.StringLength("content", step(4))), 4)
	eq(t, view.Refresh(), false)
	view.Append("ef")
	eq(t, view.Refresh(), true)
	view.Append("gh")
	eq(t, view.Refresh(), false)
	eq(t, n(view.StringLength("content", step(4))), 8)
}

func TestBoundedPrefixesAcrossEscapes(t *testing.T) {
	eq(t, s(PartialArgumentsFromText(`{"command":"\u4e2d tail"}`).TextPrefix("command", 1)), "中")
	eq(t, s(EmptyPartialArguments.TextPrefix("missing", 4)), undef)
	// DSH: 'a\n中\ud83d' (lone high surrogate); Go: U+FFFD.
	eq(t, s(PartialArgumentsFromText(`{"command":"a\n\u4e2d😀z"}`).TextPrefix("command", 4)), "a\n中\uFFFD")
	object := PartialArgumentsFromObject(map[string]any{"command": "abcdef"})
	eq(t, s(object.TextPrefix("command", 3)), "abc")
	eq(t, object.StringExceeds("command", 3), true)
	eq(t, object.StringExceeds("command", 6), false)
	number := PartialArgumentsFromObject(map[string]any{"command": 1.0})
	eq(t, s(number.TextPrefix("command", 3)), undef)
	eq(t, number.StringExceeds("command", 3), false)
}

func TestBoundedReadsThroughSplitEscapes(t *testing.T) {
	view := NewPartialArguments()
	type obs struct {
		prefix  string
		exceeds bool
	}
	observe := func() obs {
		return obs{s(view.TextPrefix("command", 1)), view.StringExceeds("command", 1)}
	}
	eq(t, observe(), obs{undef, false})
	for _, c := range []struct {
		fragment string
		want     obs
		changed  bool
	}{
		{`{"command":"\ud83`, obs{"", false}, true},
		{"d", obs{"\uFFFD", false}, true},
		{`\ude`, obs{"\uFFFD", false}, false},
		{"00", obs{"\uFFFD", true}, true},
		{`x"`, obs{"\uFFFD", true}, false},
		{`,"command":"`, obs{"", false}, true},
		{`\u4e`, obs{"", false}, false},
		{"2d", obs{"中", false}, true},
		{`x"`, obs{"中", true}, true},
		{`,"command":0}`, obs{undef, false}, true},
	} {
		view.Append(c.fragment)
		eq(t, observe(), c.want)
		eq(t, view.Refresh(), c.changed)
		eq(t, view.Refresh(), false)
	}
}

func TestHasReadAtFieldBegin(t *testing.T) {
	view := NewPartialArguments()
	eq(t, view.Has("x"), false)
	eq(t, view.Has("y"), false)
	eq(t, appendAndRefresh(view, `{"a":1,"x"`), false)
	eq(t, appendAndRefresh(view, ":"), false)
	eq(t, appendAndRefresh(view, `"`), true)
	eq(t, appendAndRefresh(view, `v","y":`), false)
	eq(t, appendAndRefresh(view, "1"), true)
	eq(t, appendAndRefresh(view, "}"), false)
}

func TestCompleteReadChanges(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"file_path":"a`)
	eq(t, view.Complete("file_path"), false)
	eq(t, view.Complete("todos"), false)
	eq(t, appendAndRefresh(view, "b"), false)
	eq(t, appendAndRefresh(view, `"`), true)
	eq(t, appendAndRefresh(view, `,"todos":[1,`), false)
	eq(t, appendAndRefresh(view, "2]"), true)
	eq(t, appendAndRefresh(view, "}"), false)
}

func TestValueReadChanges(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"todos":`)
	eq(t, v(view.Value("todos")), undefinedValue{})
	eq(t, appendAndRefresh(view, `[{"content":"x"`), false)
	eq(t, appendAndRefresh(view, "}"), false)
	eq(t, appendAndRefresh(view, "]"), true)
	eq(t, v(view.Value("todos")), []any{map[string]any{"content": "x"}})
	eq(t, appendAndRefresh(view, "}"), false)
}

func TestKeysReadChanges(t *testing.T) {
	view := NewPartialArguments()
	eq(t, view.Keys(), []string{})
	eq(t, appendAndRefresh(view, `{"":"x"`), true)
	eq(t, appendAndRefresh(view, `,"":"y"`), false)
	eq(t, appendAndRefresh(view, `,"b"`), false)
	eq(t, appendAndRefresh(view, ":1"), true)
	eq(t, view.Keys(), []string{"", "b"})
}

func TestClosedReadChanges(t *testing.T) {
	view := NewPartialArguments()
	eq(t, view.Closed(), false)
	eq(t, appendAndRefresh(view, `{"a":1,"b":"x"`), false)
	eq(t, appendAndRefresh(view, "}"), true)
	eq(t, appendAndRefresh(view, " "), false)

	broken := NewPartialArguments()
	eq(t, broken.Closed(), false)
	eq(t, appendAndRefresh(broken, `{"a":`), false)
	eq(t, appendAndRefresh(broken, "]"), true)
	eq(t, broken.Closed(), true)
	eq(t, broken.Invalid(), true)
	eq(t, appendAndRefresh(broken, "}"), false)
}

func TestTextChangePendingUntilRefresh(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"a":"`)
	eq(t, s(view.Text("a")), "")
	view.Append("xy")
	eq(t, s(view.Text("a")), "xy")
	eq(t, view.Refresh(), true)
	eq(t, view.Refresh(), false)
	view.Append("z")
	eq(t, s(view.Text("a")), "xyz")
	eq(t, view.Refresh(), true)
	eq(t, view.Refresh(), false)
}

func TestSeveralReadersSameField(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"command":"ab`)
	type obs struct {
		text, prefix string
		exceeds      bool
	}
	observe := func() obs {
		return obs{s(view.Text("command")), s(view.TextPrefix("command", 3)), view.StringExceeds("command", 3)}
	}
	eq(t, observe(), obs{"ab", "ab", false})
	view.Append("cd")
	eq(t, observe(), obs{"abcd", "abc", true})
	eq(t, n(view.StringLength("command", step(4))), 4)
	eq(t, view.Refresh(), true)
	eq(t, view.Refresh(), false)
	view.Append("e")
	eq(t, observe(), obs{"abcde", "abc", true})
	eq(t, n(view.StringLength("command", step(4))), 5)
	eq(t, view.Refresh(), true)
	eq(t, view.Refresh(), false)
}

func TestLengthObservationsIndependent(t *testing.T) {
	view := NewPartialArguments()
	view.Append(`{"content":"a`)
	observe := func() []any {
		return []any{
			n(view.StringLength("content", step(4))),
			n(view.StringLength("content", &LengthReadOptions{Step: 4, Offset: 2})),
			n(view.StringLength("content", step(8))),
		}
	}
	eq(t, observe(), []any{1, 1, 1})
	for _, c := range []struct {
		fragment string
		length   int
		changed  bool
	}{{"b", 2, false}, {"c", 3, true}, {"d", 4, false}, {"e", 5, true}, {"fgh", 8, true}, {"i", 9, true}} {
		view.Append(c.fragment)
		eq(t, observe(), []any{c.length, c.length, c.length})
		eq(t, view.Refresh(), c.changed)
		eq(t, view.Refresh(), false)
	}
}

func TestIgnoresTextAfterStructuralFailure(t *testing.T) {
	view := NewPartialArguments()
	eq(t, view.Has("file_path"), false)
	eq(t, appendAndRefresh(view, `{"n":1,"b":}`), false)
	eq(t, view.Invalid(), true)
	eq(t, v(view.Value("n")), 1.0)
	eq(t, appendAndRefresh(view, `,"file_path":"x"}`), false)
	eq(t, view.Has("file_path"), false)
	eq(t, view.Invalid(), true)

	midString := NewPartialArguments()
	midString.Append(`{"file_path":"ab`)
	eq(t, s(midString.Text("file_path")), "ab")
	eq(t, appendAndRefresh(midString, `\q"}`), false)
	eq(t, midString.Invalid(), true)
	eq(t, s(midString.Text("file_path")), "ab")
	eq(t, n(midString.StringLength("file_path", nil)), 2)
	eq(t, midString.Complete("file_path"), false)
}

func TestWriteCallOracle(t *testing.T) {
	content := strings.Join([]string{
		`import { a } from "./a.ts"`,
		``,
		"export const x = `${a}\\n`\t// \"quoted\" and C:\\path",
		"bell \u0007 中文 😀",
		``,
	}, "\n")
	encoded, err := json.Marshal(map[string]any{"file_path": "src/a.ts", "content": content, "overwrite": true})
	if err != nil {
		t.Fatal(err)
	}
	// Restore DSH's field order (Go marshals map keys sorted) and JS escaping.
	var parts map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &parts)
	text := `{"file_path":` + string(parts["file_path"]) + `,"content":` + string(parts["content"]) + `,"overwrite":true}`
	if !strings.Contains(text, `\u0007`) {
		t.Fatal("expected a \\u0007 escape")
	}
	contentLength := utf16Length(content)

	view := NewPartialArguments()
	type obs struct {
		Path      string
		PathDone  bool
		Length    any
		Steps     any
		Overwrite any
	}
	observe := func() obs {
		length, ok := view.StringLength("content", step(64))
		steps := any(undefinedValue{})
		if ok {
			steps = int(math.Ceil(float64(length) / 64))
		}
		return obs{s(view.Text("file_path")), view.Complete("file_path"), n(length, ok), steps, v(view.Value("overwrite"))}
	}
	before := observe()
	eq(t, before, obs{undef, false, undefinedValue{}, undefinedValue{}, undefinedValue{}})

	// DSH slices every 3 UTF-16 units; Go fragments are UTF-8 strings, so a
	// slice never splits a surrogate pair (it extends to the whole rune).
	var chunks []string
	var current []rune
	units := 0
	for _, r := range text {
		current = append(current, r)
		units += utf16.RuneLen(r)
		if units >= 3 {
			chunks = append(chunks, string(current))
			current, units = nil, 0
		}
	}
	if len(current) > 0 {
		chunks = append(chunks, string(current))
	}
	reported := 0
	previousLength := 0
	for _, chunk := range chunks {
		view.Append(chunk)
		changed := view.Refresh()
		after := observe()
		expectChanged := after.Path != before.Path || after.PathDone != before.PathDone ||
			after.Steps != before.Steps || after.Overwrite != before.Overwrite
		eq(t, changed, expectChanged)
		if changed {
			reported++
		}
		if length, ok := after.Length.(int); ok {
			eq(t, after.PathDone, true)
			if length < previousLength {
				t.Fatalf("length went backwards")
			}
			previousLength = length
		}
		before = after
	}
	if reported == 0 || reported >= len(chunks)/2 {
		t.Fatalf("reported %d of %d", reported, len(chunks))
	}
	eq(t, before, obs{"src/a.ts", true, contentLength, int(math.Ceil(float64(contentLength) / 64)), true})
	eq(t, view.Complete("content"), true)
	eq(t, view.Keys(), []string{"file_path", "content", "overwrite"})
	eq(t, view.Invalid(), false)
}

// --- invalid text ---

func TestFreezesInvalid(t *testing.T) {
	for _, text := range []string{
		"x", "{1", `{"a":1,}`, `{"a":1, 2`, `{"a\q":1}`, `{"a" 1`, `{"a":}`, `{"a":,`, `{"a"::`,
		`{"a":]`, `{"a":"b" x`, `{"file_path":"x"}}`, `{"a":[}`, `{"a":{"b":[]]`, `{"a\u12G4":1}`, "{\"a\nb\":1}",
	} {
		eq(t, PartialArgumentsFromText(text).Invalid(), true)
		view := NewPartialArguments()
		eq(t, view.Has("later"), false)
		view.Append(text)
		eq(t, view.Invalid(), true)
		eq(t, view.Closed(), true)
		eq(t, appendAndRefresh(view, `,"later":"x"}`), false)
		eq(t, view.Has("later"), false)
	}
}

func TestIndexesLaterKeysBeforeValidating(t *testing.T) {
	for _, c := range []struct{ text, key, prefix string }{
		{`{"file_path":"ab\q","later":"x"}`, "file_path", "ab"},
		{`{"file_path":"ab\u12G4","later":"x"}`, "file_path", "ab"},
		{"{\"file_path\":\"ab\nc\",\"later\":\"x\"}", "file_path", "ab"},
		{`{"a":tru,"later":"x"}`, "a", undef},
		{`{"a":1.,"later":"x"}`, "a", undef},
		{`{"a":1. ,"later":"x"}`, "a", undef},
		{`{"a":[tru],"later":"x"}`, "a", undef},
		{`{"a":{"b":"\q"},"later":"x"}`, "a", undef},
	} {
		view := PartialArgumentsFromText(c.text)
		eq(t, view.Keys(), []string{c.key, "later"})
		eq(t, view.Has(c.key), true)
		eq(t, view.Complete(c.key), true)
		eq(t, view.Has("later"), true)
		eq(t, view.Invalid(), false)
		eq(t, s(view.Text("later")), "x")
		eq(t, view.Invalid(), false)
		if c.prefix == undef {
			eq(t, v(view.Value(c.key)), undefinedValue{})
		} else {
			eq(t, s(view.Text(c.key)), c.prefix)
			eq(t, n(view.StringLength(c.key, nil)), len(c.prefix))
		}
		eq(t, view.Invalid(), true)
		eq(t, view.Complete(c.key), false)
		eq(t, s(view.Text("later")), "x")
	}
}

func TestOuterObjectStaysOpenAfterInvalidContents(t *testing.T) {
	for _, c := range [][2]string{{`{"bad":"ab\q",`, "ab"}, {`{"bad":[tru],`, undef}} {
		view := streamed(c[0])
		eq(t, view.Closed(), false)
		eq(t, view.Has("later"), false)
		eq(t, view.Invalid(), false)
		if c[1] == undef {
			eq(t, v(view.Value("bad")), undefinedValue{})
		} else {
			eq(t, s(view.Text("bad")), c[1])
		}
		eq(t, view.Invalid(), true)
		eq(t, view.Closed(), false)
		eq(t, view.Refresh(), false)

		view.Append(`"later":"ok"`)
		eq(t, view.Refresh(), true)
		eq(t, view.Keys(), []string{"bad", "later"})
		eq(t, s(view.Text("later")), "ok")
		eq(t, view.Invalid(), true)
		eq(t, view.Closed(), false)
		view.Append("}")
		eq(t, view.Refresh(), true)
		eq(t, view.Closed(), true)
		eq(t, view.Refresh(), false)
	}
}

func TestIncompleteUnicodeEscapeInClosedString(t *testing.T) {
	view := PartialArgumentsFromText(`{"a":"\u12"}`)
	eq(t, view.Complete("a"), true)
	eq(t, view.Invalid(), false)
	eq(t, s(view.Text("a")), "")
	eq(t, view.Invalid(), true)
	eq(t, view.Complete("a"), false)
}

func TestNestedUnescapedNewline(t *testing.T) {
	view := PartialArgumentsFromText("{\"a\":{\"b\":\"x\ny\"},\"later\":1}")
	eq(t, view.Keys(), []string{"a", "later"})
	eq(t, view.Complete("a"), true)
	eq(t, view.Invalid(), false)
	eq(t, v(view.Value("a")), undefinedValue{})
	eq(t, view.Invalid(), true)
	eq(t, view.Complete("a"), false)
	eq(t, v(view.Value("later")), 1.0)
}

func TestLengthOnlyReadFindsMalformedEscapes(t *testing.T) {
	view := PartialArgumentsFromText(`{"content":"ab\q","later":1}`)
	eq(t, view.Complete("content"), true)
	eq(t, view.Invalid(), false)
	eq(t, n(view.StringLength("content", nil)), 2)
	eq(t, view.Invalid(), true)
	eq(t, view.Complete("content"), false)
	eq(t, v(view.Value("later")), 1.0)
}

func TestMalformedContainerCached(t *testing.T) {
	view := PartialArgumentsFromText(`{"bad":[tru],"good":[1]}`)
	parses := countParses(t)
	eq(t, view.Keys(), []string{"bad", "good"})
	eq(t, view.Has("bad"), true)
	eq(t, view.Complete("bad"), true)
	eq(t, view.Complete("good"), true)
	eq(t, view.Invalid(), false)
	eq(t, len(*parses), 0)
	eq(t, v(view.Value("bad")), undefinedValue{})
	eq(t, *parses, []string{"[tru]"})
	eq(t, v(view.Value("bad")), undefinedValue{})
	eq(t, view.Complete("bad"), false)
	eq(t, view.Invalid(), true)
	eq(t, len(*parses), 1)
	eq(t, v(view.Value("good")), []any{1.0})
	box := view.entries["good"].parsed
	v(view.Value("good"))
	if view.entries["good"].parsed != box {
		t.Fatal("good value should be cached")
	}
	eq(t, len(*parses), 2)
}

func TestStopsAtFirstInvalidCharacter(t *testing.T) {
	view := PartialArgumentsFromText(`{"a" 1,"file_path":"x"}`)
	eq(t, view.Invalid(), true)
	eq(t, view.Keys(), []string{})
	eq(t, view.Has("file_path"), false)
}
