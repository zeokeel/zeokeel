// Port of DSH packages/boot/config-editor/tests/profile-rows.spec.ts: row
// insertion, removal, and config replacement through a real profile, root
// Include, and Loader.

package configeditor

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

const restoreWarning = "Prior profile patches did not reconcile after a rejected write"

// added is the probe row `added` inside a top-level `insert` item.
const added = "    - id: added\n      name: cordis:probe\n      config: {}\n"

// baseOff is a profile override that switches the bundle row `base` off.
const baseOff = "- id: base\n  disabled: true\n"

func baseBundle() []map[string]any {
	return []map[string]any{{"id": "base", "name": probe, "config": map[string]any{}}}
}

func expectText(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("text mismatch\n got: %q\nwant: %q", got, want)
	}
}

func expectError(t *testing.T, err error, substring string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), substring) {
		t.Fatalf("error %v, want %q", err, substring)
	}
}

func expectStarts(t *testing.T, f *fixture, want string) {
	t.Helper()
	if got := f.starts.json(); got != want {
		t.Fatalf("starts %s, want %s", got, want)
	}
}

func hasRestoreWarning(f *fixture) bool {
	for _, warning := range f.warnings() {
		if strings.HasPrefix(warning, restoreWarning) {
			return true
		}
	}
	return false
}

func TestInsertsRowAtEndAndStartsIt(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: baseBundle()})
	must(t, f.editor.Insert(InsertRow{ID: "added", Name: probe, Config: map[string]any{"label": "one"}}))
	expectText(t, f.read(), header+"- insert:\n    - id: added\n      name: cordis:probe\n      config:\n        label: one\n")
	if f.row("added").Fiber().State() != cordis.Active {
		t.Fatal("added not active")
	}
	expectStarts(t, f, `[{},{"label":"one"}]`)
	rows, err := f.editor.Configuration()
	must(t, err)
	inserted := map[string]bool{}
	for _, row := range rows {
		inserted[row.Entry.LocalID()] = row.Inserted
	}
	if !reflect.DeepEqual(inserted, map[string]bool{"base": false, "added": true}) {
		t.Fatal(inserted)
	}
}

func TestInsertAppendsToTrailingInsertItem(t *testing.T) {
	f := editorProfile(t, fixtureOptions{})
	must(t, f.editor.Insert(InsertRow{ID: "first", Name: probe, Config: map[string]any{}}))
	must(t, f.editor.Insert(InsertRow{ID: "second", Name: probe, Config: map[string]any{}}))
	rows := header + "- insert:\n    - id: first\n      name: cordis:probe\n      config: {}\n    - id: second\n      name: cordis:probe\n      config: {}\n"
	expectText(t, f.read(), rows)
	must(t, f.editor.EditRow(f.row("first"), func(_, _ map[string]any) map[string]any { return map[string]any{"label": "edited"} }))
	must(t, f.editor.Insert(InsertRow{ID: "third", Name: probe, Config: map[string]any{}}))
	expectText(t, f.read(), rows+"- id: first\n  name: cordis:probe\n  config:\n    label: edited\n- insert:\n    - id: third\n      name: cordis:probe\n      config: {}\n")
}

func TestCreatesMissingPatchAndWritesJsExpression(t *testing.T) {
	f := editorProfile(t, fixtureOptions{})
	must(t, os.Remove(f.profile.PatchPath))
	must(t, f.editor.Insert(InsertRow{ID: "added", Name: probe, Config: map[string]any{"label": map[string]any{"__jsExpr": "1 + 1"}}}))
	expectText(t, f.read(), "- insert:\n    - id: added\n      name: cordis:probe\n      config:\n        label: !!js 1 + 1\n")
	expectStarts(t, f, `[{"label":2}]`)
}

