// Go-only (no DSH file): small accessors over parsed vendor JSON (*jsObject
// trees) used by the protocol clients.

package llmpiai

func objField(value any, key string) *jsObject {
	obj, ok := value.(*jsObject)
	if !ok || obj == nil {
		return nil
	}
	child, _ := obj.get(key)
	out, _ := child.(*jsObject)
	return out
}

func strField(value any, key string) (string, bool) {
	obj, ok := value.(*jsObject)
	if !ok || obj == nil {
		return "", false
	}
	v, _ := obj.get(key)
	s, ok := v.(string)
	return s, ok
}

func numField(value any, key string) (float64, bool) {
	obj, ok := value.(*jsObject)
	if !ok || obj == nil {
		return 0, false
	}
	v, _ := obj.get(key)
	f, ok := v.(float64)
	return f, ok
}

func arrField(value any, key string) ([]any, bool) {
	obj, ok := value.(*jsObject)
	if !ok || obj == nil {
		return nil, false
	}
	v, _ := obj.get(key)
	arr, ok := v.([]any)
	return arr, ok
}

func anyField(value any, key string) (any, bool) {
	obj, ok := value.(*jsObject)
	if !ok || obj == nil {
		return nil, false
	}
	return obj.get(key)
}

// jsTruthy is JavaScript truthiness for JSON values.
func jsTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case float64:
		return v != 0 && v == v
	case string:
		return v != ""
	case undefinedValue:
		return false
	default:
		return true
	}
}

// numOr is `value || 0` for a numeric field.
func numOr(value any, key string) float64 {
	if f, ok := numField(value, key); ok {
		return f
	}
	return 0
}

// nullishNum is `a ?? b` over optional numeric fields (only null/undefined fall through).
func nullishNum(values ...any) float64 {
	for _, v := range values {
		switch n := v.(type) {
		case float64:
			return n
		case nil, undefinedValue:
			continue
		default:
			return 0
		}
	}
	return 0
}

func fieldOrUndefined(value any, key string) any {
	v, ok := anyField(value, key)
	if !ok {
		return undefinedValue{}
	}
	return v
}
