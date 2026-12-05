// Port of the structured-clone coverage demanded by DSH
// packages/experimental/environment/tests/protocol.spec.ts and
// daemon.spec.ts: values DSH copies with `node:v8` must encode to the same
// bytes here, so the wire stays byte-identical to DSH's.
//
// The golden file testdata/structured-clone.json holds `v8.serialize`
// encodings produced by Node's own encoder (see PARITY.md for the generator),
// so these assertions compare against V8 rather than against this
// implementation.

package environment

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func loadGoldens(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "structured-clone.json"))
	if err != nil {
		t.Fatalf("read goldens: %v", err)
	}
	var goldens map[string]string
	if err := json.Unmarshal(data, &goldens); err != nil {
		t.Fatalf("decode goldens: %v", err)
	}
	return goldens
}

// undefinedMember is `{ a: undefined }`, which a JSON object cannot hold.
func undefinedMember() *Object {
	object := NewObject("a", sf.Undefined)
	return object
}

// goldenValues rebuilds each golden's JavaScript value in Go.
func goldenValues(t *testing.T) map[string]Value {
	t.Helper()
	return map[string]Value{
		"undefined":       sf.Undefined,
		"null":            nil,
		"true":            true,
		"false":           false,
		"zero":            float64(0),
		"one":             float64(1),
		"negativeOne":     float64(-1),
		"int32Max":        float64(math.MaxInt32),
		"int32Min":        float64(math.MinInt32),
		"beyondInt32":     float64(2147483648),
		"huge":            float64(9007199254740991),
		"negativeZero":    math.Copysign(0, -1),
		"fraction":        1.5,
		"emptyString":     "",
		"ascii":           "ab",
		"latin1":          "é",
		"cjk":             "中",
		"emoji":           "😀",
		"mixed":           "a中b",
		"emptyArray":      []Value{},
		"array":           []Value{float64(1), float64(2)},
		"nested":          []Value{float64(1), []Value{float64(2), "x"}, nil, sf.Undefined},
		"emptyObject":     NewObject(),
		"object":          NewObject("a", float64(1), "b", "two"),
		"undefinedMember": undefinedMember(),
		"integerKeys":     NewObject("2", "b", "1", "a"),
		"bytes":           []byte{1, 2, 3},
		"date":            time.UnixMilli(1700000000000).UTC(),
		"regexp":          &RegExp{Source: "ab+c", Flags: "gi"},
		"map":             &MapValue{Entries: []MapEntry{{Key: "a", Value: float64(1)}, {Key: "b", Value: float64(2)}}},
		"set":             &SetValue{Values: []Value{float64(1), "two"}},
		"frame": NewObject(
			"type", "part", "id", float64(1), "reply", false, "size", float64(5), "data", []byte{1, 2},
		),
	}
}

func TestSerializeMatchesV8Bytes(t *testing.T) {
	goldens := loadGoldens(t)
	values := goldenValues(t)
	for name, want := range goldens {
		value, ok := values[name]
		if !ok {
			t.Fatalf("golden %q has no Go value", name)
		}
		encoded, err := Serialize(value)
		if err != nil {
			t.Fatalf("%s: serialize: %v", name, err)
		}
		if got := hex.EncodeToString(encoded); got != want {
			t.Fatalf("%s: encoded %s, want %s", name, got, want)
		}
	}
}

func TestDeserializeRebuildsValues(t *testing.T) {
	goldens := loadGoldens(t)
	for _, name := range []string{
		"undefined", "null", "true", "false", "zero", "one", "negativeOne", "beyondInt32",
		"fraction", "emptyString", "ascii", "latin1", "cjk", "emoji", "emptyArray", "array",
		"nested", "emptyObject", "object", "undefinedMember", "integerKeys", "bytes", "date",
		"regexp", "map", "set", "frame", "mixed", "cjk", "emoji",
	} {
		raw, err := hex.DecodeString(goldens[name])
		if err != nil {
			t.Fatalf("%s: bad golden: %v", name, err)
		}
		value, err := Deserialize(raw)
		if err != nil {
			t.Fatalf("%s: deserialize: %v", name, err)
		}
		// Re-encoding a decoded value reproduces the same bytes.
		again, err := Serialize(value)
		if err != nil {
			t.Fatalf("%s: re-serialize: %v", name, err)
		}
		if got := hex.EncodeToString(again); got != goldens[name] {
			t.Fatalf("%s: round trip produced %s, want %s", name, got, goldens[name])
		}
	}
}

