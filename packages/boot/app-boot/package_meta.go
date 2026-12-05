// Port of DSH packages/boot/app-boot/src/package-meta.ts and
// src/profile-resolution/service.ts's `PluginPackages` (the `pluginPackages`
// service): plugin display text and icons read through exported resources
// without evaluating plugin code.
//
// DSH resolves a specifier through the Node ESM resolver and reads the
// package's `locale/*.json` plus its exported `./icon`. Go has no module
// resolver, so a package is located by name in the two trees this build
// actually has — the profile's `node_modules` and the installation's embedded
// browser halves and profile bundles (`frontend.FS` `dist/packages`,
// `dist/bundles`) — and `./icon` is read
// through the manifest's `exports` map. Everything else (language files,
// fallback text, icon rules and limits, diagnostic wording) is DSH's.

package appboot

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/loader"

	"github.com/zeokeel/zeokeel/frontend"
	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// DshRuntimeVersion is the DSH release this build targets: the version
// `getDshRuntimeVersion()` reports for the app-boot package it reads (DSH
// reads its own package.json; this build has no npm package to read, and the
// whole repository is pinned to this release).
const DshRuntimeVersion = "0.2.3-alpha.3"

// PluginPackage is one resolved package: the package that owns a module
// specifier (DSH `PluginPackage`).
type PluginPackage struct {
	// Name is the manifest package name.
	Name string
	// Version is the manifest version when declared.
	Version string
	// Dir is the package directory, or the `embedded:` form for a browser
	// half the installation ships.
	Dir string
	// ManifestPath is the package.json location (README-facing label).
	ManifestPath string
	// Manifest is the parsed package.json.
	Manifest map[string]any

	readFile func(rel string) ([]byte, error)
	readDir  func(rel string) ([]fs.DirEntry, error)
}

// PluginMeta is DSH `PluginLocalizedMeta`: local display text, an icon data
// URL, or a metadata diagnostic.
type PluginMeta struct {
	Title       *pm.LocalizedText
	Description *pm.LocalizedText
	Icon        string
	Error       string
}

// PluginPackagesKey is the `pluginPackages` service (DSH `ctx.pluginPackages`):
// the deterministic package lookup metadata consumers share in one profile
// process. A build that provides no such service keeps DSH's own fallback
// behaviour (Node's lookup order), so every reader treats it as optional.
var PluginPackagesKey = cordis.NewServiceKey[*PluginPackages]("pluginPackages")

// PluginPackageSelection is one bundle layer's package selection: the packages
// that bundle declares, which its rows therefore resolve from the bundle's own
// directory. DSH computes this in `createRuntimeResolution` and installs it as
// an interception table; this build has no intercepting resolver, so the same
// decision is recorded here and consulted first (Go-only, PARITY.md).
type PluginPackageSelection struct {
	// Bundle is the bundle package name.
	Bundle string
	// Dir is the bundle package directory on disk.
	Dir string
	// Packages are the dependency names the bundle declares.
	Packages []string
}

// PluginPackages resolves package names for metadata and compatibility
// consumers (DSH `ctx.pluginPackages`).
type PluginPackages struct {
	profileDir string
	options    ProfileOptions
	selections []PluginPackageSelection
	resolution *RuntimeResolution
}

// UseResolution installs the package table this service resolves through (DSH
// `PluginPackagesConfig.resolution`). With one installed, every lookup follows
// the table's routing — the bundle bindings, the profile's own node_modules,
// and the installation and profile scopes — and nothing else, as DSH's
// interception answers for every scoped importer. Without one, the build keeps
// its metadata-only chain (PARITY.md).
func (p *PluginPackages) UseResolution(resolution *RuntimeResolution) {
	p.resolution = resolution
}

// Resolution is the package table this service resolves through (nil when the
// caller installed none).
func (p *PluginPackages) Resolution() *RuntimeResolution { return p.resolution }

