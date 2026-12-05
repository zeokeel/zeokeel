// Port of the read-only half of DSH packages/boot/app-boot's profile package
// resolution: `src/profile.ts`'s runtime-resolution computation
// (`createRuntimeResolution`, `collectInstallationScopePackages`,
// `dependencyClosure`, `collectProfileScopePackages`,
// `installedProfilePackageNames`, `linkedProfileRoots`, `mergeBundlePlugins`,
// `bundlePluginConflict`, `packageDirFromAnchor`, `resolveBundleDir`,
// `reportBundlePluginWarnings`) and the `packageDir` routing of
// `src/profile-resolution/resolver.ts` that
// `src/profile-resolution/service.ts`'s `PluginPackages.packageOf` consults.
//
// DSH installs this table as an interception on Node's ESM and CommonJS
// resolvers. Go has no module loader to intercept: the Loader resolves plugin
// rows through the compile-time registry, so the same table is consulted
// directly by `PluginPackages` (PARITY.md). Everything else — the dependency
// traversal, first-resolution-wins, bundle bindings, linked roots, the
// bundle-binding conflict wording and `resolveBundleDir`'s failure text — is
// DSH's.

package appboot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/include"
)

// RuntimeResolutionScope selects which profile tree an entry serves.
const (
	// ScopeInstallation entries serve every profile of the installation.
	ScopeInstallation = "installation"
	// ScopeProfile entries serve only the active profile.
	ScopeProfile = "profile"
)

// RuntimeResolutionEntry is one package the runtime resolution supplies at the
// interception layer (DSH `RuntimeResolutionEntry`).
type RuntimeResolutionEntry struct {
	// Name is the bare package name.
	Name string
	// PackageDir is the package directory selected by the traversal.
	PackageDir string
	// Version is the selected package version when its manifest declares one.
	Version string
	// HasVersion reports whether the manifest declared a version.
	HasVersion bool
	// Declarer is the manifest whose dependency edge selected this package.
	Declarer string
	// Scope is ScopeInstallation or ScopeProfile.
	Scope string
}

// BundlePlugin binds the rows of one plugin package name to a bundle
// (DSH `BundlePlugin`).
type BundlePlugin struct {
	// Name is the bare package name of the rows.
	Name string
	// BundleDir is the package directory of the first bundle that inserts a
	// row of that name and declares the package as its own dependency.
	BundleDir string
}

// LinkedRoot is a profile `node_modules` entry linked outside the shared
// profiles tree and the active profile (DSH `LinkedRoot`).
type LinkedRoot struct {
	// Name is the profile `node_modules` entry name, including its scope.
	Name string
	// RealPath is the real directory, which need not hold a manifest.
	RealPath string
}

// RuntimeResolution is the complete package table for one profile launch
// (DSH `RuntimeResolution`).
type RuntimeResolution struct {
	// ProfilesDir contains every profile; its node_modules is the layer.
	ProfilesDir string
	// ProfileDir is the active profile directory ("" when none).
	ProfileDir string
	// LocalPackageNames are the profile's installed direct dependencies.
	LocalPackageNames []string
	// Entries are installation-scope entries followed by profile-scope ones.
	Entries []RuntimeResolutionEntry
	// BundlePlugins is the bundle each plugin package name is bound to.
	BundlePlugins []BundlePlugin
	// LinkedRoots are the active profile's external links, sorted by name.
	LinkedRoots []LinkedRoot
	// BundlePluginWarnings is one line per later bundle that binds a name
	// another bundle holds, declares another range, and reaches another copy.
	BundlePluginWarnings []string

	installationDirs []string
}

// RuntimeResolutionOptions are the inputs of CreateRuntimeResolution.
type RuntimeResolutionOptions struct {
	// InstallAnchor is the absolute package.json path of the installation (DSH
	// `installAnchor`). A path that cannot be read means the build supplies no
	// on-disk installation tree: the installation scope is then empty.
	InstallAnchor string
	// Profile is the loaded profile whose selected bundles may carry
	// profile-local plugins; nil resolves installation packages only.
	Profile *Profile
	// Home is the Harness home; empty resolves ZEOKEEL_HOME / ~/.zeokeel.
	Home string
	// Options are the bundle-loading inputs, used only to read a bundle
	// manifest this build materializes differently (Go-only).
	Options ProfileOptions
}

