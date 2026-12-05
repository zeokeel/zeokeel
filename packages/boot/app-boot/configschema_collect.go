// Port of DSH packages/boot/app-boot/src/config-schema/collect.ts (boot-free
// inspection of declared plugin Config schemas) and config-schema/index.ts
// (`generateConfigSchema`).
//
// Go deviation (PARITY.md): DSH imports each row's module through Node and
// reads its `Config` export; this build resolves the row through
// `internal/registry`, instantiates the plugin, and reads
// `ConfigSchema()`. Rows the registry does not carry report the same
// "Cannot find package" text DSH's Node import raises.

package appboot

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ConfigSchemaOptions are the discovery inputs `generateConfigSchema` needs
// beyond the profile and its layers.
type ConfigSchemaOptions struct {
	// Lookup resolves a row name to its compiled-in plugin (registry.Lookup).
	Lookup func(string) (registry.Factory, bool)
	// Builtins resolves a `cordis:<name>` row (the loader's builtin map).
	Builtins func(string) (registry.Factory, bool)
}

// GenerateConfigSchemaDocument generates the JSON Schema document for a
// prepared profile's ordered patch layers.
func GenerateConfigSchemaDocument(
	profile *Profile,
	layers [][]include.PatchOptions,
	options ConfigSchemaOptions,
) (*sessionformat.Object, []ConfigSchemaDiagnostic, bool, error) {
	diagnostics := []ConfigSchemaDiagnostic{}
	for _, skipped := range profile.SkippedBundles {
		name, _ := json.Marshal(skipped.PackageName)
		diagnostics = append(diagnostics, ConfigSchemaDiagnostic{
			Level:   "error",
			Message: "Selected profile bundle " + string(name) + " could not be loaded; repair or remove its bundle selection.",
		})
	}
	entries := ComposeEntries(layers, func(message string) {
		diagnostics = append(diagnostics, ConfigSchemaDiagnostic{Level: "warning", Message: message})
	})
	return collectConfigSchemas(profile, entries, options, diagnostics)
}

// collectRecord is the `record()` guard: a plain mapping.
func collectRecord(value any) (map[string]any, bool) {
	record, ok := loader.AsMap(value)
	return record, ok && value != nil
}

// validateMetadata is DSH `validateMetadata`.
func validateMetadata(row map[string]any) error {
	for _, key := range []string{"id", "name"} {
		value, present := row[key]
		if present && value != nil {
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s must be a literal string", key)
			}
		}
	}
	if group, present := row["group"]; present && group != nil {
		if _, ok := group.(bool); !ok {
			return errors.New("group must be a literal boolean or null")
		}
	}
	return nil
}

// validateEntry is DSH `validateEntry`.
func validateEntry(value any) (map[string]any, error) {
	row, ok := collectRecord(value)
	if !ok {
		return nil, errors.New("each entry must be a mapping with a literal plugin name")
	}
	if _, ok := row["name"].(string); !ok {
		return nil, errors.New("each entry must be a mapping with a literal plugin name")
	}
	return row, validateMetadata(row)
}

// entryList is DSH `entryList`.
func entryList(value any, missing bool) ([]any, error) {
	if missing {
		return nil, errors.New("entry list config is missing")
	}
	rows, ok := loader.AsSlice(value)
	if !ok {
		return nil, errors.New("expected a literal entry list; config expressions are not evaluated")
	}
	return rows, nil
}

// hasNonRecordEntry is DSH `hasNonRecordEntry`.
func hasNonRecordEntry(rows []any) bool {
	for _, row := range rows {
		record, ok := collectRecord(row)
		if !ok {
			return true
		}
		if record["group"] == true {
			if children, ok := loader.AsSlice(record["config"]); ok && hasNonRecordEntry(children) {
				return true
			}
		}
	}
	return false
}