// NewPluginPackages builds the package lookup for one profile. An empty
// profileDir resolves only through each caller's own base and the
// installation's embedded halves.
func NewPluginPackages(profileDir string, options ProfileOptions) *PluginPackages {
	return &PluginPackages{profileDir: profileDir, options: options}
}

// SelectBundle records one bundle's package selection. Later selections do not
// override earlier ones for the same package, as DSH keeps the first bundle
// that declares it.
func (p *PluginPackages) SelectBundle(selection PluginPackageSelection) {
	p.selections = append(p.selections, selection)
}

// SelectProfileBundles records the selections of a profile's on-disk bundle
// layers. Embedded layers (the installation's own bundles) ship no
// `node_modules`, so they select nothing.
func (p *PluginPackages) SelectProfileBundles(profile *Profile) error {
	if profile == nil {
		return nil
	}
	selections, err := BundlesOfProfile(profile)
	if err != nil {
		return err
	}
	p.selections = append(p.selections, selections...)
	return nil
}

// BundlesOfProfile derives the package selections of a profile's on-disk
// bundle layers.
func BundlesOfProfile(profile *Profile) ([]PluginPackageSelection, error) {
	selections := []PluginPackageSelection{}
	for _, layer := range profile.Layers {
		if layer.Embedded {
			continue
		}
		data, err := os.ReadFile(filepath.Join(layer.PackageDir, "package.json"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		var manifest map[string]any
		if err := json.Unmarshal(data, &manifest); err != nil {
			return nil, err
		}
		packages := []string{}
		for _, field := range []string{"dependencies", "optionalDependencies"} {
			dependencies, _ := manifest[field].(map[string]any)
			for name := range dependencies {
				packages = append(packages, name)
			}
		}
		if len(packages) > 0 {
			sort.Strings(packages)
		}
		selections = append(selections, PluginPackageSelection{
			Bundle: layer.PackageName, Dir: layer.PackageDir, Packages: packages,
		})
	}
	return selections, nil
}

// PackageOf locates the package that owns specifier without requiring a package
// export (DSH `pluginPackages.packageOf`). parentURL is the requesting Loader
// tree's resolution base: its `node_modules` lookup order applies. An empty
// parentURL resolves from the profile directory.
func (p *PluginPackages) PackageOf(specifier, parentURL string) (*PluginPackage, bool) {
	name := BarePackageName(specifier)
	if name == "" {
		return nil, false
	}
	if p.resolution != nil {
		dir, ok := p.resolution.PackageDirFor(specifier, directoryOfBase(parentURL))
		if !ok {
			return nil, false
		}
		return p.packageIn(dir, name), true
	}
	if pkg := p.selectedPackage(name); pkg != nil {
		return pkg, true
	}
	if dir := directoryOfBase(parentURL); dir != "" {
		if pkg := p.packageFrom(dir, name); pkg != nil {
			return pkg, true
		}
	}
	if p.profileDir != "" {
		if pkg := p.packageIn(filepath.Join(p.profileDir, "node_modules", filepath.FromSlash(name)), name); pkg != nil {
			return pkg, true
		}
	}
	if pkg := p.embeddedPackage(name); pkg != nil {
		return pkg, true
	}
	if pkg := p.registeredPackage(name, parentURL); pkg != nil {
		return pkg, true
	}
	return nil, false
}

// registeredPackage resolves a package this build materializes on disk instead
// of installing (`loader.RegisterPackageRoot`): the place Node's lookup would
// have found the same package (Go-only, PARITY.md).
func (p *PluginPackages) registeredPackage(name, parentURL string) *PluginPackage {
	manifest, err := loader.ResolveRegisteredPackage(name+"/package.json", parentURL)
	if err != nil {
		return nil
	}
	return p.packageIn(filepath.Dir(manifest), name)
}

// selectedPackage resolves one package from the bundle selections.
func (p *PluginPackages) selectedPackage(name string) *PluginPackage {
	for _, selection := range p.selections {
		declared := false
		for _, candidate := range selection.Packages {
			if candidate == name {
				declared = true
				break
			}
		}
		if !declared {
			continue
		}
		if pkg := p.packageFrom(selection.Dir, name); pkg != nil {
			return pkg
		}
	}
	return nil
}

// packageFrom walks `node_modules` from dir upward, Node's own lookup order.
func (p *PluginPackages) packageFrom(dir, name string) *PluginPackage {
	current := dir
	for {
		if pkg := p.packageIn(filepath.Join(current, "node_modules", filepath.FromSlash(name)), name); pkg != nil {
			return pkg
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		current = parent
	}
}

// MetaOf reads display metadata without loading or activating the target
// plugin (DSH `pluginPackages.metaOf`).
func (p *PluginPackages) MetaOf(specifier, parentURL string) *PluginMeta {
	pkg, ok := p.PackageOf(specifier, parentURL)
	if !ok {
		return nil
	}
	return ReadPluginMeta(specifier, pkg)
}

// packageIn reads an on-disk package directory.
// PackageIn reads the package one directory holds, exactly as a bundle layer
// names it (`<Dir>/package.json`), so a reader can decide what a layer is
// before asking whether its files are on this machine. An `embedded:` root is
// read through the embedded tree; any other root is a real directory.
func PackageIn(dir, fallbackName string) *PluginPackage {
	return (&PluginPackages{}).packageIn(dir, fallbackName)
}

func (p *PluginPackages) packageIn(dir, fallbackName string) *PluginPackage {
	// A directory that carries the `embedded:` marker is never a path on this
	// machine: Windows refuses the colon (`EINVAL`, "The filename, directory
	// name, or volume label syntax is incorrect") and every other platform
	// reports a missing directory. Only the embedded trees this build produces
	// are readable; an unrecognised marker resolves to nothing rather than
	// being handed to the filesystem (Go-only; see PARITY.md).
	if tree, name, ok := embeddedTreePath(dir); ok {
		if pkg := embeddedPackageIn(tree, name); pkg != nil {
			return pkg
		}
		return nil
	}
	if namesNoDirectory(dir) {
		return nil
	}
	manifestPath := filepath.Join(dir, "package.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil
	}
	name, _ := manifest["name"].(string)
	if name == "" {
		name = fallbackName
	}
	version, _ := manifest["version"].(string)
	return &PluginPackage{
		Name: name, Version: version, Dir: dir, ManifestPath: manifestPath, Manifest: manifest,
		readFile: func(rel string) ([]byte, error) {
			return os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		},
		readDir: func(rel string) ([]fs.DirEntry, error) {
			return os.ReadDir(filepath.Join(dir, filepath.FromSlash(rel)))
		},
	}
}

// embeddedPackage reads one package the installation ships: a browser half
// (`dist/packages`) or, failing that, a profile bundle (`dist/bundles`, which
// carries the bundle's manifest, icon, locale and docs). DSH resolves both
// from the installation's node_modules.
func (p *PluginPackages) embeddedPackage(name string) *PluginPackage {
	for _, tree := range []string{"dist/packages", "dist/bundles"} {
		if pkg := embeddedPackageIn(tree, name); pkg != nil {
			return pkg
		}
	}
	return nil
}

// namesNoDirectory reports whether value is a package location this build
// materializes instead of installing, and therefore has no directory on the
// machine.
//
// Every path-based lookup asks this first and stops: an `embedded:` root is the
// only such spelling today, and handing it to `os.Stat`, `os.ReadFile` or
// `filepath.Dir` costs a failed syscall at best (Windows rejects the colon with
// EINVAL) and a misdiagnosis at worst. The predicate is deliberately spelled
// with the prefix rather than with `embeddedTreePath`, so a marker this build
// can no longer read (a tree it stopped shipping) is still never opened as a
// path.
func namesNoDirectory(value string) bool {
	return strings.HasPrefix(value, embeddedPrefix)
}

// embeddedTreePath splits one of this build's `embedded:<tree>/<name>` package
// directories (`dist/bundles`, `dist/packages`) into the embedded tree and the
// package name it addresses. Anything else — a real directory, or a marker this
// build never writes — reports ok=false and is opened as a path as before.
func embeddedTreePath(dir string) (tree, name string, ok bool) {
	// Accept both separators. On Windows a root that went through
	// `filepath.Join` comes back as `embedded:dist\bundles\<name>`, and this code
	// also runs on Linux/macOS builds (tests, cross vet), where `filepath.ToSlash`
	// would leave the backslashes alone.
	rest, found := strings.CutPrefix(strings.ReplaceAll(dir, "\\", "/"), embeddedPrefix)
	if !found {
		return "", "", false
	}
	for _, candidate := range []string{"dist/bundles", "dist/packages"} {
		if name, found := strings.CutPrefix(rest, candidate+"/"); found {
			if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "../") ||
				strings.HasPrefix(name, "./") || strings.HasSuffix(name, "/.") || strings.Contains(name, "//") {
				return "", "", false
			}
			return candidate, name, true
		}
	}
	return "", "", false
}

func embeddedPackageIn(tree, name string) *PluginPackage {
	root, err := fs.Sub(frontend.FS, tree)
	if err != nil {
		return nil
	}
	data, err := fs.ReadFile(root, path.Join(name, "package.json"))
	if err != nil {
		return nil
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil
	}
	manifestName, _ := manifest["name"].(string)
	if manifestName == "" {
		manifestName = name
	}
	version, _ := manifest["version"].(string)
	dir := embeddedPrefix + path.Join(tree, name)
	return &PluginPackage{
		Name: manifestName, Version: version, Dir: dir,
		ManifestPath: path.Join(dir, "package.json"), Manifest: manifest,
		readFile: func(rel string) ([]byte, error) {
			return fs.ReadFile(root, path.Join(name, rel))
		},
		readDir: func(rel string) ([]fs.DirEntry, error) {
			return fs.ReadDir(root, path.Join(name, rel))
		},
	}
}

// nodeBuiltins are Node's builtin module names: `isBuiltin` rejects them, so
// no package owns them.
var nodeBuiltins = map[string]bool{
	"assert": true, "assert/strict": true, "async_hooks": true, "buffer": true, "child_process": true,
	"cluster": true, "console": true, "constants": true, "crypto": true, "dgram": true, "diagnostics_channel": true,
	"dns": true, "dns/promises": true, "domain": true, "events": true, "fs": true, "fs/promises": true, "http": true,
	"http2": true, "https": true, "inspector": true, "inspector/promises": true, "module": true, "net": true,
	"os": true, "path": true, "path/posix": true, "path/win32": true, "perf_hooks": true, "process": true,
	"punycode": true, "querystring": true, "readline": true, "readline/promises": true, "repl": true, "sea": true,
	"sqlite": true, "stream": true, "stream/consumers": true, "stream/promises": true, "stream/web": true,
	"string_decoder": true, "sys": true, "test": true, "timers": true, "timers/promises": true, "tls": true,
	"trace_events": true, "tty": true, "url": true, "util": true, "util/types": true, "v8": true, "vm": true,
	"wasi": true, "worker_threads": true, "zlib": true,
}

// BarePackageName is DSH `barePackageName`: the package a module specifier
// belongs to, or "" for a relative, absolute, package-import, builtin or URL
// specifier.
func BarePackageName(specifier string) string {
	if specifier == "" || strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "/") ||
		strings.HasPrefix(specifier, "\\") || strings.HasPrefix(specifier, "#") ||
		strings.Contains(specifier, ":") || strings.HasPrefix(specifier, "@") && !strings.Contains(specifier, "/") ||
		nodeBuiltins[specifier] {
		return ""
	}
	segments := strings.Split(specifier, "/")
	if strings.HasPrefix(specifier, "@") {
		if len(segments) < 2 || segments[0] == "" || segments[1] == "" {
			return ""
		}
		return segments[0] + "/" + segments[1]
	}
	if segments[0] == "" {
		return ""
	}
	return segments[0]
}

// languageID is DSH LANGUAGE_ID: a BCP 47-shaped language file name.
var languageID = func(value string) bool {
	segments := strings.Split(value, "-")
	if len(segments[0]) < 2 || len(segments[0]) > 8 {
		return false
	}
	for _, r := range segments[0] {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return false
		}
	}
	for _, segment := range segments[1:] {
		if len(segment) < 1 || len(segment) > 8 {
			return false
		}
		for _, r := range segment {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return false
			}
		}
	}
	return true
}

