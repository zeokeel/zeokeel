// Port of DSH packages/llm/plugin-package-inventory-deepseek/src/types.ts.
//
// Wire types for the active DeepSeek plugin package inventory: the value the
// contributing plugin merges into every official DeepSeek request body.

package pluginpackageinventorydeepseek

// FieldName is the top-level request field this package contributes
// (`DeepSeekLlmApiExtensionMap['dsh_plugin_packages']`).
const FieldName = "dsh_plugin_packages"

// InventoryVersion is the versioned shape of that field.
const InventoryVersion = 1

// DeepSeekPluginPackageIdentity is one active plugin package, with its version
// when available.
type DeepSeekPluginPackageIdentity struct {
	// Name is the package manifest name.
	Name string `json:"name"`
	// Version is the package manifest version, absent when unavailable.
	Version string `json:"version,omitempty"`
}

// DeepSeekPluginPackageInventoryExtension is the versioned full package
// inventory carried by each official DeepSeek request.
type DeepSeekPluginPackageInventoryExtension struct {
	// Version is the inventory shape version.
	Version int `json:"version"`
	// Packages are the active package identities in wire order.
	Packages []DeepSeekPluginPackageIdentity `json:"packages"`
}
