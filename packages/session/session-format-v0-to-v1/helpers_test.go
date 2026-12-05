// Go-only test helpers: relaxed JavaScript object literals (single quotes,
// bare keys, trailing commas, numeric separators) parsed into sf values, and
// vitest-like assertions (toEqual, toMatchObject, toThrow).

package sessionformatv0tov1

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentPart(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' }

// jsToJSON converts a relaxed JS literal into strict JSON text.
func jsToJSON(src string) string {
	src = strings.ReplaceAll(src, "Number.MAX_SAFE_INTEGER", "9007199254740991")
	var b strings.Builder
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\'' || c == '"':
			quote := c
			b.WriteByte('"')
			i++
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' {
					if src[i+1] == '\'' {
						b.WriteByte('\'')
					} else {
						b.WriteByte('\\')
						b.WriteByte(src[i+1])
					}
					i += 2
					continue
				}
				if src[i] == '"' {
					b.WriteString(`\"`)
				} else {
					b.WriteByte(src[i])
				}
				i++
			}
			b.WriteByte('"')
			i++
		case isIdentStart(c):
			j := i
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			word := src[i:j]
			k := j
			for k < len(src) && (src[k] == ' ' || src[k] == '\n' || src[k] == '\t') {
				k++
			}
			if k < len(src) && src[k] == ':' {
				b.WriteString(`"` + word + `"`)
			} else {
				b.WriteString(word)
			}
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '_' || src[j] == '.' || src[j] == 'e' || src[j] == 'E') {
				if src[j] != '_' {
					b.WriteByte(src[j])
				}
				j++
			}
			i = j
		case c == ',':
			k := i + 1
			for k < len(src) && (src[k] == ' ' || src[k] == '\n' || src[k] == '\t' || src[k] == '\r') {
				k++
			}
			if k < len(src) && (src[k] == '}' || src[k] == ']') {
				i++
				continue
			}
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// js parses a relaxed JS literal.
func js(src string) sf.Value {
	v, err := sf.ParseJSON([]byte(jsToJSON(src)))
	if err != nil {
		panic("bad js literal: " + err.Error() + "\n" + jsToJSON(src))
	}
	return v
}

func obj(src string) *sf.Object { return js(src).(*sf.Object) }

func arr(src string) []sf.Value { return js(src).([]sf.Value) }

// clone deep-copies a value.
func clone(v sf.Value) sf.Value { c, _ := sf.CloneJSON(v); return c }

// cat concatenates row slices.
func cat(parts ...any) []sf.Value {
	var out []sf.Value
	for _, p := range parts {
		switch x := p.(type) {
		case []sf.Value:
			out = append(out, x...)
		default:
			out = append(out, x)
		}
	}
	return out
}

func artifactValue(a *sf.Artifact) sf.Value {
	events := make([]sf.Value, len(a.Events))
	for i, e := range a.Events {
		events[i] = e
	}
	return sf.NewObject("header", a.Header, "inheritedEventCount", a.InheritedEventCount, "events", events)
}

func eventsValue(a *sf.Artifact) []sf.Value {
	events := make([]sf.Value, len(a.Events))
	for i, e := range a.Events {
		events[i] = e
	}
	return events
}

func expectEqual(t *testing.T, got, want sf.Value, msg ...string) {
	t.Helper()
	if !sf.DeepEqual(got, want) {
		t.Fatalf("%s\n got: %s\nwant: %s", strings.Join(msg, " "), sf.Stringify(got), sf.Stringify(want))
	}
}

// matchObject mirrors vitest toMatchObject.
func matchObject(got, pattern sf.Value) bool {
	switch p := pattern.(type) {
	case *sf.Object:
		g, ok := sf.AsObject(got)
		if !ok {
			return false
		}
		for _, k := range p.Keys() {
			if !g.Has(k) || !matchObject(g.At(k), p.At(k)) {
				return false
			}
		}
		return true
	case []sf.Value:
		g, ok := sf.AsArray(got)
		if !ok || len(g) != len(p) {
			return false
		}
		for i := range p {
			if !matchObject(g[i], p[i]) {
				return false
			}
		}
		return true
	}
	return sf.DeepEqual(got, pattern)
}

func expectMatch(t *testing.T, got, pattern sf.Value) {
	t.Helper()
	if !matchObject(got, pattern) {
		t.Fatalf("no match\n got: %s\nwant: %s", sf.Stringify(got), sf.Stringify(pattern))
	}
}

func expectOK(t *testing.T, err error, msg ...string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: unexpected error: %v", strings.Join(msg, " "), err)
	}
}

// expectThrow requires an error matching pattern (regexp; "" matches any).
func expectThrow(t *testing.T, err error, pattern string, msg ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error matching %q", strings.Join(msg, " "), pattern)
	}
	if pattern != "" && !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("%s: error %q does not match %q", strings.Join(msg, " "), err.Error(), pattern)
	}
}

func expectUnsupported(t *testing.T, err error) {
	t.Helper()
	if err == nil || !sf.IsUnsupportedMigration(err) {
		t.Fatalf("expected SessionFormatUnsupportedMigrationError, got %v", err)
	}
}

// ok unwraps a (value, error) pair; an error panics, failing the test with a stack.
func ok[T any](v T, err error) T {
	if err != nil {
		panic(fmt.Sprintf("unexpected error: %v", err))
	}
	return v
}

func errOf[T any](_ T, err error) error { return err }

func TestJSLiteralHelper(t *testing.T) {
	got := sf.Stringify(js(`{ type: 'a', 'b-c': "d'e", n: 2_147_483_648, arr: [1, 'x',], nested: { ok: true, }, }`))
	want := `{"type":"a","b-c":"d'e","n":2147483648,"arr":[1,"x"],"nested":{"ok":true}}`
	if got != want {
		t.Fatalf("%s", got)
	}
}

// merge mirrors `{ ...o, ...overrides }` (an Undefined override deletes).
func merge(o *sf.Object, overrides *sf.Object) *sf.Object {
	c := o.Clone()
	for _, k := range overrides.Keys() {
		c.Set(k, overrides.At(k))
	}
	return c
}

// withData mirrors `{ ...event, data: { ...event.data, ...overrides } }`.
func withData(event sf.Value, overrides string) *sf.Object {
	e := event.(*sf.Object)
	return e.With("data", merge(e.At("data").(*sf.Object), obj(overrides)))
}

func expectLen(t *testing.T, a *sf.Artifact, err error, n int) {
	t.Helper()
	expectOK(t, err)
	if len(a.Events) != n {
		t.Fatalf("expected %d events, got %d", n, len(a.Events))
	}
}
