// Port of DSH packages/session/session-format/src/json.ts.

package sessionformat

// IsSessionFormatJsonObject tests whether a value is a non-null, non-array object.
func IsSessionFormatJsonObject(value Value) bool {
	_, ok := AsObject(value)
	return ok
}

// SessionFormatCount requires a non-negative safe integer without the
// JSON-unstable negative zero.
func SessionFormatCount(value Value, label string) (int, error) {
	if !IsSafeInteger(value) || IsNegativeZero(value) {
		return 0, Errorf("%s must be a non-negative safe integer", label)
	}
	n, _ := AsNumber(value)
	if n < 0 {
		return 0, Errorf("%s must be a non-negative safe integer", label)
	}
	return int(n), nil
}

// SessionFormatSafeInteger requires a safe integer without the JSON-unstable negative zero.
func SessionFormatSafeInteger(value Value, label string) (int, error) {
	if !IsSafeInteger(value) || IsNegativeZero(value) {
		return 0, Errorf("%s must be a safe integer", label)
	}
	n, _ := AsNumber(value)
	return int(n), nil
}

// SessionFormatVersion requires a non-negative integral format version. An
// empty label means "Session format version".
func SessionFormatVersion(value Value, label string) (int, error) {
	if label == "" {
		label = "Session format version"
	}
	return SessionFormatCount(value, label)
}

// InspectSessionFormatVersion reads only the version required for directional dispatch.
func InspectSessionFormatVersion(headerValue Value) (int, error) {
	o, ok := AsObject(headerValue)
	if !ok {
		return 0, Errorf("Session header must be a JSON object")
	}
	return SessionFormatVersion(o.At("version"), "")
}

// SnapshotSessionFormatJson detaches a caller-supplied lossless JSON value. An
// empty label means "Session value".
func SnapshotSessionFormatJson(value Value, label string) (Value, error) {
	if label == "" {
		label = "Session value"
	}
	snapshot, ok := CloneJSON(value)
	if !ok {
		return nil, Errorf("%s is not lossless JSON", label)
	}
	return snapshot, nil
}

// SnapshotSessionFormatHeader snapshots one logical header without inspecting
// an event body. An empty label means "Session header".
func SnapshotSessionFormatHeader(header Value, label string) (Header, error) {
	if label == "" {
		label = "Session header"
	}
	snapshot, err := SnapshotSessionFormatJson(header, label)
	if err != nil {
		return nil, err
	}
	o, ok := AsObject(snapshot)
	if !ok {
		return nil, Errorf("%s must be a JSON object", label)
	}
	if _, err := InspectSessionFormatVersion(o); err != nil {
		return nil, err
	}
	if _, ok := o.At("id").(string); !ok {
		return nil, Errorf("%s id must be a string", label)
	}
	if _, err := SessionFormatCount(o.At("createdAt"), label+" createdAt"); err != nil {
		return nil, err
	}
	if _, ok := o.At("isSeeded").(bool); !ok {
		return nil, Errorf("%s isSeeded must be a boolean", label)
	}
	if _, err := SessionFormatCount(o.At("delegationDepth"), label+" delegationDepth"); err != nil {
		return nil, err
	}
	return o, nil
}
