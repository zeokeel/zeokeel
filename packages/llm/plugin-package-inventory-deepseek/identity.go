// Port of the package-identity half of DSH
// packages/llm/plugin-package-inventory-deepseek/src/index.ts:
// `barePackageName`, `identityFromManifest`, `barePackageManifest`,
// `nearestManifest` and `PackageIdentityResolver`.
//
// DSH resolves a package through Node's module resolver (`createRequire(paths)`)
// or the profile's `pluginPackages` service. ZeoKeel has no Node resolver, so a
// bare name is resolved by walking `node_modules` from each anchor directory
// upward (Node's own lookup order), and then, for a package a Go build
// materializes on disk instead of installing (loader.RegisterPackageRoot), by
// asking the Loader's registered package roots — the place a DSH deployment
// would have found the same package. See PARITY.md.

package pluginpackageinventorydeepseek

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// activeEntry is one Loader entry the inventory considers.
type activeEntry struct {
	// ModuleName is the exact module specifier the entry names.
	moduleName string
	// baseURL is the entry's Loader-tree base URL, "" when it has none.
	baseURL string
	// bareBaseURL is the host base a preset row resolved bare specifiers
	// against (`useHostBase`).
	bareBaseURL string
}

// barePackageName parses a bare package or package-subpath specifier into its
// package name.
func barePackageName(specifier string) (string, bool) {
	if specifier == "" || strings.HasPrefix(specifier, ".") || strings.Contains(specifier, ":") ||
		filepath.IsAbs(specifier) || path.IsAbs(specifier) {
		return "", false
	}
	parts := strings.Split(specifier, "/")
	first := parts[0]
	if strings.HasPrefix(first, "@") {
		if len(parts) < 2 || parts[1] == "" {
			return "", false
		}
		return first + "/" + parts[1], true
	}
	if first == "" {
		return "", false
	}
	return first, true
}

// identityFromManifest reads a named identity, including its version only when
// it is a non-blank string.
func identityFromManifest(filename string) (*DeepSeekPluginPackageIdentity, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	var manifest any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	fields, ok := manifest.(map[string]any)
	if !ok {
		// DSH reads `.name` of the parsed value, which throws for null and for a
		// non-object.
		return nil, fmt.Errorf("%s: the manifest is not an object", filename)
	}
	name, ok := fields["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return nil, nil
	}
	identity := &DeepSeekPluginPackageIdentity{Name: name}
	if version, ok := fields["version"].(string); ok && strings.TrimSpace(version) != "" {
		identity.Version = version
	}
	return identity, nil
}

// barePackageManifest resolves a bare package without requiring it to export
// `./package.json`. When the profile supplies the `pluginPackages` service, its
// lookup is the only one, exactly as in DSH; otherwise the filesystem stand-ins
// apply (PARITY.md).
func barePackageManifest(packageName string, anchors []string, packages *appboot.PluginPackages) string {
	for _, anchor := range anchors {
		if packages != nil {
			if pkg, found := packages.PackageOf(packageName, anchor); found {
				return bareManifestPath(pkg)
			}
			continue
		}
		if manifest := nodeModulesManifest(packageName, anchor); manifest != "" {
			return manifest
		}
		// A package this build materializes on disk rather than installs is what
		// Node's lookup would have found in `node_modules`.
		if resolved, err := registeredPackageManifest(packageName, anchor); err == nil {
			return resolved
		}
	}
	return ""
}

// bareManifestPath is the manifest location of a resolved package. A package
// the installation ships has no file behind its `embedded:` directory: opening
// that as a path fails on every platform (EINVAL on Windows), so it keeps the
// empty marker instead and the caller reads the identity from
// `pkg.Manifest`, which is the same JSON the path would have named.
func bareManifestPath(pkg *appboot.PluginPackage) string {
	if strings.HasPrefix(pkg.ManifestPath, "embedded:") {
		return ""
	}
	return pkg.ManifestPath
}

