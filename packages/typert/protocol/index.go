// Port of DSH packages/typert/protocol/src/index.ts: the endpoint segment
// grammar. The `@Remote` / `@RemoteScope` decorators, TypertRemoteService and
// prototype markers have no Go counterpart: Go Services declare Remote
// methods with the Gateway's typed builders (packages/api/gateway
// `Unary`/`Stream` and their options), which produce InvocationDescriptors
// registered in `ctx.typert.local`.

package protocol

import (
	"fmt"
	"regexp"
)

var segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_$.-]+$`)

// IsTypertRemoteSegment tests one Remote name (namespace, method, lookup or
// Context segment) against the Connection endpoint grammar.
func IsTypertRemoteSegment(value string) bool {
	return value != "." && value != ".." && segmentPattern.MatchString(value)
}

// ValidateName fails unless value is a Remote segment (DSH validateName).
func ValidateName(subject, value string) error {
	if !IsTypertRemoteSegment(value) {
		return fmt.Errorf("typert-protocol: %s must contain only RPC endpoint segment characters", subject)
	}
	return nil
}
