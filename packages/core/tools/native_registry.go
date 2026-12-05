// Port of DSH packages/core/tools/src/native-registry.ts.
//
// Registry whose entries are model-callable tools.

package tools

import "github.com/zeokeel/zeokeel/packages/core/scope"

// NativeToolRegistry is a registry whose entries are its registrations plus
// the entries of the registries it includes. As a root, it offers every
// registration its scope sees.
type NativeToolRegistry struct {
	entries *ToolEntries
}

// NewNativeToolRegistry creates a registry; label names it in duplicate and
// cycle diagnostics ("" = "a native tool registry").
func NewNativeToolRegistry(label string) *NativeToolRegistry {
	if label == "" {
		label = "a native tool registry"
	}
	return &NativeToolRegistry{entries: NewToolEntries(label)}
}

// Register implements ToolRegistry.
func (r *NativeToolRegistry) Register(tool *ToolDefinition) (func(), error) {
	return r.entries.Register(tool)
}

// Include implements ToolRegistry.
func (r *NativeToolRegistry) Include(registry ToolSource) (func(), error) {
	return r.entries.Include(registry)
}

// Get implements ToolSource.
func (r *NativeToolRegistry) Get(name string, viewing scope.ScopeKey) (*ToolDefinition, error) {
	return r.entries.Get(name, viewing)
}

// GetAll implements ToolSource.
func (r *NativeToolRegistry) GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	return r.entries.GetAll(viewing)
}
