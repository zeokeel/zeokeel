// Schemastery.Meta of DSH vendor/schemastery/src/index.ts: the metadata
// object attached by builder methods. Key order is insertion order, as the
// JavaScript object spread produces it, because it is visible in toJSON().

package schemastery

import "github.com/zeokeel/zeokeel/third_party/cosmokit"

// undefined is a meta value present as a key but dropped by JSON (DSH
// `{ ...meta, role, extra }` with `extra` undefined).
type undefinedT struct{}

var undefined = undefinedT{}

// Badge is one UI badge (`deprecated`, `experimental`).
type Badge struct {
	Text string `json:"text"`
	Type string `json:"type"`
}

// Pattern is a string pattern (`{ source, flags }` of a JavaScript RegExp).
type Pattern struct {
	Source string `json:"source"`
	Flags  string `json:"flags"`
}

// Meta is the ordered metadata of one schema node.
type Meta struct {
	keys   []string
	values map[string]any
}

func newMeta() *Meta { return &Meta{values: map[string]any{}} }

// clone is the shallow `{ ...meta }` copy.
func (m *Meta) clone() *Meta {
	out := &Meta{keys: append([]string(nil), m.keys...), values: make(map[string]any, len(m.values))}
	for k, v := range m.values {
		out.values[k] = v
	}
	return out
}

// with returns `{ ...meta, [key]: value }`.
func (m *Meta) with(key string, value any) *Meta {
	out := m.clone()
	out.set(key, value)
	return out
}

func (m *Meta) set(key string, value any) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

// Get returns one meta value; ok is false when the key is absent or holds
// `undefined`.
func (m *Meta) Get(key string) (any, bool) {
	value, ok := m.values[key]
	if !ok || value == undefined {
		return nil, false
	}
	return value, true
}

// Keys returns the meta keys in insertion order.
func (m *Meta) Keys() []string { return append([]string(nil), m.keys...) }

// Default is `meta.default` (nil when absent).
func (m *Meta) Default() any { v, _ := m.Get("default"); return v }

// HasDefault reports a non-nullable default.
func (m *Meta) HasDefault() bool { return !cosmokit.IsNullable(m.Default()) }

func (m *Meta) flag(key string) bool { v, _ := m.Get(key); b, _ := v.(bool); return b }

// Required is `meta.required`.
func (m *Meta) Required() bool { return m.flag("required") }

// Volatile is `meta.volatile`.
func (m *Meta) Volatile() bool { return m.flag("volatile") }

// Hidden is `meta.hidden`.
func (m *Meta) Hidden() bool { return m.flag("hidden") }

// Loose is `meta.loose`.
func (m *Meta) Loose() bool { return m.flag("loose") }

// Disabled is `meta.disabled`.
func (m *Meta) Disabled() bool { return m.flag("disabled") }

// Collapse is `meta.collapse`.
func (m *Meta) Collapse() bool { return m.flag("collapse") }

// Role is `meta.role`.
func (m *Meta) Role() string { v, _ := m.Get("role"); s, _ := v.(string); return s }

// Extra is `meta.extra`.
func (m *Meta) Extra() any { v, _ := m.Get("extra"); return v }

// Link is `meta.link`.
func (m *Meta) Link() string { v, _ := m.Get("link"); s, _ := v.(string); return s }

// Comment is `meta.comment`.
func (m *Meta) Comment() string { v, _ := m.Get("comment"); s, _ := v.(string); return s }

// Description is `meta.description`: a string, or a locale → text map after
// i18n (nil when absent).
func (m *Meta) Description() any { v, _ := m.Get("description"); return v }

// Pattern is `meta.pattern`.
func (m *Meta) Pattern() *Pattern { v, _ := m.Get("pattern"); p, _ := v.(*Pattern); return p }

// Badges is `meta.badges`.
func (m *Meta) Badges() []Badge { v, _ := m.Get("badges"); b, _ := v.([]Badge); return b }

func (m *Meta) number(key string) (float64, bool) {
	v, ok := m.Get(key)
	if !ok {
		return 0, false
	}
	return cosmokit.ToNumber(v)
}

// Max is `meta.max`.
func (m *Meta) Max() (float64, bool) { return m.number("max") }

// Min is `meta.min`.
func (m *Meta) Min() (float64, bool) { return m.number("min") }

// Step is `meta.step`.
func (m *Meta) Step() (float64, bool) { return m.number("step") }

// Set assigns one meta key in place, appending it to the key order when new
// (JavaScript `meta[key] = value`). Use only on a node this caller owns, such
// as one returned by Clone.
func (m *Meta) Set(key string, value any) { m.set(key, value) }

// Delete removes one meta key in place (JavaScript `delete meta[key]`).
func (m *Meta) Delete(key string) {
	if _, ok := m.values[key]; !ok {
		return
	}
	delete(m.values, key)
	for i, k := range m.keys {
		if k == key {
			m.keys = append(m.keys[:i:i], m.keys[i+1:]...)
			break
		}
	}
}
