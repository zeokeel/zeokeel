// Ports of DSH packages/util/values/tests/weak-map-with-values.spec.ts and
// tests/plain-prototype.spec.ts (adapted to Go value shapes), plus coverage of
// the JSON helpers in src/index.ts, which DSH exercises through consumers.

package values

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

type named struct{ name string }

func TestWeakMapWithValuesLookupAndOrder(t *testing.T) {
	firstKey, secondKey := &struct{ a int }{}, &struct{ a int }{}
	firstValue, secondValue := &named{"first"}, &named{"second"}
	values := NewWeakMapWithValues[struct{ a int }, *named]()

	if _, ok := values.Get(firstKey); ok {
		t.Fatal("empty get")
	}
	if values.Has(firstKey) {
		t.Fatal("empty has")
	}
	if values.Set(firstKey, firstValue) != values {
		t.Fatal("set returns container")
	}
	values.Set(secondKey, secondValue)
	if got, _ := values.Get(firstKey); got != firstValue {
		t.Fatal("get first")
	}
	if !values.Has(secondKey) {
		t.Fatal("has second")
	}
	if !reflect.DeepEqual(values.Values(), []*named{firstValue, secondValue}) {
		t.Fatal("values order")
	}
}

func TestWeakMapWithValuesReplace(t *testing.T) {
	key := &struct{ a int }{}
	firstValue, replacement := &named{"first"}, &named{"replacement"}
	values := NewWeakMapWithValues[struct{ a int }, *named]()
	values.Set(key, firstValue)
	values.Set(key, firstValue)
	if !reflect.DeepEqual(values.Values(), []*named{firstValue}) {
		t.Fatal("identical association")
	}
	values.Set(key, replacement)
	if got, _ := values.Get(key); got != replacement {
		t.Fatal("replacement")
	}
	if !reflect.DeepEqual(values.Values(), []*named{replacement}) {
		t.Fatal("replaced values")
	}
}

func TestWeakMapWithValuesDeleteClear(t *testing.T) {
	firstKey, secondKey := &struct{ a int }{}, &struct{ a int }{}
	values := NewWeakMapWithValues[struct{ a int }, string]()
	values.Set(firstKey, "first").Set(secondKey, "second")
	if values.Delete(&struct{ a int }{}) {
		t.Fatal("delete unknown")
	}
	if !values.Delete(firstKey) || values.Has(firstKey) {
		t.Fatal("delete first")
	}
	if !reflect.DeepEqual(values.Values(), []string{"second"}) {
		t.Fatal("after delete")
	}
	values.Clear()
	if _, ok := values.Get(secondKey); ok || values.Has(secondKey) || len(values.Values()) != 0 {
		t.Fatal("after clear")
	}
	values.Set(firstKey, "again")
	if got, _ := values.Get(firstKey); got != "again" || !reflect.DeepEqual(values.Values(), []string{"again"}) {
		t.Fatal("after re-set")
	}
}

func TestHasPlainPrototype(t *testing.T) {
	for _, value := range []any{map[string]any{"agent": func() {}}, map[string]any(nil), []any{time.Time{}}, []any(nil)} {
		if !HasPlainPrototype(value) {
			t.Fatalf("want plain: %#v", value)
		}
	}
	type fixture struct{ value int }
	for _, value := range []any{nil, "record", 1, func() {}, fixture{1}, &fixture{1}, []int{1}, map[string]int{}, time.Time{}} {
		if HasPlainPrototype(value) {
			t.Fatalf("want not plain: %#v", value)
		}
	}
}

func TestSnapshotAndIsJsonValue(t *testing.T) {
	source := map[string]any{"a": []any{1.0, "x", nil, true, map[string]any{"b": 2}}}
	snapshot, ok := SnapshotJsonValue(source)
	if !ok || !reflect.DeepEqual(snapshot, source) {
		t.Fatalf("snapshot %#v", snapshot)
	}
	source["a"].([]any)[0] = 9.0
	if snapshot.(map[string]any)["a"].([]any)[0] != 1.0 {
		t.Fatal("snapshot not detached")
	}
	if !IsJsonValue(source) {
		t.Fatal("IsJsonValue")
	}
	cyclic := []any{nil}
	cyclic[0] = cyclic
	selfMap := map[string]any{}
	selfMap["self"] = selfMap
	shared := []any{1.0}
	for _, bad := range []any{math.NaN(), math.Inf(1), math.Copysign(0, -1), struct{}{}, []string{"x"}, func() {}, cyclic, selfMap} {
		if IsJsonValue(bad) {
			t.Fatalf("want not JSON: %#v", bad)
		}
		if _, ok := SnapshotJsonValue(bad); ok {
			t.Fatalf("want no snapshot: %#v", bad)
		}
	}
	// A shared (non-cyclic) child is fine.
	if !IsJsonValue([]any{shared, shared}) {
		t.Fatal("shared child rejected")
	}
}

func TestDeepEqualJson(t *testing.T) {
	if !DeepEqualJson(map[string]any{"a": []any{1.0, "x"}}, map[string]any{"a": []any{1, "x"}}) {
		t.Fatal("equal")
	}
	for _, pair := range [][2]any{
		{map[string]any{"a": 1.0}, map[string]any{"b": 1.0}},
		{[]any{1.0}, []any{1.0, 2.0}},
		{nil, map[string]any{}},
		{"1", 1.0},
	} {
		if DeepEqualJson(pair[0], pair[1]) {
			t.Fatalf("want unequal %#v", pair)
		}
	}
}

func TestAssertNever(t *testing.T) {
	defer func() {
		err, _ := recover().(error)
		if err == nil || err.Error() != `unreachable variant in kind switch: "x"` {
			t.Fatalf("got %v", err)
		}
	}()
	AssertNever("x", "kind switch")
}

func TestAssertNeverWithoutContext(t *testing.T) {
	defer func() {
		err, _ := recover().(error)
		if err == nil || !strings.HasPrefix(err.Error(), "unreachable variant: ") {
			t.Fatalf("got %v", err)
		}
	}()
	AssertNever(map[string]any{"k": 1}, "")
}
