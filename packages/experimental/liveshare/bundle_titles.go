// Port of DSH packages/experimental/liveshare/src/host/bundle-titles.ts.
//
// User-facing bundle titles for the packages that register Remote methods. A
// shipped optional feature is a bundle package whose patch rows mount one or
// more component packages; preferring the containing bundle's localized title
// keeps the share dialog and the plugin page in agreement.

package liveshare

import (
	"sort"
	"strings"

	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
)

// BundleTitles are localized titles keyed by lowercase language id.
type BundleTitles map[string]string

// BundleTitleEntry is one bundle that introduces component packages.
type BundleTitleEntry struct {
	Name string
	// Titles is the localized title; nil on a core bundle that ships no
	// display metadata.
	Titles BundleTitles
	// Core reports whether this is a profile/core bundle rather than an
	// installable feature.
	Core bool
}

// coreBundles are the bundles whose rows are application plumbing, never
// separately installable features.
var coreBundles = func() map[string]bool {
	names := map[string]bool{}
	for _, template := range officialbundles.ProfileTemplates {
		for _, bundle := range template.Bundles {
			names[bundle] = true
		}
	}
	return names
}()

// BundleTitleMeta is one localized title source the share host reads.
type BundleTitleMeta struct {
	Title any
}

// BundleTitleRow is one bundle row that mounts a component package.
type BundleTitleRow struct {
	ModuleName string
}

// BundleTitleBundle is the subset of a plugin-manager bundle this module reads.
type BundleTitleBundle struct {
	Name string
	Meta *BundleTitleMeta
	Rows []BundleTitleRow
}

// BundleTitleSource is the subset of the plugin manager service this module
// reads.
type BundleTitleSource interface {
	ListBundles() ([]BundleTitleBundle, error)
}

// normalizeTitle normalizes one bundle title, which may be a literal string or a
// language map.
func normalizeTitle(title any) BundleTitles {
	if text, ok := title.(string); ok {
		if text == "" {
			return nil
		}
		return BundleTitles{"en": text}
	}
	record, ok := title.(map[string]any)
	if !ok {
		return nil
	}
	titles := BundleTitles{}
	for language, value := range record {
		if text, ok := value.(string); ok && text != "" {
			titles[strings.ToLower(language)] = text
		}
	}
	if len(titles) == 0 {
		return nil
	}
	return titles
}

// BundleTitleMap indexes every bundle's row module names to the bundle title
// that introduces them. DSH iterates the catalog in the order the plugin manager
// reports; a later bundle that mounts the same module wins, as it does there.
func BundleTitleMap(bundles []BundleTitleBundle) map[string]BundleTitleEntry {
	mapped := map[string]BundleTitleEntry{}
	for _, bundle := range bundles {
		if bundle.Name == "" {
			continue
		}
		core := coreBundles[bundle.Name]
		var titles BundleTitles
		if bundle.Meta != nil {
			titles = normalizeTitle(bundle.Meta.Title)
		}
		if titles == nil && !core {
			continue
		}
		entry := BundleTitleEntry{Name: bundle.Name, Titles: titles, Core: core}
		for _, row := range bundle.Rows {
			if row.ModuleName != "" {
				mapped[row.ModuleName] = entry
			}
		}
	}
	return mapped
}

// BundleTitlesOf reads the bundle titles of the current profile; a catalog that
// cannot be read leaves the map empty, because a missing bundle catalog is not a
// reason to fail the share itself.
func BundleTitlesOf(manager BundleTitleSource) map[string]BundleTitleEntry {
	if manager == nil {
		return map[string]BundleTitleEntry{}
	}
	bundles, err := manager.ListBundles()
	if err != nil {
		return map[string]BundleTitleEntry{}
	}
	return BundleTitleMap(bundles)
}

// sortedLanguages is a deterministic language order for tests and logs.
func sortedLanguages(titles BundleTitles) []string {
	languages := make([]string, 0, len(titles))
	for language := range titles {
		languages = append(languages, language)
	}
	sort.Strings(languages)
	return languages
}