func TestDeserializeDecodedValues(t *testing.T) {
	goldens := loadGoldens(t)
	decode := func(name string) Value {
		t.Helper()
		raw, err := hex.DecodeString(goldens[name])
		if err != nil {
			t.Fatalf("%s: bad golden: %v", name, err)
		}
		value, err := Deserialize(raw)
		if err != nil {
			t.Fatalf("%s: deserialize: %v", name, err)
		}
		return value
	}

	if !sf.IsUndefined(decode("undefined")) {
		t.Fatalf("undefined decoded to %#v", decode("undefined"))
	}
	if got := decode("null"); got != nil {
		t.Fatalf("null decoded to %#v", got)
	}
	if got := decode("latin1"); got != "é" {
		t.Fatalf("latin1 decoded to %#v", got)
	}
	if got := decode("emoji"); got != "😀" {
		t.Fatalf("emoji decoded to %#v", got)
	}
	if got := decode("date"); !got.(time.Time).Equal(time.UnixMilli(1700000000000)) {
		t.Fatalf("date decoded to %#v", got)
	}
	if got := decode("regexp"); got.(*RegExp).String() != "/ab+c/gi" {
		t.Fatalf("regexp decoded to %v", got)
	}
	if got := decode("bytes"); string(got.([]byte)) != "\x01\x02\x03" {
		t.Fatalf("bytes decoded to %#v", got)
	}
	if got := decode("integerKeys").(*Object); got.Keys()[0] != "1" || got.At("1") != "a" || got.At("2") != "b" {
		t.Fatalf("integerKeys decoded to %#v", got.Keys())
	}
	if got := decode("undefinedMember"); !sf.IsUndefined(got.(*Object).At("a")) {
		t.Fatalf("undefinedMember lost undefined")
	}
	entries := decode("map").(*MapValue).Entries
	if len(entries) != 2 || entries[0].Key != "a" || entries[1].Value != float64(2) {
		t.Fatalf("map decoded to %#v", entries)
	}
	if values := decode("set").(*SetValue).Values; len(values) != 2 || values[1] != "two" {
		t.Fatalf("set decoded to %#v", values)
	}
	if !math.Signbit(decode("negativeZero").(float64)) {
		t.Fatalf("negativeZero lost its sign")
	}
}

func TestSerializedHeaderIsVersionFifteen(t *testing.T) {
	encoded, err := Serialize(nil)
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	if len(encoded) != 3 || encoded[0] != 0xFF || encoded[1] != serializedHeaderVersion {
		t.Fatalf("header = %x", encoded)
	}
}

func TestDeserializeRejectsTruncatedInput(t *testing.T) {
	if _, err := Deserialize([]byte{0xFF, 0x0F, 'I'}); err == nil {
		t.Fatal("expected an error for a truncated varint")
	}
	if _, err := Deserialize([]byte{'I', 0x00}); err == nil {
		t.Fatal("expected an error for a missing version header")
	}
}

func TestSerializeRejectsUnsupportedValues(t *testing.T) {
	for _, value := range []Value{make(chan int), func() {}, struct{ Name string }{"x"}, complex(1, 2)} {
		if _, err := Serialize(value); err == nil {
			t.Fatalf("expected %T to fail serialization", value)
		}
	}
}

func TestSerializeRejectsCycles(t *testing.T) {
	object := NewObject("a", float64(1))
	array := []Value{object}
	object.Set("self", array)
	// The encoder recurses through the same object until the depth guard
	// stops it.
	if _, err := Serialize(object); err == nil {
		t.Fatal("expected a cyclic value to fail serialization")
	}
}

func TestErrorValueRoundTrip(t *testing.T) {
	// V8 keeps only a standard error's name (one tag byte), its message and
	// its stack.
	original := &ErrorValue{Name: "RangeError", Message: "boom", Stack: "RangeError: boom\n    at <anonymous>"}
	encoded, err := Serialize(original)
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	if want := "ff0f72" + "52" + "6d" + "2204626f6f6d" + "73"; len(encoded) < len(want) || hex.EncodeToString(encoded)[:len(want)] != want {
		t.Fatalf("encoded %x", encoded)
	}
	value, err := Deserialize(encoded)
	if err != nil {
		t.Fatalf("deserialize: %v", err)
	}
	failure, ok := value.(*ErrorValue)
	if !ok {
		t.Fatalf("decoded %T", value)
	}
	if failure.Name != "RangeError" || failure.Message != "boom" || failure.Stack != original.Stack {
		t.Fatalf("decoded %#v", failure)
	}
	// A custom name is not on the wire; only the standard classes have tags.
	custom, err := Serialize(&ErrorValue{Name: "Zzz", Message: "c"})
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	decoded, err := Deserialize(custom)
	if err != nil {
		t.Fatalf("deserialize: %v", err)
	}
	if got := decoded.(*ErrorValue); got.Name != "" || got.Message != "c" {
		t.Fatalf("decoded custom error %#v", got)
	}
}

func TestSparseArrayDecodes(t *testing.T) {
	// Node's `[,1]`: tag 'a', length 2, one index/value pair, then the
	// element count and the length.
	raw, err := hex.DecodeString("ff0f610249024902400102")
	if err != nil {
		t.Fatalf("bad hex: %v", err)
	}
	value, err := Deserialize(raw)
	if err != nil {
		t.Fatalf("deserialize: %v", err)
	}
	items := value.([]Value)
	if len(items) != 2 || !sf.IsUndefined(items[0]) || items[1] != float64(1) {
		t.Fatalf("decoded %#v", items)
	}
}
