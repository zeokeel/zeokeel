// Port of DSH packages/boot/plugin-market/src/types.ts.
//
// JSON-safe records and events of the plugin market Remote namespace.

package pluginmarket

import (
	"encoding/json"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// ChangedEvent announces that the configured index sources changed
// (`plugin-market/changed`, emit mode).
const ChangedEvent = "plugin-market/changed"

// Remote error codes (DSH RemoteErrorDetailsMap entries).
const (
	// CodeInvalidIndexURL is an index address invalid for its HTTP(S) or Git
	// source; details `{ url, reason }`.
	CodeInvalidIndexURL = "plugin-market/invalid-index-url"
	// CodeUnknownIndex is a URL that is not one of the configured index
	// sources; details `{ url }`.
	CodeUnknownIndex = "plugin-market/unknown-index"
	// CodeFetchFailed is a source that did not supply the index, or an index
	// over its size limit; details `{ url, reason }`.
	CodeFetchFailed = "plugin-market/fetch-failed"
	// CodeInvalidIndex is a fetched document that is not valid format-1 JSON;
	// details `{ url, path, reason }`.
	CodeInvalidIndex = "plugin-market/invalid-index"
	// CodeInvalidQuery is an out-of-range page request; details
	// `{ field, reason }`.
	CodeInvalidQuery = "plugin-market/invalid-query"
	// CodeSettingsUnavailable is a save without the settings service or this
	// service's profile entry; details `{}`.
	CodeSettingsUnavailable = "plugin-market/settings-unavailable"
	// CodeUnknownPlugin is a plugin or version the index does not list;
	// details `{ name, version }`.
	CodeUnknownPlugin = "plugin-market/unknown-plugin"
	// CodeDetailUnavailable is a detail document that exists but cannot be
	// read; details `{ reason }`.
	CodeDetailUnavailable = "plugin-market/detail-unavailable"
)

// MarketIndexSummary is one configured index source and what the last read
// learned about it.
type MarketIndexSummary struct {
	URL string `json:"url"`
	// Title is the market title from the last successful read.
	Title       *pm.LocalizedText `json:"title,omitempty"`
	Description *pm.LocalizedText `json:"description,omitempty"`
	// Error is the failure message of the last read when it failed.
	Error string `json:"error,omitempty"`
}

// MarketInstallationStatus is how a plugin relates to the profile's bundles.
type MarketInstallationStatus = string

// The MarketInstallationStatus values.
const (
	StatusNotInstalled     MarketInstallationStatus = "not-installed"
	StatusInstalled        MarketInstallationStatus = "installed"
	StatusUpdateAvailable  MarketInstallationStatus = "update-available"
	StatusDifferentVersion MarketInstallationStatus = "different-version"
	StatusProvided         MarketInstallationStatus = "provided"
)

// MarketInstallation is a plugin's installation status and the installed
// version when the profile reports one.
type MarketInstallation struct {
	Status           MarketInstallationStatus `json:"status"`
	InstalledVersion string                   `json:"installedVersion,omitempty"`
}

// MarketCompatibility is whether the running DSH version satisfies a
// version's `engines.dsh`, as DSH's installation check evaluates it.
type MarketCompatibility struct {
	Compatible bool
	// RuntimeVersion, Requirements (keyed `engines.dsh`), and Exempted are
	// present only when Compatible is false.
	RuntimeVersion string
	Requirements   map[string]string
	Exempted       bool
}

// MarshalJSON writes `{ compatible: true }` or the incompatible shape.
func (c MarketCompatibility) MarshalJSON() ([]byte, error) {
	if c.Compatible {
		return []byte(`{"compatible":true}`), nil
	}
	requirements := c.Requirements
	if requirements == nil {
		requirements = map[string]string{}
	}
	return json.Marshal(struct {
		Compatible     bool              `json:"compatible"`
		RuntimeVersion string            `json:"runtimeVersion"`
		Requirements   map[string]string `json:"requirements"`
		Exempted       bool              `json:"exempted"`
	}{false, c.RuntimeVersion, requirements, c.Exempted})
}

// MarketListingVersion is one listed version with its compatibility and the
// arguments that install it.
type MarketListingVersion struct {
	pmi.MarketVersion
	Install       pmi.MarketInstallTarget `json:"install"`
	Compatibility MarketCompatibility     `json:"compatibility"`
	// Update is whether `pluginManager.updateBundle` accepts this version for
	// the installed copy: the copy came from a Git commit, this version is
	// newer, and it pins a commit in the same repository and `path:`
	// directory.
	Update bool `json:"update"`
}

// MarketListingEntry is one index plugin with the profile-specific facts a
// market list displays.
type MarketListingEntry struct {
	Name        string                   `json:"name"`
	Title       *pm.LocalizedText        `json:"title,omitempty"`
	Description *pm.LocalizedText        `json:"description,omitempty"`
	Icon        string                   `json:"icon,omitempty"`
	Author      string                   `json:"author,omitempty"`
	Homepage    string                   `json:"homepage,omitempty"`
	Repository  *pmi.MarketRepository    `json:"repository,omitempty"`
	Metadata    pmi.MarketPluginMetadata `json:"metadata"`
	// Versions are non-empty, in descending SemVer precedence.
	Versions []MarketListingVersion `json:"versions"`
	// DefaultVersion is the version installed by default: the highest
	// compatible version without a prerelease tag, or the highest compatible
	// prerelease when the plugin lists no version without one; "" when no
	// such version is compatible.
	DefaultVersion string             `json:"defaultVersion,omitempty"`
	Installation   MarketInstallation `json:"installation"`
}

// The MarketSort kinds.
const (
	SortIndex     = "index"
	SortRelevance = "relevance"
	SortPublished = "published"
	SortKey       = "key"
)

// MarketSort is the order of search results; ties keep index order.
type MarketSort struct {
	Kind string `json:"kind"`
	// ID is the declared sort key of kind `key`.
	ID string `json:"id,omitempty"`
	// Direction is `asc` or `desc` for kinds `published` and `key`.
	Direction string `json:"direction,omitempty"`
}

// MarketQuery is one page request over one index; an id the index does not
// declare matches no plugin.
type MarketQuery struct {
	// Text is fuzzy text matched against the package name, author, keywords,
	// and every language of the title, description, and category and label
	// titles.
	Text *string `json:"text,omitempty"`
	// Category is the category id the plugin must have.
	Category *string `json:"category,omitempty"`
	// Labels are label ids the plugin must all have.
	Labels []string   `json:"labels,omitempty"`
	Sort   MarketSort `json:"sort"`
	// Offset is the number of matching plugins to skip; a non-negative
	// integer.
	Offset float64 `json:"offset"`
	// Limit is the largest number of plugins returned; an integer from 1 to
	// 100.
	Limit float64 `json:"limit"`
	// Refresh fetches again instead of using a cached document.
	Refresh bool `json:"refresh,omitempty"`
	// FetchedAt is the `fetchedAt` of an earlier page: answer from that
	// document while it is still cached, even after `cacheTtlMs`.
	FetchedAt *float64 `json:"fetchedAt,omitempty"`
}

// MarketSearchResult is one page of matching plugins with the index facts a
// market view displays.
type MarketSearchResult struct {
	URL         string                  `json:"url"`
	Title       pm.LocalizedText        `json:"title"`
	Description *pm.LocalizedText       `json:"description,omitempty"`
	Metadata    pmi.MarketIndexMetadata `json:"metadata"`
	// FetchedAt is the fetch time of the document answering this page, in
	// Unix milliseconds.
	FetchedAt int64 `json:"fetchedAt"`
	// Entries are the matching plugins of this page, in result order.
	Entries []MarketListingEntry `json:"entries"`
	// Total is the number of matching plugins across all pages.
	Total int `json:"total"`
	// NextOffset is the `offset` of the next page, or nil after the last.
	NextOffset *int `json:"nextOffset"`
}

// PluginDetailOrigin is where a detail document comes from: `locale`,
// `readme`, or `repository`.
type PluginDetailOrigin = string

// PluginDetail is a plugin's long description (Status `found`), or
// Status `none` when no source provides one.
type PluginDetail struct {
	Status string `json:"status"`
	// Origin, Markdown, and Document are set when Status is `found`.
	Origin   PluginDetailOrigin `json:"origin,omitempty"`
	Markdown *string            `json:"markdown,omitempty"`
	// Document is the opaque id image requests name to read files beside the
	// document (DSH PluginDetailDocumentId).
	Document string `json:"document,omitempty"`
}

// noDetail is `{ status: 'none' }`.
var noDetail = PluginDetail{Status: "none"}

// ReadEntryDetailOptions are the `readEntryDetail` options.
type ReadEntryDetailOptions struct {
	// Refresh reads again instead of reusing a cached result.
	Refresh bool `json:"refresh,omitempty"`
	// NpmFileSources names npm file CDNs to ask first for an npm version.
	NpmFileSources []string `json:"npmFileSources,omitempty"`
}
