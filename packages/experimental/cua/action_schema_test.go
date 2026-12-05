// Port of DSH packages/experimental/cua/tests/action-schema.spec.ts.

package cua

import (
	"math"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

func actionParameters(argument string) string {
	return `{"type":"object","properties":{"argument":` + argument + `},"required":["argument"],"additionalProperties":false}`
}

func pairSchema(first, second string) string {
	return `{"type":"object","properties":{"` + first + `":{"type":"number"},"` + second + `":{"type":"number"}},"required":["` + first + `","` + second + `"],"additionalProperties":false}`
}

var attributeAlternatives = []string{`{"type":"string"}`, `{"type":"boolean"}`, `{"type":"number"}`,
	pairSchema("x", "y"), pairSchema("width", "height"), pairSchema("location", "length")}

func oneOfAlternatives() string {
	out := `{"oneOf":[`
	for i, a := range attributeAlternatives {
		if i > 0 {
			out += ","
		}
		out += a
	}
	return out + "]}"
}

// parseActionSchema parses raw with ActionSchemaResult and checks it is
// returned unchanged.
func parseActionSchema(t *testing.T, raw string) *tools.JsonSchemaNode {
	t.Helper()
	parsed, err := zParse(ActionSchemaResult, mustValue(t, raw))
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	if stringifyJS(parsed) != stringifyJS(mustValue(t, raw)) {
		t.Fatalf("changed: %s", stringifyJS(parsed))
	}
	node, err := tools.AssertSupportedJsonSchema([]byte(stringifyJS(parsed)))
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func validate(t *testing.T, schema *tools.JsonSchemaNode, value string) []string {
	return tools.ValidateJsonSchemaValue(schema, []byte(value), "value")
}

func TestActionSchemaAcceptsExactlyOneAttributeType(t *testing.T) {
	raw := actionParameters(oneOfAlternatives())
	if _, err := tools.AssertObjectJsonSchema([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	schema := parseActionSchema(t, raw)
	for _, argument := range []string{`"text"`, `true`, `1.5`, `{"x":-1,"y":2}`, `{"width":0,"height":1.5}`, `{"location":0.5,"length":-1}`} {
		if v := validate(t, schema, `{"argument":`+argument+`}`); len(v) != 0 {
			t.Fatalf("%s: %v", argument, v)
		}
		matches := 0
		for _, branch := range attributeAlternatives {
			node, err := tools.AssertSupportedJsonSchema([]byte(branch))
			if err != nil {
				t.Fatal(err)
			}
			if len(validate(t, node, argument)) == 0 {
				matches++
			}
		}
		if matches != 1 {
			t.Fatalf("%s matched %d alternatives", argument, matches)
		}
	}
}

func TestActionSchemaRejectsValuesOutsideAlternatives(t *testing.T) {
	schema := parseActionSchema(t, actionParameters(oneOfAlternatives()))
	for _, argument := range []string{`null`, `[]`, `{"x":1}`, `{"x":1,"y":2,"width":3,"height":4}`} {
		if len(validate(t, schema, `{"argument":`+argument+`}`)) == 0 {
			t.Fatalf("%s accepted", argument)
		}
	}
}

func TestActionSchemaPreservesDescriptionsWithoutNumericLimits(t *testing.T) {
	raw := actionParameters(`{"type":"object","properties":{"width":{"type":"number","description":"Finite number greater than zero."},"height":{"type":"number","description":"Finite number greater than zero."}},"required":["width","height"],"additionalProperties":false,"description":"Window size in pixels."}`)
	schema := parseActionSchema(t, raw)
	if v := validate(t, schema, `{"argument":{"width":-1,"height":0}}`); len(v) != 0 {
		t.Fatal(v)
	}
	if len(validate(t, schema, `{"argument":{"width":"1","height":1}}`)) == 0 {
		t.Fatal("string width accepted")
	}
}

func TestActionSchemaUnionDescriptionsWithoutProseEnforcement(t *testing.T) {
	raw := actionParameters(`{"description":"The accepted value depends on the selected control.","oneOf":[{"type":"number","description":"A nonnegative integer."},{"type":"string","description":"One of: Normal, Maximized, Minimized."}]}`)
	schema := parseActionSchema(t, raw)
	for _, argument := range []string{`1.5`, `"Other"`} {
		if v := validate(t, schema, `{"argument":`+argument+`}`); len(v) != 0 {
			t.Fatal(argument, v)
		}
	}
}

func TestActionSchemaOptionalNullArgument(t *testing.T) {
	schema := parseActionSchema(t, `{"type":"object","properties":{"argument":{"type":"null"}},"required":[],"additionalProperties":false}`)
	if v := validate(t, schema, `{}`); len(v) != 0 {
		t.Fatal(v)
	}
	if v := validate(t, schema, `{"argument":null}`); len(v) != 0 {
		t.Fatal(v)
	}
	if len(validate(t, schema, `{"argument":0}`)) == 0 {
		t.Fatal("0 accepted")
	}
}

func TestActionSchemaPreservesNativeKeywords(t *testing.T) {
	for _, argument := range []string{`{"anyOf":[{"type":"string"},{"type":"number"}]}`, `{"type":"number","minimum":0}`} {
		raw := actionParameters(argument)
		parsed, err := zParse(ActionSchemaResult, mustValue(t, raw))
		if err != nil || stringifyJS(parsed) != stringifyJS(mustValue(t, raw)) {
			t.Fatalf("%s: %v", argument, err)
		}
	}
}

func TestActionSchemaRejectsNonObjectOrNonJSONArguments(t *testing.T) {
	values := []any{nil, []any{}, newObject("type", undefined)}
	for _, argument := range values {
		raw := newObject("type", "object", "properties", newObject("argument", argument), "required", []any{"argument"}, "additionalProperties", false)
		if _, err := zParse(ActionSchemaResult, raw); err == nil {
			t.Fatalf("%v accepted", argument)
		}
	}
	// Non-finite defaults are not JSON values (DSH Infinity / NaN).
	for _, bad := range []float64{math.Inf(1), math.NaN()} {
		raw := newObject("type", "object", "properties", newObject("argument", newObject("type", "number", "default", bad)),
			"required", []any{"argument"}, "additionalProperties", false)
		if _, err := zParse(ActionSchemaResult, raw); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
}

func TestActionSchemaRetainsEnvelopeRequirements(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"type":"string"}`,
		`{"type":"object","properties":{"other":{"type":"string"}},"required":["argument"],"additionalProperties":false}`,
		`{"type":"object","properties":{"argument":{"type":"string"}},"required":["other"],"additionalProperties":false}`,
		`{"type":"object","properties":{"argument":{"type":"string"}},"required":["argument"],"additionalProperties":true}`,
	} {
		if _, err := zParse(ActionSchemaResult, mustValue(t, raw)); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
}