// CreateRuntimeResolution computes the runtime resolution without writing
// module-resolution files.
func CreateRuntimeResolution(options RuntimeResolutionOptions) (*RuntimeResolution, error) {
	profile := options.Profile
	profilesDir := filepath.Join(options.Home, ProfilesDir)
	resolution := &RuntimeResolution{ProfilesDir: profilesDir}
	if profile != nil {
		resolution.ProfileDir = profile.Dir
	}
	manifest, err := readOptionalProfileManifest(profile)
	if err != nil {
		return nil, err
	}
	skipped := map[string]bool{}
	if profile != nil {
		for _, skip := range profile.SkippedBundles {
			skipped[skip.PackageName] = true
		}
	}
	installation, err := collectInstallationScopePackages(options.InstallAnchor, skipped, options.Options)
	if err != nil {
		return nil, err
	}
	resolution.Entries = append(resolution.Entries, installation.render(ScopeInstallation)...)
	for _, entry := range installation.render(ScopeInstallation) {
		resolution.installationDirs = append(resolution.installationDirs, entry.PackageDir)
	}
	if profile != nil {
		resolution.LocalPackageNames = installedProfilePackageNames(profile, manifest)
		profilePackages, err := collectProfileScopePackages(profile, installation.names, options.Options)
		if err != nil {
			return nil, err
		}
		resolution.Entries = append(resolution.Entries, profilePackages...)
		roots, err := linkedProfileRoots(profile, profilesDir)
		if err != nil {
			return nil, err
		}
		resolution.LinkedRoots = roots
		plugins, warnings := mergeBundlePlugins(profile, options.Options)
		resolution.BundlePlugins = plugins
		resolution.BundlePluginWarnings = warnings
	}
	return resolution, nil
}

// ReportBundlePluginWarnings renders each bundle-binding warning once, prefixed
// as DSH's `reportBundlePluginWarnings` writes it to stderr.
func ReportBundlePluginWarnings(binName string, resolution *RuntimeResolution) string {
	var b strings.Builder
	for _, warning := range resolution.BundlePluginWarnings {
		fmt.Fprintf(&b, "%s: warning: %s\n", binName, warning)
	}
	return b.String()
}