func TestRestoresWhenInsertedRowDoesNotStart(t *testing.T) {
	cases := []struct {
		name    string
		module  string
		config  map[string]any
		message string
	}{
		{"throws at start", probe, map[string]any{"fail": "refused to start"}, "added (cordis:probe): refused to start"},
		{"has a config its plugin rejects", probe, map[string]any{"invalid": true}, "invalid is not a probe field"},
		{"waits for a service", waiting, map[string]any{}, "added (cordis:waiting): pending (waiting for service: absentService)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := editorProfile(t, fixtureOptions{bundle: baseBundle()})
			expectError(t, f.editor.Insert(InsertRow{ID: "added", Name: c.module, Config: c.config}), c.message)
			expectText(t, f.read(), template)
			if ids := f.ids(); !reflect.DeepEqual(ids, []string{"base"}) {
				t.Fatal(ids)
			}
			expectStarts(t, f, `[{}]`)
			if hasRestoreWarning(f) {
				t.Fatal("restore warning logged")
			}
		})
	}
}

func TestRefusesInsertOfComposedID(t *testing.T) {
	f := editorProfile(t, fixtureOptions{
		bundle: []map[string]any{{"id": "base", "name": probe, "config": map[string]any{}}, {"id": "off", "name": probe, "config": map[string]any{}}},
		patch:  ptr("- id: off\n  disabled: true\n"),
	})
	expectError(t, f.editor.Insert(InsertRow{ID: "base", Name: probe}), `Configuration entry "base" already exists`)
	expectError(t, f.editor.Insert(InsertRow{ID: "off", Name: probe}), `Configuration entry "off" already exists`)
	expectText(t, f.read(), "- id: off\n  disabled: true\n")
}

func TestRefusesInsertOverriddenByHomePatch(t *testing.T) {
	f := editorProfile(t, fixtureOptions{home: ptr("- id: added\n  config:\n    label: home\n")})
	expectError(t, f.editor.Insert(InsertRow{ID: "added", Name: probe, Config: map[string]any{"label": "profile"}}),
		`Configuration for "added" is overridden by a home patch or command-line overlay`)
	expectText(t, f.read(), template)
	if len(f.ids()) != 0 {
		t.Fatal(f.ids())
	}
}

func TestStoresInsertedRowSwitchedOffByHome(t *testing.T) {
	f := editorProfile(t, fixtureOptions{home: ptr("- id: added\n  disabled: true\n")})
	must(t, f.editor.Insert(InsertRow{ID: "added", Name: probe, Config: map[string]any{}}))
	expectText(t, f.read(), header+"- insert:\n"+added)
	if !f.row("added").Disabled() {
		t.Fatal("not disabled")
	}
	expectStarts(t, f, `[]`)
}

func TestRemovesInsertedRowWithOverride(t *testing.T) {
	f := editorProfile(t, fixtureOptions{})
	must(t, f.editor.Insert(InsertRow{ID: "added", Name: probe, Config: map[string]any{}}))
	must(t, f.editor.EditRow(f.row("added"), func(_, _ map[string]any) map[string]any { return map[string]any{"label": "edited"} }))
	must(t, f.editor.Remove(f.row("added")))
	expectText(t, f.read(), template)
	if len(f.ids()) != 0 {
		t.Fatal(f.ids())
	}
}

func TestRemovesOneRowOfSeveral(t *testing.T) {
	other := "- insert:\n    - id: other\n      name: cordis:probe\n      config: {}\n- id: other\n  disabled: true\n"
	kept := "    - id: kept\n      name: cordis:probe\n      config: {}\n"
	f := editorProfile(t, fixtureOptions{patch: ptr(other + "- insert:\n" + added + kept + "- id: added\n  disabled: true\n")})
	must(t, f.editor.Remove(f.row("added")))
	expectText(t, f.read(), other+"- insert:\n"+kept)
	if ids := f.ids(); !reflect.DeepEqual(ids, []string{"other", "kept"}) {
		t.Fatal(ids)
	}
}

func TestKeepsCommentAboveRemovedItem(t *testing.T) {
	cases := []struct{ name, patch, want string }{
		{"above the item that takes its place", "# header\n- insert:\n" + added + baseOff, "# header\n" + baseOff},
		{"above the comment of the item that takes its place", "# header\n- insert:\n" + added + "# about base\n" + baseOff, "# header\n# about base\n" + baseOff},
		{"above an emptied list", "# header\n- insert:\n" + added, "# header\n[]\n"},
		{"after the items that remain", baseOff + "# about added\n- insert:\n" + added, baseOff + "\n# about added\n"},
		{"above a trailing comment", baseOff + "# about added\n- insert:\n" + added + "\n# trailing\n", baseOff + "\n# about added\n# trailing\n"},
		{
			"after the items that remain, in file order for two removed items",
			baseOff + "# about added\n- insert:\n" + added + "# about the override\n- id: added\n  disabled: true\n",
			baseOff + "\n# about added\n# about the override\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := editorProfile(t, fixtureOptions{bundle: baseBundle(), patch: ptr(c.patch)})
			must(t, f.editor.Remove(f.row("added")))
			expectText(t, f.read(), c.want)
		})
	}
}

