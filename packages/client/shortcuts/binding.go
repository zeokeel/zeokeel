// Port of DSH packages/client/shortcuts/src/binding.ts.
//
// Physical-key protocol shared by browser commands and desktop adapters; no
// DOM or runtime state.

package shortcuts

import (
	"errors"
	"regexp"
	"sort"
	"strings"
)

// ShortcutCommandID is the stable command identity owned by the registering feature.
type ShortcutCommandID string

// ShortcutPlatform is the operating system of the device receiving input.
type ShortcutPlatform string

// Platforms.
const (
	PlatformMacOS   ShortcutPlatform = "macos"
	PlatformWindows ShortcutPlatform = "windows"
	PlatformLinux   ShortcutPlatform = "linux"
)

// ShortcutRuntime is the application shell selecting the default bindings.
type ShortcutRuntime string

// Runtimes.
const (
	RuntimeDesktop ShortcutRuntime = "desktop"
	RuntimeWeb     ShortcutRuntime = "web"
)

// ShortcutProfile is `${runtime}:${platform}`.
type ShortcutProfile string

// ProfileOf returns the profile of runtime and platform.
func ProfileOf(runtime ShortcutRuntime, platform ShortcutPlatform) ShortcutProfile {
	return ShortcutProfile(string(runtime) + ":" + string(platform))
}

// ShortcutModifier is a declared modifier; logical primary expands to Meta on
// macOS and Control elsewhere.
type ShortcutModifier string

// Modifiers.
const (
	ModifierPrimary ShortcutModifier = "primary"
	ModifierControl ShortcutModifier = "control"
	ModifierAlt     ShortcutModifier = "alt"
	ModifierShift   ShortcutModifier = "shift"
	ModifierMeta    ShortcutModifier = "meta"
)

// ShortcutBinding is one or two distinct physical keys held together, plus an
// exact set of modifiers. Field order is the order DSH writes (`parseBinding`).
type ShortcutBinding struct {
	Code       string             `json:"code"`
	Modifiers  []ShortcutModifier `json:"modifiers"`
	SecondCode string             `json:"secondCode,omitempty"`
}

// NormalizedBinding is a canonical binding; modifier order is also the keycap order.
type NormalizedBinding struct {
	Code       string             `json:"code"`
	SecondCode string             `json:"secondCode,omitempty"`
	Modifiers  []ShortcutModifier `json:"modifiers"`
}

var keyNames = map[string]string{
	"Slash": "/", "Comma": ",", "Period": ".", "Backslash": "\\", "Backquote": "`", "Minus": "-", "Equal": "=",
	"BracketLeft": "[", "BracketRight": "]", "Semicolon": ";", "Quote": "'", "Enter": "Enter",
	"Escape": "Esc", "Space": "Space", "Tab": "Tab", "Backspace": "Backspace", "Delete": "Delete",
	"ArrowUp": "↑", "ArrowDown": "↓", "ArrowLeft": "←", "ArrowRight": "→",
}

var modifierOrder = []ShortcutModifier{ModifierControl, ModifierAlt, ModifierShift, ModifierMeta}

var (
	codePattern    = regexp.MustCompile(`^(Key[A-Z]|Digit[0-9]|F([1-9]|1[0-9]|2[0-4]))$`)
	keyPrefix      = regexp.MustCompile(`^(Key|Digit)`)
	errDistinct    = errors.New("Shortcut keys must be distinct")
	errUnsupported = "Unsupported shortcut code: "
)

// UnsupportedCodeError is DSH `Error('Unsupported shortcut code: <code>')`.
type UnsupportedCodeError struct{ Code string }

func (e *UnsupportedCodeError) Error() string { return errUnsupported + e.Code }

func (b ShortcutBinding) codes() []string {
	if b.SecondCode == "" {
		return []string{b.Code}
	}
	return []string{b.Code, b.SecondCode}
}

// NormalizeBinding expands logical modifiers, deduplicates, and validates the
// physical code; unsupported codes fail during registration.
func NormalizeBinding(binding ShortcutBinding, platform ShortcutPlatform) (NormalizedBinding, error) {
	codes := binding.codes()
	sort.Strings(codes)
	for _, code := range codes {
		if _, named := keyNames[code]; !codePattern.MatchString(code) && !named {
			return NormalizedBinding{}, &UnsupportedCodeError{Code: code}
		}
	}
	if len(codes) == 2 && codes[0] == codes[1] {
		return NormalizedBinding{}, errDistinct
	}
	present := map[ShortcutModifier]bool{}
	for _, value := range binding.Modifiers {
		if value == ModifierPrimary {
			if platform == PlatformMacOS {
				value = ModifierMeta
			} else {
				value = ModifierControl
			}
		}
		present[value] = true
	}
	out := NormalizedBinding{Code: codes[0], Modifiers: []ShortcutModifier{}}
	if len(codes) == 2 {
		out.SecondCode = codes[1]
	}
	for _, value := range modifierOrder {
		if present[value] {
			out.Modifiers = append(out.Modifiers, value)
		}
	}
	return out, nil
}

