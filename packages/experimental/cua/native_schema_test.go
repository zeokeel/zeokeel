// Port of DSH packages/experimental/cua/tests/native-schema.spec.ts (the
// cases that do not replace zod's toJSONSchema output with a module mock).

package cua

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

func setOf(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for k := range values {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sorted(values ...string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func mustNativeProtocol(t *testing.T) *NativeProtocolSchema {
	t.Helper()
	native, err := NativeProtocol(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return native
}

func TestNativeSchemaOpaqueWindowTargets(t *testing.T) {
	index := -1
	for i, option := range Request.options {
		if method, _ := option.field("method").(*zLiteral); method != nil && method.value == "screenshot" {
			index = i
		}
	}
	if index < 0 {
		t.Fatal("screenshot operation missing")
	}
	var document struct {
		OneOf []struct {
			Properties struct {
				Params struct {
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"params"`
			} `json:"properties"`
		} `json:"oneOf"`
	}
	if err := json.Unmarshal([]byte(mustNativeProtocol(t).JSON), &document); err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, document.OneOf[index].Properties.Params.Properties["windowId"]); err != nil {
		t.Fatal(err)
	}
	if got := compact.String(); got != `{"type":"string","minLength":1}` {
		t.Fatal(got)
	}
}

func TestNativeSchemaInvokeLocatorFieldsOnly(t *testing.T) {
	if got := setOf(mustNativeProtocol(t).Fields["invoke"]); !reflect.DeepEqual(got, sorted("appHandle", "snapshotId", "elementId", "windowId")) {
		t.Fatal(got)
	}
}

func TestNativeSchemaPressKeyModifiersWithoutEnum(t *testing.T) {
	native := mustNativeProtocol(t)
	if !native.Fields["pressKey"]["modifiers"] {
		t.Fatal("modifiers missing")
	}
	if _, ok := native.Enums["pressKey"]["modifiers"]; ok {
		t.Fatal("unexpected modifiers enum")
	}
}

func TestNativeSchemaKeyEventsDirectionEnumOnly(t *testing.T) {
	native := mustNativeProtocol(t)
	if got := setOf(native.Fields["sendKeyEvent"]); !reflect.DeepEqual(got, sorted("appHandle", "windowId", "key", "direction")) {
		t.Fatal(got)
	}
	if got := setOf(native.Enums["sendKeyEvent"]["direction"]); !reflect.DeepEqual(got, sorted("down", "up")) {
		t.Fatal(got)
	}
	for _, name := range []string{"modifiers", "key"} {
		if _, ok := native.Enums["sendKeyEvent"][name]; ok {
			t.Fatalf("unexpected %s enum", name)
		}
	}
}

func TestNativeSchemaToggleMouseEnums(t *testing.T) {
	native := mustNativeProtocol(t)
	if got := setOf(native.Fields["toggleMouse"]); !reflect.DeepEqual(got, sorted("appHandle", "windowId", "mouseButton", "direction")) {
		t.Fatal(got)
	}
	if got := setOf(native.Enums["toggleMouse"]["mouseButton"]); !reflect.DeepEqual(got, sorted("left", "right", "middle")) {
		t.Fatal(got)
	}
	if got := setOf(native.Enums["toggleMouse"]["direction"]); !reflect.DeepEqual(got, sorted("down", "up")) {
		t.Fatal(got)
	}
}

// Go-only stand-in for the mocked "retains optional resource fields" case:
// provider fields and private operations are merged without inventing
// required fields.
func TestNativeSchemaProviderExtensions(t *testing.T) {
	native, err := NativeProtocol(map[string]ZodObject{
		"getState": zObject("optionalLimit", zOptional(zNum())),
	}, []ZodObject{operation("privateProbe", "choice", zEnum("one", "two"))})
	if err != nil {
		t.Fatal(err)
	}
	if !native.Fields["getState"]["optionalLimit"] {
		t.Fatal("provider field missing")
	}
	if got := setOf(native.Enums["privateProbe"]["choice"]); !reflect.DeepEqual(got, sorted("one", "two")) {
		t.Fatal(got)
	}
	if native.Methods[len(native.Methods)-1] != "privateProbe" {
		t.Fatal(native.Methods)
	}
}

func TestNativeSchemaParameterFreeObject(t *testing.T) {
	if got := mustNativeProtocol(t).Fields["getCapabilities"]; len(got) != 0 {
		t.Fatal(got)
	}
}
