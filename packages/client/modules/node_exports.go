// Go-only helper (no DSH file): the slice of Node's package `exports`
// resolution DSH's asset route relies on — `createRequire(manifest)
// .resolve('<pkg>/assets/<path>')`, a self-reference through the package's
// own `exports` map — applied to files in an fs.FS.
//
// Implemented: exact subpath keys, single-`*` pattern keys ordered by Node's
// patternKeyCompare, null targets (excluded subpaths), string / array /
// conditional targets (conditions `require`, `node`, `default`), the invalid
// segment check on targets and pattern matches (`.`, `..`, `node_modules`,
// percent-encoded forms), URL semantics of the resolved target (`#` starts a
// fragment, `?` a query, percent-escapes decode, an encoded `/` is invalid),
// and the CommonJS requirement that the result is a regular file.

package modules

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// invalidSegment is Node's deprecatedInvalidSegmentRegEx (the throwing form).
var invalidSegment = regexp.MustCompile(`(?i)(^|\\|/)((\.|%2e)(\.|%2e)?|(n|%6e|%4e)(o|%6f|%4f)(d|%64|%44)(e|%65|%45)(_|%5f)(m|%6d|%4d)(o|%6f|%4f)(d|%64|%44)(u|%75|%55)(l|%6c|%4c)(e|%65|%45)(s|%73|%53))(\\|/|$)`)

var requireConditions = map[string]bool{"require": true, "node": true, "default": true}

// resolvePackageExport resolves subpath (`./assets/…`, already
// percent-decoded) through the `exports` of the manifest at manifestPath and
// returns the FS path of an existing regular file.
func resolvePackageExport(fsys fs.FS, manifestPath, subpath string) (string, bool) {
	data, err := fs.ReadFile(fsys, manifestPath)
	if err != nil {
		return "", false
	}
	manifest, err := parseOrderedJSON(data)
	if err != nil {
		return "", false
	}
	object, ok := manifest.(jsObject)
	if !ok {
		return "", false
	}
	exports, ok := object.get("exports")
	if !ok {
		return "", false
	}
	exportMap, ok := exports.(jsObject)
	if !ok || len(exportMap) == 0 || !strings.HasPrefix(exportMap[0].Key, ".") {
		// A string, array or conditions-only exports exports only ".".
		return "", false
	}
	var target any
	match := ""
	pattern := false
	if value, ok := exportMap.get(subpath); ok && !strings.Contains(subpath, "*") {
		target = value
	} else {
		bestKey := ""
		for _, field := range exportMap {
			key := field.Key
			star := strings.Index(key, "*")
			if star == -1 || strings.LastIndex(key, "*") != star || !strings.HasPrefix(subpath, key[:star]) {
				continue
			}
			trailer := key[star+1:]
			if len(subpath) >= len(key) && strings.HasSuffix(subpath, trailer) && patternKeyCompare(bestKey, key) == 1 {
				bestKey = key
				target = field.Value
				match = subpath[star : len(subpath)-len(trailer)]
				pattern = true
			}
		}
		if bestKey == "" {
			return "", false
		}
	}
	resolved, ok := resolveExportTarget(target, match, pattern)
	if !ok {
		return "", false
	}
	// URL semantics of `new URL(resolved, packageJSONUrl)` + fileURLToPath.
	if cut := strings.IndexAny(resolved, "#?"); cut != -1 {
		resolved = resolved[:cut]
	}
	lower := strings.ToLower(resolved)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return "", false
	}
	decoded, err := decodeURIComponent(strings.ReplaceAll(resolved, "\\", "/"))
	if err != nil {
		return "", false
	}
	file := path.Join(path.Dir(manifestPath), path.Clean(strings.TrimPrefix(decoded, "./")))
	if !fs.ValidPath(file) || !strings.HasPrefix(file, path.Dir(manifestPath)+"/") {
		return "", false
	}
	info, err := fs.Stat(fsys, file)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return file, true
}

// patternKeyCompare is Node's ordering: 1 when b is the better match than a.
func patternKeyCompare(a, b string) int {
	if a == "" {
		return 1
	}
	aStar, bStar := strings.Index(a, "*"), strings.Index(b, "*")
	baseA, baseB := len(a), len(b)
	if aStar != -1 {
		baseA = aStar + 1
	}
	if bStar != -1 {
		baseB = bStar + 1
	}
	switch {
	case baseA > baseB:
		return -1
	case baseB > baseA:
		return 1
	case aStar == -1:
		return 1
	case bStar == -1:
		return -1
	case len(a) > len(b):
		return -1
	case len(b) > len(a):
		return 1
	}
	return 0
}

// resolveExportTarget resolves one exports target to a package-relative path.
func resolveExportTarget(target any, match string, pattern bool) (string, bool) {
	switch t := target.(type) {
	case string:
		if !strings.HasPrefix(t, "./") {
			return "", false
		}
		if invalidSegment.MatchString(t[2:]) {
			return "", false
		}
		if pattern {
			if invalidSegment.MatchString(match) {
				return "", false
			}
			return strings.ReplaceAll(t, "*", match), true
		}
		return t, true
	case []any:
		for _, item := range t {
			if resolved, ok := resolveExportTarget(item, match, pattern); ok {
				return resolved, true
			}
		}
		return "", false
	case jsObject:
		for _, field := range t {
			if requireConditions[field.Key] {
				if resolved, ok := resolveExportTarget(field.Value, match, pattern); ok {
					return resolved, true
				}
				if field.Value == nil {
					return "", false
				}
			}
		}
		return "", false
	}
	// null excludes the subpath.
	return "", false
}

func utf8Valid(s string) bool { return utf8.ValidString(s) }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
