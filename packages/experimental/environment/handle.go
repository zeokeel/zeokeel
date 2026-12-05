// Port of DSH packages/experimental/environment/src/handle.ts.
//
// Provider-owned identifiers for registered execution environments.

package environment

import "errors"

// Handle is a stable provider-owned registry key; display names do not
// identify an environment (DSH `EnvironmentHandle`, a branded string).
type Handle string

// NewHandle admits a non-empty provider identifier without interpreting its
// format. The error text is zod's `z.string().min(1)` message, as DSH reports.
func NewHandle(value string) (Handle, error) {
	if value == "" {
		return "", errors.New("String must contain at least 1 character(s)")
	}
	return Handle(value), nil
}