// readOptionalProfileManifest reads the profile's own manifest; a synthetic
// profile without one has none.
func readOptionalProfileManifest(profile *Profile) (ProfileManifest, error) {
	if profile == nil {
		return nil, nil
	}
	p := filepath.Join(profile.Dir, "package.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	manifest, ok := parsed.(map[string]any)
	if !ok {
		return nil, errors.New(p + " must hold a JSON object")
	}
	return ProfileManifest(manifest), nil
}

// profileDependencyNames returns the dependency names a loader-visible plugin
// may import: dependencies, peers, then optional dependencies.
func profileDependencyNames(manifest map[string]any) []string {
	var out []string
	for _, field := range []string{"dependencies", "peerDependencies", "optionalDependencies"} {
		names := mapKeys(manifest[field])
		sort.Strings(names)
		out = append(out, names...)
	}
	return out
}

// mapKeys returns the keys of one JSON object value.
func mapKeys(value any) []string {
	object, _ := value.(map[string]any)
	names := make([]string, 0, len(object))
	for name := range object {
		names = append(names, name)
	}
	return names
}

// packageDirFromAnchor resolves a package's root directory from one anchor
// through Node's own node_modules lookup order: probe the require resolution
// paths for a directory holding the named manifest, without requiring the
// package to export `./package.json`.
func PackageDirFromAnchor(anchor, packageName string) (string, bool) {
	dir := filepath.Dir(anchor)
	for {
		candidate := filepath.Join(dir, "node_modules", filepath.FromSlash(packageName))
		if isFile(filepath.Join(candidate, "package.json")) {
			return candidate, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// isFile reports a regular file (symlinks followed).
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// realDirectory canonicalizes an existing directory (DSH `realModuleDirectory`).
func realDirectory(path string) (string, error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real, nil
	} else if errors.Is(err, fs.ErrNotExist) {
		return "", err
	} else {
		// A caller only needs the canonical spelling of a directory it created.
		return filepath.Abs(path)
	}
}

// canonicalAnchor keeps the anchor's file name while canonicalizing its
// directory, as DSH's `realModuleDirectory(dirname(anchor)) + basename(anchor)`.
func canonicalAnchor(anchor string) string {
	dir, err := realDirectory(filepath.Dir(anchor))
	if err != nil {
		dir = filepath.Dir(anchor)
	}
	return filepath.Join(dir, filepath.Base(anchor))
}

// readManifestFile reads one package manifest while traversing a dependency
// graph, without the profile-manifest labelling.
func readManifestFile(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, err
	}
	manifest, ok := decoded.(map[string]any)
	if !ok {
		return nil, errors.New(path + " must hold a JSON object")
	}
	return manifest, nil
}

// scopePackages is the collected installation-scope package table.
type scopePackages struct {
	names      map[string]bool
	dirs       map[string]string
	declarers  map[string]string
	versions   map[string]string
	hasVersion map[string]bool
	order      []string
}

func newScopePackages() *scopePackages {
	return &scopePackages{names: map[string]bool{}, dirs: map[string]string{},
		declarers: map[string]string{}, versions: map[string]string{}, hasVersion: map[string]bool{}}
}

func (s *scopePackages) add(name, dir, declarer, version string, hasVersion bool) {
	s.names[name] = true
	s.dirs[name] = dir
	s.declarers[name] = declarer
	s.versions[name] = version
	s.hasVersion[name] = hasVersion
	s.order = append(s.order, name)
}

// entries renders the collected packages in traversal order.
func (s *scopePackages) render(scope string) []RuntimeResolutionEntry {
	out := make([]RuntimeResolutionEntry, 0, len(s.order))
	for _, name := range s.order {
		out = append(out, RuntimeResolutionEntry{
			Name: name, PackageDir: s.dirs[name], Version: s.versions[name],
			HasVersion: s.hasVersion[name], Declarer: s.declarers[name], Scope: scope,
		})
	}
	return out
}

// collectInstallationScopePackages resolves the packages the runtime resolver
// supplies to every profile: a breadth-first walk of the installation's own
// dependency graph, where the visited set is the link map itself (first
// resolution wins, matching Node's nearest-wins).
//
// A build whose installation anchor is not a readable manifest has no on-disk
// installation tree (this build's plugins are compiled in), so it supplies
// nothing (PARITY.md).
func collectInstallationScopePackages(
	installAnchor string, skippedBundles map[string]bool, options ProfileOptions,
) (*scopePackages, error) {
	packages := newScopePackages()
	if installAnchor == "" {
		return packages, nil
	}
	anchor := canonicalAnchor(installAnchor)
	appManifest, err := readManifestFile(anchor)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return packages, nil
		}
		return nil, err
	}
	if name, ok := appManifest["name"].(string); ok && name != "" {
		version, hasVersion := manifestVersion(appManifest)
		packages.add(name, filepath.Dir(installAnchor), anchor, version, hasVersion)
	}
	type node struct {
		anchor   string
		manifest map[string]any
	}
	queue := []node{{anchor: anchor, manifest: appManifest}}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, dep := range profileDependencyNames(next.manifest) {
			if packages.names[dep] {
				continue
			}
			dir, ok := PackageDirFromAnchor(next.anchor, dep)
			if !ok {
				// A declared-but-uninstalled dependency cannot be a
				// loader-visible plugin; skip it rather than fail the boot.
				continue
			}
			manifestPath := filepath.Join(dir, "package.json")
			if real, err := realDirectory(dir); err == nil {
				manifestPath = filepath.Join(real, "package.json")
			}
			manifest, err := readManifestFile(manifestPath)
			if err != nil {
				if skippedBundles[dep] {
					manifest, err = readBundleManifest(dir, options)
				}
				if err != nil {
					if skippedBundles[dep] {
						continue
					}
					return nil, err
				}
			}
			version, hasVersion := manifestVersion(manifest)
			packages.add(dep, dir, next.anchor, version, hasVersion)
			queue = append(queue, node{anchor: manifestPath, manifest: manifest})
		}
	}
	return packages, nil
}

// manifestVersion reads one manifest's `version`.
func manifestVersion(manifest map[string]any) (string, bool) {
	version, ok := manifest["version"].(string)
	return version, ok
}

// readBundleManifest reads a bundle package's manifest through this build's
// bundle sources, which may be embedded (Go-only).
func readBundleManifest(dir string, options ProfileOptions) (map[string]any, error) {
	if tree, name, ok := embeddedTreePath(dir); ok && tree == "dist/bundles" {
		data, err := fs.ReadFile(options.bundles(), path.Join(name, "package.json"))
		if err != nil {
			return nil, err
		}
		var decoded any
		if err := json.Unmarshal(data, &decoded); err != nil {
			return nil, err
		}
		manifest, ok := decoded.(map[string]any)
		if !ok {
			return nil, errors.New(dir + "/package.json must hold a JSON object")
		}
		return manifest, nil
	}
	if namesNoDirectory(dir) {
		// A marker this build cannot read (a tree it no longer ships) names no
		// file: report that instead of opening the marker as a path.
		return nil, fmt.Errorf("%s is not one of this build's embedded package trees", dir)
	}
	return readManifestFile(filepath.Join(dir, "package.json"))
}

