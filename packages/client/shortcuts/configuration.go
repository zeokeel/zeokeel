// Port of DSH packages/client/shortcuts/src/configuration.ts.
//
// Validated preference documents and deterministic conflict resolution,
// without browser dependencies.

package shortcuts

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// BindingOverride is one command override; a nil Binding explicitly unbinds.
type BindingOverride struct {
	ID      string
	Binding *ShortcutBinding
}

// ProfileOverrides are one profile's overrides in document key order.
type ProfileOverrides []BindingOverride

// Get returns the override of id; ok reports an own property (DSH Object.hasOwn).
func (o ProfileOverrides) Get(id string) (binding *ShortcutBinding, ok bool) {
	for _, entry := range o {
		if entry.ID == id {
			return entry.Binding, true
		}
	}
	return nil, false
}

// with returns a copy with id set, keeping an existing key's position.
func (o ProfileOverrides) with(id string, binding *ShortcutBinding) ProfileOverrides {
	out := append(ProfileOverrides{}, o...)
	for i := range out {
		if out[i].ID == id {
			out[i].Binding = binding
			return out
		}
	}
	return append(out, BindingOverride{id, binding})
}

func (o ProfileOverrides) without(id string) ProfileOverrides {
	out := ProfileOverrides{}
	for _, entry := range o {
		if entry.ID != id {
			out = append(out, entry)
		}
	}
	return out
}

// MarshalJSON writes the overrides as an object in key order.
func (o ProfileOverrides) MarshalJSON() ([]byte, error) {
	fields := make([]orderedField, len(o))
	for i, entry := range o {
		fields[i] = orderedField{entry.ID, entry.Binding}
	}
	return marshalOrdered(fields)
}

// ProfileEntry is one profile of a document.
type ProfileEntry struct {
	Profile   ShortcutProfile
	Overrides ProfileOverrides
}

// ShortcutProfiles are a document's profiles in key order.
type ShortcutProfiles []ProfileEntry

// Get returns the overrides of profile.
func (p ShortcutProfiles) Get(profile ShortcutProfile) (ProfileOverrides, bool) {
	for _, entry := range p {
		if entry.Profile == profile {
			return entry.Overrides, true
		}
	}
	return nil, false
}

// MarshalJSON writes the profiles as an object in key order.
func (p ShortcutProfiles) MarshalJSON() ([]byte, error) {
	fields := make([]orderedField, len(p))
	for i, entry := range p {
		overrides := entry.Overrides
		if overrides == nil {
			overrides = ProfileOverrides{}
		}
		fields[i] = orderedField{string(entry.Profile), overrides}
	}
	return marshalOrdered(fields)
}

type orderedField struct {
	key   string
	value any
}

func marshalOrdered(fields []orderedField) ([]byte, error) {
	out := []byte{'{'}
	for i, field := range fields {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := json.Marshal(field.key)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(field.value)
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, key...), ':'), value...)
	}
	return append(out, '}'), nil
}

// ShortcutDocument holds platform-local overrides; absent commands inherit
// defaults and null explicitly unbinds.
type ShortcutDocument struct {
	SchemaVersion int              `json:"schemaVersion"`
	Profiles      ShortcutProfiles `json:"profiles"`
}

// UnmarshalJSON accepts a document through ParseShortcutDocument.
func (d *ShortcutDocument) UnmarshalJSON(data []byte) error {
	raw := string(data)
	document, failure := ParseShortcutDocument(&raw)
	if failure != "" {
		return fmt.Errorf("shortcuts: %s shortcut document", failure)
	}
	*d = document
	return nil
}

// ShortcutDefinition is a serializable command definition accepted from the
// trusted product frame.
type ShortcutDefinition struct {
	ID       ShortcutCommandID                   `json:"id"`
	Defaults map[ShortcutProfile]ShortcutBinding `json:"defaults"`
	// Fixed actions reserve one or more combinations instead of exposing an editable default.
	Fixed []ShortcutBinding `json:"fixed,omitempty"`
}

// BindingIssue selects localized validation copy in the UI.
type BindingIssue string

// Binding issues; the empty issue is DSH null.
const (
	IssueReserved           BindingIssue = "reserved"
	IssueUnsupportedBrowser BindingIssue = "unsupported-browser"
	IssueModifierRequired   BindingIssue = "modifier-required"
	IssueUnsupportedKey     BindingIssue = "unsupported-key"
)

