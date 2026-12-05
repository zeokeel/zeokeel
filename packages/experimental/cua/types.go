// Port of DSH packages/experimental/cua/src/types.ts,
// application-types.ts and access-types.ts (the host-visible types; the
// object API interfaces live in the embedded bridge).

package cua

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// CuaAppHandle is a helper-issued application selection.
type CuaAppHandle string

// CuaApplicationId is a native-provider digest of platform application
// metadata, separate from process and window handles.
type CuaApplicationId string

// CuaApplicationGrant is the identity shown to the human before application
// access is granted.
type CuaApplicationGrant struct {
	// ID is the native identity digest.
	ID CuaApplicationId `json:"id"`
	// Name is the application label presented when the decision was made.
	Name string `json:"name"`
	// ExecutablePath is the canonical executable path; "" when absent.
	ExecutablePath string `json:"executablePath,omitempty"`
	// IconPath is the native icon lookup target; "" when absent.
	IconPath string `json:"iconPath,omitempty"`
}

// CuaSystemPermission is a macOS privilege used by the native provider
// ("accessibility" or "screenRecording").
type CuaSystemPermission string

// CuaApplicationState is the saved grants and refused applications.
type CuaApplicationState struct {
	AllowedApps []CuaApplicationGrant `json:"allowedApps"`
	// BlockedApps are refusals from any session, excluding saved grants.
	BlockedApps         []CuaApplicationGrant `json:"blockedApps"`
	PersistentAvailable bool                  `json:"persistentAvailable"`
}

// CuaStartupCapabilities are the provider capabilities fixed when the
// provider is installed; runtime fields come from getCapabilities.
type CuaStartupCapabilities struct {
	// Platform is the CUA platform tag ("darwin" or "windows").
	Platform string `json:"platform"`
	// Methods are the supported operation names.
	Methods []string `json:"methods"`
	// AppLevelAccessibility reports application-scope accessibility reads.
	AppLevelAccessibility bool `json:"appLevelAccessibility"`
	// Keyboard lists the scopes accepting keyboard input.
	Keyboard []string `json:"keyboard"`
	// Browser reports browser support.
	Browser bool `json:"browser"`
	// CoordinateSpace names the native coordinate space.
	CoordinateSpace string `json:"coordinateSpace"`
	// SystemInput declares explicit system keyboard and mouse input.
	SystemInput bool `json:"systemInput,omitempty"`
}

// orderedMap is a JSON object keyed by string that keeps insertion order
// (a JS object's own-key order for non-integer keys), so stored records
// round-trip in DSH's on-disk shape.
type orderedMap[V any] struct {
	keys   []string
	values map[string]V
}

func newOrderedMap[V any]() *orderedMap[V] {
	return &orderedMap[V]{values: map[string]V{}}
}

func (m *orderedMap[V]) Len() int {
	if m == nil {
		return 0
	}
	return len(m.keys)
}

func (m *orderedMap[V]) Get(key string) (V, bool) {
	var zero V
	if m == nil {
		return zero, false
	}
	v, ok := m.values[key]
	return v, ok
}

func (m *orderedMap[V]) Set(key string, value V) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

func (m *orderedMap[V]) Keys() []string {
	if m == nil {
		return nil
	}
	return append([]string(nil), m.keys...)
}

// Clone is a shallow copy (DSH `{ ...object }`).
func (m *orderedMap[V]) Clone() *orderedMap[V] {
	out := newOrderedMap[V]()
	if m == nil {
		return out
	}
	for _, k := range m.keys {
		out.Set(k, m.values[k])
	}
	return out
}

func (m *orderedMap[V]) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	if m != nil {
		for i, k := range m.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			key, _ := json.Marshal(k)
			buf.Write(key)
			buf.WriteByte(':')
			value, err := json.Marshal(m.values[k])
			if err != nil {
				return nil, err
			}
			buf.Write(value)
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (m *orderedMap[V]) UnmarshalJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return fmt.Errorf("expected object")
	}
	m.keys, m.values = nil, map[string]V{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return err
		}
		key, _ := keyToken.(string)
		var value V
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		m.Set(key, value)
	}
	_, err = decoder.Token()
	return err
}

func (m *orderedMap[V]) Delete(key string) {
	if m == nil {
		return
	}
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
