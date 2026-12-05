// Port of DSH packages/util/package-manifest/src/types.ts.
//
// Shared declarations for package.json fields and plugin display metadata.
// Each reader owns JSON validation and resolved defaults.

package packagemanifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// DshPackageManifest is package identity and metadata; local profile readers
// may accept a partial declaration.
type DshPackageManifest struct {
	// Name is the published npm package name.
	Name string `json:"name"`
	// Version is the published npm package version.
	Version string `json:"version"`
	// Description is the package summary for discovery and display.
	Description string `json:"description,omitempty"`
	// Icon is an SVG, PNG, JPEG, or WebP file relative to this manifest's
	// directory, at most 256 KiB and contained there after realpath resolution.
	Icon string `json:"icon,omitempty"`
	// Private prevents npm publication, for example for local profile projects.
	Private *bool `json:"private,omitempty"`
	// Dependencies are packages installed alongside this package.
	Dependencies map[string]string `json:"dependencies,omitempty"`
	// OptionalDependencies may be absent when installation or platform checks
	// skip them.
	OptionalDependencies map[string]string `json:"optionalDependencies,omitempty"`
	// PeerDependencies are compatible versions of packages supplied by the
	// consuming project.
	PeerDependencies map[string]string `json:"peerDependencies,omitempty"`
	// Engines are runtime requirements; DSH compatibility is declarative until
	// a reader enforces it.
	Engines DshEnginesManifest `json:"engines,omitempty"`
	// Dsh holds the DSH-specific author declarations.
	Dsh *DshManifest `json:"dsh,omitempty"`
}

// DshManifest is the public author fields under `package.json.dsh`; a package
// may declare several roles.
type DshManifest struct {
	// ManifestVersion is the manifest format version (only 1 is defined),
	// independent of the npm package and Session format versions.
	ManifestVersion *int `json:"manifestVersion,omitempty"`
	// Bundle is the bundle metadata consumed by the profile launcher.
	Bundle *DshBundleManifest `json:"bundle,omitempty"`
	// Profile is the profile metadata consumed by the profile launcher.
	Profile *DshProfileManifest `json:"profile,omitempty"`
	// Client is the client module loading and build metadata.
	Client *DshClientManifest `json:"client,omitempty"`
}

// LocaleText is one language's entry of a LocalizedText.
type LocaleText struct {
	// Language is the lowercase language id, such as `en` or `zh-cn`.
	Language string
	// Text is the translation.
	Text string
}

// LocalizedText is literal text or translations indexed by lowercase language
// id, with a required English fallback (DSH
// `string | { en: string; [locale: string]: string }`).
//
// The zero value is the empty literal. Translations keep their declaration
// order, which JSON (un)marshalling preserves, so Values matches DSH's
// `Object.values`.
type LocalizedText struct {
	// Text is the literal text when Locales is nil.
	Text string
	// Locales are the translations in declaration order; nil means a literal.
	Locales []LocaleText
}

// PlainText is the literal form of LocalizedText.
func PlainText(text string) LocalizedText { return LocalizedText{Text: text} }

// Translations builds the translated form from language/text pairs in order:
// Translations("en", "Filter", "zh", "筛选").
func Translations(pairs ...string) LocalizedText {
	if len(pairs)%2 != 0 {
		panic("packagemanifest.Translations: odd number of arguments")
	}
	locales := make([]LocaleText, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		locales = append(locales, LocaleText{Language: pairs[i], Text: pairs[i+1]})
	}
	return LocalizedText{Locales: locales}
}

// IsPlain reports whether the value is literal text rather than translations.
func (t LocalizedText) IsPlain() bool { return t.Locales == nil }

// Get returns one language's translation.
func (t LocalizedText) Get(language string) (string, bool) {
	for _, entry := range t.Locales {
		if entry.Language == language {
			return entry.Text, true
		}
	}
	return "", false
}

// Values is the literal text, or every translation in declaration order.
func (t LocalizedText) Values() []string {
	if t.IsPlain() {
		return []string{t.Text}
	}
	values := make([]string, len(t.Locales))
	for i, entry := range t.Locales {
		values[i] = entry.Text
	}
	return values
}