// MarshalJSON writes the empty issue as null.
func (i BindingIssue) MarshalJSON() ([]byte, error) {
	if i == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(i))
}

// EffectiveShortcut is one active command; a conflicting row keeps its
// requested binding visible but cannot execute it.
type EffectiveShortcut struct {
	ID        ShortcutCommandID   `json:"id"`
	Binding   *NormalizedBinding  `json:"binding"`
	Modified  bool                `json:"modified"`
	Issue     BindingIssue        `json:"issue"`
	Conflicts []ShortcutCommandID `json:"conflicts"`
}

// Edit types.
const (
	EditSet      = "set"
	EditReset    = "reset"
	EditResetAll = "reset-all"
)

// ShortcutEdit is one revision-checked preference edit, limited to the
// current runtime and platform. Binding is used by `set` (nil unbinds).
type ShortcutEdit struct {
	Type    string
	ID      ShortcutCommandID
	Binding *ShortcutBinding
}

var (
	commandPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9-]*(?:\.[a-zA-Z][a-zA-Z0-9-]*)+$`)
	profilePattern = regexp.MustCompile(`^(desktop|web):(macos|windows|linux)$`)
)

var allModifiers = map[string]bool{"primary": true, "control": true, "alt": true, "shift": true, "meta": true}

// ParseBinding validates JSON binding fields before normalization; unknown
// fields are rejected to prevent lossy rewrites. nil is an explicit removal.
func ParseBinding(value any) (*ShortcutBinding, error) {
	if value == nil {
		return nil, nil
	}
	invalid := errors.New("Invalid shortcut binding")
	fields, ok := record(value)
	if !ok {
		return nil, invalid
	}
	for _, field := range fields {
		if field.key != "code" && field.key != "secondCode" && field.key != "modifiers" {
			return nil, invalid
		}
	}
	codeValue, _ := fields.get("code")
	code, ok := codeValue.(string)
	if !ok {
		return nil, invalid
	}
	modifiersValue, _ := fields.get("modifiers")
	list, ok := modifiersValue.([]any)
	if !ok {
		return nil, invalid
	}
	secondValue, hasSecond := fields.get("secondCode")
	second, secondIsString := secondValue.(string)
	if hasSecond && !secondIsString {
		return nil, invalid
	}
	modifiers := make([]ShortcutModifier, 0, len(list))
	for _, item := range list {
		modifier, ok := item.(string)
		if !ok || !allModifiers[modifier] {
			return nil, invalid
		}
		modifiers = append(modifiers, ShortcutModifier(modifier))
	}
	binding := &ShortcutBinding{Code: code, Modifiers: modifiers, SecondCode: second}
	if hasSecond && second == "" {
		// DSH keeps an empty secondCode, which then fails code validation.
		return nil, &UnsupportedCodeError{Code: ""}
	}
	if _, err := NormalizeBinding(*binding, PlatformWindows); err != nil {
		return nil, err
	}
	return binding, nil
}

// DocumentReadError classifies a rejected document: "invalid" or "future".
type DocumentReadError string

// Document read failures.
const (
	DocumentInvalid DocumentReadError = "invalid"
	DocumentFuture  DocumentReadError = "future"
)

// ParseShortcutDocument decodes the complete document while preserving
// dormant command overrides. raw nil is a missing document.
func ParseShortcutDocument(raw *string) (ShortcutDocument, DocumentReadError) {
	if raw == nil {
		return ShortcutDocument{SchemaVersion: 1, Profiles: ShortcutProfiles{}}, ""
	}
	parsed, err := parseOrderedJSON([]byte(*raw))
	if err != nil {
		return ShortcutDocument{}, DocumentInvalid
	}
	value, ok := parsed.(jsObject)
	if !ok {
		return ShortcutDocument{}, DocumentInvalid
	}
	versionValue, _ := value.get("schemaVersion")
	version, isNumber := versionValue.(float64)
	if isNumber && version > 2 {
		return ShortcutDocument{}, DocumentFuture
	}
	profilesValue, _ := value.get("profiles")
	profiles, profilesOK := profilesValue.(jsObject)
	if !isNumber || (version != 1 && version != 2) || !profilesOK {
		return ShortcutDocument{}, DocumentInvalid
	}
	for _, field := range value {
		if field.key != "schemaVersion" && field.key != "profiles" {
			return ShortcutDocument{}, DocumentInvalid
		}
	}
	document := ShortcutDocument{SchemaVersion: int(version), Profiles: ShortcutProfiles{}}
	for _, profile := range profiles {
		overrides, ok := profile.value.(jsObject)
		if !profilePattern.MatchString(profile.key) || !ok {
			return ShortcutDocument{}, DocumentInvalid
		}
		bindings := ProfileOverrides{}
		for _, override := range overrides {
			if !commandPattern.MatchString(override.key) {
				return ShortcutDocument{}, DocumentInvalid
			}
			binding, err := ParseBinding(override.value)
			if err != nil {
				// Invalid binding fields preserve the original document.
				return ShortcutDocument{}, DocumentInvalid
			}
			if version == 1 && binding != nil && binding.SecondCode != "" {
				return ShortcutDocument{}, DocumentInvalid
			}
			bindings = append(bindings, BindingOverride{override.key, binding})
		}
		document.Profiles = append(document.Profiles, ProfileEntry{ShortcutProfile(profile.key), bindings})
	}
	return document, ""
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// BindingIssueOf checks system, editor, and browser reservations using
// expanded physical modifiers (DSH `bindingIssue`); "" allows the combination.
func BindingIssueOf(binding NormalizedBinding, runtime ShortcutRuntime, platform ShortcutPlatform) BindingIssue {
	code, modifiers := binding.Code, binding.Modifiers
	if runtime == RuntimeDesktop && (platform == PlatformWindows || platform == PlatformMacOS) {
		return ""
	}
	if binding.SecondCode != "" {
		return IssueUnsupportedKey
	}
	shiftOnly := true
	for _, m := range modifiers {
		if m != ModifierShift {
			shiftOnly = false
		}
	}
	if len(modifiers) == 0 || shiftOnly {
		return IssueModifierRequired
	}
	if (platform == PlatformWindows || platform == PlatformMacOS) && len(modifiers) >= 3 {
		return ""
	}
	if runtime == RuntimeWeb && (platform == PlatformWindows || platform == PlatformMacOS) && IsWebBindingAllowed(binding, platform) {
		return ""
	}
	primaryModifier := ModifierControl
	if platform == PlatformMacOS {
		primaryModifier = ModifierMeta
	}
	primary := hasModifier(modifiers, primaryModifier)
	if contains([]string{"Escape", "Tab", "Space", "Backspace", "Delete", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight"}, code) ||
		(code == "Enter" && !hasModifier(modifiers, ModifierAlt)) ||
		(primary && contains([]string{"KeyC", "KeyV", "KeyX", "KeyZ", "KeyY", "KeyQ", "KeyH"}, code)) ||
		(primary && code == "KeyA" && !hasModifier(modifiers, ModifierShift)) ||
		(platform != PlatformMacOS && (hasModifier(modifiers, ModifierMeta) || (hasModifier(modifiers, ModifierAlt) && (code == "F4" || code == "F2")))) ||
		(platform == PlatformMacOS && hasModifier(modifiers, ModifierControl) && hasModifier(modifiers, ModifierMeta)) ||
		(platform == PlatformMacOS && hasModifier(modifiers, ModifierAlt) && !primary) {
		return IssueReserved
	}
	if runtime == RuntimeWeb && !IsWebBindingAllowed(binding, platform) {
		return IssueUnsupportedBrowser
	}
	return ""
}

// ResolveShortcutDefault selects the command owner's explicit default for one
// device profile; nil is an unbound action.
func ResolveShortcutDefault(definition ShortcutDefinition, runtime ShortcutRuntime, platform ShortcutPlatform) *ShortcutBinding {
	binding, ok := definition.Defaults[ProfileOf(runtime, platform)]
	if !ok {
		return nil
	}
	return &binding
}

type fixedBinding struct {
	id      ShortcutCommandID
	binding NormalizedBinding
}

// EffectiveShortcuts resolves overrides and conflicts independently of
// registration order. Explicit overrides displace defaults. Every active
// command is returned, including unavailable conflicting bindings.
func EffectiveShortcuts(definitions []ShortcutDefinition, document ShortcutDocument, runtime ShortcutRuntime, platform ShortcutPlatform) ([]EffectiveShortcut, error) {
	overrides, _ := document.Profiles.Get(ProfileOf(runtime, platform))
	var fixed []fixedBinding
	for _, row := range definitions {
		for _, binding := range row.Fixed {
			normalized, err := NormalizeBinding(binding, platform)
			if err != nil {
				return nil, err
			}
			fixed = append(fixed, fixedBinding{row.ID, normalized})
		}
	}
	rows := []EffectiveShortcut{}
	for _, row := range definitions {
		if row.Fixed != nil {
			continue
		}
		candidate, modified := overrides.Get(string(row.ID))
		if !modified {
			candidate = ResolveShortcutDefault(ShortcutDefinition{ID: row.ID, Defaults: row.Defaults}, runtime, platform)
		}
		effective := EffectiveShortcut{ID: row.ID, Modified: modified}
		if candidate != nil {
			normalized, err := NormalizeBinding(*candidate, platform)
			if err != nil {
				return nil, err
			}
			effective.Binding = &normalized
			effective.Issue = BindingIssueOf(normalized, runtime, platform)
		}
		rows = append(rows, effective)
	}
	out := make([]EffectiveShortcut, len(rows))
	for i, row := range rows {
		row.Conflicts = []ShortcutCommandID{}
		if row.Binding != nil {
			seen := map[ShortcutCommandID]bool{}
			add := func(id ShortcutCommandID) {
				if !seen[id] {
					seen[id] = true
					row.Conflicts = append(row.Conflicts, id)
				}
			}
			for _, other := range rows {
				if other.ID != row.ID && other.Binding != nil && other.Issue == "" &&
					OverlappingBindings(*other.Binding, *row.Binding) && (!row.Modified || other.Modified) {
					add(other.ID)
				}
			}
			for _, other := range fixed {
				if OverlappingBindings(other.binding, *row.Binding) {
					add(other.id)
				}
			}
		}
		out[i] = row
	}
	return out, nil
}

// OverlappingBindings detects identical combinations or a single key
// contained in a two-key chord; both bindings must require the same modifiers.
func OverlappingBindings(left, right NormalizedBinding) bool {
	if joinModifiers(left.Modifiers) != joinModifiers(right.Modifiers) {
		return false
	}
	if left.SecondCode != "" && right.SecondCode != "" {
		return BindingKey(left) == BindingKey(right)
	}
	for _, code := range []string{left.Code, left.SecondCode} {
		if code != "" && (code == right.Code || code == right.SecondCode) {
			return true
		}
	}
	return false
}

// EditShortcutDocument applies an edit without modifying other profiles or
// dormant overrides; the result is a candidate pending conflict checks and
// durable storage.
func EditShortcutDocument(document ShortcutDocument, edit ShortcutEdit, runtime ShortcutRuntime, platform ShortcutPlatform) ShortcutDocument {
	schemaVersion := document.SchemaVersion
	if runtime == RuntimeDesktop && (platform == PlatformMacOS || platform == PlatformWindows) {
		schemaVersion = 2
	}
	profile := ProfileOf(runtime, platform)
	overrides, _ := document.Profiles.Get(profile)
	switch edit.Type {
	case EditSet:
		overrides = overrides.with(string(edit.ID), edit.Binding)
	case EditReset:
		overrides = overrides.without(string(edit.ID))
	case EditResetAll:
		overrides = ProfileOverrides{}
	default:
		panic(fmt.Sprintf("Unexpected shortcut edit: %q", edit.Type))
	}
	if overrides == nil {
		overrides = ProfileOverrides{}
	}
	profiles := append(ShortcutProfiles{}, document.Profiles...)
	replaced := false
	for i := range profiles {
		if profiles[i].Profile == profile {
			profiles[i].Overrides, replaced = overrides, true
		}
	}
	if !replaced {
		profiles = append(profiles, ProfileEntry{profile, overrides})
	}
	return ShortcutDocument{SchemaVersion: schemaVersion, Profiles: profiles}
}

// ParseShortcutEdit validates a preference edit at the Desktop IPC boundary;
// value is a JSON-shaped request.
func ParseShortcutEdit(value any) (ShortcutEdit, error) {
	fields, ok := record(value)
	if !ok {
		return ShortcutEdit{}, errors.New("Invalid shortcut edit")
	}
	editType, _ := fields.get("type")
	if editType == EditResetAll && len(fields) == 1 {
		return ShortcutEdit{Type: EditResetAll}, nil
	}
	idValue, _ := fields.get("id")
	id, ok := idValue.(string)
	if !ok || !commandPattern.MatchString(id) {
		return ShortcutEdit{}, errors.New("Invalid shortcut command")
	}
	if editType == EditReset && len(fields) == 2 {
		return ShortcutEdit{Type: EditReset, ID: ShortcutCommandID(id)}, nil
	}
	if editType == EditSet && len(fields) == 3 {
		bindingValue, _ := fields.get("binding")
		binding, err := ParseBinding(bindingValue)
		if err != nil {
			return ShortcutEdit{}, err
		}
		return ShortcutEdit{Type: EditSet, ID: ShortcutCommandID(id), Binding: binding}, nil
	}
	return ShortcutEdit{}, errors.New("Invalid shortcut edit")
}

// ParseShortcutDefinitions validates the trusted product's serializable
// command catalog at IPC ingress; duplicate IDs, overlapping defaults, and
// unsupported combinations fail.
func ParseShortcutDefinitions(value any) ([]ShortcutDefinition, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("Invalid shortcut catalog")
	}
	ids := map[string]bool{}
	definitions := make([]ShortcutDefinition, 0, len(list))
	for _, item := range list {
		entry, ok := record(item)
		invalid := errors.New("Invalid shortcut definition")
		if !ok {
			return nil, invalid
		}
		idValue, _ := entry.get("id")
		id, ok := idValue.(string)
		defaultsValue, _ := entry.get("defaults")
		defaults, defaultsOK := record(defaultsValue)
		if !ok || !commandPattern.MatchString(id) || ids[id] || !defaultsOK {
			return nil, invalid
		}
		for _, field := range entry {
			if field.key != "id" && field.key != "defaults" && field.key != "fixed" {
				return nil, invalid
			}
		}
		ids[id] = true
		definition := ShortcutDefinition{ID: ShortcutCommandID(id), Defaults: map[ShortcutProfile]ShortcutBinding{}}
		if fixedValue, has := entry.get("fixed"); has {
			fixed, ok := fixedValue.([]any)
			if !ok || len(fixed) == 0 || len(defaults) > 0 {
				return nil, errors.New("Invalid fixed shortcut definition")
			}
			for _, candidate := range fixed {
				binding, err := ParseBinding(candidate)
				if err != nil {
					return nil, err
				}
				if binding == nil {
					return nil, errors.New("Invalid fixed shortcut binding")
				}
				definition.Fixed = append(definition.Fixed, *binding)
			}
		}
		for _, field := range defaults {
			if !profilePattern.MatchString(field.key) {
				return nil, errors.New("Invalid shortcut profile")
			}
			binding, err := ParseBinding(field.value)
			if err != nil {
				return nil, err
			}
			if binding == nil {
				return nil, errors.New("Invalid shortcut default")
			}
			definition.Defaults[ShortcutProfile(field.key)] = *binding
		}
		definitions = append(definitions, definition)
	}
	for _, runtime := range []ShortcutRuntime{RuntimeDesktop, RuntimeWeb} {
		for _, platform := range []ShortcutPlatform{PlatformMacOS, PlatformWindows, PlatformLinux} {
			var bindings []NormalizedBinding
			for _, entry := range definitions {
				binding := ResolveShortcutDefault(entry, runtime, platform)
				if binding == nil {
					continue
				}
				normalized, err := NormalizeBinding(*binding, platform)
				if err != nil {
					return nil, err
				}
				for _, other := range bindings {
					if OverlappingBindings(other, normalized) {
						return nil, errors.New("Conflicting or reserved shortcut default")
					}
				}
				if BindingIssueOf(normalized, runtime, platform) != "" {
					return nil, errors.New("Conflicting or reserved shortcut default")
				}
				bindings = append(bindings, normalized)
			}
		}
	}
	return definitions, nil
}
