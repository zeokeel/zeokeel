// Port of DSH packages/core/tools/tests/json-schema.spec.ts (the cases that
// have a Go counterpart; JS realm, proxy, and getter cases do not).

package tools

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func violationsOf(t *testing.T, schema string, objectRoot bool) []string {
	t.Helper()
	var err error
	if objectRoot {
		_, err = AssertObjectJsonSchema(json.RawMessage(schema))
	} else {
		_, err = AssertSupportedJsonSchema(json.RawMessage(schema))
	}
	var schemaErr *JsonSchemaError
	if !errors.As(err, &schemaErr) {
		t.Fatalf("expected schema rejection for %s, got %v", schema, err)
	}
	return schemaErr.Violations
}

func asserted(t *testing.T, schema string) *JsonSchemaNode {
	t.Helper()
	node, err := AssertSupportedJsonSchema(json.RawMessage(schema))
	if err != nil {
		t.Fatalf("%s: %v", schema, err)
	}
	return node
}

func expectStrings(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got == nil {
		got = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestAcceptsEveryJSONRootAndEverySupportedNode(t *testing.T) {
	for _, schema := range []string{
		`{"type":"string"}`, `{"type":"number"}`, `{"type":"integer"}`, `{"type":"boolean"}`, `{"type":"null"}`,
		`{"type":"array","items":{"type":"string"}}`,
		`{"type":"object","properties":{"nested":{"type":"object","properties":{},"additionalProperties":false},"free":{}},"required":["nested"],"additionalProperties":true}`,
		`{"oneOf":[{"type":"string"},{"type":"number"}]}`,
		`{"description":"any JSON","title":"JSON","default":null,"examples":[1,"x"]}`,
	} {
		asserted(t, schema)
	}
}

func TestRetainsAnObjectRootGuardOnlyAtConsumersThatNeedIt(t *testing.T) {
	node, err := AssertObjectJsonSchema(json.RawMessage(`{"type":"object"}`))
	if err != nil || node.Type != "object" {
		t.Fatal(node, err)
	}
	for _, schema := range []string{`{}`, `{"type":"string"}`, `{"type":"array"}`, `{"oneOf":[{"type":"string"},{"type":"null"}]}`} {
		expectStrings(t, violationsOf(t, schema, true), `schema.type must be "object" (structured output is object-rooted)`)
	}
}

func TestRejectsNonSchemaNodesUnknownTypesAndTypeArrays(t *testing.T) {
	expectStrings(t, violationsOf(t, `null`, false), "schema must be a schema object")
	expectStrings(t, violationsOf(t, `[]`, false), "schema must be a schema object")
	expectStrings(t, violationsOf(t, `"no"`, false), "schema must be a schema object")
	if got := violationsOf(t, `{"type":"tuple"}`, false)[0]; !strings.Contains(got, "type must be one of") {
		t.Fatal(got)
	}
	expectStrings(t, violationsOf(t, `{"type":["string","null"]}`, false), "schema.type must be a single type string (type arrays are not supported)")
}

func TestEnforcesOneOfVocabularyAndItsMinimumBranchCount(t *testing.T) {
	expectStrings(t, violationsOf(t, `{"oneOf":[]}`, false), "schema.oneOf must be an array of at least two schemas")
	expectStrings(t, violationsOf(t, `{"oneOf":[{}]}`, false), "schema.oneOf must be an array of at least two schemas")
	expectStrings(t, violationsOf(t, `{"oneOf":"x"}`, false), "schema.oneOf must be an array of at least two schemas")
	expectStrings(t, violationsOf(t, `{"type":"string","oneOf":[{},{}]}`, false), "schema cannot declare both type and oneOf")
	expectStrings(t, violationsOf(t, `{"oneOf":[{"type":"string"},{"type":"number"}],"items":{}}`, false), "schema.items is not supported beside oneOf")
	if got := violationsOf(t, `{"oneOf":[{"type":"string"},{"type":"weird"}]}`, false)[0]; !strings.Contains(got, "schema.oneOf[1].type") {
		t.Fatal(got)
	}
}

func TestRejectsUnknownAndMisplacedKeywords(t *testing.T) {
	for _, keyword := range []string{"anyOf", "allOf", "not", "pattern", "minimum", "maxLength", "$ref"} {
		if got := violationsOf(t, `{"type":"object","`+keyword+`":[]}`, false)[0]; !strings.Contains(got, "schema."+keyword+" is not a supported keyword") {
			t.Fatal(got)
		}
	}
	expectStrings(t, violationsOf(t, `{"type":"object","items":{}}`, false), `schema.items is not supported on type "object"`)
	expectStrings(t, violationsOf(t, `{"type":"array","properties":{}}`, false), `schema.properties is not supported on type "array"`)
	expectStrings(t, violationsOf(t, `{"type":"object","enum":["x"]}`, false), `schema.enum is not supported on type "object"`)
	expectStrings(t, violationsOf(t, `{"type":"array","const":null}`, false), `schema.const is not supported on type "array"`)
	expectStrings(t, violationsOf(t, `{"properties":{},"required":[],"additionalProperties":true,"items":{},"enum":[],"const":null}`, false),
		"schema.properties requires type or oneOf",
		"schema.required requires type or oneOf",
		"schema.additionalProperties requires type or oneOf",
		"schema.items requires type or oneOf",
		"schema.enum requires type or oneOf",
		"schema.const requires type or oneOf",
	)
}

func TestReportsEveryIndependentSchemaViolation(t *testing.T) {
	if got := violationsOf(t, `{"type":"object","pattern":"x","properties":{"a":{"type":"weird"},"b":{"type":"string","minimum":1}}}`, false); len(got) != 3 {
		t.Fatal(got)
	}
}

func TestValidatesObjectPropertiesRequiredNamesAndOpenness(t *testing.T) {
	expectStrings(t, violationsOf(t, `{"type":"object","properties":[]}`, false), "schema.properties must be an object of schemas")
	expectStrings(t, violationsOf(t, `{"type":"object","properties":{"a":"x"}}`, false), "schema.properties.a must be a schema object")
	expectStrings(t, violationsOf(t, `{"type":"object","required":"a"}`, false), "schema.required must be an array of strings")
	expectStrings(t, violationsOf(t, `{"type":"object","required":[1]}`, false), "schema.required must be an array of strings")
	expectStrings(t, violationsOf(t, `{"type":"object","properties":{},"required":["missing"]}`, false), `schema.required names "missing" which is not in properties`)
	expectStrings(t, violationsOf(t, `{"type":"object","additionalProperties":"yes"}`, false), "schema.additionalProperties must be a boolean")
	expectStrings(t, violationsOf(t, `{"type":"object","properties":null,"required":["missing"]}`, false),
		"schema.properties must be an object of schemas",
		`schema.required names "missing" which is not in properties`)
	expectStrings(t, violationsOf(t, `{"type":"object","properties":{},"required":["toString"]}`, false), `schema.required names "toString" which is not in properties`)
}

func TestRequiresTypeCorrectScalarEnumAndConstValues(t *testing.T) {
	for _, schema := range []string{
		`{"type":"string","enum":["a"],"const":"a"}`,
		`{"type":"number","enum":[1.5],"const":1.5}`,
		`{"type":"integer","enum":[1],"const":1}`,
		`{"type":"boolean","enum":[true],"const":true}`,
		`{"type":"null","enum":[null],"const":null}`,
	} {
		asserted(t, schema)
	}
	expectStrings(t, violationsOf(t, `{"type":"string","enum":[]}`, false), "schema.enum must be a non-empty array of string values")
	expectStrings(t, violationsOf(t, `{"type":"number","enum":["1"]}`, false), "schema.enum must be a non-empty array of number values")
	expectStrings(t, violationsOf(t, `{"type":"integer","enum":[1.5]}`, false), "schema.enum must be a non-empty array of integer values")
	expectStrings(t, violationsOf(t, `{"type":"number","const":-0}`, false), "schema.const must be a number value")
	expectStrings(t, violationsOf(t, `{"type":"boolean","const":1}`, false), "schema.const must be a boolean value")
	expectStrings(t, violationsOf(t, `{"type":"string","enum":null}`, false), "schema.enum must be a non-empty array of string values")
	expectStrings(t, violationsOf(t, `{"type":"string","enum":["a"],"const":"b"}`, false), "schema.const must be one of schema.enum when both are declared")
}

func TestValidatesAnnotationTypes(t *testing.T) {
	expectStrings(t, violationsOf(t, `{"description":1,"title":false}`, false), "schema.description must be a string", "schema.title must be a string")
	expectStrings(t, violationsOf(t, `{"default":1e400}`, false), "schema.default annotation must be lossless JSON data")
}

func TestAssertsDeeplyNestedRawUnions(t *testing.T) {
	var schema strings.Builder
	depth := 2000
	for range depth {
		schema.WriteString(`{"oneOf":[`)
	}
	schema.WriteString(`{"type":"string"}`)
	for range depth {
		schema.WriteString(`,{"type":"null"}]}`)
	}
	node := asserted(t, schema.String())
	expectStrings(t, ValidateJsonSchemaValue(node, "leaf", "value"))
	expectStrings(t, ValidateJsonSchemaValue(node, 42, "value"), `"value" must match exactly one oneOf branch (matched 0)`)
}

func TestValidatesScalarArrayObjectAndNullRoots(t *testing.T) {
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"string"}`), "x", "value"))
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"number"}`), 1.5, "value"))
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"integer"}`), 2, "value"))
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"boolean"}`), true, "value"))
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"null"}`), nil, "value"))
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"array","items":{"type":"string"}}`), []any{"x"}, "value"))
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"object"}`), map[string]any{"x": 1}, "value"))
}

func TestRejectsWrongScalarTypesAndLossyNumbers(t *testing.T) {
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"string"}`), 1, "value"), `"value" must be a string`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"number"}`), "1", "value"), `"value" must be a number`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"number"}`), math.NaN(), "value"), `"value" must be a finite JSON number`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"number"}`), math.Copysign(0, -1), "value"), `"value" must be a finite JSON number`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"number"}`), json.RawMessage(`-0`), "value"), `"value" must be a finite JSON number`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"integer"}`), 1.5, "value"), `"value" must be an integer`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"boolean"}`), "true", "value"), `"value" must be a boolean`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"null"}`), 0, "value"), `"value" must be null`)
}

func TestEnforcesScalarEnumAndConstTogether(t *testing.T) {
	schema := asserted(t, `{"type":"string","enum":["a","b"],"const":"a"}`)
	expectStrings(t, ValidateJsonSchemaValue(schema, "a", "value"))
	expectStrings(t, ValidateJsonSchemaValue(schema, "c", "value"), `"value" must be one of ["a","b"]`)
	expectStrings(t, ValidateJsonSchemaValue(schema, "b", "value"), `"value" must be "a"`)
}

func TestValidatesObjectRequirednessNestedValuesAndRawOpenDefaults(t *testing.T) {
	open := asserted(t, `{"type":"object","properties":{"file":{"type":"string"},"nested":{"type":"object","properties":{"line":{"type":"integer"}},"required":["line"],"additionalProperties":false}},"required":["file"]}`)
	value := func(raw string) json.RawMessage { return json.RawMessage(raw) }
	expectStrings(t, ValidateJsonSchemaValue(open, value(`{"file":"a","extra":[1],"nested":{"line":2}}`), "value"))
	expectStrings(t, ValidateJsonSchemaValue(open, value(`{"nested":{"line":1}}`), "value"), `missing required property "value.file"`)
	expectStrings(t, ValidateJsonSchemaValue(open, value(`{"file":1,"nested":{}}`), "value"),
		`"value.file" must be a string`, `missing required property "value.nested.line"`)
	expectStrings(t, ValidateJsonSchemaValue(open, value(`{"file":"a","nested":{"line":1,"extra":true}}`), "value"),
		`"value.nested.extra" is not a declared property (additionalProperties: false)`)
	expectStrings(t, ValidateJsonSchemaValue(open, "x", "value"), `"value" must be an object`)
	type notJSON struct{ C chan int }
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"object"}`), notJSON{}, "value"), `"value" must be an object`)
}

