// Port of DSH packages/boot/app-boot/src/config-schema/document.ts: compose
// the Loader entry/patch structure and the discovered plugin input schemas into
// one JSON Schema document.

package appboot

import (
	"sort"

	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// schemaRef is `{ $ref: '#/$defs/<name>' }`.
func schemaRef(name string) *sessionformat.Object {
	return sessionformat.NewObject("$ref", "#/$defs/"+name)
}

// entryMetadataSchema is DSH `metadata()`.
func entryMetadataSchema() *sessionformat.Object {
	return sessionformat.NewObject(
		"id", sessionformat.NewObject("type", "string",
			"description", "Entry id. Loader generates an id when an entry omits it; patches use the configured id."),
		"name", sessionformat.NewObject("type", "string",
			"description", "Plugin module specifier. Inserted relative plugin paths are anchored beside their patch file."),
		"config", sessionformat.NewObject(),
		"group", sessionformat.NewObject("type", []sessionformat.Value{"boolean", "null"},
			"description", "Allows patch indexing and insertion into an entry-list config, which a group: true entry requires; does not select the plugin implementation."),
		"disabled", sessionformat.NewObject("anyOf", []sessionformat.Value{
			sessionformat.NewObject("type", []sessionformat.Value{"boolean", "null"}),
			schemaRef("loaderExpression"),
		}, "description", "Boolean or !!js expression. The Loader coerces other truthy values as disabled; this schema rejects them."),
		"inject", sessionformat.NewObject("anyOf", []sessionformat.Value{
			sessionformat.NewObject("type", "array", "items", sessionformat.NewObject("type", "string")),
			sessionformat.NewObject("type", "object"),
			sessionformat.NewObject("type", "null"),
		}),
		"intercept", sessionformat.NewObject("type", []sessionformat.Value{"object", "null"}),
		"isolate", sessionformat.NewObject("type", []sessionformat.Value{"object", "null"},
			"additionalProperties", sessionformat.NewObject("anyOf", []sessionformat.Value{
				sessionformat.NewObject("const", true),
				sessionformat.NewObject("type", "string"),
			})),
	)
}

// patchStructureSchema is DSH `patchStructure()`.
func patchStructureSchema() *sessionformat.Object {
	return sessionformat.NewObject(
		"type", "object",
		"allOf", []sessionformat.Value{schemaRef("entryMetadata")},
		"properties", sessionformat.NewObject("insert", schemaRef("entryList")),
		"description", "An insert appends entries, optionally inside the group identified by id. Other patches replace "+
			"supplied fields; config is replaced wholesale, not deep-merged. A truthy name asserts the existing plugin "+
			"name rather than renaming it. Unknown targets and non-insert patches without a nonempty id are warned and skipped.",
	)
}

// configSchemaTarget is one last-id-wins patch target of the root tree.
type configSchemaTarget struct {
	id    string
	entry *collectedConfigEntry
}

// configSchemaNameChoices is one plugin name and the schema references its
// rows resolved to.
type configSchemaNameChoices struct {
	name    string
	choices []string
}

type projectedConfig struct {
	reference string
	required  bool
}

// BuildConfigSchemaDocument builds the schema for the composed entry list and a
// separately addressable root-tree patch list.
func BuildConfigSchemaDocument(
	profile string,
	entries []collectedConfigEntry,
	targets []configSchemaTarget,
	initialDiagnostics []ConfigSchemaDiagnostic,
) (*sessionformat.Object, []ConfigSchemaDiagnostic, bool, error) {
	project := CreateConfigProjector()
	diagnostics := append([]ConfigSchemaDiagnostic(nil), initialDiagnostics...)
	definitions := sessionformat.NewObject(
		"loaderExpression", loaderExpressionSchema,
		"entryMetadata", sessionformat.NewObject("type", "object", "properties", entryMetadataSchema()),
		"entryList", sessionformat.NewObject("type", "array", "items", schemaRef("entry")),
		"patchList", sessionformat.NewObject("type", "array", "items", schemaRef("patch")),
		"unknownConfig", sessionformat.NewObject("$comment",
			"No projected Config schema is available; this is unknown configuration, not a prohibition on fields."),
		"includeConfig", sessionformat.NewObject(
			"type", "object", "required", []sessionformat.Value{"path"},
			"properties", sessionformat.NewObject(
				"path", sessionformat.NewObject("type", "string",
					"description", "YAML/JSON filename resolved relative to the owning Loader tree. This field is literal, not a !!js expression."),
				"initial", schemaRef("entryList"),
				"patches", sessionformat.NewObject("type", "array", "items", schemaRef("includePatch")),
				"enableLogs", sessionformat.NewObject("type", "boolean"),
			),
			"description", "Native Include configuration stays literal. initial is used only when the file is absent. "+
				"Included files have their own module-resolution base and patch target index.",
		),
		"includePatch", patchStructureSchema(),
	)
	trees := map[string]bool{"#/$defs/entryList": true, "#/$defs/includeConfig": true}
	requiredConfigs := map[string]bool{"#/$defs/entryList": true, "#/$defs/includeConfig": true}
	nameChoices := []*configSchemaNameChoices{
		{name: "cordis:group", choices: []string{"#/$defs/entryList"}},
		{name: "cordis:include", choices: []string{"#/$defs/includeConfig"}},
	}
	choicesByName := map[string]*configSchemaNameChoices{}
	for _, item := range nameChoices {
		choicesByName[item.name] = item
	}
	projections := map[*schemastery.Schema]*projectedConfig{}

	for index := range entries {
		entry := &entries[index]
		if entry.Tree != "" {
			if entry.Tree == "group" {
				entry.ConfigRef = "#/$defs/entryList"
			} else {
				entry.ConfigRef = "#/$defs/includeConfig"
			}
		} else if entry.Native != nil {
			projection, ok := projections[entry.Native]
			if !ok {
				name := "config" + itoa(len(projections))
				result, err := project(entry.Native, name)
				if err != nil {
					entry.Status = "error"
					diagnostics = append(diagnostics, ConfigSchemaDiagnostic{
						Level: "error", Path: entry.Path, HasPath: true, Message: err.Error(),
					})
				} else {
					definitions.Set(name, result.Schema)
					result.Definitions.Range(func(key string, value sessionformat.Value) bool {
						definitions.Set(key, value)
						return true
					})
					projection = &projectedConfig{
						reference: "#/$defs/" + name,
						required:  result.AcceptsMissing == false,
					}
					projections[entry.Native] = projection
					limitations := result.Limitations
					entry.projectedLimitations = limitations
				}
			}
			if projection != nil {
				entry.ConfigRef = projection.reference
				if len(entry.projectedLimitations) > 0 {
					entry.Status = "partial"
					for _, message := range entry.projectedLimitations {
						diagnostics = append(diagnostics, ConfigSchemaDiagnostic{
							Level: "warning", Path: entry.Path, HasPath: true, Message: message,
						})
					}
				} else {
					entry.Status = "schema"
				}
				if projection.required {
					requiredConfigs[projection.reference] = true
				}
			}
		}
		if entry.ConfigRef == "" {
			entry.ConfigRef = "#/$defs/unknownConfig"
		}
		if entry.HasName {
			item, ok := choicesByName[entry.Name]
			if !ok {
				item = &configSchemaNameChoices{name: entry.Name}
				choicesByName[entry.Name] = item
				nameChoices = append(nameChoices, item)
			}
			duplicate := false
			for _, choice := range item.choices {
				if choice == entry.ConfigRef {
					duplicate = true
					break
				}
			}
			if !duplicate {
				item.choices = append(item.choices, entry.ConfigRef)
			}
		}
	}

	// The Loader never initializes a disabled row unless group: true forces it,
	// so its required config may be omitted.
	dormant := sessionformat.NewObject(
		"properties", sessionformat.NewObject(
			"disabled", sessionformat.NewObject("anyOf", []sessionformat.Value{
				sessionformat.NewObject("const", true), schemaRef("loaderExpression"),
			}),
			"group", sessionformat.NewObject("not", sessionformat.NewObject("const", true)),
		),
		"required", []sessionformat.Value{"disabled"},
	)
	entryRules := []sessionformat.Value{}
	for _, item := range nameChoices {
		references := make([]sessionformat.Value, len(item.choices))
		allRequired := true
		allTrees := true
		for index, choice := range item.choices {
			references[index] = sessionformat.NewObject("$ref", choice)
			if !requiredConfigs[choice] {
				allRequired = false
			}
			if !trees[choice] {
				allTrees = false
			}
		}
		validated := sessionformat.NewObject("properties", sessionformat.NewObject(
			"config", sessionformat.NewObject("anyOf", references),
		))
		var then sessionformat.Value = validated
		if allRequired {
			elseBranch := copyObject(validated, "required", []sessionformat.Value{"config"})
			var thenRule sessionformat.Value = elseBranch
			_ = thenRule
			then = sessionformat.NewObject("if", dormant, "else", elseBranch)
			if !allTrees {
				then.(*sessionformat.Object).Set("then", validated)
			}
		}
		entryRules = append(entryRules, sessionformat.NewObject(
			"if", sessionformat.NewObject(
				"properties", sessionformat.NewObject("name", sessionformat.NewObject("const", item.name)),
				"required", []sessionformat.Value{"name"},
			),
			"then", then,
		))
		if len(item.choices) > 1 {
			diagnostics = append(diagnostics, ConfigSchemaDiagnostic{
				Level: "warning",
				Message: "Plugin " + jsonString(item.name) + " has multiple collected schemas; entry validation accepts " +
					"their union because module resolution depends on the owning tree.",
			})
		}
	}
	// The Loader rejects a group entry without an entry-list config, disabled or not.
	groupRule := sessionformat.NewObject(
		"if", sessionformat.NewObject(
			"properties", sessionformat.NewObject("group", sessionformat.NewObject("const", true)),
			"required", []sessionformat.Value{"group"},
		),
		"then", sessionformat.NewObject(
			"properties", sessionformat.NewObject("config", schemaRef("entryList")),
			"required", []sessionformat.Value{"config"},
		),
	)
	allOf := []sessionformat.Value{schemaRef("entryMetadata"), groupRule}
	allOf = append(allOf, entryRules...)
	definitions.Set("entry", sessionformat.NewObject(
		"type", "object",
		"required", []sessionformat.Value{"name"},
		"allOf", allOf,
		"description", "Loader entry. Unknown metadata and plugin names are accepted; plugin-specific validation "+
			"is available only for the names collected in this profile. Distinct resolutions of one name use a union of their schemas.",
	))

	patchRules := []sessionformat.Value{}
	for _, target := range targets {
		if !target.entry.HasName {
			continue
		}
		configRef := target.entry.ConfigRef
		if configRef == "" {
			configRef = "#/$defs/unknownConfig"
		}
		patchRules = append(patchRules, sessionformat.NewObject(
			"if", sessionformat.NewObject(
				"required", []sessionformat.Value{"id"},
				"properties", sessionformat.NewObject("id", sessionformat.NewObject("const", target.id)),
				"allOf", []sessionformat.Value{
					sessionformat.NewObject("not", sessionformat.NewObject("required", []sessionformat.Value{"insert"})),
					sessionformat.NewObject("anyOf", []sessionformat.Value{
						sessionformat.NewObject("not", sessionformat.NewObject("required", []sessionformat.Value{"name"})),
						sessionformat.NewObject("properties", sessionformat.NewObject("name",
							sessionformat.NewObject("enum", []sessionformat.Value{"", target.entry.Name}))),
					}),
				},
			),
			"then", sessionformat.NewObject("properties", sessionformat.NewObject("config", sessionformat.NewObject("$ref", configRef))),
		))
	}
	patchDefinition := patchStructureSchema()
	allOf = []sessionformat.Value{schemaRef("entryMetadata")}
	allOf = append(allOf, patchRules...)
	patchDefinition.Set("allOf", allOf)
	definitions.Set("patch", patchDefinition)

	positions := map[string]int{}
	for index, entry := range entries {
		positions[entry.Path] = index
	}
	sort.SliceStable(diagnostics, func(left, right int) bool {
		return diagnosticPosition(positions, diagnostics[left]) < diagnosticPosition(positions, diagnostics[right])
	})
	complete := true
	for _, diagnostic := range diagnostics {
		if diagnostic.Level == "error" {
			complete = false
		}
	}
	for _, entry := range entries {
		if entry.Status == "partial" || entry.Status == "unsupported" || entry.Status == "error" {
			complete = false
		}
	}
	for _, item := range nameChoices {
		if len(item.choices) > 1 {
			complete = false
		}
	}
	entryValues := make([]sessionformat.Value, len(entries))
	for index := range entries {
		entryValues[index] = entries[index].toJSON()
	}
	diagnosticValues := make([]sessionformat.Value, len(diagnostics))
	for index, diagnostic := range diagnostics {
		diagnosticValues[index] = diagnostic.toJSON()
	}
	return sessionformat.NewObject(
		"$schema", "https://json-schema.org/draft/2020-12/schema",
		"title", "Cordis configuration for profile "+profile,
		"description", "Describes the parsed entry-list YAML printed by --dump-config. Use $defs.patchList for a "+
			"profile/home/CLI overlay. Parse !!js with the Cordis entry-list YAML dialect. Expression results, service "+
			"dependencies, plugin startup checks, and sequence-dependent patch targets still require runtime validation.",
		"$comment", "Bundle, profile, home, and CLI layers apply in that order. A patch config replaces the whole config. "+
			"JSON Schema defaults are annotations; Schemastery validates a fallback on null/omission unless required "+
			"rejects it first. Schemastery unions select the first successful branch. Root patch id constraints describe "+
			"the current index, not ids introduced or changed by earlier patches. Include-local patches have a separate "+
			"index. Relative plugin insertions require their source patch directory; this document does not infer future "+
			"overlay locations.",
		"type", "array",
		"items", schemaRef("entry"),
		"$defs", definitions,
		"x-cordis", sessionformat.NewObject(
			"profile", profile,
			"complete", complete,
			"entries", entryValues,
			"diagnostics", diagnosticValues,
			"patchSchema", "#/$defs/patchList",
		),
	), diagnostics, complete, nil
}

func diagnosticPosition(positions map[string]int, diagnostic ConfigSchemaDiagnostic) int {
	if !diagnostic.HasPath {
		return -1
	}
	if position, ok := positions[diagnostic.Path]; ok {
		return position
	}
	return -1
}

// toJSON renders one entry in the order the document publishes.
func (entry *collectedConfigEntry) toJSON() sessionformat.Value {
	object := sessionformat.NewObject("path", entry.Path)
	if entry.HasID {
		object.Set("id", entry.ID)
	}
	if entry.HasName {
		object.Set("name", entry.Name)
	}
	object.Set("status", entry.Status)
	if entry.Tree != "" {
		object.Set("tree", entry.Tree)
	}
	object.Set("configRef", entry.ConfigRef)
	return object
}

// toJSON renders one diagnostic (`{ level, path?, message }`).
func (diagnostic ConfigSchemaDiagnostic) toJSON() sessionformat.Value {
	object := sessionformat.NewObject("level", diagnostic.Level)
	if diagnostic.HasPath {
		object.Set("path", diagnostic.Path)
	}
	object.Set("message", diagnostic.Message)
	return object
}

// itoa renders a definition counter.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

// jsonString is `JSON.stringify(value)` for a string.
func jsonString(value string) string {
	return sessionformat.Stringify(value)
}
