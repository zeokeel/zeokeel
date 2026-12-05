// Port of DSH packages/boot/app-boot/src/compatibility-preflight.ts.
//
// Compatibility checks at the composition entry points DSH owns; no Loader
// instrumentation. A row reaches the Loader already denied when its declared
// dsh requirements conflict with this runtime, so a plugin whose code would
// crash the process never loads.

package appboot

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// DefaultBinName is DSH's diagnostic prefix for a denied row.
const DefaultBinName = "dsh"

// EntryDenialReporter receives one denial per denied row: the row, its reason,
// and the label DSH renders for it.
type EntryDenialReporter func(row map[string]any, label, reason string)

// PrepareProfileEntries is DSH `prepareProfileEntries`: apply the profile
// compatibility policy to rows before the Loader imports them. Only a
// compatibility conflict denies a row; a row whose manifest cannot be resolved
// keeps the Loader's own import failure. A denied ordinary row gains
// `disabled`; a group-shaped row also loses its group marker; a native Include
// that reaches a denied plugin is denied as a whole, because its file is never
// rewritten.
//
// binName is the diagnostic prefix and report receives each denial and
// compatibility warning (nil writes DSH's stderr lines).
func PrepareProfileEntries(
	ctx cordis.Context, entries []any, parentURL, binName string, report EntryDenialReporter,
) ([]any, error) {
	if binName == "" {
		binName = DefaultBinName
	}
	if report == nil {
		report = stderrReporter(binName)
	}
	rows, _, err := preflight(ctx, entries, parentURL, report, stderrWarning)
	return rows, err
}

// PrepareProfilePatches is DSH `prepareProfilePatches`: apply the compatibility
// policy to the complete patch composition over a profile's empty root and
// return it as one insertion patch. The caller passes every patch layer of the
// profile, because a non-empty root config would lose the caller's override
// patches by id. A composition without a profile context keeps its patches.
func PrepareProfilePatches(
	ctx cordis.Context, patches []include.PatchOptions, parentURL, binName string,
) ([]include.PatchOptions, error) {
	if _, ok := ctx.Get(ProfileContextKey); !ok {
		return patches, nil
	}
	entries := include.ApplyPatches(nil, patches, func(format string, args ...any) {
		ctx.Logger().Warn(include.FormatWarn(format, args...), nil)
	}).Data
	rows := make([]any, len(entries))
	for index, entry := range entries {
		rows[index] = map[string]any(entry)
	}
	prepared, err := PrepareProfileEntries(ctx, rows, parentURL, binName, nil)
	if err != nil {
		return nil, err
	}
	if len(prepared) == 0 {
		return []include.PatchOptions{}, nil
	}
	return []include.PatchOptions{{"insert": prepared}}, nil
}

// stderrReporter writes DSH's denial lines to stderr.
func stderrReporter(binName string) EntryDenialReporter {
	return func(_ map[string]any, label, reason string) {
		_, _ = io.WriteString(os.Stderr, binName+": disabling profile plugin "+label+": "+reason+"\n")
	}
}

// stderrWarning writes one line of composition-stage diagnostics verbatim:
// DSH writes these from preflight itself, without the bin prefix, because the
// admission runs before any plugin-owned logger exporter exists.
func stderrWarning(line string) {
	_, _ = io.WriteString(os.Stderr, line+"\n")
}