// dependencyClosure collects the first resolvable package directory for each
// dependency name over a set of anchors, in breadth-first order.
func dependencyClosure(anchors []string, reserved map[string]bool, options ProfileOptions) (*scopePackages, error) {
	links := newScopePackages()
	visited := map[string]bool{}
	for name := range reserved {
		visited[name] = true
	}
	type node struct {
		anchor   string
		manifest map[string]any
	}
	for _, anchor := range anchors {
		canonical := canonicalAnchor(anchor)
		manifest, err := readManifestFile(canonical)
		if err != nil {
			return nil, err
		}
		if name, ok := manifest["name"].(string); ok && name != "" && !visited[name] {
			visited[name] = true
			version, hasVersion := manifestVersion(manifest)
			links.add(name, filepath.Dir(canonical), canonical, version, hasVersion)
		}
		queue := []node{{anchor: canonical, manifest: manifest}}
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			for _, dep := range profileDependencyNames(next.manifest) {
				if visited[dep] {
					continue
				}
				dir, ok := PackageDirFromAnchor(next.anchor, dep)
				if !ok {
					continue
				}
				visited[dep] = true
				manifestPath := filepath.Join(dir, "package.json")
				if real, err := realDirectory(dir); err == nil {
					manifestPath = filepath.Join(real, "package.json")
				}
				dependencyManifest, err := readManifestFile(manifestPath)
				if err != nil {
					return nil, err
				}
				version, hasVersion := manifestVersion(dependencyManifest)
				links.add(dep, dir, next.anchor, version, hasVersion)
				queue = append(queue, node{anchor: manifestPath, manifest: dependencyManifest})
			}
		}
	}
	return links, nil
}

// collectProfileScopePackages collects the packages carried by the profile's
// selected bundles that the installation does not supply.
func collectProfileScopePackages(
	profile *Profile, installationNames map[string]bool, options ProfileOptions,
) ([]RuntimeResolutionEntry, error) {
	var anchors []string
	for _, layer := range profile.Layers {
		if installationNames[layer.PackageName] || layer.Embedded {
			// An embedded layer ships no node_modules: it carries no packages
			// this build resolves from disk (PARITY.md).
			continue
		}
		anchors = append(anchors, filepath.Join(layer.PackageDir, "package.json"))
	}
	links, err := dependencyClosure(anchors, installationNames, options)
	if err != nil {
		return nil, err
	}
	for _, layer := range profile.Layers {
		links.remove(layer.PackageName)
	}
	return links.render(ScopeProfile), nil
}

// remove drops one collected name.
func (s *scopePackages) remove(name string) {
	if !s.names[name] {
		return
	}
	delete(s.names, name)
	delete(s.dirs, name)
	delete(s.declarers, name)
	delete(s.versions, name)
	delete(s.hasVersion, name)
	for index, candidate := range s.order {
		if candidate == name {
			s.order = append(s.order[:index:index], s.order[index+1:]...)
			break
		}
	}
}

// installedProfilePackageNames returns the installed direct dependencies that
// Node resolves before the profile fallback.
func installedProfilePackageNames(profile *Profile, manifest ProfileManifest) []string {
	if manifest == nil {
		return nil
	}
	var out []string
	for _, name := range profileDependencyNames(manifest) {
		if isFile(filepath.Join(profile.Dir, "node_modules", filepath.FromSlash(name), "package.json")) {
			out = append(out, name)
		}
	}
	return out
}

// symlinksUnder lists top-level and scoped entries under a node_modules
// directory that are symlinks or junctions.
func symlinksUnder(modules string) []string {
	entries, err := os.ReadDir(modules)
	if err != nil {
		return nil
	}
	var links []string
	for _, entry := range entries {
		path := filepath.Join(modules, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links = append(links, path)
			continue
		}
		if strings.HasPrefix(entry.Name(), "@") && entry.IsDir() {
			children, err := os.ReadDir(path)
			if err != nil {
				continue
			}
			for _, child := range children {
				childPath := filepath.Join(path, child.Name())
				if childInfo, err := os.Lstat(childPath); err == nil && childInfo.Mode()&os.ModeSymlink != 0 {
					links = append(links, childPath)
				}
			}
		}
	}
	return links
}