// includePatches is DSH `includePatches`.
func includePatches(value any, present bool) ([]include.PatchOptions, error) {
	if !present {
		return nil, nil
	}
	list, ok := loader.AsSlice(value)
	if !ok {
		return nil, errors.New("include patches must be a literal patch list; config expressions are not evaluated")
	}
	out := make([]include.PatchOptions, 0, len(list))
	for _, patch := range list {
		record, ok := collectRecord(patch)
		if !ok || loader.IsJsExpr(patch) {
			return nil, errors.New("include patches must be literal mappings; config expressions are not evaluated")
		}
		if err := validateMetadata(record); err != nil {
			return nil, err
		}
		if insert, present := record["insert"]; present {
			if _, err := entryList(insert, false); err != nil {
				return nil, err
			}
		}
		out = append(out, include.PatchOptions(record))
	}
	return out, nil
}

// configSchemaCollector accumulates discovered declarations.
type configSchemaCollector struct {
	profile     *Profile
	options     ConfigSchemaOptions
	entries     []collectedConfigEntry
	byPath      map[string]int
	diagnostics []ConfigSchemaDiagnostic
	ancestors   map[string]bool
}

func (c *configSchemaCollector) report(path string, err error) {
	c.diagnostics = append(c.diagnostics, ConfigSchemaDiagnostic{
		Level: "error", Path: path, HasPath: true, Message: err.Error(),
	})
}

// walk visits one entry list discovered at baseURL and prefix.
func (c *configSchemaCollector) walk(rows []any, baseURL, prefix string) {
	for index, value := range rows {
		path := prefix + "/" + strconv.Itoa(index)
		entry := collectedConfigEntry{Path: path, Status: "error"}
		if record, ok := collectRecord(value); ok {
			if id, ok := record["id"].(string); ok {
				entry.ID, entry.HasID = id, true
			}
			if name, ok := record["name"].(string); ok {
				entry.Name, entry.HasName = name, true
			}
		}
		c.entries = append(c.entries, entry)
		position := len(c.entries) - 1

		row, err := validateEntry(value)
		if err != nil {
			c.report(path, err)
			continue
		}
		c.entries[position].Status = "absent"
		c.byPath[path] = position

		var plugin cordis.Plugin
		var pluginValid bool
		name := row["name"].(string)
		if builtin, isBuiltin := strings.CutPrefix(name, "cordis:"); isBuiltin {
			var factory registry.Factory
			factory, pluginValid = lookupBuiltin(c.options, builtin)
			if !pluginValid {
				c.entries[position].Status = "error"
				c.report(path, fmt.Errorf("unknown Cordis builtin %s", jsonString(name)))
			} else {
				plugin = factory()
			}
		} else {
			var factory registry.Factory
			factory, pluginValid = lookupFactory(c.options, name)
			if !pluginValid {
				c.entries[position].Status = "error"
				c.report(path, fmt.Errorf("Cannot find package '%s' imported from %s", name, baseURL))
			} else {
				plugin = factory()
			}
		}
		if pluginValid {
			if schemaful, ok := plugin.(cordis.PluginConfigSchema); ok && schemaful != nil {
				if schema := schemaful.ConfigSchema(); schema != nil {
					native, ok := IsNativeConfigSchema(schema)
					if !ok {
						c.entries[position].Status = "unsupported"
						c.report(path, errors.New("Config is not a native Schemastery schema"))
					} else {
						c.entries[position].Status = "schema"
						c.entries[position].Native = native
					}
				}
			}
		}

		carrier, err := c.carrier(plugin, name)
		if err != nil {
			c.report(path, err)
			continue
		}
		if carrier == "" {
			continue
		}
		c.entries[position].Tree = carrier
		// The Loader never initializes a disabled carrier unless group: true
		// forces it, so a missing config declares no children.
		config, hasConfig := row["config"]
		if !hasConfig && row["group"] != true {
			if disabled, present := row["disabled"]; present && (disabled == true || loader.IsJsExpr(disabled)) {
				continue
			}
		}
		if carrier == "group" {
			children, err := entryList(config, !hasConfig)
			if err != nil {
				c.report(path, err)
				continue
			}
			c.walk(children, baseURL, path+"/config")
			continue
		}
		if err := c.walkInclude(config, hasConfig, baseURL, path); err != nil {
			c.report(path, err)
		}
	}
}

