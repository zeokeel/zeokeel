// Port of DSH scripts/loader-config-diff.spec.ts: raw config comparison reads
// schema metadata without resolving config or committing references.
package loader

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func equal(t *testing.T, previous, next any, schema *schemastery.Schema) bool {
	t.Helper()
	return EqualExceptVolatile(previous, next, schema)
}

func TestDiffIgnoresVolatileFieldsWithoutRunningSchemaCallbacks(t *testing.T) {
	calls := 0
	schema := schemastery.Object(
		schemastery.Field("title", schemastery.Transform(schemastery.String(), func(value any, _ *schemastery.Options) (any, error) {
			calls++
			return strings.TrimSpace(value.(string)), nil
		}).Volatile()),
		schemastery.Field("fixed", schemastery.String()),
	)
	previous := map[string]any{"title": "old", "fixed": "same"}
	next := map[string]any{"title": JsExpr{Expr: `throw new Error("must not run")`}, "fixed": "same"}
	if !equal(t, previous, next, schema) || !equal(t, previous, next, schema) {
		t.Fatal("volatile-only difference was not ignored")
	}
	if calls != 0 {
		t.Fatalf("schema callback ran %d times", calls)
	}
	if previous["title"] != "old" || !reflect.DeepEqual(next["title"], JsExpr{Expr: `throw new Error("must not run")`}) {
		t.Fatalf("inputs modified: %#v %#v", previous, next)
	}
}

func TestDiffIgnoresAbsentNestedAndWholeObjectArrayUnionVolatileFields(t *testing.T) {
	schema := schemastery.Object(
		schemastery.Field("nested", schemastery.Object(schemastery.Field("value", schemastery.String().Volatile()))),
		schemastery.Field("block", schemastery.Object(schemastery.Field("title", schemastery.String())).Volatile()),
		schemastery.Field("list", schemastery.Array(schemastery.String()).Volatile()),
		schemastery.Field("choice", schemastery.Union(schemastery.String(), schemastery.Number()).Volatile()),
	)
	next := map[string]any{
		"nested": map[string]any{"value": "new"},
		"block":  map[string]any{"title": "new"},
		"list":   []any{"new"},
		"choice": 1.0,
	}
	if !equal(t, map[string]any{}, next, schema) || !equal(t, next, map[string]any{}, schema) {
		t.Fatal("absent volatile fields were not ignored")
	}
	if !EqualExceptVolatile("old", "new", schemastery.String().Volatile()) {
		t.Fatal("whole-value volatile schema was not ignored")
	}
}

