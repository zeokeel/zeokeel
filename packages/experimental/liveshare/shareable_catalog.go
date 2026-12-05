// Port of DSH packages/experimental/liveshare/src/host/shareable-catalog.ts.
//
// Installed-plugin Remote methods a share may offer its viewers. The catalog is
// read from the Host's live local Typert registry: every method the current
// composition registers belongs to a namespace, and namespaces that belong to
// DSH core services or LiveShare itself are excluded. The owner still chooses
// which of the remaining methods one share exposes; the catalog only states the
// offer, and never distinguishes read from write.

package liveshare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// ExcludedShareNamespaces are the namespaces whose methods never enter the
// share catalog.
var ExcludedShareNamespaces = map[string]bool{
	"session": true, "workspace": true, "workspaceFiles": true, "terminal": true, "settings": true,
	"credentials": true, "account": true, "job": true, "goals": true, "schedule": true,
	"subagents": true, "userQuestions": true, "messageFeedback": true, "llm": true,
	"pluginManager": true, "pluginMarket": true, "pluginRegistryProbe": true, "directoryPicker": true,
	"fileUploads": true, "skills": true, "toolResults": true, "remoteAccess": true,
	"sessionFeedback": true, "sessionReferenceResolver": true, "agentPresets": true, "liveshareShares": true,
}

// titleLanguages are the languages the owner-facing dialog can display.
var titleLanguages = []string{"en", "zh", "ja", "es", "fr", "de", "ru", "pt"}

// PluginMetadata is what one package contributes to a catalog group.
type PluginMetadata struct {
	// Package is the package name parsed from the descriptor id.
	Package *string
	// Titles are the localized plugin titles keyed by language.
	Titles map[string]string
	// Bundle is the feature bundle that introduces this component.
	Bundle string
	// Core reports whether the component belongs to a core profile bundle.
	Core bool
}

// PluginMetadataReader reads one package's display metadata.
type PluginMetadataReader func(packageName string) PluginMetadata

// PluginPackagesDirEnv names the directory holding installed DSH package
// metadata (package.json and locale/*.json), when a deployment supplies one.
// The Go build embeds the frontend's built output rather than a node_modules
// tree, so without this directory a package contributes only its name.
const PluginPackagesDirEnv = "ZEOKEEL_PLUGIN_PACKAGES_DIR"

// PackageRoot finds one package directory by looking for its manifest.
func PackageRoot(packageName string, searchPaths []string) string {
	if len(searchPaths) == 0 {
		if configured, ok := os.LookupEnv(PluginPackagesDirEnv); ok && configured != "" {
			searchPaths = []string{configured}
		}
	}
	for _, searchPath := range searchPaths {
		directory := filepath.Join(searchPath, packageName)
		manifestPath := filepath.Join(directory, "package.json")
		content, err := os.ReadFile(manifestPath)
		if err != nil {
			continue
		}
		var manifest struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(content, &manifest) != nil || manifest.Name != packageName {
			continue
		}
		return directory
	}
	return ""
}

// ReadTitles reads one package's localized plugin titles.
func ReadTitles(root string) map[string]string {
	titles := map[string]string{}
	for _, language := range titleLanguages {
		path := filepath.Join(root, "locale", language+".json")
		content, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var document struct {
			Meta struct {
				Title any `json:"title"`
			} `json:"meta"`
		}
		if json.Unmarshal(content, &document) != nil {
			continue
		}
		if title, ok := document.Meta.Title.(string); ok && title != "" {
			titles[language] = title
		}
	}
	if len(titles) == 0 {
		return nil
	}
	return titles
}

// ReadPluginMetadata reads one package's display metadata.
func ReadPluginMetadata(packageName string) PluginMetadata {
	root := PackageRoot(packageName, nil)
	metadata := PluginMetadata{Package: &packageName}
	if root != "" {
		metadata.Titles = ReadTitles(root)
	}
	return metadata
}

// ShareableViewerCatalog builds the catalog from the live local Typert
// registry.
func ShareableViewerCatalog(local *registry.LocalRegistry, readMetadata PluginMetadataReader) []ShareablePluginCatalog {
	if local == nil {
		return nil
	}
	if readMetadata == nil {
		readMetadata = ReadPluginMetadata
	}
	type group struct {
		metadata     PluginMetadata
		endpoints    map[string]bool
		descriptions map[string]string
	}
	byPlugin := map[string]*group{}
	order := []string{}
	for _, descriptor := range local.List() {
		if descriptor == nil {
			continue
		}
		namespace := descriptor.Namespace
		if namespace == "" || descriptor.Method == "" || ExcludedShareNamespaces[namespace] {
			continue
		}
		var packageName string
		if separator := strings.IndexByte(descriptor.ID, '#'); separator > 0 {
			packageName = descriptor.ID[:separator]
		}
		metadata := PluginMetadata{}
		if packageName != "" {
			metadata = readMetadata(packageName)
		}
		if metadata.Core {
			continue
		}
		groupKey := metadata.Bundle
		if groupKey == "" {
			groupKey = namespace
		}
		existing := byPlugin[groupKey]
		if existing == nil {
			existing = &group{metadata: metadata, endpoints: map[string]bool{}, descriptions: map[string]string{}}
			byPlugin[groupKey] = existing
			order = append(order, groupKey)
		}
		endpoint := namespace + "/" + descriptor.Method
		existing.endpoints[endpoint] = true
		if descriptor.Description != "" {
			existing.descriptions[endpoint] = descriptor.Description
		}
	}
	groups := make([]ShareablePluginCatalog, 0, len(order))
	for _, key := range order {
		entry := byPlugin[key]
		endpoints := make([]string, 0, len(entry.endpoints))
		for endpoint := range entry.endpoints {
			endpoints = append(endpoints, endpoint)
		}
		sort.Strings(endpoints)
		catalog := ShareablePluginCatalog{Plugin: key, Endpoints: endpoints}
		catalog.Package = entry.metadata.Package
		if len(entry.metadata.Titles) > 0 {
			catalog.Titles = entry.metadata.Titles
		}
		if len(entry.descriptions) > 0 {
			names := make([]string, 0, len(entry.descriptions))
			for name := range entry.descriptions {
				names = append(names, name)
			}
			sort.Strings(names)
			catalog.Descriptions = map[string]string{}
			for _, name := range names {
				catalog.Descriptions[name] = entry.descriptions[name]
			}
		}
		groups = append(groups, catalog)
	}
	sort.SliceStable(groups, func(left, right int) bool { return groups[left].Plugin < groups[right].Plugin })
	return groups
}

// descriptorOf is one local descriptor's catalog-relevant fields (test helper).
func descriptorOf(descriptor *protocol.InvocationDescriptor) (namespace, method, description string) {
	if descriptor == nil {
		return "", "", ""
	}
	return descriptor.Namespace, descriptor.Method, descriptor.Description
}