// carrier classifies a row's plugin as a native Loader tree carrier.
func (c *configSchemaCollector) carrier(plugin cordis.Plugin, name string) (string, error) {
	if builtin, isBuiltin := strings.CutPrefix(name, "cordis:"); isBuiltin {
		switch builtin {
		case "group":
			return "group", nil
		case "include":
			return "include", nil
		}
		return "", nil
	}
	if plugin == nil {
		return "", nil
	}
	if _, ok := plugin.(loader.TreeCarrier); ok {
		// DSH compares the plugin against the tree's own group/include
		// instances and refuses any other carrier (see PARITY.md).
		return "", errors.New("unrecognized Loader tree carrier; use cordis:group or cordis:include for native child collection")
	}
	return "", nil
}

// walkInclude discovers the declarations of one Include config.
func (c *configSchemaCollector) walkInclude(config any, present bool, baseURL, path string) error {
	if !present || config == nil {
		return errors.New("include config is missing")
	}
	record, ok := collectRecord(config)
	if !ok || loader.IsJsExpr(config) {
		return errors.New("include config must be literal; config expressions are not evaluated")
	}
	includePath, ok := record["path"].(string)
	if !ok {
		return errors.New("include path must be literal; config expressions are not evaluated")
	}
	filename, err := IncludeFilename(includePath, fileURL(baseURL), nodePlatform())
	if err != nil {
		return err
	}
	extension := filepath.Ext(filename)
	if extension != ".json" && extension != ".yaml" && extension != ".yml" {
		return fmt.Errorf("include extension %s is not supported", jsonString(extension))
	}
	canonical, err := filepath.EvalSymlinks(filename)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		canonical = filename
	}
	if c.ancestors[canonical] {
		return fmt.Errorf("include cycle at %s", filename)
	}
	var source any
	content, err := os.ReadFile(filename)
	switch {
	case err == nil:
		if extension == ".json" {
			if parseErr := json.Unmarshal(content, &source); parseErr != nil {
				return fmt.Errorf("invalid JSON include %s", filename)
			}
		} else {
			parsed, parseErr := include.ParseEntryYAML(string(content))
			if parseErr != nil {
				line, column, ok := include.EntryYAMLErrorPosition(parseErr)
				if !ok {
					return fmt.Errorf("invalid YAML include %s", filename)
				}
				return fmt.Errorf("invalid YAML include %s at line %d, column %d", filename, line, column)
			}
			source = parsed
		}
	case errors.Is(err, os.ErrNotExist):
		initial, hasInitial := record["initial"]
		if !hasInitial {
			return fmt.Errorf("include file not found: %s", filename)
		}
		source = initial
	default:
		return err
	}
	patches, err := includePatches(record["patches"], record["patches"] != nil)
	if err != nil {
		return err
	}
	rows, err := entryList(source, source == nil)
	if err != nil {
		return err
	}
	// Include rejects the whole file when any entry, including a group child,
	// is not a mapping.
	if hasNonRecordEntry(rows) {
		return fmt.Errorf("include %s has an entry that is not a mapping; child declarations are unavailable", filename)
	}
	options := make([]loader.EntryOptions, 0, len(rows))
	for _, row := range rows {
		entryOptions, ok := loader.ToEntryOptions(row)
		if !ok {
			return fmt.Errorf("include %s has an entry that is not a mapping; child declarations are unavailable", filename)
		}
		options = append(options, entryOptions)
	}
	cloned, _ := clonePatchOptions(patches)
	result := include.ApplyPatches(options, cloned, func(format string, args ...any) {
		c.diagnostics = append(c.diagnostics, ConfigSchemaDiagnostic{
			Level: "warning", Path: path, HasPath: true, Message: include.FormatWarn(format, args...),
		})
	})
	children := make([]any, len(result.Data))
	for index, child := range result.Data {
		children[index] = map[string]any(child)
	}
	c.ancestors[canonical] = true
	defer delete(c.ancestors, canonical)
	c.walk(children, filepath.Join(filepath.Dir(filename), "")+string(filepath.Separator), path+"/include")
	return nil
}