func mustNormalize(binding ShortcutBinding, platform ShortcutPlatform) NormalizedBinding {
	normalized, err := NormalizeBinding(binding, platform)
	if err != nil {
		panic(err)
	}
	return normalized
}

func joinModifiers(modifiers []ShortcutModifier) string {
	parts := make([]string, len(modifiers))
	for i, m := range modifiers {
		parts[i] = string(m)
	}
	return strings.Join(parts, "+")
}

// BindingKey produces the exact-match index used for both matching and conflict checks.
func BindingKey(binding NormalizedBinding) string {
	codes := []string{binding.Code}
	if binding.SecondCode != "" {
		codes = append(codes, binding.SecondCode)
		sort.Strings(codes)
	}
	parts := make([]string, 0, len(binding.Modifiers)+len(codes))
	for _, m := range binding.Modifiers {
		parts = append(parts, string(m))
	}
	return strings.Join(append(parts, codes...), "+")
}

// Presentation is the visible keycaps and ARIA shortcut of a binding.
type Presentation struct {
	Keys []string
	// Aria is empty (DSH undefined) for unbound commands and two-key chords.
	Aria string
}

func keyLabel(code string) string {
	if name, ok := keyNames[code]; ok {
		return name
	}
	return keyPrefix.ReplaceAllString(code, "")
}

// PresentBinding formats keycaps and ARIA; Windows separates modifiers with
// plus signs, while chord keys remain adjacent. binding nil is an unbound command.
func PresentBinding(binding *NormalizedBinding, platform ShortcutPlatform) Presentation {
	if binding == nil {
		return Presentation{Keys: []string{}}
	}
	key := keyLabel(binding.Code)
	symbols := map[ShortcutModifier]string{ModifierControl: "Ctrl", ModifierAlt: "Alt", ModifierShift: "Shift", ModifierMeta: "Meta"}
	if platform == PlatformMacOS {
		symbols = map[ShortcutModifier]string{ModifierControl: "⌃", ModifierAlt: "⌥", ModifierShift: "⇧", ModifierMeta: "⌘"}
	}
	ariaNames := map[ShortcutModifier]string{ModifierControl: "Control", ModifierAlt: "Alt", ModifierShift: "Shift", ModifierMeta: "Meta"}
	ariaKey := key
	switch {
	case binding.Code == "Space":
		ariaKey = "Space"
	case binding.Code == "Escape":
		ariaKey = "Escape"
	case strings.HasPrefix(binding.Code, "Arrow"):
		ariaKey = binding.Code
	}
	keys := make([]string, 0, len(binding.Modifiers)+1)
	for _, m := range binding.Modifiers {
		keys = append(keys, symbols[m])
	}
	keys = append(keys, key)
	if platform == PlatformWindows {
		joined := make([]string, 0, len(keys)*2)
		for i, label := range keys {
			if i > 0 {
				joined = append(joined, "+")
			}
			joined = append(joined, label)
		}
		keys = joined
	}
	out := Presentation{}
	if binding.SecondCode != "" {
		out.Keys = append(keys, keyLabel(binding.SecondCode))
		return out
	}
	out.Keys = keys
	aria := make([]string, 0, len(binding.Modifiers)+1)
	for _, m := range binding.Modifiers {
		aria = append(aria, ariaNames[m])
	}
	out.Aria = strings.Join(append(aria, ariaKey), "+")
	return out
}

func hasModifier(modifiers []ShortcutModifier, m ShortcutModifier) bool {
	for _, value := range modifiers {
		if value == m {
			return true
		}
	}
	return false
}

// IsWebBindingAllowed checks Web combinations: Windows and macOS also admit
// any three or four modifiers; Linux retains the limited set. Admission does
// not guarantee browser or system delivery.
func IsWebBindingAllowed(binding NormalizedBinding, platform ShortcutPlatform) bool {
	if binding.SecondCode != "" {
		return false
	}
	if platform == PlatformWindows || platform == PlatformMacOS {
		if len(binding.Modifiers) >= 3 {
			return true
		}
		primary := ModifierControl
		if platform == PlatformMacOS {
			primary = ModifierMeta
		}
		if len(binding.Modifiers) == 1 &&
			(((binding.Code == "Comma" || binding.Code == "Backslash") && binding.Modifiers[0] == primary) ||
				(binding.Code == "Backquote" && binding.Modifiers[0] == ModifierControl)) {
			return true
		}
		if len(binding.Modifiers) == 2 && hasModifier(binding.Modifiers, primary) &&
			(hasModifier(binding.Modifiers, ModifierAlt) || hasModifier(binding.Modifiers, ModifierShift)) {
			return true
		}
	}
	key := BindingKey(binding)
	for _, candidate := range []ShortcutBinding{
		{Code: "Slash", Modifiers: []ShortcutModifier{ModifierPrimary}},
		{Code: "Comma", Modifiers: []ShortcutModifier{ModifierPrimary, ModifierShift}},
		{Code: "Period", Modifiers: []ShortcutModifier{ModifierPrimary, ModifierShift}},
	} {
		if key == BindingKey(mustNormalize(candidate, platform)) {
			return true
		}
	}
	return false
}
