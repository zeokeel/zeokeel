// Port of DSH packages/util/plugin-market-index/src/types.ts.
//
// Validated plugin market index records.

package pluginmarketindex

import (
	"bytes"
	"encoding/json"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// Record is DSH `Readonly<Record<string, T>>` with JavaScript own-key order
// (array-index keys ascending, then insertion order), which JSON marshalling
// keeps. The zero value is an empty record.
type Record[T any] struct {
	keys   []string
	values map[string]T
}

// Keys returns the ids in order.
func (r Record[T]) Keys() []string { return append([]string(nil), r.keys...) }

// Len is the number of ids.
func (r Record[T]) Len() int { return len(r.keys) }

// Get returns one id's value (DSH `Object.hasOwn` + index).
func (r Record[T]) Get(id string) (T, bool) {
	value, ok := r.values[id]
	return value, ok
}

// Has reports whether id is an own key.
func (r Record[T]) Has(id string) bool {
	_, ok := r.values[id]
	return ok
}

// set defines an own member, keeping JavaScript key order.
func (r *Record[T]) set(id string, value T) {
	if r.values == nil {
		r.values = map[string]T{}
	}
	if _, ok := r.values[id]; !ok {
		r.keys = insertKey(r.keys, id)
	}
	r.values[id] = value
}

// MarshalJSON writes the record as an object in key order.
func (r Record[T]) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, key := range r.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(r.values[key])
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// MarketDeclaration is a market-declared category or label: an opaque id's
// display title.
type MarketDeclaration struct {
	Title pm.LocalizedText `json:"title"`
}

// MarketSortKeyDeclaration is a market-declared sort key: its display title
// and initial direction (`asc` or `desc`).
type MarketSortKeyDeclaration struct {
	Title pm.LocalizedText `json:"title"`
	Order string           `json:"order"`
}

// MarketIndexMetadata is the market-defined declarations; absent groups are
// empty records.
type MarketIndexMetadata struct {
	Categories Record[MarketDeclaration]        `json:"categories"`
	Labels     Record[MarketDeclaration]        `json:"labels"`
	SortKeys   Record[MarketSortKeyDeclaration] `json:"sortKeys"`
}

// MarketPluginMetadata is the market-defined values of one plugin; category,
// label, and sort-key ids require index declarations.
type MarketPluginMetadata struct {
	Category string `json:"category,omitempty"`
	// Keywords are free-form strings, conventionally from package keywords;
	// absent or null input becomes an empty array.
	Keywords []string `json:"keywords"`
	Labels   []string `json:"labels"`
	// SortKeys omits unavailable values (absent or null in JSON); zero remains
	// a measured value.
	SortKeys Record[float64] `json:"sortKeys"`
}

// MarketRepository is where a plugin's source code is published; display
// only, never an install source.
type MarketRepository struct {
	// URL is the absolute http(s) URL of the repository's web page, without
	// credentials, query, or fragment.
	URL string `json:"url"`
	// Directory is the relative POSIX directory of the package inside the
	// repository; "" means the repository root.
	Directory string `json:"directory,omitempty"`
}

// MarketSource is where one exact version is installed from: Type `npm`
// (Registry: http(s) registry URL; "" means the installing client's
// configured registry) or `git` (URL: canonical https repository URL without
// credentials, query, or fragment; Commit: lowercase 40-hex-digit commit SHA;
// Path: relative POSIX package directory, "" for the repository root).
type MarketSource struct {
	Type     string `json:"type"`
	Registry string `json:"registry,omitempty"`
	URL      string `json:"url,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Path     string `json:"path,omitempty"`
}

// MarketEngines is the runtime requirements of one version.
type MarketEngines struct {
	// Dsh is the SemVer range of DSH versions the version runs on; "" means
	// any DSH version.
	Dsh string `json:"dsh,omitempty"`
}

// MarketVersion is one installable version of a plugin.
type MarketVersion struct {
	// Version is the exact SemVer version, unique within its plugin.
	Version string `json:"version"`
	// PublishTimestamp is the publish time of Version in Unix seconds.
	PublishTimestamp int64         `json:"publishTimestamp"`
	Source           MarketSource  `json:"source"`
	Engines          MarketEngines `json:"engines"`
}

// MarketPlugin is one installable bundle and its listed versions.
type MarketPlugin struct {
	// Name is the npm package name, unique within its index.
	Name        string            `json:"name"`
	Title       *pm.LocalizedText `json:"title,omitempty"`
	Description *pm.LocalizedText `json:"description,omitempty"`
	// Icon is a base64 `data:` URL or absolute URL; a relative index
	// reference is already resolved against the index URL.
	Icon   string `json:"icon,omitempty"`
	Author string `json:"author,omitempty"`
	// Homepage is the absolute http(s) URL of a page about the plugin.
	Homepage string `json:"homepage,omitempty"`
	// Repository is the web page of the plugin's source repository and its
	// package directory; display only.
	Repository *MarketRepository    `json:"repository,omitempty"`
	Metadata   MarketPluginMetadata `json:"metadata"`
	// Versions is non-empty, in descending SemVer precedence.
	Versions []MarketVersion `json:"versions"`
}

// MarketIndex is one validated format-1 index; members the format does not
// define are dropped.
type MarketIndex struct {
	Format      int                 `json:"format"`
	Title       pm.LocalizedText    `json:"title"`
	Description *pm.LocalizedText   `json:"description,omitempty"`
	Metadata    MarketIndexMetadata `json:"metadata"`
	// Plugins are in the index's default order.
	Plugins []MarketPlugin `json:"plugins"`
}

// MarketInstallTarget is the arguments that install one exact version.
type MarketInstallTarget struct {
	// Spec is the install spec accepted by `pnpm add`.
	Spec string `json:"spec"`
	// Registry is the registry to ask first; "" means the installing client's
	// configured registry.
	Registry string `json:"registry,omitempty"`
}