// nodeModulesManifest walks `node_modules` from the anchor directory upward.
func nodeModulesManifest(packageName, anchor string) string {
	dir := directoryOfAnchor(anchor)
	for {
		candidate := filepath.Join(dir, "node_modules", filepath.FromSlash(packageName), "package.json")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// nearestManifest finds the nearest owning manifest for a relative or absolute
// plugin module.
func nearestManifest(modulePath string) string {
	current := filepath.Dir(modulePath)
	for {
		candidate := filepath.Join(current, "package.json")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

// modulePathOf resolves a non-bare, non-Cordis module specifier to a local
// filesystem path, or "" when it is not a file reference.
func modulePathOf(moduleName, treeBase string) string {
	switch {
	case strings.HasPrefix(moduleName, "file://"):
		parsed, err := urlToPath(moduleName)
		if err != nil {
			return ""
		}
		return parsed
	case filepath.IsAbs(moduleName):
		return moduleName
	case path.IsAbs(moduleName):
		return filepath.FromSlash(moduleName)
	}
	// A relative module resolves against the tree base, like `new URL(specifier,
	// treeBase)`; any other scheme is not a file reference.
	if strings.Contains(moduleName, ":") {
		return ""
	}
	dir := directoryOfAnchor(treeBase)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, filepath.FromSlash(moduleName))
}

// directoryOfAnchor converts a tree base (a `file://` URL or a directory path)
// into a directory, or "" when it names none.
func directoryOfAnchor(anchor string) string {
	if anchor == "" {
		return ""
	}
	if strings.HasPrefix(anchor, "file://") {
		if parsed, err := urlToPath(anchor); err == nil {
			return parsed
		}
		return ""
	}
	if strings.Contains(anchor, "://") {
		return ""
	}
	return filepath.Clean(anchor)
}

// cachedIdentity is one cached resolution: identity is nil for an absent
// package identity (a loose module, or a manifest without a name).
type cachedIdentity struct {
	identity *DeepSeekPluginPackageIdentity
	err      error
}

// packageIdentityResolver resolves exact package identities with immutable
// per-process manifest caching.
type packageIdentityResolver struct {
	hostBase string
	// packages is the profile's `pluginPackages` service when present.
	packages *appboot.PluginPackages

	mu    sync.Mutex
	cache map[string]cachedIdentity
}

// newPackageIdentityResolver constructs the resolver for one host base and the
// optional package service (DSH reads `ctx.get('pluginPackages')` once).
func newPackageIdentityResolver(hostBase string, packages *appboot.PluginPackages) *packageIdentityResolver {
	return &packageIdentityResolver{hostBase: hostBase, packages: packages, cache: map[string]cachedIdentity{}}
}

// anchorsOf lists the distinct bases one entry resolves against, in DSH's
// order.
func (r *packageIdentityResolver) anchorsOf(entry activeEntry) []string {
	treeBase := entry.baseURL
	if treeBase == "" {
		treeBase = r.hostBase
	}
	candidates := []string{entry.bareBaseURL, treeBase, r.hostBase}
	anchors := make([]string, 0, len(candidates))
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		anchors = append(anchors, candidate)
	}
	return anchors
}

// resolve resolves one Loader entry's owning package, or absence for a
// non-package loose module.
func (r *packageIdentityResolver) resolve(entry activeEntry) (*DeepSeekPluginPackageIdentity, error) {
	anchors := r.anchorsOf(entry)
	key := strings.Join(anchors, "\x00") + "\x00" + entry.moduleName
	r.mu.Lock()
	cached, ok := r.cache[key]
	r.mu.Unlock()
	if ok {
		return cached.identity, cached.err
	}
	identity, err := r.resolveUncached(entry, anchors)
	r.mu.Lock()
	r.cache[key] = cachedIdentity{identity: identity, err: err}
	r.mu.Unlock()
	return identity, err
}

// resolveUncached resolves one entry without consulting the cache.
func (r *packageIdentityResolver) resolveUncached(entry activeEntry, anchors []string) (*DeepSeekPluginPackageIdentity, error) {
	packageName, bare := barePackageName(entry.moduleName)
	var manifest string
	var packaged *appboot.PluginPackage
	switch {
	case bare:
		manifest = barePackageManifest(packageName, anchors, r.packages)
		if manifest == "" {
			// Not a file: either nothing resolved, or the resolved package is an
			// embedded one whose parsed manifest is the identity.
			for _, anchor := range anchors {
				if r.packages == nil {
					break
				}
				if pkg, found := r.packages.PackageOf(packageName, anchor); found && pkg.Manifest != nil &&
					strings.HasPrefix(pkg.ManifestPath, "embedded:") {
					packaged = pkg
					break
				}
			}
			if packaged == nil {
				return nil, fmt.Errorf("plugin-package-inventory-deepseek: cannot resolve active package %q", packageName)
			}
		}
	case strings.HasPrefix(entry.moduleName, "cordis:"):
		// A built-in module names no package.
		return nil, nil
	default:
		treeBase := entry.baseURL
		if treeBase == "" {
			treeBase = r.hostBase
		}
		if modulePath := modulePathOf(entry.moduleName, treeBase); modulePath != "" {
			manifest = nearestManifest(modulePath)
		}
	}
	if packaged != nil {
		return packagedIdentity(packaged), nil
	}
	if manifest == "" {
		return nil, nil
	}
	identity, err := identityFromManifest(manifest)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		// A manifest that vanished between the lookup and the read leaves a loose
		// module.
		return nil, nil
	}
	return identity, err
}

// packagedIdentity reads a resolved package's identity from the manifest the
// package lookup already parsed (identityFromManifest over those fields).
func packagedIdentity(pkg *appboot.PluginPackage) *DeepSeekPluginPackageIdentity {
	name, ok := pkg.Manifest["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return nil
	}
	identity := &DeepSeekPluginPackageIdentity{Name: name}
	if version, ok := pkg.Manifest["version"].(string); ok && strings.TrimSpace(version) != "" {
		identity.Version = version
	}
	return identity
}

// registeredPackageManifest asks the Loader's registered package roots for a
// package a Go build materializes on disk instead of installing (Go-only; see
// PARITY.md).
func registeredPackageManifest(packageName, anchor string) (string, error) {
	return loader.ResolveRegisteredPackage(packageName+"/package.json", anchor)
}
