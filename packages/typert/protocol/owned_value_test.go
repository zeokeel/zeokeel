// Port of DSH packages/typert/protocol/tests/owned-value.spec.ts.

package protocol

import "testing"

func TestOwnedValueReleasesOnceAcrossExplicitDisposal(t *testing.T) {
	value := map[string]string{"context": "owned"}
	releases := 0
	owned := NewTypertOwnedValue(value, func() { releases++ })
	if owned.Value["context"] != "owned" || !IsTypertOwnedValue(owned) {
		t.Fatal("owned value")
	}
	owned.Dispose()
	owned.Dispose()
	if releases != 1 {
		t.Fatalf("released %d times", releases)
	}
}

func TestOwnedValueRejectsBorrowedValues(t *testing.T) {
	for _, value := range []any{nil, 1, map[string]any{}, struct{}{}, "owned"} {
		if IsTypertOwnedValue(value) {
			t.Fatalf("%v is borrowed", value)
		}
	}
	// A value released without a callback still disposes idempotently.
	owned := NewTypertOwnedValue(7, nil)
	owned.Dispose()
	if !IsTypertOwnedValue(owned) || owned.Value != 7 {
		t.Fatal("borrowed payload")
	}
}