func TestValidatesDenseArraysPerIndex(t *testing.T) {
	schema := asserted(t, `{"type":"array","items":{"type":"integer"}}`)
	expectStrings(t, ValidateJsonSchemaValue(schema, []any{1, 2}, "value"))
	expectStrings(t, ValidateJsonSchemaValue(schema, []any{1, 1.5}, "value"), `"value[1]" must be an integer`)
	expectStrings(t, ValidateJsonSchemaValue(schema, "x", "value"), `"value" must be an array`)
}

func TestValidatesExactOneOneOfSemanticsIncludingOverlap(t *testing.T) {
	disjoint := asserted(t, `{"oneOf":[{"type":"string"},{"type":"number"}]}`)
	expectStrings(t, ValidateJsonSchemaValue(disjoint, "x", "value"))
	expectStrings(t, ValidateJsonSchemaValue(disjoint, nil, "value"), `"value" must match exactly one oneOf branch (matched 0)`)
	overlap := asserted(t, `{"oneOf":[{"type":"number"},{"type":"integer"}]}`)
	expectStrings(t, ValidateJsonSchemaValue(overlap, 1, "value"), `"value" must match exactly one oneOf branch (matched 2)`)
	expectStrings(t, ValidateJsonSchemaValue(overlap, 1.5, "value"))
}

