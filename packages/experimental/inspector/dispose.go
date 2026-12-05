// Port of DSH packages/experimental/inspector/src/shared/dispose.ts.
//
// Ordered release of Inspector registrations before their source transport
// closes.

package inspector

import "fmt"

// DisposeFunc is one registration disposer.
type DisposeFunc func() error

// DisposeInspectorResources joins every registration disposer in reverse order,
// then closes the source even after failures, and aggregates what failed.
func DisposeInspectorResources(disposers []DisposeFunc, closeSource DisposeFunc, message string) error {
	failures := make([]error, 0)
	ordered := make([]DisposeFunc, 0, len(disposers)+1)
	for index := len(disposers) - 1; index >= 0; index-- {
		ordered = append(ordered, disposers[index])
	}
	if closeSource != nil {
		ordered = append(ordered, closeSource)
	}
	for _, dispose := range ordered {
		if dispose == nil {
			continue
		}
		if err := dispose(); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s: %v", message, failures)
	}
	return nil
}