// displayFields are the display values one locale file contributes.
type displayFields struct {
	title       *string
	description *string
}

// ReadPluginMeta reads plugin locale JSON display text and icon without
// evaluating JavaScript entries (DSH `readPluginMeta`).
//
// Only a package-root specifier reads its exported package.json: `name` and
// `description` fill missing locale fields, and a declared `icon` takes
// priority over the `<specifier>/icon` export. A subpath specifier never reads
// package.json; its icon comes only from the export.
func ReadPluginMeta(specifier string, pkg *PluginPackage) *PluginMeta {
	if pkg == nil {
		return nil
	}
	dictionaries := map[string]displayFields{}
	order := []string{}
	fail := func(_ error, detail string) *PluginMeta {
		return &PluginMeta{Error: "Plugin metadata for " + specifier + ": " + detail}
	}
	// Only a package that exports an English locale is scanned: DSH resolves
	// `<specifier>/locale/en.json` through the package's `exports` map and
	// reads that resource's siblings from the directory it resolved to.
	localePrefix := "./locale"
	if subpath := strings.TrimPrefix(strings.TrimPrefix(specifier, BarePackageName(specifier)), "/"); subpath != "" {
		localePrefix = "./" + subpath + "/locale"
	}
	englishTarget, englishExported := resolvePackageSubpath(pkg, localePrefix+"/en.json")
	englishDir := ""
	if englishExported {
		if _, err := pkg.readFile(englishTarget); err == nil {
			englishDir = path.Dir(englishTarget)
		}
	}
	if englishDir != "" {
		entries, err := pkg.readDir(englishDir)
		if err != nil {
			return fail(err, err.Error())
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			resource := specifier + "/locale/" + name
			language := strings.TrimSuffix(name, ".json")
			if !languageID(language) {
				return fail(nil, resource+" must use a language id as its filename")
			}
			id := strings.ToLower(language)
			if _, duplicate := dictionaries[id]; duplicate {
				return fail(nil, resource+" duplicates locale "+id)
			}
			target, exported := resolvePackageSubpath(pkg, localePrefix+"/"+name)
			if !exported {
				return fail(nil, resource+" is not exported by its package")
			}
			if path.Dir(target) != englishDir {
				return fail(nil, resource+": "+target+" must share the English locale directory "+englishDir)
			}
			parsed, err := readObject(pkg, target, name)
			if err != nil {
				return fail(err, err.Error())
			}
			var meta map[string]any
			if value, present := parsed["meta"]; present && value != nil {
				object, ok := value.(map[string]any)
				if !ok {
					return fail(nil, resource+": meta must be an object")
				}
				meta = object
			}
			fields := displayFields{}
			if text, err := textOf(meta["title"], "meta.title"); err != nil {
				return fail(err, err.Error())
			} else {
				fields.title = text
			}
			if text, err := textOf(meta["description"], "meta.description"); err != nil {
				return fail(err, err.Error())
			} else {
				fields.description = text
			}
			dictionaries[id] = fields
			order = append(order, id)
		}
	}
	// Only a package-root specifier reads its manifest, and only when the
	// package exports `./package.json`: Node's exports map hides every other
	// file, so DSH's resource resolver cannot reach it.
	var manifest map[string]any
	if BarePackageName(specifier) == specifier {
		if _, exported := resolvePackageSubpath(pkg, "./package.json"); exported {
			manifest = pkg.Manifest
		}
	}
	title := localizedText("title", dictionaries, order, fallbackText(manifest["name"]), specifier)
	description := localizedText("description", dictionaries, order, fallbackText(manifest["description"]), "")
	meta := &PluginMeta{Title: title, Description: description}
	icon, err := iconOf(specifier, pkg, manifest)
	if err != nil {
		meta.Error = "Plugin metadata for " + specifier + ": " + err.Error()
		return meta
	}
	meta.Icon = icon
	if title == nil && description == nil && icon == "" {
		return nil
	}
	return meta
}

