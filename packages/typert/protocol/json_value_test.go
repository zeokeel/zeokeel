// Port of DSH packages/typert/protocol/tests/json-value.spec.ts, expressed in
// Go values: JavaScript realms and prototypes have no counterpart, so the
// cases cover the lossless-JSON predicate itself (numbers, nesting, cycles,
// records, arrays and byte views).

package protocol

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestRemoteJSONValuesAcceptPlainRecordsAndArrays(t *testing.T) {
	var parsed any
	if err := json.Unmarshal([]byte(`{"answer":{"selected":["a","b"],"notes":{"text":"ok"}}}`), &parsed); err != nil {
		t.Fatal(err)
	}
	if !IsRemoteJSONValue(parsed) {
		t.Fatal("parsed JSON record")
	}
	if !IsRemoteJSONValue([]any{[]any{}, map[string]any{}}) {
		t.Fatal("nested empty containers")
	}
	if !IsRemoteUplinkItem(map[string]any{"item": []any{true}}) {
		t.Fatal("uplink record")
	}
	// A typed Go slice or string-keyed map is the same JSON value.
	if !IsRemoteJSONValue([]string{"a", "b"}) || !IsRemoteJSONValue(map[string]string{"a": "b"}) {
		t.Fatal("typed containers")
	}
	type list []any
	if !IsRemoteJSONValue(list{1, "two", nil}) {
		t.Fatal("named slice type")
	}
	if !IsRemoteJSONValue([2]int{1, 2}) {
		t.Fatal("array")
	}
}

func TestRemoteJSONValuesRejectValuesThatCoerce(t *testing.T) {
	for name, value := range map[string]any{
		"function":      func() {},
		"channel":       make(chan int),
		"struct":        time.Unix(0, 0),
		"byte slice":    []byte("bytes"),
		"typed bytes":   [2]byte{1, 2},
		"int-keyed map": map[int]any{1: "x"},
		"nil record":    map[string]any(nil),
		"pointer":       new(int),
		"nan":           math.NaN(),
		"infinity":      math.Inf(1),
		"negative zero": math.Copysign(0, -1),
		"nested nan":    map[string]any{"value": math.NaN()},
		"nested bytes":  map[string]any{"value": []byte("bytes")},
	} {
		if IsRemoteJSONValue(value) {
			t.Fatalf("%s must not cross JSON transport", name)
		}
	}
}

func TestRemoteJSONValuesRejectCycles(t *testing.T) {
	record := map[string]any{}
	record["self"] = record
	if IsRemoteJSONValue(record) {
		t.Fatal("record cycle")
	}
	list := make([]any, 1)
	list[0] = list
	if IsRemoteJSONValue(list) {
		t.Fatal("array cycle")
	}
	shared := map[string]any{"value": 1}
	if !IsRemoteJSONValue([]any{shared, shared}) {
		t.Fatal("sharing is not a cycle")
	}
}

func TestRemoteJSONRawRejectsCoercingNumbers(t *testing.T) {
	if !IsRemoteJSONRaw(json.RawMessage(`{"null":null,"string":"value","boolean":true,"number":1.5,"array":[{"value":1}]}`)) {
		t.Fatal("lossless document")
	}
	for _, text := range []string{`-0`, `{"value":-0}`, `[1e999]`, `{"value":1e999}`} {
		if IsRemoteJSONRaw(json.RawMessage(text)) {
			t.Fatalf("%s must be rejected", text)
		}
	}
	if IsRemoteJSONValue(json.RawMessage(nil)) {
		t.Fatal("a nil raw message is not a JSON value")
	}
	if !IsRemoteUplinkItem(json.RawMessage(nil)) {
		t.Fatal("an uplink item may be absent")
	}
}