// linkedProfileRoots lists the active profile's `node_modules` entries linked
// outside the shared profiles tree and the active profile.
func linkedProfileRoots(profile *Profile, profilesDir string) ([]LinkedRoot, error) {
	modules := filepath.Join(profile.Dir, "node_modules")
	links := symlinksUnder(modules)
	if len(links) == 0 {
		return nil, nil
	}
	tree, err := realDirectory(profilesDir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		tree, _ = filepath.Abs(profilesDir)
	}
	tree += string(filepath.Separator)
	profileRoot, err := realDirectory(profile.Dir)
	if err != nil {
		return nil, err
	}
	excluded := []string{tree, profileRoot + string(filepath.Separator)}
	var roots []LinkedRoot
	for _, link := range links {
		realPath, err := realDirectory(link)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// A dangling link is not a package Node can load from the profile.
				continue
			}
			return nil, err
		}
		info, err := os.Stat(realPath)
		if err != nil || !info.IsDir() {
			continue
		}
		skip := false
		for _, prefix := range excluded {
			if realPath+string(filepath.Separator) == prefix || strings.HasPrefix(realPath, prefix) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		rel, err := filepath.Rel(modules, link)
		if err != nil {
			continue
		}
		roots = append(roots, LinkedRoot{Name: filepath.ToSlash(rel), RealPath: realPath})
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].Name < roots[j].Name })
	return roots, nil
}

// prefixesOf renders each directory with a trailing separator.
func prefixesOf(dirs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		prefix := filepath.Clean(dir) + string(filepath.Separator)
		if seen[prefix] {
			continue
		}
		seen[prefix] = true
		out = append(out, prefix)
	}
	return out
}

// mergeBundlePlugins binds each plugin package name that the bundle layers
// insert as rows to the first layer that inserts it and declares the package as
// its own dependency. A name the bundle does not declare, or declares only as a
// peer or a development dependency, is not bound by that bundle.
func mergeBundlePlugins(profile *Profile, options ProfileOptions) ([]BundlePlugin, []string) {
	type binding struct {
		layer  ProfileLayer
		rangeS string
	}
	selected := map[string]*binding{}
	var order []string
	var warnings []string
	for _, layer := range profile.Layers {
		if layer.Embedded {
			// An embedded bundle ships no node_modules, so it cannot declare a
			// copy to bind (PARITY.md).
			continue
		}
		manifest, err := readManifestFile(filepath.Join(layer.PackageDir, "package.json"))
		if err != nil {
			continue
		}
		declared := map[string]string{}
		for _, field := range []string{"optionalDependencies", "dependencies"} {
			if object, ok := manifest[field].(map[string]any); ok {
				for name, value := range object {
					if text, ok := value.(string); ok {
						declared[name] = text
					}
				}
			}
		}
		for _, name := range insertedPackageNames(layer.Patches) {
			declaredRange, ok := declared[name]
			if !ok {
				continue
			}
			first, seen := selected[name]
			if !seen {
				selected[name] = &binding{layer: layer, rangeS: declaredRange}
				order = append(order, name)
				continue
			}
			// Bundles that declare the same range are taken to reach the same
			// copy, without reading the disk.
			if first.rangeS != declaredRange {
				warnings = append(warnings, bundlePluginConflict(name, first.layer, layer)...)
			}
		}
	}
	plugins := make([]BundlePlugin, 0, len(order))
	for _, name := range order {
		plugins = append(plugins, BundlePlugin{Name: name, BundleDir: selected[name].layer.PackageDir})
	}
	return plugins, warnings
}

// insertedPackageNames returns the bare package names of the rows a patch list
// inserts, each once, in the order the configuration first names them: the
// inserted rows, the rows of inserted groups, and the rows an inserted row
// lists under `config.plugins`, as an agent preset does.
func insertedPackageNames(patches []include.PatchOptions) []string {
	names := map[string]bool{}
	var order []string
	var visit func(entry map[string]any)
	visit = func(entry map[string]any) {
		if entry == nil {
			return
		}
		if raw, ok := entry["name"].(string); ok {
			if name := BarePackageName(raw); name != "" && !names[name] {
				names[name] = true
				order = append(order, name)
			}
		}
		group, _ := entry["group"].(bool)
		isGroup := group || entry["name"] == "cordis:group" || entry["name"] == "@deepseek-ai/cordis-plugin-group"
		var rows any
		if isGroup {
			rows = entry["config"]
		} else if config, ok := entry["config"].(map[string]any); ok {
			rows = config["plugins"]
		}
		if list, ok := rows.([]any); ok {
			for _, item := range list {
				if row, ok := item.(map[string]any); ok {
					visit(row)
				}
			}
		}
	}
	for _, patch := range patches {
		if list, ok := patch["insert"].([]any); ok {
			for _, item := range list {
				if row, ok := item.(map[string]any); ok {
					visit(row)
				}
			}
		}
	}
	return order
}

