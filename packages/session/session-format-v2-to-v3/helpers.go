// Go-only internal helpers: DSH throws exceptions; this package's internals
// panic with a typed failure that every exported entry point recovers into an
// error return.

package sessionformatv2tov3

import (
	"fmt"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

type failure struct{ err error }

func throw(err error) { panic(failure{err}) }

func catch(errp *error) {
	if r := recover(); r != nil {
		if f, ok := r.(failure); ok {
			*errp = f.err
			return
		}
		panic(r)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		throw(err)
	}
	return v
}

func check(err error) {
	if err != nil {
		throw(err)
	}
}

func num(v sf.Value) float64 { n, _ := sf.AsNumber(v); return n }

func set(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

func eventType(event sf.Event) string { t, _ := event.At("type").(string); return t }

// jsString renders a value like a JavaScript template literal or String(value).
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
	return fmt.Sprint(v)
}

// jsonStringify renders `JSON.stringify(value)` ("undefined" for Undefined).
func jsonStringify(v sf.Value) string {
	if sf.IsUndefined(v) {
		return "undefined"
	}
	return sf.Stringify(v)
}

// errorString renders `String(error)` for a thrown Error.
func errorString(err error) string {
	if named, ok := err.(interface{ Name() string }); ok {
		return named.Name() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}
