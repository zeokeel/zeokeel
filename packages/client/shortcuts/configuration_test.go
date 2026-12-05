// Port of DSH packages/client/shortcuts/tests/configuration.client.spec.ts
// (the protocol cases; the spec imports only `src/protocol.ts`).

package shortcuts

import (
	"reflect"
	"strings"
	"testing"
)

type mods = []ShortcutModifier

func b(code string, modifiers ...ShortcutModifier) ShortcutBinding {
	return ShortcutBinding{Code: code, Modifiers: append(mods{}, modifiers...)}
}

func primary(code string) ShortcutBinding { return b(code, ModifierPrimary) }

func norm(t *testing.T, binding ShortcutBinding, platform ShortcutPlatform) NormalizedBinding {
	t.Helper()
	out, err := NormalizeBinding(binding, platform)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func desktopDefaults(binding ShortcutBinding) map[ShortcutProfile]ShortcutBinding {
	return map[ShortcutProfile]ShortcutBinding{"desktop:macos": binding, "desktop:windows": binding, "desktop:linux": binding}
}

var testDefinitions = []ShortcutDefinition{
	{ID: "test.one", Defaults: desktopDefaults(primary("KeyB"))},
	{ID: "test.two", Defaults: desktopDefaults(primary("KeyJ"))},
}

func effective(t *testing.T, definitions []ShortcutDefinition, document ShortcutDocument, runtime ShortcutRuntime, platform ShortcutPlatform) []EffectiveShortcut {
	t.Helper()
	rows, err := EffectiveShortcuts(definitions, document, runtime, platform)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func conflictsOf(rows []EffectiveShortcut) [][]ShortcutCommandID {
	out := make([][]ShortcutCommandID, len(rows))
	for i, row := range rows {
		out[i] = row.Conflicts
	}
	return out
}

func emptyDocument() ShortcutDocument {
	return ShortcutDocument{SchemaVersion: 1, Profiles: ShortcutProfiles{}}
}

func ptr(binding ShortcutBinding) *ShortcutBinding { return &binding }

func TestOverlappingChords(t *testing.T) {
	left := NormalizedBinding{Code: "KeyA", SecondCode: "KeyB", Modifiers: mods{}}
	if !OverlappingBindings(left, NormalizedBinding{Code: "KeyB", SecondCode: "KeyA", Modifiers: mods{}}) {
		t.Fatal("identical chords")
	}
	if OverlappingBindings(left, NormalizedBinding{Code: "KeyB", SecondCode: "KeyC", Modifiers: mods{}}) {
		t.Fatal("pairs sharing one key")
	}
}

func TestModShiftPeriod(t *testing.T) {
	for _, platform := range []ShortcutPlatform{PlatformMacOS, PlatformWindows, PlatformLinux} {
		binding := norm(t, b("Period", ModifierPrimary, ModifierShift), platform)
		for _, runtime := range []ShortcutRuntime{RuntimeWeb, RuntimeDesktop} {
			if issue := BindingIssueOf(binding, runtime, platform); issue != "" {
				t.Fatalf("%s %s: %s", runtime, platform, issue)
			}
		}
		for _, code := range []string{"Period", "F12", "KeyJ"} {
			if issue := BindingIssueOf(norm(t, b(code, ModifierShift), platform), RuntimeWeb, platform); issue != IssueModifierRequired {
				t.Fatalf("%s shift %s: %q", platform, code, issue)
			}
		}
	}
}

func TestMacOSWebControlCommand(t *testing.T) {
	if issue := BindingIssueOf(NormalizedBinding{Code: "KeyB", Modifiers: mods{ModifierControl, ModifierMeta}}, RuntimeWeb, PlatformMacOS); issue != IssueReserved {
		t.Fatal(issue)
	}
}

func TestInheritedClearedResetDormant(t *testing.T) {
	document := ShortcutDocument{SchemaVersion: 1, Profiles: ShortcutProfiles{
		{"desktop:macos", ProfileOverrides{{"dormant.command", ptr(primary("KeyU"))}, {"test.one", nil}}},
		{"web:windows", ProfileOverrides{{"test.one", ptr(primary("Slash"))}}},
	}}
	encoded, _ := stringifyIndented(document)
	parsed, failure := ParseShortcutDocument(&encoded)
	if failure != "" || !reflect.DeepEqual(parsed, document) {
		t.Fatalf("round trip = %#v %q", parsed, failure)
	}
	row := effective(t, testDefinitions, document, RuntimeDesktop, PlatformMacOS)[0]
	if !row.Modified || row.Binding != nil {
		t.Fatalf("cleared row = %#v", row)
	}
	reset := EditShortcutDocument(document, ShortcutEdit{Type: EditReset, ID: "test.one"}, RuntimeDesktop, PlatformMacOS)
	if got, _ := reset.Profiles.Get("desktop:macos"); !reflect.DeepEqual(got, ProfileOverrides{{"dormant.command", ptr(primary("KeyU"))}}) {
		t.Fatalf("reset = %#v", got)
	}
	row = effective(t, testDefinitions, reset, RuntimeDesktop, PlatformMacOS)[0]
	if row.Modified || row.Binding == nil || row.Binding.Code != "KeyB" {
		t.Fatalf("reset row = %#v", row)
	}
	all := EditShortcutDocument(document, ShortcutEdit{Type: EditResetAll}, RuntimeDesktop, PlatformMacOS)
	if !reflect.DeepEqual(all.Profiles, ShortcutProfiles{{"desktop:macos", ProfileOverrides{}}, document.Profiles[1]}) {
		t.Fatalf("reset-all = %#v", all.Profiles)
	}
}

func TestRetainsInvalidDocuments(t *testing.T) {
	for _, raw := range []string{"{", "null", "[]", `{"schemaVersion":0,"profiles":{}}`, `{"schemaVersion":1,"profiles":{"alien":{}}}`,
		`{"schemaVersion":1,"profiles":{"web:macos":{"bad":null}}}`, `{"schemaVersion":1,"profiles":{},"extra":1}`,
		`{"schemaVersion":1,"profiles":{"web:macos":{"test.one":{"code":"KeyB","modifiers":["bogus"]}}}}`} {
		if _, failure := ParseShortcutDocument(&raw); failure != DocumentInvalid {
			t.Fatalf("%s: %q", raw, failure)
		}
	}
}

func TestFutureVersions(t *testing.T) {
	raw := `{"schemaVersion":3,"profiles":17}`
	if _, failure := ParseShortcutDocument(&raw); failure != DocumentFuture {
		t.Fatal(failure)
	}
	if document, failure := ParseShortcutDocument(nil); failure != "" || !reflect.DeepEqual(document, emptyDocument()) {
		t.Fatal(document)
	}
	if _, err := ParseBinding(map[string]any{"code": "KeyB", "modifiers": []any{"primary"}, "extra": true}); err == nil {
		t.Fatal("extra field accepted")
	}
	if _, err := ParseBinding(map[string]any{"code": "Unknown", "modifiers": []any{}}); err == nil {
		t.Fatal("unknown code accepted")
	}
}

func TestExplicitOverridesDisplaceDefaults(t *testing.T) {
	document := ShortcutDocument{SchemaVersion: 1, Profiles: ShortcutProfiles{{"desktop:windows", ProfileOverrides{{"test.one", ptr(primary("KeyJ"))}}}}}
	if got := conflictsOf(effective(t, testDefinitions, document, RuntimeDesktop, PlatformWindows)); !reflect.DeepEqual(got, [][]ShortcutCommandID{{}, {"test.one"}}) {
		t.Fatal(got)
	}
	both := EditShortcutDocument(document, ShortcutEdit{Type: EditSet, ID: "test.two", Binding: ptr(b("KeyJ", ModifierControl))}, RuntimeDesktop, PlatformWindows)
	reversed := []ShortcutDefinition{testDefinitions[1], testDefinitions[0]}
	if got := conflictsOf(effective(t, reversed, both, RuntimeDesktop, PlatformWindows)); !reflect.DeepEqual(got, [][]ShortcutCommandID{{"test.one"}, {"test.two"}}) {
		t.Fatal(got)
	}
}

func TestLinuxReservations(t *testing.T) {
	check := func(code string, modifiers mods, runtime ShortcutRuntime) BindingIssue {
		return BindingIssueOf(norm(t, ShortcutBinding{Code: code, Modifiers: modifiers}, PlatformLinux), runtime, PlatformLinux)
	}
	p := mods{ModifierPrimary}
	for _, code := range []string{"KeyC", "KeyV", "KeyX", "KeyZ", "KeyY", "KeyQ", "Tab", "Escape", "Space", "Enter"} {
		if check(code, p, RuntimeDesktop) != IssueReserved {
			t.Fatal(code)
		}
	}
	cases := []struct {
		code      string
		modifiers mods
		runtime   ShortcutRuntime
		want      BindingIssue
	}{
		{"KeyA", mods{ModifierPrimary, ModifierShift}, RuntimeDesktop, ""},
		{"KeyA", p, RuntimeDesktop, IssueReserved},
		{"KeyJ", mods{}, RuntimeDesktop, IssueModifierRequired},
		{"KeyJ", mods{ModifierShift}, RuntimeDesktop, IssueModifierRequired},
		{"KeyJ", p, RuntimeDesktop, ""},
		{"Comma", mods{ModifierPrimary, ModifierShift}, RuntimeWeb, ""},
		{"Period", mods{ModifierPrimary, ModifierShift}, RuntimeWeb, ""},
		{"Slash", p, RuntimeWeb, ""},
		{"F4", mods{ModifierAlt}, RuntimeDesktop, IssueReserved},
		{"KeyL", mods{ModifierMeta, ModifierControl}, RuntimeDesktop, IssueReserved},
	}
	for _, code := range []string{"KeyN", "KeyP", "KeyW", "KeyR", "KeyO", "KeyJ"} {
		cases = append(cases, struct {
			code      string
			modifiers mods
			runtime   ShortcutRuntime
			want      BindingIssue
		}{code, p, RuntimeWeb, IssueUnsupportedBrowser})
	}
	for _, c := range cases {
		if got := check(c.code, c.modifiers, c.runtime); got != c.want {
			t.Fatalf("%v: %q", c, got)
		}
	}
}

func TestDesktopEditingCombinations(t *testing.T) {
	for _, platform := range []ShortcutPlatform{PlatformMacOS, PlatformWindows} {
		var candidates []ShortcutBinding
		for _, code := range []string{"KeyC", "KeyV", "KeyX", "KeyZ", "KeyY", "KeyA", "KeyQ", "KeyH", "Tab", "Space"} {
			candidates = append(candidates, primary(code))
		}
		candidates = append(candidates, b("KeyC", ModifierControl), b("KeyX", ModifierControl), b("KeyN", ModifierShift),
			b("Tab", ModifierControl), b("Tab", ModifierShift), b("Escape", ModifierAlt), b("F4", ModifierAlt), b("KeyL", ModifierMeta),
			b("Delete", ModifierControl, ModifierAlt), b("KeyL", ModifierControl, ModifierMeta), b("ArrowLeft", ModifierAlt), b("KeyC"))
		for _, candidate := range candidates {
			if issue := BindingIssueOf(norm(t, candidate, platform), RuntimeDesktop, platform); issue != "" {
				t.Fatalf("%s %v: %s", platform, candidate, issue)
			}
		}
		if BindingIssueOf(norm(t, primary("KeyC"), platform), RuntimeWeb, platform) != IssueReserved {
			t.Fatal("web Mod+C")
		}
		document := emptyDocument()
		for _, entry := range testDefinitions {
			document = EditShortcutDocument(document, ShortcutEdit{Type: EditSet, ID: entry.ID, Binding: ptr(primary("KeyC"))}, RuntimeDesktop, platform)
		}
		if got := conflictsOf(effective(t, testDefinitions, document, RuntimeDesktop, platform)); !reflect.DeepEqual(got, [][]ShortcutCommandID{{"test.two"}, {"test.one"}}) {
			t.Fatal(got)
		}
	}
}

func TestThreeAndFourModifiers(t *testing.T) {
	for _, profile := range [][2]string{{"web", "macos"}, {"web", "windows"}, {"desktop", "macos"}, {"desktop", "windows"}} {
		runtime, platform := ShortcutRuntime(profile[0]), ShortcutPlatform(profile[1])
		for _, modifiers := range []mods{
			{ModifierControl, ModifierAlt, ModifierShift}, {ModifierControl, ModifierAlt, ModifierMeta}, {ModifierControl, ModifierShift, ModifierMeta},
			{ModifierAlt, ModifierShift, ModifierMeta}, {ModifierControl, ModifierAlt, ModifierShift, ModifierMeta},
		} {
			for _, code := range []string{"KeyN", "KeyR", "KeyX", "Tab", "F4"} {
				if issue := BindingIssueOf(norm(t, ShortcutBinding{Code: code, Modifiers: modifiers}, platform), runtime, platform); issue != "" {
					t.Fatalf("%v %v %s: %s", profile, modifiers, code, issue)
				}
			}
		}
		binding := b("KeyX", ModifierPrimary, ModifierAlt, ModifierShift)
		document := emptyDocument()
		for _, entry := range testDefinitions {
			document = EditShortcutDocument(document, ShortcutEdit{Type: EditSet, ID: entry.ID, Binding: ptr(binding)}, runtime, platform)
		}
		if got := conflictsOf(effective(t, testDefinitions, document, runtime, platform)); !reflect.DeepEqual(got, [][]ShortcutCommandID{{"test.two"}, {"test.one"}}) {
			t.Fatal(got)
		}
		want := IssueModifierRequired
		if runtime == RuntimeDesktop {
			want = ""
		}
		if got := BindingIssueOf(norm(t, b("KeyN"), platform), runtime, platform); got != want {
			t.Fatal(got)
		}
	}
}

func TestExpandedDistinctModifiers(t *testing.T) {
	if got := norm(t, b("KeyX", ModifierPrimary, ModifierMeta, ModifierShift), PlatformMacOS).Modifiers; !reflect.DeepEqual(got, mods{ModifierShift, ModifierMeta}) {
		t.Fatal(got)
	}
	if BindingIssueOf(norm(t, b("KeyN", ModifierPrimary, ModifierControl, ModifierControl), PlatformWindows), RuntimeWeb, PlatformWindows) != IssueUnsupportedBrowser {
		t.Fatal("windows")
	}
	if BindingIssueOf(norm(t, b("KeyN", ModifierControl, ModifierAlt, ModifierShift), PlatformLinux), RuntimeWeb, PlatformLinux) != IssueUnsupportedBrowser {
		t.Fatal("linux")
	}
}

func TestOwnerDeclaredProfiles(t *testing.T) {
	entry := ShortcutDefinition{ID: "page.refresh", Defaults: map[ShortcutProfile]ShortcutBinding{
		"desktop:macos": primary("KeyR"), "desktop:windows": primary("KeyR"),
		"web:macos":   b("KeyP", ModifierPrimary, ModifierShift),
		"web:windows": b("KeyJ", ModifierPrimary, ModifierAlt),
	}}
	resolve := func(runtime ShortcutRuntime, platform ShortcutPlatform, source ShortcutDocument) *NormalizedBinding {
		return effective(t, []ShortcutDefinition{entry}, source, runtime, platform)[0].Binding
	}
	document := emptyDocument()
	expect := func(got *NormalizedBinding, code string, modifiers ...ShortcutModifier) {
		t.Helper()
		if code == "" {
			if got != nil {
				t.Fatal(got)
			}
			return
		}
		if got == nil || !reflect.DeepEqual(*got, NormalizedBinding{Code: code, Modifiers: append(mods{}, modifiers...)}) {
			t.Fatalf("%#v", got)
		}
	}
	expect(resolve(RuntimeDesktop, PlatformMacOS, document), "KeyR", ModifierMeta)
	expect(resolve(RuntimeDesktop, PlatformWindows, document), "KeyR", ModifierControl)
	expect(resolve(RuntimeWeb, PlatformMacOS, document), "KeyP", ModifierShift, ModifierMeta)
	expect(resolve(RuntimeWeb, PlatformWindows, document), "KeyJ", ModifierControl, ModifierAlt)
	expect(resolve(RuntimeDesktop, PlatformLinux, document), "")
	expect(resolve(RuntimeWeb, PlatformLinux, document), "")
	override := EditShortcutDocument(document, ShortcutEdit{Type: EditSet, ID: entry.ID}, RuntimeWeb, PlatformMacOS)
	expect(resolve(RuntimeWeb, PlatformMacOS, override), "")
	reset := EditShortcutDocument(override, ShortcutEdit{Type: EditReset, ID: entry.ID}, RuntimeWeb, PlatformMacOS)
	expect(resolve(RuntimeWeb, PlatformMacOS, reset), "KeyP", ModifierShift, ModifierMeta)

	raw := func(id string) any {
		defaults := map[string]any{}
		for profile, binding := range entry.Defaults {
			defaults[string(profile)] = bindingJSON(binding)
		}
		return map[string]any{"id": id, "defaults": defaults}
	}
	if _, err := ParseShortcutDefinitions([]any{raw("page.refresh")}); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseShortcutDefinitions([]any{raw("page.refresh"), raw("other.refresh")}); err == nil || !strings.Contains(err.Error(), "Conflicting") {
		t.Fatal(err)
	}
}

func bindingJSON(binding ShortcutBinding) map[string]any {
	modifiers := []any{}
	for _, m := range binding.Modifiers {
		modifiers = append(modifiers, string(m))
	}
	return map[string]any{"code": binding.Code, "modifiers": modifiers}
}

func TestBrowserAdmission(t *testing.T) {
	for _, platform := range []ShortcutPlatform{PlatformMacOS, PlatformWindows} {
		p := ModifierControl
		if platform == PlatformMacOS {
			p = ModifierMeta
		}
		for _, other := range []ShortcutModifier{ModifierAlt, ModifierShift} {
			if issue := BindingIssueOf(norm(t, b("KeyX", p, other), platform), RuntimeWeb, platform); issue != "" {
				t.Fatal(issue)
			}
		}
	}
	if BindingIssueOf(norm(t, primary("Backquote"), PlatformMacOS), RuntimeWeb, PlatformMacOS) != IssueUnsupportedBrowser {
		t.Fatal("backquote")
	}
	if BindingIssueOf(norm(t, b("KeyB", ModifierAlt), PlatformMacOS), RuntimeWeb, PlatformMacOS) != IssueReserved {
		t.Fatal("alt")
	}
	if BindingIssueOf(norm(t, primary("KeyN"), PlatformWindows), RuntimeWeb, PlatformWindows) != IssueUnsupportedBrowser {
		t.Fatal("Mod+N")
	}
}

func definitionsJSON(defaults func(ShortcutBinding) map[string]any) []any {
	out := []any{}
	for _, entry := range testDefinitions {
		out = append(out, map[string]any{"id": string(entry.ID), "defaults": defaults(entry.Defaults["desktop:macos"])})
	}
	return out
}

func TestValidatesIPC(t *testing.T) {
	desktop := func(binding ShortcutBinding) map[string]any {
		return map[string]any{"desktop:macos": bindingJSON(binding), "desktop:windows": bindingJSON(binding), "desktop:linux": bindingJSON(binding)}
	}
	parsed, err := ParseShortcutDefinitions(definitionsJSON(desktop))
	if err != nil || !reflect.DeepEqual(parsed, testDefinitions) {
		t.Fatalf("%#v %v", parsed, err)
	}
	edit, err := ParseShortcutEdit(map[string]any{"type": "set", "id": "test.one", "binding": nil})
	if err != nil || !reflect.DeepEqual(edit, ShortcutEdit{Type: EditSet, ID: "test.one"}) {
		t.Fatal(edit, err)
	}
	if edit, _ := ParseShortcutEdit(map[string]any{"type": "reset", "id": "test.one"}); edit.Type != EditReset {
		t.Fatal(edit)
	}
	if edit, _ := ParseShortcutEdit(map[string]any{"type": "reset-all"}); edit.Type != EditResetAll {
		t.Fatal(edit)
	}
	for _, value := range []any{nil, map[string]any{}, map[string]any{"type": "recover"}, map[string]any{"type": "reset", "id": "../x"},
		map[string]any{"type": "reset-all", "path": "/tmp"}, map[string]any{"type": "other", "id": "test.one"}} {
		if _, err := ParseShortcutEdit(value); err == nil {
			t.Fatalf("%v accepted", value)
		}
	}
	nullDefaults := map[string]any{"id": "test.one", "defaults": map[string]any{"desktop:macos": nil, "desktop:windows": nil, "desktop:linux": nil}}
	duplicate := append(definitionsJSON(desktop), definitionsJSON(desktop)[0])
	other := map[string]any{"id": "test.one", "defaults": map[string]any{"other": bindingJSON(primary("KeyJ"))}}
	web := map[string]any{"id": "test.one", "defaults": map[string]any{"web:macos": bindingJSON(primary("KeyN")), "web:windows": bindingJSON(primary("KeyN")), "web:linux": bindingJSON(primary("KeyN"))}}
	reserved := map[string]any{"id": "test.one", "defaults": desktop(primary("KeyC"))}
	for _, value := range []any{nil, []any{nullDefaults}, duplicate, []any{other}, []any{web}, []any{reserved}} {
		if _, err := ParseShortcutDefinitions(value); err == nil {
			t.Fatalf("%v accepted", value)
		}
	}
}