// MarshalJSON writes a string, or an object in declaration order.
func (t LocalizedText) MarshalJSON() ([]byte, error) {
	if t.IsPlain() {
		return json.Marshal(t.Text)
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, entry := range t.Locales {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(entry.Language)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(entry.Text)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// UnmarshalJSON reads a string or an object of strings, keeping key order. A
// repeated key keeps its first position and its last value, as JSON.parse does.
func (t *LocalizedText) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		*t = PlainText(text)
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return errors.New("localized text must be a string or an object of strings")
	}
	locales := []LocaleText{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return err
		}
		key, _ := keyToken.(string)
		var value string
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("localized text %q: %w", key, err)
		}
		replaced := false
		for i := range locales {
			if locales[i].Language == key {
				locales[i].Text = value
				replaced = true
			}
		}
		if !replaced {
			locales = append(locales, LocaleText{Language: key, Text: value})
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	*t = LocalizedText{Locales: locales}
	return nil
}

// PluginLocalizedMeta is validated plugin display fields and diagnostics from
// exported locales, manifests, or icon files.
type PluginLocalizedMeta struct {
	// Title is the display title; omission preserves the consumer's
	// technical-name fallback.
	Title *LocalizedText `json:"title,omitempty"`
	// Description is the display introduction after locale and package-field
	// fallback.
	Description *LocalizedText `json:"description,omitempty"`
	// Icon is a base64 image data URL from a package root's manifest icon or an
	// exported `<specifier>/icon`; render as an image, not inline markup.
	Icon string `json:"icon,omitempty"`
	// Error is an unmodified local metadata diagnostic; the plugin remains
	// manageable.
	Error string `json:"error,omitempty"`
}

// DshEnginesManifest is the runtime version requirements under
// `package.json.engines`: `dsh` (a SemVer range of compatible DSH versions,
// including an exact version), `node`, `npm`, and requirements for additional
// runtimes or package managers.
type DshEnginesManifest map[string]string

// DshBundleManifest is the configuration layer exported by a bundle package.
type DshBundleManifest struct {
	// Platforms are the supported Node Host platform names; omission allows
	// every operating system.
	Platforms []string `json:"platforms,omitempty"`
	// Patch is one patch file path, or an ordered list applied in sequence,
	// each relative to the declaring package root.
	Patch PatchPaths `json:"patch"`
	// ListedByDefault shows the bundle in GUI lists before the profile enables
	// or installs it; omission means true.
	ListedByDefault *bool `json:"listedByDefault,omitempty"`
}

// PatchPaths is DSH `string | string[]`: Paths in order, with Single recording
// the one-string spelling so the value marshals back as written.
type PatchPaths struct {
	Paths  []string
	Single bool
}

// MarshalJSON writes a string when Single, else an array.
func (p PatchPaths) MarshalJSON() ([]byte, error) {
	if p.Single && len(p.Paths) == 1 {
		return json.Marshal(p.Paths[0])
	}
	if p.Paths == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(p.Paths)
}

// UnmarshalJSON reads a string or an array of strings.
func (p *PatchPaths) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*p = PatchPaths{Paths: []string{single}, Single: true}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return errors.New("patch must be a string or an array of strings")
	}
	*p = PatchPaths{Paths: list}
	return nil
}

// DshProfileManifest is the bundle composition declared by a profile
// directory.
type DshProfileManifest struct {
	// Bundles is the ordered bundle layer list, using installed package names.
	Bundles []string `json:"bundles,omitempty"`
}

// DshClientManifest is the client module declaration read by client-modules
// and the client build.
type DshClientManifest struct {
	// Platform is the client platform identifier; the Web consumer selects
	// `web`.
	Platform string `json:"platform"`
	// Inject lists informational package-name dependencies, not Cordis service
	// injection.
	Inject []string `json:"inject,omitempty"`
	// Immediately is the boot phase-one registration barrier; absent means the
	// shared application batch.
	Immediately *bool `json:"immediately,omitempty"`
	// External lists exact module-table requests beyond the implicit client
	// baseline, including subpaths such as `<pkg>/client`; absent means
	// baseline externals only.
	External []string `json:"external,omitempty"`
}
