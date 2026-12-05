// Port of DSH packages/extensions/creation-recommendations/src/generated-bundle.ts.
//
// Admit only a newly named bundle whose patch adds its own rows: package
// identity, insert-only rows, built runtime entries, the built `./client`
// entry of a package declaring `dsh.client`, and portable links.

package creationrecommendations

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
)

// runtimeExtensions are the file extensions a built runtime entry may have.
var runtimeExtensions = map[string]bool{".js": true, ".mjs": true, ".cjs": true}

// ValidateGeneratedBundle validates model-written files before profile
// installation.
func ValidateGeneratedBundle(directory, name string) error {
	manifestPath, err := containedFile(directory, "package.json")
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("%s: %v", manifestPath, err)
	}
	if value, _ := manifest["name"].(string); value != name {
		return fmt.Errorf("%s: the package name must be %q", manifestPath, name)
	}
	if version, _ := manifest["version"].(string); version == "" {
		return fmt.Errorf("%s: the package version is missing", manifestPath)
	}
	dsh, ok := manifest["dsh"].(map[string]any)
	if !ok {
		return fmt.Errorf("%s: dsh.bundle is missing", manifestPath)
	}
	bundle, ok := dsh["bundle"].(map[string]any)
	if !ok {
		return fmt.Errorf("%s: dsh.bundle is missing", manifestPath)
	}
	patchRelative, _ := bundle["patch"].(string)
	if patchRelative != "./cordis.patch.yml" {
		return fmt.Errorf("%s: dsh.bundle.patch must be ./cordis.patch.yml", manifestPath)
	}
	_, declaresClient := dsh["client"]
	patchPath, err := containedFile(directory, patchRelative)
	if err != nil {
		return err
	}
	patchText, err := os.ReadFile(patchPath)
	if err != nil {
		return err
	}
	parsed := eemeliyaml.Parse(string(patchText))
	if len(parsed.Errors) > 0 || parsed.Root == nil {
		return fmt.Errorf("Generated patches must use plain YAML without custom tags or includes. (%v root=%v text=%q)", parsed.Errors, parsed.Root != nil, string(patchText))
	}
	var document any
	if err := parsed.Root.Decode(&document); err != nil {
		return fmt.Errorf("Generated patches must use plain YAML without custom tags or includes. (%v)", err)
	}
	operations, ok := document.([]any)
	if !ok || len(operations) == 0 {
		return errors.New("Generated patches must be a non-empty list of {insert: [...]} operations.")
	}
	ids := map[string]bool{}
	for _, operation := range operations {
		fields, ok := operation.(map[string]any)
		if !ok || len(fields) != 1 {
			return errors.New("Generated patches may only contain {insert: [...]} operations.")
		}
		rows, ok := fields["insert"].([]any)
		if !ok || len(rows) == 0 {
			return errors.New("Generated patches may only contain {insert: [...]} operations.")
		}
		for _, row := range rows {
			entry, ok := row.(map[string]any)
			if !ok {
				return errors.New("Generated bundles must add uniquely named rows from their own package.")
			}
			id, _ := entry["id"].(string)
			moduleName, _ := entry["name"].(string)
			if id == "" || moduleName == "" {
				return errors.New("Generated bundles must add uniquely named rows from their own package.")
			}
			if group, present := entry["group"]; present {
				if value, ok := group.(bool); !ok || value {
					return errors.New("Generated bundles must add uniquely named rows from their own package.")
				}
			}
			if !strings.HasPrefix(id, name+":") || ids[id] || (moduleName != name && !strings.HasPrefix(moduleName, name+"/")) {
				return errors.New("Generated bundles must add uniquely named rows from their own package.")
			}
			ids[id] = true
			target := ""
			if _, hasExports := manifest["exports"]; hasExports {
				target = exportedEntry(manifest, moduleName)
			} else if moduleName == name {
				target, _ = manifest["main"].(string)
				if target == "" {
					target = "./index.js"
				}
			} else {
				target = "./" + strings.TrimPrefix(moduleName, name+"/")
			}
			if target == "" || !runtimeExtensions[path.Ext(target)] {
				return fmt.Errorf("Build and export the runtime entry for %s before installation.", moduleName)
			}
			entryPath, err := containedFile(directory, target)
			if err != nil {
				return fmt.Errorf("Build and export the runtime entry for %s before installation.", moduleName)
			}
			info, err := os.Lstat(entryPath)
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("The runtime entry for %s must be a built file.", moduleName)
			}
		}
	}
	// The client module system loads `exports["./client"]` for every package
	// declaring `dsh.client`.
	if declaresClient && !isBuiltFile(directory, exportedEntry(manifest, name+"/client")) {
		return errors.New(`Build and export the "./client" entry before installation.`)
	}
	return validateLinks(directory)
}