// resolvePackageSubpath resolves one package subpath through the package's
// `exports` map, which Node enforces as the gate for every file a package does
// not publish implicitly: an exact key wins, then a `*` pattern key, and a
// conditional target selects the first available condition. It returns the
// package-relative target file and whether the subpath is exported at all. A
// package without an `exports` map exposes every file, so the subpath itself
// is the target.
func resolvePackageSubpath(pkg *PluginPackage, subpath string) (string, bool) {
	if pkg == nil {
		return "", false
	}
	raw, present := pkg.Manifest["exports"]
	if !present || raw == nil {
		return subpathTarget(subpath), true
	}
	switch exports := raw.(type) {
	case string:
		// A bare string export maps the package root only.
		if subpath == "." {
			return packageRelativeTarget(exports)
		}
		return "", false
	case map[string]any:
		if value, found := exports[subpath]; found {
			return packageRelativeExport(value)
		}
		// A pattern key selects the longest matching prefix.
		bestKey, bestValue := "", any(nil)
		for key, value := range exports {
			star := strings.IndexByte(key, '*')
			if star < 0 {
				continue
			}
			prefix, suffix := key[:star], key[star+1:]
			if !strings.HasPrefix(subpath, prefix) || !strings.HasSuffix(subpath, suffix) ||
				len(subpath) < len(prefix)+len(suffix) {
				continue
			}
			if len(key) > len(bestKey) {
				bestKey, bestValue = key, value
			}
		}
		if bestKey == "" {
			return "", false
		}
		star := strings.IndexByte(bestKey, '*')
		wildcard := subpath[len(bestKey[:star]) : len(subpath)-len(bestKey[star+1:])]
		target, ok := packageRelativeExport(bestValue)
		if !ok {
			return "", false
		}
		return strings.ReplaceAll(target, "*", wildcard), true
	}
	return "", false
}