func TestAnUnconstrainedSchemaAcceptsOnlyLosslessJSONValues(t *testing.T) {
	anyJSON := asserted(t, `{}`)
	for _, value := range []any{nil, true, 1, "x", []any{1}, map[string]any{"x": nil}} {
		expectStrings(t, ValidateJsonSchemaValue(anyJSON, value, "value"))
	}
	for _, value := range []any{func() int { return 1 }, math.Inf(1), math.Copysign(0, -1), make(chan int)} {
		expectStrings(t, ValidateJsonSchemaValue(anyJSON, value, "value"), `"value" must be a lossless JSON value`)
	}
}

func TestUsesOwnPropertiesForRequirednessAndClosedObjects(t *testing.T) {
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"object","properties":{"toString":{"type":"string"}},"required":["toString"]}`), map[string]any{}, "value"),
		`missing required property "value.toString"`)
	expectStrings(t, ValidateJsonSchemaValue(asserted(t, `{"type":"object","additionalProperties":false}`), map[string]any{"toString": 1}, "value"),
		`"value.toString" is not a declared property (additionalProperties: false)`)
}

func TestKeepsAssertNeverAsAForgedSchemaBackstop(t *testing.T) {
	defer func() {
		if r := recover(); r == nil || !strings.Contains(ToolErrorMessage(r), "tuple") {
			t.Fatalf("expected a tuple panic, got %v", r)
		}
	}()
	ValidateJsonSchemaValue(&JsonSchemaNode{Type: "tuple"}, 1, "value")
}

func TestRawSchemaKeepsItsKeyOrder(t *testing.T) {
	raw := `{"required":["b"],"properties":{"b":{"description":"x","type":"string"},"a":{}},"type":"object"}`
	node := asserted(t, raw)
	encoded, err := json.Marshal(node)
	if err != nil || string(encoded) != raw {
		t.Fatalf("%s %v", encoded, err)
	}
}
