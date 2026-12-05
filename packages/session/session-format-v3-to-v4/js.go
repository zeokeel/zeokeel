// Go-only helpers standing in for JavaScript built-ins used by the DSH sources
// of this package (`String(value)`, `path.isAbsolute`). See PARITY.md.

package sessionformatv3tov4

import (
	"regexp"
	"runtime"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// jsString renders a JSON value like JavaScript `String(value)`.
func jsString(v sf.Value) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return sf.FormatNumber(x)
	case []sf.Value:
		parts := make([]string, len(x))
		for i, it := range x {
			if it == nil || sf.IsUndefined(it) {
				continue
			}
			parts[i] = jsString(it)
		}
		return strings.Join(parts, ",")
	case *sf.Object:
		return "[object Object]"
	}
	if sf.IsUndefined(v) {
		return "undefined"
	}
	if n, ok := sf.AsNumber(v); ok {
		return sf.FormatNumber(n)
	}
	return ""
}

// isAbsolutePath mirrors Node's platform `path.isAbsolute`.
func isAbsolutePath(p string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(p, "/")
	}
	if p == "" {
		return false
	}
	if p[0] == '/' || p[0] == '\\' {
		return true
	}
	return len(p) > 2 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

var decimalIndex = regexp.MustCompile(`^(0|[1-9]\d*)$`)

// safeDecimal reports `/^(0|[1-9]\d*)$/.test(s) && Number.isSafeInteger(Number(s))`
// and returns the number.
func safeDecimal(s string) (float64, bool) {
	if !decimalIndex.MatchString(s) {
		return 0, false
	}
	v, err := sf.ParseJSON([]byte(s))
	if err != nil || !sf.IsSafeInteger(v) {
		return 0, false
	}
	n, _ := sf.AsNumber(v)
	return n, true
}

func isObject(v sf.Value) bool { _, ok := sf.AsObject(v); return ok }

func obj(v sf.Value) *sf.Object { o, _ := sf.AsObject(v); return o }

func isNonEmptyString(v sf.Value) bool { s, ok := v.(string); return ok && s != "" }

// numEq reports `value === n`.
func numEq(v sf.Value, n int) bool { return sf.StrictEqual(v, float64(n)) }

// intPtrValue converts `number | null` to a JSON value.
func intPtrValue(p *int) sf.Value {
	if p == nil {
		return nil
	}
	return float64(*p)
}

func intPtr(n int) *int { return &n }

func intPtrEq(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func includesValue(values []sf.Value, v sf.Value) bool {
	for _, it := range values {
		if sf.StrictEqual(it, v) {
			return true
		}
	}
	return false
}
