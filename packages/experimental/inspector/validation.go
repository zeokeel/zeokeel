// Port of DSH packages/experimental/inspector/src/shared/validation.ts.
//
// Shared exact-object readers for versioned Inspector wire protocols. DSH
// rejects unknown fields by name; the same messages and field allowlists are
// used here so a malformed frame fails with identical text on both sides.

package inspector

import (
	"fmt"
	"math"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// protocolError renders DSH's `inspector protocol: ...` failure. Messages that
// already carry the prefix (the Client Runtime and source codecs spell it out
// verbatim) are not prefixed twice.
func protocolError(message string) error {
	const prefix = "inspector protocol: "
	if len(message) >= len(prefix) && message[:len(prefix)] == prefix {
		return fmt.Errorf("%s", message)
	}
	return fmt.Errorf("inspector protocol: %s", message)
}

// ExactObject requires a plain object containing only the listed fields.
func ExactObject(value sessionformat.Value, keys []string, label string) (*sessionformat.Object, error) {
	object, ok := plainObject(value)
	if !ok {
		return nil, protocolError(label + " must be an object")
	}
	if err := ExactKeys(object, keys, label); err != nil {
		return nil, err
	}
	return object, nil
}

// ExactKeys rejects fields outside one versioned object's declared field set.
func ExactKeys(value *sessionformat.Object, keys []string, label string) error {
	allowed := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		allowed[key] = struct{}{}
	}
	for _, key := range value.Keys() {
		if _, ok := allowed[key]; !ok {
			return protocolError(fmt.Sprintf("%s has unknown field %s", label, quoteJSONString(key)))
		}
	}
	return nil
}

// WireID reads one non-empty opaque identifier.
func WireID[Role any](value sessionformat.Value, label string) (InspectorID[Role], error) {
	text, ok := value.(string)
	if !ok {
		return "", protocolError(label + " must be a string")
	}
	return InspectorIDOf[Role](text, label)
}

// OptionalString reads one optional string field.
func OptionalString(value *sessionformat.Object, key string) (string, bool, error) {
	item, present := value.Get(key)
	if !present {
		return "", false, nil
	}
	text, ok := item.(string)
	if !ok {
		return "", false, protocolError(key + " must be a string")
	}
	return text, true, nil
}

// OptionalBoolean reads one optional boolean field.
func OptionalBoolean(value *sessionformat.Object, key string) (bool, bool, error) {
	item, present := value.Get(key)
	if !present {
		return false, false, nil
	}
	flag, ok := item.(bool)
	if !ok {
		return false, false, protocolError(key + " must be a boolean")
	}
	return flag, true, nil
}

// OptionalNonNegativeNumber reads one optional non-negative finite number.
func OptionalNonNegativeNumber(value *sessionformat.Object, key string) (float64, bool, error) {
	item, present := value.Get(key)
	if !present {
		return 0, false, nil
	}
	number, ok := item.(float64)
	if !ok || number < 0 || isNotFinite(number) {
		return 0, false, protocolError(key + " must be a non-negative finite number")
	}
	return number, true, nil
}

// naturalProtocol reads one positive (or non-negative) safe integer with the
// `inspector protocol:` prefix used by the wire codecs.
func naturalProtocol(value sessionformat.Value, label string, zero bool) (int64, error) {
	number, ok := safeInteger(value)
	if !ok {
		return 0, protocolError(naturalExpectation(label, zero))
	}
	if zero && number < 0 {
		return 0, protocolError(naturalExpectation(label, zero))
	}
	if !zero && number < 1 {
		return 0, protocolError(naturalExpectation(label, zero))
	}
	return number, nil
}

// naturalInspector reads one positive (or non-negative) safe integer with the
// `inspector:` prefix used by resolveInspectorOptions.
func naturalInspector(value float64, name string, zero bool) (int64, error) {
	number, ok := safeInteger(value)
	if !ok || (zero && number < 0) || (!zero && number < 1) {
		return 0, fmt.Errorf("inspector: %s must be %s safe integer", name, naturalKind(zero))
	}
	return number, nil
}

func naturalExpectation(label string, zero bool) string {
	return fmt.Sprintf("%s must be %s safe integer", label, naturalKind(zero))
}

func naturalKind(zero bool) string {
	if zero {
		return "a non-negative"
	}
	return "a positive"
}

// safeInteger is `Number.isSafeInteger`.
func safeInteger(value sessionformat.Value) (int64, bool) {
	number, ok := value.(float64)
	if !ok || isNotFinite(number) || math.Trunc(number) != number {
		return 0, false
	}
	if math.Abs(number) > 9007199254740991 {
		return 0, false
	}
	return int64(number), true
}