func TestRefusesRemoveOfBundleRow(t *testing.T) {
	patch := "- id: base\n  config:\n    label: profile\n"
	f := editorProfile(t, fixtureOptions{bundle: baseBundle(), patch: ptr(patch)})
	expectError(t, f.editor.Remove(f.row("base")), `Configuration entry "base" is not a row this profile adds`)
	expectText(t, f.read(), patch)
	expectStarts(t, f, `[{"label":"profile"}]`)
}

func TestRefusesRemoveAfterExternalRemoval(t *testing.T) {
	f := editorProfile(t, fixtureOptions{patch: ptr("- insert:\n" + added)})
	entry := f.row("added")
	must(t, os.WriteFile(f.profile.PatchPath, []byte("[]\n"), 0o644))
	expectError(t, f.editor.Remove(entry), "Configuration entry changed during reload")
	expectError(t, f.editor.Remove(entry), "Configuration entry is no longer available")
}

func TestStoresConfigOfSwitchedOffRow(t *testing.T) {
	patch := "- insert:\n" + added + "- id: added\n  disabled: true\n"
	f := editorProfile(t, fixtureOptions{patch: ptr(patch)})
	expectError(t, f.editor.Edit(f.row("added"), func(_, _ map[string]any) map[string]any { return map[string]any{} }), "Configuration entry is no longer available")
	must(t, f.editor.EditRow(f.row("added"), func(_, _ map[string]any) map[string]any { return map[string]any{"invalid": true} }))
	expectText(t, f.read(), patch+"  config:\n    invalid: true\n")
	if !reflect.DeepEqual(plainConfig(f.row("added").Config()), map[string]any{"invalid": true}) {
		t.Fatal(f.row("added").Config())
	}
	expectStarts(t, f, `[]`)
}

func TestStoresConfigOfRowSwitchedOffExternally(t *testing.T) {
	f := editorProfile(t, fixtureOptions{patch: ptr("- insert:\n" + added)})
	off := "- insert:\n" + added + "- id: added\n  disabled: true\n"
	must(t, os.WriteFile(f.profile.PatchPath, []byte(off), 0o644))
	expectError(t, f.editor.Edit(f.row("added"), func(_, _ map[string]any) map[string]any { return map[string]any{} }), "Configuration plugin is no longer active")
	must(t, f.editor.EditRow(f.row("added"), func(_, _ map[string]any) map[string]any { return map[string]any{"invalid": true} }))
	expectText(t, f.read(), off+"  config:\n    invalid: true\n")
	if !reflect.DeepEqual(plainConfig(f.row("added").Config()), map[string]any{"invalid": true}) {
		t.Fatal(f.row("added").Config())
	}
	expectStarts(t, f, `[{}]`)
}

func TestStartsFailedRowWithNextConfig(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: []map[string]any{{"id": "broken", "name": probe, "config": map[string]any{"fail": "first failure"}}}})
	if f.row("broken").Fiber().State() != cordis.Failed {
		t.Fatal("broken not failed")
	}
	expectError(t, f.editor.Edit(f.row("broken"), func(_, _ map[string]any) map[string]any { return map[string]any{} }), "Configuration plugin is no longer active")
	must(t, f.editor.EditRow(f.row("broken"), func(_, _ map[string]any) map[string]any { return map[string]any{"label": "fixed"} }))
	expectText(t, f.read(), header+"- id: broken\n  name: cordis:probe\n  config:\n    label: fixed\n")
	if f.row("broken").Fiber().State() != cordis.Active {
		t.Fatal("broken not active")
	}
	expectStarts(t, f, `[{"label":"fixed"}]`)
}

