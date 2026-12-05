// Go-only: a prepared extension field and the request body it lands in
// serialize byte for byte like DSH's `JSON.stringify`, at every nesting level:
// JavaScript own-key order (array-index keys ascending first), JSON.stringify's
// number shapes (`-0` -> `0`, `1e21` -> `1e+21`, an integer above 2^53, `0.1`,
// `1.5e-7`), its string escapes (no HTML escaping, `\u0001`, `\b\f\n\r`) and
// UTF-8 passthrough for non-ASCII keys.
//
// The two expected strings are the output of node v24.16.0 `JSON.stringify` on
// `JSON.parse(orderedFieldRequestJSON)` and on
// `{ model: 'deepseek-chat', stream: true, my_field: <that value> }`
// (recorded 2026-12-04), so the assertion is against the JS implementation
// itself, not against another Go encoder.

package deepseekllmapiextensions

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// orderedFieldRequestJSON is one extension field value as JSON text: layered
// objects, objects inside arrays, an object whose keys are array indices, a
// Unicode key, an astral character, every escape class and the number shapes.
const orderedFieldRequestJSON = `{"unicode_键":"välue é😀","nested":{"z":1,"a":{"deep":{"k2":[1,2,3],"k1":null,"k3":true}}},"items":[{"b":1,"a":2},[{"y":0,"x":-0}],-0,9007199254740993,1e21,0.1,1.5e-7],"num":-0,"big":12345678901234567890,"idx":{"10":"ten","2":"two","b":"B","a":"A"},"esc":"quote\"back\\slash\ttab\u0001ctl</t>é\b\f\n\r"}`

// orderedFieldJSON is JSON.stringify of that value.
const orderedFieldJSON = `{"unicode_键":"välue é😀","nested":{"z":1,"a":{"deep":{"k2":[1,2,3],"k1":null,"k3":true}}},"items":[{"b":1,"a":2},[{"y":0,"x":0}],0,9007199254740992,1e+21,0.1,1.5e-7],"num":0,"big":12345678901234567000,"idx":{"2":"two","10":"ten","b":"B","a":"A"},"esc":"quote\"back\\slash\ttab\u0001ctl</t>é\b\f\n\r"}`

// orderedBodyJSON is JSON.stringify of the merged request body the adapter
// writes for it.
const orderedBodyJSON = `{"model":"deepseek-chat","stream":true,"my_field":{"unicode_键":"välue é😀","nested":{"z":1,"a":{"deep":{"k2":[1,2,3],"k1":null,"k3":true}}},"items":[{"b":1,"a":2},[{"y":0,"x":0}],0,9007199254740992,1e+21,0.1,1.5e-7],"num":0,"big":12345678901234567000,"idx":{"2":"two","10":"ten","b":"B","a":"A"},"esc":"quote\"back\\slash\ttab\u0001ctl</t>é\b\f\n\r"}}`

// TestPreparedFieldSerializesLikeJSStringify pins the request bytes: an ordered
// field value is cloned as ordered session-format value, and both the
// session-format writer and the adapter's encoder produce JSON.stringify bytes.
func TestPreparedFieldSerializesLikeJSStringify(t *testing.T) {
	value := must[sf.Value](t)(sf.ParseJSON([]byte(orderedFieldRequestJSON)))
	root, registry, _ := harness(t)
	must[func()](t)(registry.Register(root, "my_field", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: value}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(DeepSeekLlmApiExtensionRequest{Signal: context.Background()}))
	field, ok := prepared.Fields["my_field"]
	if !ok {
		t.Fatal("field was omitted")
	}
	if got := sf.Stringify(field); got != orderedFieldJSON {
		t.Fatalf("JSON.stringify(field)\n got: %s\nwant: %s", got, orderedFieldJSON)
	}
	// The adapter writes the merged body as one ordered object (objectwriter +
	// jsJSON), which is this encoding.
	if got := fieldJSON(t, field); got != orderedFieldJSON {
		t.Fatalf("adapter field bytes\n got: %s\nwant: %s", got, orderedFieldJSON)
	}
	body := sf.NewObject("model", "deepseek-chat", "stream", true, "my_field", field)
	if got := sf.Stringify(body); got != orderedBodyJSON {
		t.Fatalf("JSON.stringify(body)\n got: %s\nwant: %s", got, orderedBodyJSON)
	}
	// jsJSON (the adapter's encoder) is encoding/json with HTML escaping off,
	// over the ordered object. json.Marshal would escape `<`/`>`/`&`, which
	// JSON.stringify does not.
	if got := fieldJSON(t, body); got != orderedBodyJSON {
		t.Fatalf("adapter body bytes\n got: %s\nwant: %s", got, orderedBodyJSON)
	}
}

