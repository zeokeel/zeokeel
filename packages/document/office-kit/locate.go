// Port of DSH packages/document/office-kit/src/locate.ts.
//
// Locate LibreOffice Kit and its engine packages from the consumer's Kit
// installation. DSH imports the npm Kit at run time; a Go Host cannot load
// it, so the provider receives a Go `Kit` implementation through a KitLookup
// (see index.go and PARITY.md). The resolution vocabulary and the engine
// package resolver are kept for such an implementation.

package officekit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// EnginePackageResolver locates an engine package manifest for Kit and
// returns the absolute path of the package's `package.json`.
type EnginePackageResolver func(name string) (string, error)

// KitEntryLookup locates the Kit entry the consumer uses (an absolute path).
type KitEntryLookup func() (string, error)

// KitModuleResolution is the Kit module location: Kind "available" carries
// Entry and ResolveEnginePackage; Kind "missing" carries Error.
type KitModuleResolution struct {
	Kind                 string
	Entry                string
	ResolveEnginePackage EnginePackageResolver
	Error                error
}

// ErrModuleNotFound is the absent-package failure (Node `MODULE_NOT_FOUND`).
var ErrModuleNotFound = errors.New("MODULE_NOT_FOUND")

// ResolveKitModule locates Kit for a consumer: `available` with the entry and
// an engine resolver anchored at it, or `missing` when the lookup fails.
func ResolveKitModule(lookup KitEntryLookup) KitModuleResolution {
	entry, err := lookup()
	if err != nil {
		return KitModuleResolution{Kind: "missing", Error: err}
	}
	return KitModuleResolution{Kind: "available", Entry: entry, ResolveEnginePackage: CreateEnginePackageResolver(entry)}
}

// CreateEnginePackageResolver anchors engine resolution to the Kit entry the
// consumer actually uses: `node_modules/<name>/package.json` in the entry's
// directory or any ancestor (Node's lookup paths). Native paths map the first
// ASAR segment to its unpacked copy; the WASM engine stays unchanged. An
// installed package without a manifest is an incomplete installation.
func CreateEnginePackageResolver(kitEntry string) EnginePackageResolver {
	return func(name string) (string, error) {
		var installed bool
		for directory := filepath.Dir(kitEntry); ; directory = filepath.Dir(directory) {
			root := filepath.Join(directory, "node_modules", filepath.FromSlash(name))
			manifest := filepath.Join(root, "package.json")
			if info, err := os.Stat(manifest); err == nil && info.Mode().IsRegular() {
				if name == "@deepseek-ai/libreoffice-kit-wasm" {
					return manifest, nil
				}
				return unpackedPath(manifest), nil
			}
			if _, err := os.Lstat(root); err == nil {
				installed = true
			} else if !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
			if parent := filepath.Dir(directory); parent == directory {
				break
			}
		}
		cause := fmt.Errorf("Cannot find module '%s/package.json': %w", name, ErrModuleNotFound)
		if installed {
			return "", fmt.Errorf("Installed LibreOfficeKit package is incomplete: %s. Reinstall the package.: %w", name, cause)
		}
		return "", cause
	}
}

var asarSegment = regexp.MustCompile(`\.asar([\\/]|$)`)

// unpackedPath maps an ASAR path to its physical unpacked copy.
func unpackedPath(path string) string {
	location := asarSegment.FindStringSubmatchIndex(path)
	if location == nil {
		return path
	}
	return path[:location[0]] + ".asar.unpacked" + path[location[0]+len(".asar"):]
}
