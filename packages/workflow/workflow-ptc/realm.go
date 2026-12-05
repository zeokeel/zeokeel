// Port of DSH packages/workflow/workflow-ptc/src/realm.ts (host half only).
//
// Materializing script VM values as plain JSON happens INSIDE the guest
// (`materializeFromRealm` lives in the embedded guest source and runs in the
// confined Node process); the Go host only receives lossless JSON over the PTC
// wire. What the host needs from realm.ts is renderThrown.

package workflowptc

import "fmt"

// RenderThrown renders a thrown value to failure text without ever failing.
func RenderThrown(value any) (text string) {
	defer func() {
		if recover() != nil {
			text = "[unrenderable thrown value]"
		}
	}()
	switch typed := value.(type) {
	case nil:
		return "null"
	case error:
		if typed.Error() != "" {
			return typed.Error()
		}
		return fmt.Sprintf("%v", typed)
	case string:
		return typed
	default:
		return fmt.Sprint(value)
	}
}

// MaterializeError is DSH's realm materialization failure: the offending path
// and the reason.
type MaterializeError struct {
	Path   string
	Reason string
}

// Error implements error (`<path>: <reason>`).
func (e *MaterializeError) Error() string { return e.Path + ": " + e.Reason }

// MaterializeFromRealm validates one JSON-shaped value and returns a detached
// copy. PTC already transfers binding values as lossless JSON, so this exists
// for the exported surface DSH declares and for host-side validation of values
// a test harness hands in directly.
func MaterializeFromRealm(value any, root string) (any, error) {
	if root == "" {
		root = "value"
	}
	return materialize(value, root, map[any]bool{})
}

// materialize copies one JSON value, rejecting anything JSON cannot represent.
func materialize(value any, path string, seen map[any]bool) (any, error) {
	switch typed := value.(type) {
	case nil, bool, string:
		return typed, nil
	case float64:
		if isNonFinite(typed) {
			return nil, &MaterializeError{Path: path, Reason: "non-finite numbers are not JSON data"}
		}
		return typed, nil
	case []any:
		if seen[sliceIdentity(typed)] {
			return nil, &MaterializeError{Path: path, Reason: "circular references are not JSON data"}
		}
		seen[sliceIdentity(typed)] = true
		out := make([]any, 0, len(typed))
		for index, item := range typed {
			copied, err := materialize(item, fmt.Sprintf("%s[%d]", path, index), seen)
			if err != nil {
				return nil, err
			}
			out = append(out, copied)
		}
		delete(seen, sliceIdentity(typed))
		return out, nil
	case map[string]any:
		if seen[typed] {
			return nil, &MaterializeError{Path: path, Reason: "circular references are not JSON data"}
		}
		seen[typed] = true
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			copied, err := materialize(item, path+"."+key, seen)
			if err != nil {
				return nil, err
			}
			out[key] = copied
		}
		delete(seen, typed)
		return out, nil
	default:
		return nil, &MaterializeError{Path: path, Reason: "only plain objects and arrays are JSON data"}
	}
}