// packageRelativeExport reads one export value: a target string, an array of
// fallbacks, or a conditional object whose conditions apply in DSH's order.
func packageRelativeExport(value any) (string, bool) {
	switch target := value.(type) {
	case string:
		return packageRelativeTarget(target)
	case []any:
		for _, item := range target {
			if resolved, ok := packageRelativeExport(item); ok {
				return resolved, true
			}
		}
	case map[string]any:
		for _, key := range []string{"default", "import", "require", "node"} {
			if nested, present := target[key]; present {
				if resolved, ok := packageRelativeExport(nested); ok {
					return resolved, true
				}
			}
		}
	}
	return "", false
}

// packageRelativeTarget normalizes one export target to a package-relative
// path; a target that escapes the package directory is not exported.
func packageRelativeTarget(target string) (string, bool) {
	if !strings.HasPrefix(target, "./") {
		// Absolute and bare targets address another package, which this reader
		// does not follow (PARITY.md).
		return "", false
	}
	cleaned := path.Clean(target)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	return cleaned, true
}

// subpathTarget is the package-relative path of an unguarded subpath.
func subpathTarget(subpath string) string {
	cleaned := path.Clean(subpath)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

// readObject reads and parses one JSON object of the package.
func readObject(pkg *PluginPackage, rel, label string) (map[string]any, error) {
	data, err := pkg.readFile(rel)
	if err != nil {
		return nil, err
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, errors.New(pkg.ManifestPath + ": " + err.Error())
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, errors.New(label + " must be an object")
	}
	return object, nil
}

// textOf validates one optional display string.
func textOf(value any, label string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return nil, errors.New(label + " must be a non-empty string")
	}
	return &text, nil
}

