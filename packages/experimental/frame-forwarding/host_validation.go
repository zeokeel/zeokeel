// Port of DSH packages/experimental/frame-forwarding/src/host/validation.ts.
//
// Validation of renderer viewports that enter the Host over Remote.

package frameforwarding

import (
	"fmt"
	"math"
	"strings"
)

const maxSafeInteger = 1<<53 - 1

// ViewportValidationError is DSH's ZodError for an invalid viewport: one issue
// per failed field, in schema order.
type ViewportValidationError struct {
	Issues []string
}

func (e *ViewportValidationError) Error() string {
	return "Invalid frame-forwarding viewport: " + strings.Join(e.Issues, "; ")
}

func natural(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && value >= 0 && value <= maxSafeInteger
}

// ParseFrameForwardingViewport parses a viewport received over Remote; size
// is bounded before native allocation.
func ParseFrameForwardingViewport(value FrameForwardingViewport) (FrameForwardingViewport, error) {
	var issues []string
	if !natural(value.Version) {
		issues = append(issues, "version: expected a nonnegative safe integer")
	}
	for _, axis := range []struct {
		name  string
		value float64
	}{{"width", value.Width}, {"height", value.Height}} {
		if !natural(axis.value) || axis.value < 1 || axis.value > 16384 {
			issues = append(issues, fmt.Sprintf("%s: expected an integer from 1 to 16384", axis.name))
		}
	}
	if math.IsNaN(value.DeviceScaleFactor) || value.DeviceScaleFactor <= 0 || value.DeviceScaleFactor > 16 {
		issues = append(issues, "deviceScaleFactor: expected a positive number at most 16")
	}
	if len(issues) > 0 {
		return FrameForwardingViewport{}, &ViewportValidationError{Issues: issues}
	}
	return value, nil
}