// preflight clones the rows, applies the policy, and reports whether any row
// was denied. warn receives each compatibility-file warning as one line.
func preflight(
	ctx cordis.Context, entries []any, parentURL string, report EntryDenialReporter, warn func(line string),
) ([]any, bool, error) {
	cloned, _ := loader.Clone(entries).([]any)
	if cloned == nil {
		cloned = []any{}
	}
	profile, ok := ctx.Get(ProfileContextKey)
	if !ok || profile == nil {
		return cloned, false, nil
	}
	if parentURL == "" {
		return nil, false, errors.New("Profile compatibility preflight requires a resolution base")
	}
	// A damaged permission file authorizes nothing, but it must not stop the
	// profile from starting.
	compatibility := ReadProfileCompatibility(profile.Dir)
	for _, warning := range compatibility.Warnings {
		warn(warning)
	}
	includes := map[string]bool{}
	deny := func(row map[string]any, reason string) {
		row["disabled"] = true
		if group, _ := row["group"].(bool); group {
			row["group"] = false
		}
		if report == nil {
			return
		}
		label := rowName(row)
		if id, ok := row["id"].(string); ok {
			label = "row " + quoteJSON(id)
		}
		report(row, label, reason)
	}
	// Only a compatibility conflict denies a row; every other failure keeps the
	// Loader's own diagnosis.
	denial := func(row map[string]any, base string) string {
		manifest, decided, err := manifestOf(ctx, rowName(row), base)
		if err != nil {
			return "its declared dsh requirements cannot be validated: " + err.Error()
		}
		if !decided || manifest == nil {
			return ""
		}
		issue, err := EvaluatePluginCompatibility(manifest, compatibility.Exemptions, "")
		if err != nil {
			return "its declared dsh requirements cannot be validated: " + err.Error()
		}
		if issue == nil || issue.Exempted {
			return ""
		}
		return PluginCompatibilityWarning(issue)
	}
	var check func(rows []any, base string) (bool, error)
	includedConflicts := func(row map[string]any, base string) (string, error) {
		config, _ := loader.AsMap(row["config"])
		requested, _ := config["path"].(string)
		if requested == "" {
			return "", nil
		}
		switch strings.ToLower(path.Ext(requested)) {
		case ".yml", ".yaml", ".json":
		default:
			// A dynamic Include is resolved by the Include plugin itself; this
			// walk cannot judge its rows.
			return "", nil
		}
		resolved, err := IncludeFilename(config["path"].(string), base, loader.DefaultEnv().Platform)
		if err != nil {
			return "", nil
		}
		filename := resolved
		if real, err := filepath.EvalSymlinks(resolved); err == nil {
			filename = real
		}
		if includes[filename] {
			return "", nil
		}
		includes[filename] = true
		defer delete(includes, filename)
		content, readErr := os.ReadFile(filename)
		var data any
		if readErr != nil {
			if !(errors.Is(readErr, os.ErrNotExist) && config["initial"] != nil) {
				return "", nil
			}
			data = config["initial"]
		} else {
			parsed, parseErr := include.ParseEntryYAML(string(content))
			if parseErr != nil {
				return "", nil
			}
			data = parsed
		}
		list, ok := loader.AsSlice(data)
		if !ok {
			return "", nil
		}
		children := []loader.EntryOptions{}
		for _, item := range list {
			if options, ok := loader.ToEntryOptions(item); ok {
				children = append(children, options)
			}
		}
		patches := patchListOf(config["patches"])
		applied := include.ApplyPatches(children, patches, func(format string, args ...any) {
			ctx.Logger().Warn(include.FormatWarn(format, args...), nil)
		})
		rows := make([]any, len(applied.Data))
		for index, entry := range applied.Data {
			rows[index] = map[string]any(entry)
		}
		blocked, err := check(rows, fileURL(filename))
		if err != nil {
			return "", err
		}
		if blocked {
			return "its included file " + filename +
				" reaches an incompatible plugin, and that file is never rewritten", nil
		}
		return "", nil
	}
	check = func(rows []any, base string) (bool, error) {
		blocked := false
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if disabled, _ := row["disabled"].(bool); disabled {
				if group, _ := row["group"].(bool); !group {
					continue
				}
			}
			if conflict := denial(row, base); conflict != "" {
				deny(row, conflict)
				blocked = true
				continue
			}
			// The `group` marker, not the module name, is what makes a row
			// another tree carrier.
			name := rowName(row)
			group, _ := row["group"].(bool)
			if group || name == "cordis:group" || name == "@deepseek-ai/cordis-plugin-group" {
				if children, ok := loader.AsSlice(row["config"]); ok {
					nested, err := check(children, base)
					if err != nil {
						return blocked, err
					}
					if nested {
						blocked = true
					}
				}
			}
			if name != "cordis:include" && name != "@deepseek-ai/cordis-plugin-include" {
				continue
			}
			reached, err := includedConflicts(row, base)
			if err != nil {
				return blocked, err
			}
			if reached != "" {
				deny(row, reached)
				blocked = true
			}
		}
		return blocked, nil
	}
	blocked, err := check(cloned, parentURL)
	return cloned, blocked, err
}

// rowName is one row's module specifier.
func rowName(row map[string]any) string {
	name, _ := row["name"].(string)
	return name
}

// patchListOf reads a row's `patches` option.
func patchListOf(value any) []include.PatchOptions {
	list, ok := loader.AsSlice(value)
	if !ok {
		return nil
	}
	out := make([]include.PatchOptions, 0, len(list))
	for _, item := range list {
		switch patch := item.(type) {
		case include.PatchOptions:
			out = append(out, patch)
		case map[string]any:
			out = append(out, include.PatchOptions(patch))
		}
	}
	return out
}