// TestFieldNumbersFollowJSONStringify pins the number shapes a provider may hand
// over: `-0` and `0` are `0`, a non-finite number is `null` (not a dropped
// field), a float32 is its JS double, and a large number uses JS formatting.
func TestFieldNumbersFollowJSONStringify(t *testing.T) {
	value := sf.NewObject(
		"neg_zero", math.Copysign(0, -1),
		"zero", 0,
		"nan", math.NaN(),
		"inf", math.Inf(1),
		"ninf", math.Inf(-1),
		"f32", float32(0.1),
		"big_int", 1e21,
		"safe", float64(9007199254740993),
	)
	root, registry, _ := harness(t)
	must[func()](t)(registry.Register(root, "numbers", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: value}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(DeepSeekLlmApiExtensionRequest{Signal: context.Background()}))
	want := `{"neg_zero":0,"zero":0,"nan":null,"inf":null,"ninf":null,"f32":0.10000000149011612,"big_int":1e+21,"safe":9007199254740992}`
	if got := fieldJSON(t, prepared.Fields["numbers"]); got != want {
		t.Fatalf("numbers\n got: %s\nwant: %s", got, want)
	}
}

// TestMapFieldValueIsMaterializedInCanonicalKeyOrder covers the one value Go
// cannot order for the provider: a Go map carries no JavaScript own-key order,
// so the clone materializes it as an ordered object in session-format's
// canonical order (array-index keys ascending first, then UTF-16 code-unit
// order) - deterministic, and the order encoding/json already produced for such
// a map before this migration.
func TestMapFieldValueIsMaterializedInCanonicalKeyOrder(t *testing.T) {
	value := map[string]any{
		"b":  1,
		"a":  map[string]any{"y": true, "x": nil},
		"10": "ten",
		"2":  "two",
		"é":  []any{map[string]any{"n": 1, "m": 2}},
	}
	root, registry, _ := harness(t)
	must[func()](t)(registry.Register(root, "mapped", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: value}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(DeepSeekLlmApiExtensionRequest{Signal: context.Background()}))
	want := `{"2":"two","10":"ten","a":{"x":null,"y":true},"b":1,"é":[{"m":2,"n":1}]}`
	if got := fieldJSON(t, prepared.Fields["mapped"]); got != want {
		t.Fatalf("mapped\n got: %s\nwant: %s", got, want)
	}
}

// TestRawJSONFieldValueKeepsItsBytes pins the passthrough: a provider that
// supplies JSON.stringify bytes keeps them verbatim (compact), and a raw value
// nested in an ordered object is re-parsed into ordered members.
func TestRawJSONFieldValueKeepsItsBytes(t *testing.T) {
	root, registry, _ := harness(t)
	raw := json.RawMessage(`{"z": 1, "a":{"b": [1,2]}}`)
	must[func()](t)(registry.Register(root, "raw_field", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: raw}, nil
	})))
	must[func()](t)(registry.Register(root, "nested_raw", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: sf.NewObject("outer", []any{raw})}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(DeepSeekLlmApiExtensionRequest{Signal: context.Background()}))
	if got := fieldJSON(t, prepared.Fields["raw_field"]); got != `{"z":1,"a":{"b":[1,2]}}` {
		t.Fatal(got)
	}
	if got := fieldJSON(t, prepared.Fields["nested_raw"]); got != `{"outer":[{"z":1,"a":{"b":[1,2]}}]}` {
		t.Fatal(got)
	}
}
