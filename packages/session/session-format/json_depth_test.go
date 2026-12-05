// Go-only: writeJS/MarshalJS must refuse a cyclic (or unbounded) value rather
// than recursing until the goroutine stack overflows (DSH's JSON.stringify
// throws a TypeError on a circular structure).

package sessionformat

import (
	"errors"
	"strings"
	"testing"
)

func TestMarshalJSRefusesCyclicValues(t *testing.T) {
	cyclic := NewObject()
	cyclic.Set("self", cyclic)
	if _, err := MarshalJS(cyclic); !errors.Is(err, ErrDeepJSON) {
		t.Fatalf("cyclic object error = %v", err)
	}
	array := []Value{nil}
	array[0] = array
	if _, err := MarshalJS(array); !errors.Is(err, ErrDeepJSON) {
		t.Fatalf("cyclic array error = %v", err)
	}
	if Stringify(cyclic) != "" {
		t.Fatal("Stringify must report the failure as empty text")
	}
}

func TestMarshalJSAcceptsDeepButFiniteValues(t *testing.T) {
	var value Value = "leaf"
	for depth := 0; depth < 5000; depth++ {
		value = []Value{value}
	}
	encoded, err := MarshalJS(value)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	if strings.Count(text, "[") != 5000 || strings.Count(text, "]") != 5000 || !strings.Contains(text, `"leaf"`) {
		t.Fatal("deep value changed shape")
	}
}