// manifestOf resolves the manifest a row declares, or no opinion. It mirrors
// DSH `manifestOf`, whose `pluginPackages` lookup is the profile's package
// service; without that service it walks `node_modules` (PARITY.md).
func manifestOf(ctx cordis.Context, name, parentURL string) (map[string]any, bool, error) {
	if strings.HasPrefix(name, "cordis:") {
		return nil, false, nil
	}
	specifier := name
	if strings.HasPrefix(name, "#") {
		resolved, err := resolvePackageImport(name, parentURL)
		if err != nil {
			return nil, false, err
		}
		if resolved == "" {
			return nil, false, nil
		}
		specifier = resolved
	}
	if packages, ok := ctx.Get(PluginPackagesKey); ok && packages != nil {
		if pkg, found := packages.PackageOf(specifier, parentURL); found {
			return pkg.Manifest, true, nil
		}
	} else if pkg, found := NewPluginPackages("", ProfileOptions{}).PackageOf(specifier, parentURL); found {
		// An embedder without the package service falls back to Node's own
		// lookup, as DSH's `packageDirFromParent` does.
		return pkg.Manifest, true, nil
	}
	// A row this profile cannot resolve is the Loader's import failure to
	// report, not a compatibility decision.
	if !filepath.IsAbs(specifier) && !strings.HasPrefix(specifier, ".") && !strings.HasPrefix(specifier, "file:") {
		return nil, false, nil
	}
	var filename string
	switch {
	case filepath.IsAbs(specifier):
		filename = specifier
	case strings.HasPrefix(specifier, "file:"):
		parsed, err := url.Parse(specifier)
		if err != nil {
			return nil, false, nil
		}
		filename = filepath.FromSlash(parsed.Path)
	default:
		base, err := url.Parse(parentURL)
		if err != nil {
			return nil, false, nil
		}
		ref, err := url.Parse(specifier)
		if err != nil {
			return nil, false, nil
		}
		resolved := base.ResolveReference(ref)
		if resolved.Scheme != "file" {
			return nil, false, nil
		}
		filename = filepath.FromSlash(resolved.Path)
	}
	if real, err := filepath.EvalSymlinks(filename); err == nil {
		filename = real
	} else if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else {
		return nil, false, err
	}
	return nearestManifest(filename)
}

// nearestManifest walks up from one module file to its owning package.json.
func nearestManifest(filename string) (map[string]any, bool, error) {
	if namesNoDirectory(filename) {
		// An `embedded:` root is a marker, not a path: walking up would open it
		// (and every invented parent above it) as a directory, which Windows
		// refuses outright. Such a module belongs to the installation's own
		// package, which callers reach through the embedded trees.
		return nil, false, nil
	}
	dir := filepath.Dir(filename)
	for {
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err == nil {
			var decoded any
			if err := json.Unmarshal(data, &decoded); err != nil {
				return nil, false, err
			}
			manifest, ok := decoded.(map[string]any)
			if !ok {
				return nil, false, errors.New(filepath.Join(dir, "package.json") + " must be an object")
			}
			return manifest, true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, false, nil
		}
		dir = parent
	}
}

// resolvePackageImport resolves a `#alias` specifier through the nearest
// package.json `imports` map (the Go stand-in for DSH's Node ESM
// `resolvePluginResource`; PARITY.md).
func resolvePackageImport(name, parentURL string) (string, error) {
	dir := directoryOfBase(parentURL)
	if dir == "" || namesNoDirectory(dir) {
		// A marker base names no directory to search (see nearestManifest).
		return "", nil
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err == nil {
			var decoded any
			if err := json.Unmarshal(data, &decoded); err != nil {
				return "", err
			}
			if manifest, ok := decoded.(map[string]any); ok {
				if imports, ok := manifest["imports"].(map[string]any); ok {
					if target, ok := imports[name].(string); ok && strings.HasPrefix(target, "./") {
						return filepath.ToSlash(filepath.Join(dir, filepath.FromSlash(target))), nil
					}
				}
			}
			return "", nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// directoryOfBase converts one tree base (a file URL or directory) to a
// directory, or "" for none.
func directoryOfBase(base string) string {
	if base == "" {
		return ""
	}
	if strings.Contains(base, "://") {
		parsed, err := url.Parse(base)
		if err != nil || parsed.Scheme != "file" {
			return ""
		}
		return filepath.FromSlash(parsed.Path)
	}
	return filepath.Clean(base)
}
