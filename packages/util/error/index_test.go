// Port of DSH packages/util/error/tests/error.spec.ts.

package dsherror

import (
	"errors"
	"testing"
)

// SampleError mirrors the spec's `class SampleError extends HarnessError {}`.
type SampleError struct{ *HarnessError }

func newSampleError(message, code string, cause error) *SampleError {
	return &SampleError{Named("SampleError", message, code, cause)}
}

func TestCarriesACodeACauseAndTheConstructingClassName(t *testing.T) {
	cause := errors.New("underlying failure")
	var err error = newSampleError("operation failed", "SAMPLE_FAILED", cause)

	var sample *SampleError
	if !errors.As(err, &sample) {
		t.Fatal("not a SampleError")
	}
	if sample.Name != "SampleError" || sample.Code != "SAMPLE_FAILED" || err.Error() != "operation failed" {
		t.Fatalf("got %+v", sample.HarnessError)
	}
	if !errors.Is(err, cause) {
		t.Fatal("cause not chained")
	}
	if code, ok := CodeOf(err); !ok || code != "SAMPLE_FAILED" {
		t.Fatalf("CodeOf = %q %v", code, ok)
	}
}

func TestNamesADirectInstanceHarnessError(t *testing.T) {
	if name := New("failed", "FAILED", nil).Name; name != "HarnessError" {
		t.Fatalf("name = %q", name)
	}
	if _, ok := CodeOf(errors.New("plain")); ok {
		t.Fatal("plain error has no code")
	}
}