// indexTargets is DSH `indexTargets`: last-id-wins patch targets of the root
// tree, including group children.
func (c *configSchemaCollector) indexTargets(rows []any, prefix string, targets *[]configSchemaTarget, index map[string]int) {
	for childIndex, value := range rows {
		record, ok := collectRecord(value)
		if !ok {
			continue
		}
		path := prefix + "/" + strconv.Itoa(childIndex)
		if id, ok := record["id"].(string); ok && id != "" {
			if position, ok := c.byPath[path]; ok {
				entry := &c.entries[position]
				if existing, ok := index[id]; ok {
					(*targets)[existing].entry = entry
				} else {
					index[id] = len(*targets)
					*targets = append(*targets, configSchemaTarget{id: id, entry: entry})
				}
			} else if existing, ok := index[id]; ok {
				*targets = append((*targets)[:existing], (*targets)[existing+1:]...)
				delete(index, id)
			}
		}
		if record["group"] == true {
			if children, ok := loader.AsSlice(record["config"]); ok {
				c.indexTargets(children, path+"/config", targets, index)
			}
		}
	}
}

// collectConfigSchemas discovers the declarations of a composed entry list.
func collectConfigSchemas(
	profile *Profile,
	entries []loader.EntryOptions,
	options ConfigSchemaOptions,
	diagnostics []ConfigSchemaDiagnostic,
) (*sessionformat.Object, []ConfigSchemaDiagnostic, bool, error) {
	collector := &configSchemaCollector{
		profile:     profile,
		options:     options,
		byPath:      map[string]int{},
		diagnostics: append([]ConfigSchemaDiagnostic(nil), diagnostics...),
		ancestors:   map[string]bool{},
	}
	rows := make([]any, len(entries))
	for index, entry := range entries {
		rows[index] = map[string]any(entry)
	}
	collector.walk(rows, filepath.Join(profile.Dir, "cordis.yml"), "")
	var targets []configSchemaTarget
	index := map[string]int{}
	collector.indexTargets(rows, "", &targets, index)
	return BuildConfigSchemaDocument(profile.Name, collector.entries, targets, collector.diagnostics)
}

// nodePlatform names the platform the way Node does (`process.platform`).
func nodePlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	}
	return "linux"
}

// lookupFactory resolves one row through the compile-time registry.
func lookupFactory(options ConfigSchemaOptions, name string) (registry.Factory, bool) {
	if options.Lookup == nil {
		return nil, false
	}
	return options.Lookup(name)
}

// lookupBuiltin resolves one `cordis:<name>` row.
func lookupBuiltin(options ConfigSchemaOptions, name string) (registry.Factory, bool) {
	if options.Builtins == nil {
		return nil, false
	}
	return options.Builtins(name)
}

// clonePatchOptions deep-copies a patch list (DSH `structuredClone`).
func clonePatchOptions(patches []include.PatchOptions) ([]include.PatchOptions, error) {
	if patches == nil {
		return nil, nil
	}
	out := make([]include.PatchOptions, len(patches))
	for index, patch := range patches {
		cloned, ok := loader.AsMap(loader.Clone(map[string]any(patch)))
		if !ok {
			return nil, errors.New("include patches must be literal mappings")
		}
		out[index] = include.PatchOptions(cloned)
	}
	return out, nil
}
