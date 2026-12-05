// Port of DSH packages/preset/agent-preset-registry/src/display.ts: display
// resolution for roster presets. Shipped presets resolve through locale
// dictionary keys; user-authored metadata is never translated.

package agentpresetregistry

type presetLocaleKeys struct {
	name        BuiltInPresetCopyKey
	description BuiltInPresetCopyKey
}

var builtInPresetKeys = map[string]presetLocaleKeys{
	"standard": {PresetStandardName, PresetStandardDescription},
	"ptc":      {PresetPtcName, PresetPtcDescription},
	"minimal":  {PresetMinimalName, PresetMinimalDescription},
	"cordis":   {PresetCordisName, PresetCordisDescription},
}

// IsBuiltInPreset reports whether a roster row is one of the shipped presets
// whose copy the dictionaries carry. A shipped preset publishes no name; a
// declaration that names itself owns its copy.
func IsBuiltInPreset(preset PresetDisplaySource) bool {
	_, ok := builtInPresetKeys[preset.ID]
	return preset.Name == nil && ok
}

// PresetDisplayTextFor resolves preset display copy (DSH `presetDisplayText`)
// without making user-authored metadata translatable: localized copy for a
// known shipped preset, otherwise the declaration metadata.
func PresetDisplayTextFor(preset PresetDisplaySource, t func(key BuiltInPresetCopyKey) string) PresetDisplayText {
	if IsBuiltInPreset(preset) {
		keys := builtInPresetKeys[preset.ID]
		description := t(keys.description)
		return PresetDisplayText{Name: t(keys.name), Description: &description}
	}
	name := preset.ID
	if preset.Name != nil {
		name = *preset.Name
	}
	return PresetDisplayText{Name: name, Description: preset.Description}
}
