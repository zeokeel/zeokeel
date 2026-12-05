// Go-only internal helpers: DSH throws exceptions; this package's internals
// panic with a typed failure that every exported entry point recovers into an
// error return.

package sessionformatv1tov2

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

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

// rec mirrors the unchecked TypeScript cast `value as SessionFormatJsonObject`.
func rec(v sf.Value) *sf.Object { o, _ := v.(*sf.Object); return o }

func set(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}
