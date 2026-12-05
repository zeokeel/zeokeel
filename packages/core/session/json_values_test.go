// Port of DSH packages/core/session/tests/json.spec.ts.
//
// DSH's spec exercises `snapshotJsonValue`/`isJsonValue` from
// `@deepseek-ai/dsh-util-values` through JavaScript object semantics (getters,
// proxies, cross-realm intrinsics, sparse arrays). The Go value model has no
// equivalent objects; the portable part is the lossless JSON domain and the
// detaching snapshot, which is what this file asserts through
// `ToJSONValue`/`Session.Append`. The session-format package owns the JSON
// value semantics themselves (see its PARITY).

package session

import (
	"math"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestJSONValuesCopyTheScalarVocabularyAndRejectUnsupportedScalars(t *testing.T) {
	for _, value := range []any{nil, true, "text", 1.25, float64(0)} {
		got, ok := ToJSONValue(value)
		if !ok {
			t.Fatalf("%v must be lossless JSON", value)
		}
		if !sf.IsJSONValue(got) {
			t.Fatalf("%v decoded outside the JSON domain", value)
		}
	}
	if got, ok := ToJSONValue(nil); !ok || got != nil {
		t.Fatalf("null = %v, %v", got, ok)
	}
	for name, value := range map[string]any{
		"negative zero":     math.Copysign(0, -1),
		"nan":               math.NaN(),
		"positive infinity": math.Inf(1),
		"negative infinity": math.Inf(-1),
		"function":          func() {},
		"complex":           complex(1, 2),
		"unsupported type":  make(chan int),
	} {
		if _, ok := ToJSONValue(value); ok {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestJSONValuesDetachNestedContainers(t *testing.T) {
	shared := sf.NewObject("value", float64(1))
	nullPrototype := sf.NewObject("shared", shared)
	source := sf.NewObject("list", []sf.Value{nullPrototype, shared}, "alias", shared)

	snapshot, ok := ToJSONValue(source)
	if !ok {
		t.Fatal("source must be lossless JSON")
	}
	shared.Set("value", float64(2))
	if sf.Stringify(snapshot) != `{"list":[{"shared":{"value":1}},{"value":1}],"alias":{"value":1}}` {
		t.Fatalf("snapshot = %s", sf.Stringify(snapshot))
	}
	if snapshot == sf.Value(source) {
		t.Fatal("snapshot must not alias the source")
	}
	if list, _ := sf.AsArray(snapshot.(*sf.Object).At("list")); list[0] == sf.Value(nullPrototype) {
		t.Fatal("nested object must be detached")
	}
}

func TestJSONValuesSnapshotRejectsCyclesAndInvalidChildren(t *testing.T) {
	cyclic := sf.NewObject()
	cyclic.Set("self", cyclic)
	if _, ok := ToJSONValue(cyclic); ok {
		t.Fatal("cycles must be refused")
	}
	// An Object cannot hold an undefined member (Set drops it), so the
	// object-member case is unrepresentable in Go; the array slot is.
	if _, ok := ToJSONValue([]sf.Value{sf.Undefined}); ok {
		t.Fatal("undefined array members must be refused")
	}
	if _, ok := ToJSONValue(map[string]any{"value": sf.Undefined}); ok {
		t.Fatal("nested undefined members must be refused")
	}
}

func TestJSONValuesPreserveALiteralProtoKey(t *testing.T) {
	source, err := sf.ParseJSON([]byte(`{"__proto__":{"safe":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, ok := ToJSONValue(source)
	if !ok {
		t.Fatal("source must be lossless JSON")
	}
	object, ok := snapshot.(*sf.Object)
	if !ok || !object.Has("__proto__") {
		t.Fatalf("snapshot = %s", sf.Stringify(snapshot))
	}
	if value := object.At("__proto__"); sf.Stringify(value) != `{"safe":true}` {
		t.Fatalf("__proto__ = %s", sf.Stringify(value))
	}
}

func TestJSONValuesDetachEveryOccurrenceOfASharedChildInAWideArray(t *testing.T) {
	shared := sf.NewObject("nested", []sf.Value{sf.NewObject("value", float64(1))})
	items := make([]sf.Value, 4096)
	for i := range items {
		items[i] = shared
	}
	snapshot, ok := ToJSONValue(items)
	if !ok {
		t.Fatal("array must be lossless JSON")
	}
	nested, _ := sf.AsArray(shared.At("nested"))
	nested[0].(*sf.Object).Set("value", float64(2))
	snapshotItems, _ := sf.AsArray(snapshot)
	first, _ := sf.AsArray(snapshotItems[0].(*sf.Object).At("nested"))
	first[0].(*sf.Object).Set("value", float64(3))
	last, _ := sf.AsArray(snapshotItems[len(snapshotItems)-1].(*sf.Object).At("nested"))
	if last[0].(*sf.Object).At("value") != float64(1) {
		t.Fatalf("shared child was not detached: %s", sf.Stringify(last[0]))
	}
	if nested[0].(*sf.Object).At("value") != float64(2) {
		t.Fatal("the source must keep its own value")
	}
}

func TestJSONValuesAcceptDeeplyNestedJSON(t *testing.T) {
	var value sf.Value = "leaf"
	for depth := 0; depth < 5000; depth++ {
		value = []sf.Value{value}
	}
	snapshot, ok := ToJSONValue(value)
	if !ok {
		t.Fatal("deep JSON must be accepted")
	}
	cursor := snapshot
	for depth := 0; depth < 5000; depth++ {
		items, ok := sf.AsArray(cursor)
		if !ok || len(items) != 1 {
			t.Fatalf("depth %d is not an array", depth)
		}
		cursor = items[0]
	}
	if cursor != "leaf" {
		t.Fatalf("leaf = %v", cursor)
	}
}

func TestJSONValuesAppendRejectsUnsupportedValuesWithoutChangingTheLog(t *testing.T) {
	session, err := NewSession("non-json", nil, nil, nil, nil)
	mustOK(t, err)
	for _, data := range []any{math.NaN(), math.Inf(1), func() {}, map[string]any{"value": math.NaN()}} {
		_, err := session.Append(EventTurnStart, data, nil)
		if err == nil || !strings.Contains(err.Error(), "non-JSON-serializable") {
			t.Fatalf("%v: %v", data, err)
		}
	}
	if session.Seq() != 0 {
		t.Fatalf("seq = %d", session.Seq())
	}
}

func TestJSONValuesAppendSnapshotsThePayload(t *testing.T) {
	session, err := NewSession("snapshot-payload", nil, nil, nil, nil)
	mustOK(t, err)
	data := sf.NewObject("turn", float64(1), "nested", sf.NewObject("value", float64(1)))
	event, err := session.Append(EventTurnStart, data, nil)
	mustOK(t, err)
	data.Set("turn", float64(2))
	if sf.Stringify(event.Data) != `{"turn":1,"nested":{"value":1}}` {
		t.Fatalf("committed data changed: %s", sf.Stringify(event.Data))
	}
	stored, ok := session.EventAt(0)
	if !ok || sf.Stringify(stored.Data) != `{"turn":1,"nested":{"value":1}}` {
		t.Fatalf("stored data = %s", sf.Stringify(stored.Data))
	}
}