func TestRejectsWhenFailedRowFailsAgain(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: []map[string]any{{"id": "broken", "name": probe, "config": map[string]any{"fail": "first failure"}}}})
	expectError(t, f.editor.EditRow(f.row("broken"), func(_, _ map[string]any) map[string]any { return map[string]any{"fail": "second failure"} }), "broken (cordis:probe): second failure")
	expectText(t, f.read(), template)
	if f.row("broken").Fiber().State() != cordis.Failed {
		t.Fatal("broken not failed")
	}
	if !reflect.DeepEqual(plainConfig(f.row("broken").Config()), map[string]any{"fail": "first failure"}) {
		t.Fatal(f.row("broken").Config())
	}
	found := false
	for _, warning := range f.warnings() {
		if strings.HasPrefix(warning, restoreWarning) && strings.Contains(warning, "broken (cordis:probe): first failure") {
			found = true
		}
	}
	if !found {
		t.Fatal(f.warnings())
	}
}

func TestValidatesActiveRowAndRestoresWhenItDoesNotStart(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: []map[string]any{{"id": "base", "name": probe, "config": map[string]any{"label": "bundle"}}}})
	expectError(t, f.editor.EditRow(f.row("base"), func(_, _ map[string]any) map[string]any { return map[string]any{"invalid": true} }), "invalid is not a probe field")
	expectText(t, f.read(), template)
	must(t, f.editor.EditRow(f.row("base"), func(_, _ map[string]any) map[string]any { return map[string]any{"label": "profile"} }))
	stored := header + "- id: base\n  name: cordis:probe\n  config:\n    label: profile\n"
	expectText(t, f.read(), stored)
	expectError(t, f.editor.EditRow(f.row("base"), func(_, _ map[string]any) map[string]any { return map[string]any{"fail": "refused to start"} }), "base (cordis:probe): refused to start")
	expectText(t, f.read(), stored)
	if f.row("base").Fiber().State() != cordis.Active {
		t.Fatal("base not active")
	}
	expectStarts(t, f, `[{"label":"bundle"},{"label":"profile"},{"label":"profile"}]`)
	if hasRestoreWarning(f) {
		t.Fatal("restore warning logged")
	}
}

func TestRefusesConfigOfWaitingRow(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: []map[string]any{{"id": "waiting", "name": waiting, "config": map[string]any{}}}})
	expectError(t, f.editor.EditRow(f.row("waiting"), func(_, _ map[string]any) map[string]any { return map[string]any{"label": "next"} }),
		"waiting (cordis:waiting): pending (waiting for service: absentService)")
	expectText(t, f.read(), template)
	if !reflect.DeepEqual(plainConfig(f.row("waiting").Config()), map[string]any{}) {
		t.Fatal(f.row("waiting").Config())
	}
}

func TestKeepsHeaderWhenEditResetsFirstOverride(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: baseBundle(), patch: ptr(header + "- id: base\n  name: cordis:probe\n  config:\n    label: profile\n")})
	must(t, f.editor.Edit(f.row("base"), func(_, inherited map[string]any) map[string]any { return inherited }))
	expectText(t, f.read(), template)
}

// TestRefusesWriteThePluginConfigCheckRejects asserts DSH's `internal/config`
// gate on the pre-write resolve: the running plugin's candidate check refuses
// the config and the profile file keeps its prior content.
func TestRefusesWriteThePluginConfigCheckRejects(t *testing.T) {
	patch := "- insert:\n" + added
	f := editorProfile(t, fixtureOptions{patch: ptr(patch)})
	entry := f.row("added")
	withdraw, err := entry.OnConfigCandidate(func(candidate cordis.Value) error {
		config, _ := candidate.(map[string]any)
		if _, taken := config["taken"]; taken {
			return errors.New("servers.taken: a plugin already registers this server name — rename the entry key")
		}
		return nil
	})
	must(t, err)
	defer withdraw()
	expectError(t, f.editor.Edit(entry, func(_, _ map[string]any) map[string]any {
		return map[string]any{"taken": "x"}
	}), "a plugin already registers this server name")
	expectText(t, f.read(), patch)
	must(t, f.editor.Edit(entry, func(_, _ map[string]any) map[string]any {
		return map[string]any{"label": "ok"}
	}))
	expectText(t, f.read(), patch+"- id: added\n  name: cordis:probe\n  config:\n    label: ok\n")
}
