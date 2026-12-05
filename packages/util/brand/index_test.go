// Port of DSH packages/util/brand/tests/brand.spec.ts.

package brand

import "testing"

type eventOrdinal int64

type sessionID string

func TestBrandsANumberWithoutChangingItsRuntimeValue(t *testing.T) {
	value := BrandNumber[eventOrdinal](7)
	if value != 7 {
		t.Fatalf("value = %d", value)
	}
	var _ eventOrdinal = value // compile-time: the brand is the declared type
}

func TestBrandsAStringWithoutChangingItsRuntimeValue(t *testing.T) {
	id := BrandString[sessionID]("s-1")
	if string(id) != "s-1" {
		t.Fatalf("id = %q", id)
	}
}
