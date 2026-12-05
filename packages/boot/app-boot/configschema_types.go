// Port of DSH packages/boot/app-boot/src/config-schema/types.ts (the JSON
// Schema output shapes) and native.ts (the Schemastery graph identity check).
//
// The document is built from ordered JSON objects (session-format's *Object),
// because `--dump-config-schema` prints `JSON.stringify(dump, null, 2)` and the
// member order is part of the observable output.

package appboot

import (
	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ConfigSchemaDiagnostic is one collection or projection diagnostic, without
// independently collected config values.
type ConfigSchemaDiagnostic struct {
	Level string // "warning" | "error"
	// Path is the structural position in the discovered entry tree.
	Path    string
	HasPath bool
	Message string
}

// ConfigSchemaEntry is one declared entry and its generated Config reference.
type ConfigSchemaEntry struct {
	Path string
	// ID is the row's literal id, when it has one.
	ID    string
	HasID bool
	// Name is the row's literal plugin name; absent for a malformed row.
	Name    string
	HasName bool
	// Status is schema, partial, absent, unsupported, or error.
	Status string
	// ConfigRef defaults to #/$defs/unknownConfig.
	ConfigRef string
	// Tree marks a native Loader carrier whose config is not interpolated as an
	// ordinary plugin config: "group" or "include".
	Tree string
	// Native is the discovered Schemastery graph while the document is built.
	Native *schemastery.Schema
	// projectedLimitations are the projector's limitation messages, carried
	// from the projection to the entry's diagnostics.
	projectedLimitations []string
}

// collectedConfigEntry is ConfigSchemaEntry with its native schema.
type collectedConfigEntry = ConfigSchemaEntry

// IsNativeConfigSchema reports whether a plugin's Config export is a
// Schemastery graph (DSH checks its `Symbol.for('schemastery')` marker).
func IsNativeConfigSchema(value any) (*schemastery.Schema, bool) {
	schema, ok := value.(*schemastery.Schema)
	if !ok || schema == nil {
		return nil, false
	}
	if schema.Type == "" || schema.Meta() == nil {
		return nil, false
	}
	return schema, true
}

// valueAt returns one member of a JSON object value.
func valueAt(value sessionformat.Value, key string) (sessionformat.Value, bool) {
	object, ok := value.(*sessionformat.Object)
	if !ok || object == nil {
		return nil, false
	}
	return object.Get(key)
}

// objectValue returns the object form of a JSON value.
func objectValue(value sessionformat.Value) (*sessionformat.Object, bool) {
	object, ok := value.(*sessionformat.Object)
	return object, ok && object != nil
}

// copyObject shallow-copies an object's members in order.
func copyObject(object *sessionformat.Object, kv ...any) *sessionformat.Object {
	out := sessionformat.NewObject()
	if object != nil {
		object.Range(func(key string, value sessionformat.Value) bool {
			out.Set(key, value)
			return true
		})
	}
	for index := 0; index+1 < len(kv); index += 2 {
		out.Set(kv[index].(string), kv[index+1])
	}
	return out
}