// containedFile resolves one relative path inside the bundle.
func containedFile(directory, relative string) (string, error) {
	if relative == "" || filepath.IsAbs(relative) || strings.HasPrefix(relative, "../") || strings.Contains(relative, "/../") {
		return "", fmt.Errorf("%s: the path must stay inside the bundle", relative)
	}
	target := filepath.Join(directory, filepath.FromSlash(relative))
	root, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if absolute != root && !strings.HasPrefix(absolute, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%s: the path must stay inside the bundle", relative)
	}
	return absolute, nil
}

// isBuiltFile reports whether a relative entry path names an existing
// JavaScript file inside the bundle.
func isBuiltFile(directory, target string) bool {
	if target == "" || !runtimeExtensions[path.Ext(target)] {
		return false
	}
	entry, err := containedFile(directory, target)
	if err != nil {
		return false
	}
	info, err := os.Lstat(entry)
	return err == nil && info.Mode().IsRegular()
}

// exportedEntry is the first file `exports` maps a package specifier to
// (the `resolve.exports` subset a generated bundle uses: an exact subpath, a
// single `*` pattern, or the `.` root with `default`/`import` conditions).
func exportedEntry(manifest map[string]any, specifier string) string {
	exports, ok := manifest["exports"].(map[string]any)
	if !ok {
		return ""
	}
	name, _ := manifest["name"].(string)
	subpath := "."
	if specifier != name {
		subpath = "./" + strings.TrimPrefix(specifier, name+"/")
	}
	if value, ok := exports[subpath]; ok {
		return firstExportTarget(value)
	}
	best := ""
	for key, value := range exports {
		if !strings.Contains(key, "*") {
			continue
		}
		prefix, suffix, _ := strings.Cut(key, "*")
		if !strings.HasPrefix(subpath, prefix) || !strings.HasSuffix(subpath, suffix) {
			continue
		}
		matched := strings.TrimSuffix(strings.TrimPrefix(subpath, prefix), suffix)
		target := firstExportTarget(value)
		if target == "" {
			continue
		}
		target = strings.ReplaceAll(target, "*", matched)
		if best == "" || len(key) > len(best) {
			best = key
			if path.Ext(target) != "" {
				return target
			}
		}
	}
	if best == "" {
		return ""
	}
	return ""
}

// firstExportTarget reads the first path a condition object names.
func firstExportTarget(value any) string {
	switch x := value.(type) {
	case string:
		return x
	case map[string]any:
		for _, condition := range []string{"default", "import", "require"} {
			if nested, ok := x[condition]; ok {
				if target := firstExportTarget(nested); target != "" {
					return target
				}
			}
		}
	}
	return ""
}

// validateLinks refuses a link that leaves the bundle or is absolute.
func validateLinks(directory string) error {
	return filepath.Walk(directory, func(target string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		link, err := os.Readlink(target)
		if err != nil {
			return err
		}
		if filepath.IsAbs(link) {
			return fmt.Errorf("%s: links must be relative and remain inside the package", target)
		}
		resolved := filepath.Clean(filepath.Join(filepath.Dir(target), link))
		root, err := filepath.Abs(directory)
		if err != nil {
			return err
		}
		absolute, err := filepath.Abs(resolved)
		if err != nil {
			return err
		}
		if absolute != root && !strings.HasPrefix(absolute, root+string(filepath.Separator)) {
			return fmt.Errorf("%s: links must be relative and remain inside the package", target)
		}
		return nil
	})
}