// bundlePluginConflict describes two layers that bind one name and reach
// different copies of the package; none when they agree.
func bundlePluginConflict(name string, first, later ProfileLayer) []string {
	copyDir := func(layer ProfileLayer) (string, bool) {
		dir, ok := PackageDirFromAnchor(filepath.Join(layer.PackageDir, "package.json"), name)
		if !ok {
			return "", false
		}
		if real, err := realDirectory(dir); err == nil {
			return real, true
		}
		return dir, true
	}
	kept, keptOK := copyDir(first)
	other, otherOK := copyDir(later)
	if !keptOK || !otherOK || kept == other {
		return nil
	}
	version := func(dir string) string {
		manifest, err := readManifestFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return "undefined"
		}
		if value, ok := manifest["version"]; ok {
			switch typed := value.(type) {
			case string:
				return typed
			case float64:
				return fmt.Sprintf("%v", typed)
			}
		}
		return "undefined"
	}
	laterName, _ := json.Marshal(later.PackageName)
	firstName, _ := json.Marshal(first.PackageName)
	nameJSON, _ := json.Marshal(name)
	return []string{fmt.Sprintf(
		"bundle %s resolves plugin %s to %s (version %s), but bundle %s already resolved it to %s (version %s); "+
			"every %s row loads %s",
		laterName, nameJSON, other, version(other), firstName, kept, version(kept), nameJSON, kept)}
}

// PackageDirFor locates the package directory a bare specifier selects for one
// importer (DSH `RuntimeInterception.packageDir`). parentDir is the importing
// module's directory.
func (r *RuntimeResolution) PackageDirFor(specifier, parentDir string) (string, bool) {
	return r.route(specifier, parentDir, 0)
}

func (r *RuntimeResolution) route(specifier, parentDir string, depth int) (string, bool) {
	name := BarePackageName(specifier)
	if name == "" || depth > 8 {
		return "", false
	}
	_, kind, active := r.layerFor(parentDir)
	switch kind {
	case layerNone:
		return nativePackageDir(parentDir, name)
	case layerLinked:
		return r.routeLinked(name, parentDir)
	}
	// A row of the config tree is requested from the active profile directory
	// itself; a bound name resolves again as an import of its bundle.
	if active && r.ProfileDir != "" && filepath.Clean(parentDir) == filepath.Clean(r.ProfileDir) {
		if bundleDir, ok := r.bundleDirOf(name); ok {
			if dir, ok := r.route(name, bundleDir, depth+1); ok {
				return dir, true
			}
			return nativePackageDir(bundleDir, name)
		}
	}
	// Packages installed in the profile's own node_modules resolve before the
	// fallback: their physical copy is the answer.
	if active {
		for _, local := range r.LocalPackageNames {
			if local == name {
				return nativePackageDir(parentDir, name)
			}
		}
	}
	if dir, ok := nativeWithin(parentDir, r.profileRoot(), name); ok {
		return dir, true
	}
	for _, entry := range r.Entries {
		if entry.Name != name {
			continue
		}
		if entry.Scope == ScopeInstallation || active {
			return entry.PackageDir, true
		}
	}
	// Node continues above the layer from the profile's parent directory.
	return nativePackageDir(filepath.Dir(r.profileRoot()), name)
}

