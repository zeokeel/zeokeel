// Port of DSH packages/api/gateway/src/access.ts.
//
// Resource resolution for non-owner access decisions: the resources one call
// or one forwarded event touches, read from validated arguments before any
// lookup or Context resolves them.

package gateway

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// RemoteAccessResource is one resource a call or event touches; Kind
// "global" carries no ID.
type RemoteAccessResource = protocol.RemoteAccessResource

var globalResources = []RemoteAccessResource{{Kind: protocol.GlobalResourceKind}}

// resourceParameters projects the declared parameters a resource resolver
// sees.
func resourceParameters(params []Param) []protocol.ResourceParameter {
	out := make([]protocol.ResourceParameter, len(params))
	for i, param := range params {
		out[i] = protocol.ResourceParameter{Name: param.Name, Wire: param.Wire}
	}
	return out
}

// resourceIDs is one source's resource ids, or invalid for a malformed value.
type resourceIDs struct {
	ids     []any
	invalid bool
}

type kindSource struct {
	kind   string
	source func() resourceIDs
}

// callResources resolves the resources one call touches. For each kind a
// `resources` reader of the method wins; otherwise lookup parameters and the
// Context identity contribute; otherwise the kind's registered default.
// Returns nil when the resources are invalid.
func callResources(table *remoteTable, method *Method, args map[string]any, signal context.Context) []RemoteAccessResource {
	var sources []kindSource
	set := func(kind string, source func() resourceIDs) {
		for i := range sources {
			if sources[i].kind == kind {
				sources[i].source = source
				return
			}
		}
		sources = append(sources, kindSource{kind, source})
	}
	positional := make([]any, 0, len(method.Params)+1)
	for _, param := range method.Params {
		positional = append(positional, args[param.Wire])
	}
	if method.Cancellation {
		positional = append(positional, signal)
	}
	for _, declaration := range table.resourceDeclarations() {
		set(declaration.Kind, func() (result resourceIDs) {
			var id any
			if declaration.Resolve != nil {
				defer func() {
					if recover() != nil {
						result = resourceIDs{invalid: true}
					}
				}()
				resolved, err := declaration.Resolve(protocol.ResourceResolveInput{Args: args, Parameters: resourceParameters(method.Params)})
				if err != nil {
					return resourceIDs{invalid: true}
				}
				id = resolved
			} else {
				id = defaultFieldID(method, args, declaration.Field)
			}
			switch id.(type) {
			case []any, []string:
				return resourceIDs{invalid: true}
			case nil:
				return resourceIDs{}
			}
			return resourceIDs{ids: []any{id}}
		})
	}
	for _, entry := range lookupResources(table, method, args) {
		ids := entry.ids
		set(entry.kind, func() resourceIDs { return resourceIDs{ids: ids} })
	}
	for _, kind := range sortedKeys(method.Resources) {
		reader := method.Resources[kind]
		set(kind, func() resourceIDs {
			return readIDs(func() (any, error) { return reader(positional...) }, resourceIDs{})
		})
	}
	resources := []RemoteAccessResource{}
	for _, source := range sources {
		if !collect(&resources, source.kind, source.source()) {
			return nil
		}
	}
	if len(resources) == 0 {
		return globalResources
	}
	return resources
}

// eventResources resolves the resources one forwarded notification touches.
// Returns nil when they are invalid.
func eventResources(readers map[string]ResourceReader, args []any) []RemoteAccessResource {
	if len(readers) == 0 {
		return globalResources
	}
	resources := []RemoteAccessResource{}
	for _, kind := range sortedKeys(readers) {
		reader := readers[kind]
		if !collect(&resources, kind, readIDs(func() (any, error) { return reader(args...) }, resourceIDs{invalid: true})) {
			return nil
		}
	}
	return resources
}

type kindIDs struct {
	kind string
	ids  []any
}

// lookupResources lists the ids lookup parameters and the Context identity
// name per kind: the Context identity first, then lookups in order.
func lookupResources(table *remoteTable, method *Method, args map[string]any) []kindIDs {
	var out []kindIDs
	add := func(kind string, id any) {
		for i := range out {
			if out[i].kind == kind {
				out[i].ids = append(out[i].ids, id)
				return
			}
		}
		out = append(out, kindIDs{kind, []any{id}})
	}
	if method.Scope != "" {
		if provider := table.context(method.Scope); provider != nil && provider.Resource != "" {
			add(provider.Resource, args[method.contextWire()])
		}
	}
	for _, param := range method.Params {
		if param.Lookup == "" {
			continue
		}
		provider := table.lookup(param.Lookup)
		id, present := args[param.Wire]
		if provider != nil && provider.Resource != "" && present {
			add(provider.Resource, id)
		}
	}
	return out
}

// readIDs reads resource identities: nil yields absent; a list must not be
// empty.
func readIDs(reader func() (any, error), absent resourceIDs) (result resourceIDs) {
	defer func() {
		if recover() != nil {
			result = resourceIDs{invalid: true}
		}
	}()
	value, err := reader()
	if err != nil {
		return resourceIDs{invalid: true}
	}
	switch v := value.(type) {
	case nil:
		return absent
	case []string:
		if len(v) == 0 {
			return resourceIDs{invalid: true}
		}
		ids := make([]any, len(v))
		for i, id := range v {
			ids[i] = id
		}
		return resourceIDs{ids: ids}
	case []any:
		if len(v) == 0 {
			return resourceIDs{invalid: true}
		}
		return resourceIDs{ids: v}
	}
	return resourceIDs{ids: []any{value}}
}

// collect appends one kind's ids; false when any is malformed.
func collect(resources *[]RemoteAccessResource, kind string, ids resourceIDs) bool {
	if ids.invalid {
		return false
	}
	for _, id := range ids.ids {
		text, ok := wireString(id)
		if !ok || text == "" {
			return false
		}
		*resources = append(*resources, RemoteAccessResource{Kind: kind, ID: text})
	}
	return true
}

// wireString reads a string from a Go string or a JSON string wire value.
func wireString(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case json.RawMessage:
		return jsonStringValue(v)
	}
	return "", false
}

// defaultFieldID reads a top-level argument, else that field of the first
// object argument.
func defaultFieldID(method *Method, args map[string]any, field string) any {
	for _, param := range method.Params {
		if param.Wire == field {
			return args[field]
		}
	}
	for _, param := range method.Params {
		value := args[param.Wire]
		raw, ok := value.(json.RawMessage)
		if !ok {
			if value == nil {
				continue
			}
			encoded, err := json.Marshal(value)
			if err != nil {
				continue
			}
			raw = encoded
		}
		fields, isObject := jsonObject(raw)
		if !isObject {
			continue
		}
		member, present := fields[field]
		if !present {
			return nil
		}
		var decoded any
		if json.Unmarshal(member, &decoded) != nil {
			return nil
		}
		return decoded
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
