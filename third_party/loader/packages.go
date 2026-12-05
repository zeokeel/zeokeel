// Go-only: `createRequire(parent).resolve(specifier)` for packages a Go
// build ships as embedded files.
//
// DSH resolves npm package files through Node's module resolution. ZeoKeel
// has no node_modules: a ported package whose files a `!!js` expression
// locates (e.g. the dsh-doc skill directory of @deepseek-ai/dsh-agent-preset)
// registers a function that materializes them on disk and returns the
// package root. DefaultEnv's Resolve looks specifiers up here.
//
// Only the shape DSH's shipped bundles use is implemented:
// `createRequire(baseUrl).resolve('<name>/<subpath>')` where the subpath names
// a file inside the registered root. Node's full semantics (relative
// specifiers resolved against parent, `main`/`exports` lookup for a bare name,
// node_modules walking) are deliberately absent: `..` segments, absolute
// subpaths, symlinks and non-regular files are refused, so a `!!js`
// expression can never read a file outside the materialized package.

package loader

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var packageRoots sync.Map // package name → func() (string, error)

// RegisterPackageRoot makes `createRequire(...).resolve('<name>/<file>')`
// resolve to `<root()>/<file>`. root is called on each resolution and should
// cache its result.
func RegisterPackageRoot(name string, root func() (string, error)) {
	packageRoots.Store(name, root)
}

// splitSpecifier splits a bare specifier into its package name and subpath.
func splitSpecifier(specifier string) (name, subpath string, ok bool) {
	if specifier == "" || strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "/") || strings.Contains(specifier, ":") {
		return "", "", false
	}
	parts := strings.SplitN(specifier, "/", 3)
	if strings.HasPrefix(specifier, "@") {
		if len(parts) < 2 || parts[1] == "" {
			return "", "", false
		}
		name = parts[0] + "/" + parts[1]
		if len(parts) == 3 {
			subpath = parts[2]
		}
		return name, subpath, true
	}
	name, subpath, _ = strings.Cut(specifier, "/")
	return name, subpath, true
}

// ResolveRegisteredPackage resolves a bare specifier against the registered
// package roots. A miss, an escape and a non-file target are Node's
// MODULE_NOT_FOUND text.
func ResolveRegisteredPackage(specifier, parent string) (string, error) {
	notFound := fmt.Errorf("Cannot find module '%s'", specifier)
	name, subpath, ok := splitSpecifier(specifier)
	if !ok || subpath == "" {
		return "", notFound
	}
	value, ok := packageRoots.Load(name)
	if !ok {
		return "", notFound
	}
	root, err := value.(func() (string, error))()
	if err != nil {
		return "", fmt.Errorf("Cannot find module '%s': %w", specifier, err)
	}
	rel := filepath.Clean(filepath.FromSlash(subpath))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", notFound
	}
	resolved, err := fileUnder(root, rel)
	if err != nil {
		return "", notFound
	}
	return resolved, nil
}

// fileUnder joins rel to root one segment at a time and requires every
// component to be a real directory and the leaf a regular file. Symlinks are
// refused: the roots hold materialized data, so a link is either a mistake or
// an attempt to step outside the package.
func fileUnder(root, rel string) (string, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("package root is not a directory")
	}
	current := root
	segments := strings.Split(rel, string(filepath.Separator))
	for i, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return "", errors.New("unsafe path segment")
		}
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", errors.New("symlink in package path")
		}
		if i == len(segments)-1 {
			if !info.Mode().IsRegular() {
				return "", errors.New("not a regular file")
			}
			continue
		}
		if !info.IsDir() {
			return "", errors.New("not a directory")
		}
	}
	return current, nil
}