func TestDiffPreservesOrdinaryAndUnknownFieldsDefaultsAndParentExpressions(t *testing.T) {
	schema := schemastery.Object(
		schemastery.Field("nested", schemastery.Object(
			schemastery.Field("live", schemastery.String().Volatile()),
			schemastery.Field("fixed", schemastery.String()),
		).Default(map[string]any{"fixed": "default"})),
	)
	cases := []struct {
		name     string
		previous any
		next     any
		want     bool
	}{
		{"absent equals its default", map[string]any{}, map[string]any{"nested": map[string]any{"live": "new", "fixed": "default"}}, true},
		{"ordinary default missing", map[string]any{}, map[string]any{"nested": map[string]any{"live": "new"}}, false},
		{"unknown field", map[string]any{}, map[string]any{"unknown": "new"}, false},
		{"parent expression edit", map[string]any{"nested": JsExpr{Expr: "source.a"}}, map[string]any{"nested": JsExpr{Expr: "source.b"}}, false},
		{"opaque value", map[string]any{"nested": "invalid"}, map[string]any{"nested": map[string]any{"live": "new"}}, false},
		{"array edit", map[string]any{"nested": []any{}}, map[string]any{"nested": []any{"new"}}, false},
	}
	for _, tc := range cases {
		if got := equal(t, tc.previous, tc.next, schema); got != tc.want {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestDiffKeepsOrdinaryRawChangesThatValidationWouldNormalize(t *testing.T) {
	calls := 0
	schema := schemastery.Object(
		schemastery.Field("fixed", schemastery.Transform(schemastery.String(), func(any, *schemastery.Options) (any, error) {
			calls++
			return "same", nil
		})),
		schemastery.Field("live", schemastery.String().Volatile()),
	)
	if EqualExceptVolatile(map[string]any{"fixed": "first"}, map[string]any{"fixed": "second"}, schema) {
		t.Fatal("ordinary raw change was treated as volatile-only")
	}
	if calls != 0 {
		t.Fatalf("schema callback ran %d times", calls)
	}
	if EqualExceptVolatile("first", "second", nil) {
		t.Fatal("no schema must compare raw")
	}
}

func TestDiffComparesRawValuesStrictlyWithoutASchema(t *testing.T) {
	if EqualExceptVolatile([]any{nil}, []any{nil}, nil) != true {
		t.Fatal("identical raw values must compare equal")
	}
	if EqualExceptVolatile(map[string]any{"fixed": "same"}, map[string]any{"fixed": "same"}, nil) != true {
		t.Fatal("identical objects must compare equal")
	}
	if EqualExceptVolatile(map[string]any{"list": []any{nil}}, map[string]any{"list": []any{"new"}}, nil) {
		t.Fatal("sparse versus filled array must differ")
	}
	if !EqualExceptVolatile(nil, nil, nil) || EqualExceptVolatile(nil, map[string]any{}, nil) {
		t.Fatal("null and an object must differ without a schema")
	}
}

func TestDiffComparesRecursiveSchemasConservatively(t *testing.T) {
	recursive := schemastery.Object(schemastery.Field("value", schemastery.String())).Extra("default", nil)
	recursive.Set("child", recursive)
	if EqualExceptVolatile(map[string]any{"value": "old"}, map[string]any{"value": "new"}, recursive) {
		t.Fatal("recursive schema compared a shared node as equal")
	}
	shared := schemastery.Object(schemastery.Field("value", schemastery.String().Volatile()))
	schema := schemastery.Object(schemastery.Field("first", shared), schemastery.Field("second", shared))
	if !EqualExceptVolatile(map[string]any{}, map[string]any{
		"first":  map[string]any{"value": "one"},
		"second": map[string]any{"value": "two"},
	}, schema) {
		t.Fatal("a shared schema node must be visited at each path")
	}
}

func TestDiffEquatesAbsentObjectsWithDefaults(t *testing.T) {
	schema := schemastery.Object(
		schemastery.Field("nested", schemastery.Object(
			schemastery.Field("fixed", schemastery.String()),
		).Default(map[string]any{"fixed": "default"})),
	)
	if !EqualExceptVolatile(nil, map[string]any{}, schema) || !EqualExceptVolatile(map[string]any{}, nil, schema) {
		t.Fatal("absent root and empty object must not differ")
	}
	if !EqualExceptVolatile(map[string]any{"nested": nil}, map[string]any{"nested": map[string]any{"fixed": "default"}}, schema) {
		t.Fatal("absent object equals its default")
	}
	if EqualExceptVolatile(map[string]any{}, map[string]any{"nested": map[string]any{"fixed": "changed"}}, schema) {
		t.Fatal("changed default field must differ")
	}
	if EqualExceptVolatile(map[string]any{}, map[string]any{"nested": map[string]any{}}, schema) {
		t.Fatal("an empty object is not its default")
	}
}

func TestDiffPreservesParentExpressionEditsUnderAMatchingMarkerKey(t *testing.T) {
	schema := schemastery.Object(schemastery.Field("__jsExpr", schemastery.String().Volatile()))
	if EqualExceptVolatile(map[string]any{"__jsExpr": "first"}, map[string]any{"__jsExpr": "second"}, schema) {
		t.Fatal("parent expression edit was treated as a volatile field")
	}
}

func TestDiffDetectsOrdinarySparseArrayEditsInBothDirections(t *testing.T) {
	schema := schemastery.Object(
		schemastery.Field("list", schemastery.Array(schemastery.String())),
		schemastery.Field("live", schemastery.String().Volatile()),
	)
	before := map[string]any{"list": []any{nil}, "live": "before"}
	after := map[string]any{"list": []any{"new"}, "live": "after"}
	if EqualExceptVolatile(before, after, schema) || EqualExceptVolatile(after, before, schema) {
		t.Fatal("sparse array edit was not detected")
	}
}

func TestDiffComparesUnknownFieldsNamedLikeObjectPrototypeProperties(t *testing.T) {
	schema := schemastery.Object(schemastery.Field("live", schemastery.String().Volatile()))
	for _, key := range []string{"constructor", "toString", "__proto__"} {
		previous := map[string]any{key: "first", "live": "old"}
		if EqualExceptVolatile(previous, map[string]any{key: "second", "live": "new"}, schema) {
			t.Fatalf("%s: unknown field change was ignored", key)
		}
		if !EqualExceptVolatile(previous, map[string]any{key: "first", "live": "new"}, schema) {
			t.Fatalf("%s: unchanged unknown field made configs differ", key)
		}
	}
}

func TestDiffComparesMetadataFreeSerializedSchemaNodes(t *testing.T) {
	schema := schemastery.Object(
		schemastery.Field("nested", schemastery.Object(schemastery.Field("enabled", schemastery.Boolean()))),
	)
	if EqualExceptVolatile(
		map[string]any{"nested": map[string]any{"enabled": true}},
		map[string]any{"nested": map[string]any{"enabled": false}},
		schema,
	) {
		t.Fatal("ordinary nested change was ignored")
	}
}
