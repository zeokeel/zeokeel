// Port of DSH packages/experimental/inspector/src/shared/identity.ts.

package inspector

import "fmt"

// InspectorID is a string branded with one Inspector identity role. Go's
// phantom parameter is documentation: every protocol boundary revalidates with
// InspectorIDOf.
type InspectorID[Role any] = string

// InspectorIDOf validates and brands a non-empty identifier received from or
// sent across a runtime boundary.
func InspectorIDOf[Role any](value string, label string) (InspectorID[Role], error) {
	if length := UTF16Length(value); length == 0 || length > 256 {
		return "", fmt.Errorf("inspector protocol: %s must contain 1 to 256 characters", label)
	}
	return value, nil
}