// fallbackText is one manifest string, when it is non-empty.
func fallbackText(value any) string {
	text, _ := value.(string)
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// localizedText builds the display field: the translations in declaration
// order with the English fallback first, or the plain fallback.
func localizedText(
	field string, dictionaries map[string]displayFields, order []string, fallback string, finalFallback string,
) *pm.LocalizedText {
	locales := []pm.LocaleText{}
	for _, language := range order {
		fields := dictionaries[language]
		var value *string
		if field == "title" {
			value = fields.title
		} else {
			value = fields.description
		}
		if value == nil {
			continue
		}
		locales = append(locales, pm.LocaleText{Language: language, Text: *value})
	}
	if len(locales) == 0 {
		if fallback == "" {
			return nil
		}
		return &pm.LocalizedText{Text: fallback}
	}
	english := fallback
	if english == "" {
		english = finalFallback
	}
	// DSH writes `{ en: fallback, ...translations }`: an `en` translation
	// replaces the fallback in place, every other language follows.
	merged := []pm.LocaleText{{Language: "en", Text: english}}
	for _, entry := range locales {
		if entry.Language == "en" {
			merged[0].Text = entry.Text
			continue
		}
		merged = append(merged, entry)
	}
	return &pm.LocalizedText{Locales: merged}
}

// maxIconBytes is the largest raw icon admitted to plugin metadata.
const maxIconBytes = 256 * 1024

// iconMediaTypes are the accepted icon extensions and their media types.
var iconMediaTypes = map[string]string{
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".webp": "image/webp",
}

// iconOf reads the declared manifest icon or the exported `./icon` resource
// as a data URL (DSH `iconOf`).
func iconOf(specifier string, pkg *PluginPackage, manifest map[string]any) (string, error) {
	target := ""
	label := ""
	if manifest != nil {
		icon, err := textOf(manifest["icon"], pkg.ManifestPath+": icon")
		if err != nil {
			return "", err
		}
		if icon != nil {
			value := *icon
			if filepath.IsAbs(value) || path.IsAbs(value) || hasScheme(value) {
				return "", errors.New(pkg.ManifestPath + ": icon must be a relative file path")
			}
			label = pkg.ManifestPath
			target = path.Clean(value)
			if target == ".." || strings.HasPrefix(target, "../") {
				return "", errors.New(label + ": icon must remain inside its manifest directory")
			}
		}
	}
	if target == "" {
		exported, ok := resolvePackageSubpath(pkg, "./icon")
		if !ok || exported == "" {
			return "", nil
		}
		target = exported
		label = path.Join(pkg.Dir, target)
	}
	mediaType, ok := iconMediaTypes[strings.ToLower(path.Ext(target))]
	if !ok {
		return "", errors.New(label + ": icon must be SVG, PNG, JPEG, or WebP")
	}
	data, err := pkg.readFile(target)
	if err != nil {
		return "", errors.New(label + ": icon must be a regular file")
	}
	if len(data) > maxIconBytes {
		return "", errors.New(label + ": icon exceeds 256 KiB")
	}
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// hasScheme reports an absolute URL-like value (`node:` style).
func hasScheme(value string) bool {
	for _, r := range value {
		if r == ':' {
			return true
		}
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return false
}
