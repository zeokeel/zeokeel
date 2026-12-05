// Port of DSH packages/util/official-bundles/src/index.ts.
//
// Installation-owned bundle lists and the plugin manager's protected and
// presented packages, kept apart from the code that applies them.

package officialbundles

import pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"

// OfficialBundleCatalogEntry is offline discovery metadata; installation state
// and the requested version belong to the running host.
type OfficialBundleCatalogEntry struct {
	// PackageName is the exact npm package name accepted by the existing
	// bundle installer.
	PackageName string `json:"packageName"`
	// Platforms is the package-owned Host platform declaration, available
	// before installation.
	Platforms []string `json:"platforms,omitempty"`
	// Meta is the package-owned title and description, each keyed by language
	// id with an entry for every shipped language, and a self-contained icon,
	// embedded without provider code.
	Meta OfficialBundleMeta `json:"meta"`
}

// OfficialBundleMeta is OfficialBundleCatalogEntry.meta. Title and Description
// are always the translated form of LocalizedText.
type OfficialBundleMeta struct {
	Title       pm.LocalizedText `json:"title"`
	Description pm.LocalizedText `json:"description"`
	Icon        string           `json:"icon"`
}