// routeLinked resolves a request from a module inside a linked root: a peer
// declaration at an ancestor node_modules position selects the mapped entry;
// otherwise the physical copy at that position wins.
func (r *RuntimeResolution) routeLinked(name, parentDir string) (string, bool) {
	entry, mapped := r.entry(name)
	dir := parentDir
	for {
		if mapped && peerDeclares(filepath.Dir(dir), name) {
			return entry.PackageDir, true
		}
		candidate := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		if isFile(filepath.Join(candidate, "package.json")) {
			return candidate, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// entry finds one resolution entry by bare package name.
func (r *RuntimeResolution) entry(name string) (RuntimeResolutionEntry, bool) {
	for _, candidate := range r.Entries {
		if candidate.Name == name {
			return candidate, true
		}
	}
	return RuntimeResolutionEntry{}, false
}

// bundleDirOf finds the bundle a package name is bound to.
func (r *RuntimeResolution) bundleDirOf(name string) (string, bool) {
	for _, plugin := range r.BundlePlugins {
		if plugin.Name == name {
			return plugin.BundleDir, true
		}
	}
	return "", false
}

// installationPrefixes is the installation-scope directories with trailing
// separators; a linked root never intercepts below one.
func (r *RuntimeResolution) installationPrefixes() []string {
	return prefixesOf(r.installationDirs)
}

// profileRoot is the active profile directory ("" when there is none).
func (r *RuntimeResolution) profileRoot() string { return r.ProfileDir }

// layerKind is one importer's interception layer.
type layerKind int

const (
	layerNone layerKind = iota
	layerProfile
	layerLinked
)

// layerFor classifies an importer directory: inside the profiles tree or the
// active profile it has a profile layer (active only inside the active
// profile); inside a linked root it has the linked layer; elsewhere none.
func (r *RuntimeResolution) layerFor(parentDir string) (string, layerKind, bool) {
	if parentDir == "" {
		return "", layerNone, false
	}
	dir := filepath.Clean(parentDir)
	if r.ProfileDir != "" {
		if within(dir, r.ProfileDir) {
			return r.ProfileDir, layerProfile, true
		}
	}
	if r.ProfilesDir != "" {
		if profileDir, ok := r.profileUnder(dir); ok {
			return profileDir, layerProfile, false
		}
	}
	for _, root := range r.LinkedRoots {
		if within(dir, root.RealPath) && !withinAny(dir, r.installationPrefixes()) {
			return root.RealPath, layerLinked, false
		}
	}
	return "", layerNone, false
}

// profileUnder returns the profile directory owning a path inside the profiles
// tree (the first segment below the tree root).
func (r *RuntimeResolution) profileUnder(path string) (string, bool) {
	tree, err := realDirectory(r.ProfilesDir)
	if err != nil {
		tree, _ = filepath.Abs(r.ProfilesDir)
	}
	for _, prefix := range []string{filepath.Clean(r.ProfilesDir), filepath.Clean(tree)} {
		rel, err := filepath.Rel(prefix, path)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		segment := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
		return filepath.Join(prefix, filepath.FromSlash(segment)), true
	}
	return "", false
}

// within reports whether path is dir or lies below it.
func within(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func withinAny(path string, roots []string) bool {
	for _, root := range roots {
		if within(path, strings.TrimSuffix(root, string(filepath.Separator))) {
			return true
		}
	}
	return false
}

// nativeWithin resolves a package through the profile's own node_modules
// subtree only: search positions below the layer belong to their physical
// content.
func nativeWithin(parentDir, root, name string) (string, bool) {
	dir := parentDir
	for {
		if root != "" && !within(dir, root) {
			return "", false
		}
		candidate := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		if isFile(filepath.Join(candidate, "package.json")) {
			return candidate, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// nativePackageDir is Node's own `node_modules` lookup from one directory.
func nativePackageDir(parentDir, name string) (string, bool) {
	if parentDir == "" {
		return "", false
	}
	dir := parentDir
	for {
		candidate := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		if isFile(filepath.Join(candidate, "package.json")) {
			return candidate, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// peerDeclares reports whether a directory's manifest lists name as a peer.
func peerDeclares(directory, name string) bool {
	manifest, err := readManifestFile(filepath.Join(directory, "package.json"))
	if err != nil {
		return false
	}
	peers, ok := manifest["peerDependencies"].(map[string]any)
	if !ok {
		return false
	}
	_, declared := peers[name]
	return declared
}

// ResolveBundleDir resolves one bundle package's directory: the installation
// anchor first, then the profile directory. The installation-first order is
// the contract that the in-box bundles always come from the same installation
// as the running binary, never from a profile-local copy.
func ResolveBundleDir(binName, packageName, installAnchor, profileDir string) (string, error) {
	for _, anchor := range []string{installAnchor, filepath.Join(profileDir, "package.json")} {
		if anchor == "" {
			continue
		}
		if dir, ok := PackageDirFromAnchor(anchor, packageName); ok {
			return dir, nil
		}
	}
	quoted, _ := json.Marshal(packageName)
	return "", fmt.Errorf("%s: cannot resolve profile bundle %s from the dsh installation or %s; "+
		"run 'dsh plugin --profile %s install' if its dependency is not installed",
		binName, quoted, profileDir, filepath.Base(profileDir))
}

// ProfilePluginLocation is the profile and installation a plugin inventory
// reads (DSH `ProfilePluginLocation`).
type ProfilePluginLocation struct {
	// BinName is the diagnostic prefix for profile manifest failures.
	BinName string
	// ProfileDir is the profile package directory.
	ProfileDir string
	// InstallAnchor is the absolute package.json path of the installation.
	InstallAnchor string
}

// ProfilePluginDependency is one dependency under its package-manager key,
// including npm aliases (DSH `ProfilePluginDependency`).
type ProfilePluginDependency struct {
	// Name is the dependency key used in package.json and the bundle list.
	Name string
	// Version is the installed version, or the dependency spec when installed
	// metadata is unavailable.
	Version string
	// Bundle reports whether the package the bundle resolver selects declares
	// a patch.
	Bundle bool
	// Enabled reports whether the dependency is in the active bundle list.
	Enabled bool
}

// ProfilePluginInventory is a profile's manifest and dependencies in manifest
// order (DSH `ProfilePluginInventory`).
type ProfilePluginInventory struct {
	Manifest     ProfileManifest
	Dependencies []ProfilePluginDependency
}

// ReadProfilePlugins reads installed versions and bundle declarations without
// requiring loadable plugin code (DSH `readProfilePlugins`). Missing or
// unreadable installed metadata leaves the dependency visible for repair or
// removal.
func ReadProfilePlugins(location ProfilePluginLocation) (ProfilePluginInventory, error) {
	manifest, err := ReadProfileManifest(location.BinName, location.ProfileDir)
	if err != nil {
		return ProfilePluginInventory{}, err
	}
	bundles := manifest.Bundles()
	enabled := map[string]bool{}
	for _, name := range bundles {
		enabled[name] = true
	}
	dependencies := []ProfilePluginDependency{}
	for _, name := range orderedDependencyNames(location.ProfileDir, manifest) {
		spec, _ := manifest["dependencies"].(map[string]any)[name].(string)
		installed := optionalManifest(location.BinName, filepath.Join(location.ProfileDir, "node_modules", filepath.FromSlash(name)))
		version := spec
		if installed != nil {
			if text, ok := installed["version"].(string); ok {
				version = text
			}
		}
		bundle := false
		if bundleManifest := bundleManifestOf(location, name); bundleManifest != nil {
			_, bundle = bundleManifest.Bundle()
		}
		dependencies = append(dependencies, ProfilePluginDependency{
			Name: name, Version: version, Bundle: bundle, Enabled: enabled[name]})
	}
	return ProfilePluginInventory{Manifest: manifest, Dependencies: dependencies}, nil
}

// optionalManifest reads an installed manifest; unavailable metadata must not
// prevent listing or removing dependencies.
func optionalManifest(binName, packageDir string) ProfileManifest {
	manifest, err := ReadProfileManifest(binName, packageDir)
	if err != nil {
		return nil
	}
	return manifest
}

// bundleManifestOf resolves activation metadata with the same installation
// precedence as profile loading.
func bundleManifestOf(location ProfilePluginLocation, name string) ProfileManifest {
	dir, err := ResolveBundleDir(location.BinName, name, location.InstallAnchor, location.ProfileDir)
	if err != nil {
		// An unresolved dependency remains visible as an ordinary package.
		return nil
	}
	return optionalManifest(location.BinName, dir)
}

// WriteProfileBundles writes a bundle list while preserving the supplied
// profile's other metadata (DSH `writeProfileBundles`).
func WriteProfileBundles(profileDir string, manifest ProfileManifest, bundles []string) (ProfileManifest, error) {
	updated := withBundles(manifest, bundles)
	return updated, WriteProfileManifest(profileDir, updated)
}

// orderedDependencyNames returns the profile manifest's dependency keys in
// file order (DSH iterates `Object.entries(manifest.dependencies)`), falling
// back to sorted keys when the file cannot be re-read as ordered JSON.
func orderedDependencyNames(profileDir string, manifest ProfileManifest) []string {
	data, err := os.ReadFile(filepath.Join(profileDir, "package.json"))
	if err == nil {
		if value, parseErr := sf.ParseJSON(data); parseErr == nil {
			if object, ok := value.(*sf.Object); ok {
				if dependencies, ok := object.Get("dependencies"); ok {
					if fields, ok := dependencies.(*sf.Object); ok {
						return fields.Keys()
					}
				}
				return nil
			}
		}
	}
	keys := mapKeys(manifest["dependencies"])
	sort.Strings(keys)
	return keys
}
