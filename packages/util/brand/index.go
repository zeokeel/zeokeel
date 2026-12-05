// Port of DSH packages/util/brand/src/index.ts.
//
// Duplicate-install-safe nominal primitive helpers. A brand makes structurally
// identical strings or numbers non-interchangeable at the type level: a
// SessionId cannot be passed where a ToolCallId is expected. This package owns
// no concrete domain value and keeps no runtime identity or mutable state.

package brand

// Branded is the constraint satisfied by every string brand (DSH
// `Branded<B>`): a Go defined type whose underlying type is string.
type Branded interface{ ~string }

// BrandedNumber is the constraint satisfied by every numeric brand (DSH
// `BrandedNumber<B>`).
type BrandedNumber interface {
	~int | ~int32 | ~int64 | ~uint | ~uint32 | ~uint64 | ~float64
}

// BrandString applies a compile-time string brand without changing the value.
func BrandString[T Branded](value string) T { return T(value) }

// BrandNumber applies a compile-time number brand without changing the value.
func BrandNumber[T BrandedNumber, N BrandedNumber](value N) T { return T(value) }
