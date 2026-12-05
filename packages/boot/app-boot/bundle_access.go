// Go-only accessors for DSH packages/boot/app-boot/src/profile.ts and
// packages/boot/plugin-manager/src/operations.ts#bundleManifest: resolve one
// bundle package, read its manifest, and parse its patch layer.
//
// These exports exist because the plugin manager lists and toggles bundle
// layers at run time (`listBundles`, `setBundleEnabled`) and needs the same
// resolution `boot` uses internally. The behaviour and the diagnostics are the
// ones profile.go already implements.

package appboot

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/zeokeel/zeokeel/third_party/include"
)

// BundlePackage is one resolved bundle package: DSH `resolveBundleDir` +
// `readProfileManifest(bundleDir)` + `bundlePatchPaths` + `loadOverlayPatches`.
type BundlePackage struct {
	// Name is the package name as the profile spells it.
	Name string
	// Dir is the resolved package directory: an absolute path, or the
	// `embedded:` form for a bundle the installation ships.
	Dir string
	// Manifest is the package's package.json.
	Manifest ProfileManifest
	// Patches are the bundle's patch lists, concatenated in application order.
	Patches []include.PatchOptions
}

// Bundle returns the package's `dsh.bundle` declaration.
func (p *BundlePackage) Bundle() (map[string]any, bool) { return p.Manifest.Bundle() }

// LoadBundlePackage resolves one bundle package and parses its patch layer.
// A package that cannot be resolved, declares no `dsh.bundle`, or is not
// supported on this Host is an error; DSH reports each case through its own
// error type (the resolve diagnostic, `not-bundle`, and
// UnsupportedBundlePlatformError).
func LoadBundlePackage(binName, packageName, profileDir string, options ProfileOptions) (*BundlePackage, error) {
	source, err := resolveBundle(binName, packageName, profileDir, options)
	if err != nil {
		return nil, err
	}
	manifest, err := parseManifest(binName, source.dir+"/package.json", source.manifest)
	if err != nil {
		return nil, err
	}
	bundle, ok := manifest.Bundle()
	if !ok {
		quoted, _ := json.Marshal(packageName)
		return nil, fmt.Errorf("%s: profile bundle %s declares no dsh.bundle in its package.json", binName, quoted)
	}
	if err := AssertBundlePlatform(bundle["platforms"], options.platform(), options.Facts); err != nil {
		return nil, err
	}
	files, err := BundlePatchFiles(bundle)
	if err != nil {
		return nil, err
	}
	resolved := &BundlePackage{Name: packageName, Dir: source.dir, Manifest: manifest}
	for _, file := range files {
		label, content, err := source.read(file)
		if err != nil {
			return nil, fmt.Errorf("%s: failed to read overlay %s: %v", binName, label, err)
		}
		patches, err := parsePatchList(binName, label, string(content), "overlay")
		if err != nil {
			return nil, err
		}
		resolved.Patches = append(resolved.Patches, patches...)
	}
	return resolved, nil
}

// InstallationBundleNames lists the bundle packages the installation ships, as
// package names. DSH reads them from the installation manifest's
// `dependencies`; this build's installation is the embedded `dist/bundles`
// tree, so the directory listing is the same fact.
func InstallationBundleNames(options ProfileOptions) ([]string, error) {
	root := options.bundles()
	tops, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, top := range tops {
		if !top.IsDir() {
			continue
		}
		if !strings.HasPrefix(top.Name(), "@") {
			if _, err := fs.Stat(root, path.Join(top.Name(), "package.json")); err == nil {
				names = append(names, top.Name())
			}
			continue
		}
		scoped, err := fs.ReadDir(root, top.Name())
		if err != nil {
			return nil, err
		}
		for _, entry := range scoped {
			if !entry.IsDir() {
				continue
			}
			name := top.Name() + "/" + entry.Name()
			if _, err := fs.Stat(root, path.Join(name, "package.json")); err == nil {
				names = append(names, name)
			}
		}
	}
	return names, nil
}

// ReadBundleManifest resolves one bundle package and parses its package.json,
// whether or not it declares a bundle (DSH `resolveBundleDir` +
// `readProfileManifest(packageDir)`). The resolved directory is returned
// alongside, so a caller can resolve the bundle's own files.
func ReadBundleManifest(binName, packageName, profileDir string, options ProfileOptions) (ProfileManifest, string, error) {
	source, err := resolveBundle(binName, packageName, profileDir, options)
	if err != nil {
		return nil, "", err
	}
	manifest, err := parseManifest(binName, source.dir+"/package.json", source.manifest)
	if err != nil {
		return nil, "", err
	}
	return manifest, source.dir, nil
}
