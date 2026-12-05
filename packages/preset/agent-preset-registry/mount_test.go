// Port of DSH packages/preset/agent-preset-registry/tests/mount.spec.ts,
// tests/composition-inventory.spec.ts, tests/display.spec.ts and
// tests/session.spec.ts.

package agentpresetregistry

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestActiveModulesKeepOrderAndSkipInactiveDisabledAndGroupRows(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	noop := func(name string, inject ...string) registry.Factory {
		return func() cordis.Plugin { return &funcPlugin{name: name, inject: inject} }
	}
	ld, _, err := loader.Start(root, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"first": noop("first"), "last": noop("last"), "group": loader.NewGroup,
			"waiting": noop("waiting", "unavailableForInspection"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	must(0, ld.Root.Update([]any{
		map[string]any{"id": "first", "name": "cordis:first"},
		map[string]any{"id": "group", "name": "cordis:group", "group": true, "config": []any{}},
		map[string]any{"id": "disabled", "name": "cordis:last", "disabled": true},
		map[string]any{"id": "waiting", "name": "cordis:waiting"},
		map[string]any{"id": "missing", "name": "cordis:unavailableForInspection"},
		map[string]any{"id": "last", "name": "cordis:last"},
	}))
	eq(t, ActiveCompositionModules(ld.EntryTree), []CompositionModule{
		{ModuleName: "cordis:first", UseHostBase: true},
		{ModuleName: "cordis:last", UseHostBase: true},
	})
}

// aggregateError is DSH's AggregateError: a message beside member errors.
type aggregateError struct {
	message string
	errors  []error
}

func (e *aggregateError) Error() string   { return e.message }
func (e *aggregateError) Unwrap() []error { return e.errors }

// wrapped is an Error with a cause (`new Error(message, { cause })`).
type wrapped struct {
	message string
	cause   error
}

func (e *wrapped) Error() string { return e.message }
func (e *wrapped) Unwrap() error { return e.cause }

func TestPreservesIndividualCausesOfImportAndPluginFailures(t *testing.T) {
	h := newHarness(t, nil)
	h.loader.Builtins["stringFailure"] = fixture(&funcPlugin{name: "string", activate: func(cordis.Context, cordis.Value) error {
		return errors.New("string rejection")
	}})
	h.loader.Builtins["aggregateFailure"] = fixture(&funcPlugin{name: "aggregate", activate: func(cordis.Context, cordis.Value) error {
		return &aggregateError{"aggregate rejection", []error{
			errors.New("first member"),
			&wrapped{"wrapped member", &aggregateError{"nested aggregate", []error{errors.New("nested member")}}},
		}}
	}})
	must(0, h.loader.Root.Update([]any{
		map[string]any{"id": "missing", "name": "cordis:missingBuiltin"},
		map[string]any{"id": "disabled", "name": "cordis:missingBuiltin", "disabled": true},
		map[string]any{"id": "string", "name": "cordis:stringFailure"},
		map[string]any{"id": "aggregate", "name": "cordis:aggregateFailure"},
	}))
	eq(t, AuditRows(h.loader.EntryTree), RowAudit{Failed: []string{
		"missing (cordis:missingBuiltin): never started",
		"string (cordis:stringFailure): string rejection",
		"aggregate (cordis:aggregateFailure): aggregate rejection\n- first member\n- wrapped member\n  - nested member",
	}, Pending: []string{}})
	_, err := MountPreset(h.root, h.loader, nil, "", "unscoped", []any{})
	wantErr(t, err, "requires a scope")
}

func TestDetachedTreeDoesNotReplaceDeclaringEntrySubtree(t *testing.T) {
	h := newHarness(t, nil)
	var scopes []*scope.Scope
	var failure error
	h.loader.Builtins["parent"] = fixture(&funcPlugin{name: "parent", inject: []string{"loader"}, activate: func(owner cordis.Context, _ cordis.Value) error {
		var entry *loader.Entry
		for _, candidate := range h.loader.Entries() {
			if f := candidate.Fiber(); f != nil && f.ID() == owner.Fiber().ID() {
				entry = candidate
			}
		}
		if entry == nil {
			failure = errors.New("no owning entry")
			return nil
		}
		previous := entry.Subtree()
		s := must(scope.CreateScope(owner, new(int), nil))
		scopes = append(scopes, s)
		mount, err := MountPreset(s.Ctx, h.loader, entry, "", "owned", []any{map[string]any{"id": "child", "name": "missing", "disabled": true}})
		if err != nil {
			failure = err
			return nil
		}
		ids := []string{}
		for _, e := range mount.Tree.Entries() {
			ids = append(ids, e.ID())
		}
		if fmt.Sprint(ids) != "[parent:child]" {
			failure = fmt.Errorf("ids %v", ids)
		} else if id := *MountedCompositionRows(mount.Tree)[0].EntryID; id != "child" {
			failure = fmt.Errorf("entryId %q", id)
		} else if entry.Subtree() != previous {
			failure = errors.New("the declaring entry adopted the preset tree")
		}
		for _, e := range h.loader.Entries() {
			if e.ID() == "parent:child" {
				failure = errors.New("the Loader lists the preset row")
			}
		}
		return nil
	}})
	must(0, h.loader.Root.Update([]any{map[string]any{"id": "parent", "name": "cordis:parent"}}))
	if failure != nil {
		t.Fatal(failure)
	}
	eq(t, AuditRows(h.loader.EntryTree), RowAudit{Failed: []string{}, Pending: []string{}})
	eq(t, len(scopes), 1)
	for _, s := range scopes {
		must(0, s.Dispose())
	}
}

func TestReportsGroupedAndConditionalRowsFromActivatedTree(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "standard", Plugins: []any{map[string]any{
		"name": "cordis:group", "group": true, "config": []any{
			map[string]any{"id": "off", "name": "missing", "disabled": loader.JsExpr{Expr: "true"}},
		},
	}}})
	composition := h.presets.CompositionInventory()[0]
	eq(t, composition.Rows, []AgentPresetCompositionRow{{EntryID: strp("off"), ModuleName: "missing", Enabled: RowDisabled, Condition: strp("true")}})
}

// --- composition-inventory.spec.ts ---

func TestDefinitionCompositionReportsConditionsWithAncestorEnablement(t *testing.T) {
	js := func(code string) loader.JsExpr { return loader.JsExpr{Expr: code} }
	env := loader.Env{}
	rows, _, broken := DefinitionComposition([]any{
		map[string]any{"name": "enabled", "id": "enabled-id"},
		map[string]any{"name": "off", "disabled": true},
		map[string]any{"name": "on", "disabled": js("false")},
		map[string]any{"name": "conditional", "disabled": js("unknownVariable")},
		map[string]any{"name": "group", "group": true, "disabled": js("unknownVariable"), "config": []any{
			map[string]any{"name": "child"}, map[string]any{"name": "disabled-child", "disabled": true},
		}},
		map[string]any{"name": "off-group", "group": true, "disabled": true, "config": []any{map[string]any{"name": "buried"}}},
	}, func(expression string) (any, error) { return loader.Evaluate(&env, expression) })
	if broken {
		t.Fatal("broken")
	}
	got, _ := json.Marshal(rows)
	eq(t, string(got), `[{"entryId":"enabled-id","moduleName":"enabled","enabled":true},`+
		`{"entryId":null,"moduleName":"off","enabled":false},`+
		`{"entryId":null,"moduleName":"on","enabled":true,"condition":"false"},`+
		`{"entryId":null,"moduleName":"conditional","enabled":"conditional","condition":"unknownVariable"},`+
		`{"entryId":null,"moduleName":"child","enabled":"conditional"},`+
		`{"entryId":null,"moduleName":"disabled-child","enabled":false},`+
		`{"entryId":null,"moduleName":"buried","enabled":false}]`)
	if _, _, broken := DefinitionComposition([]any{map[string]any{"group": true}}, func(string) (any, error) { return false, nil }); !broken {
		t.Fatal("a nameless row was accepted")
	}
}

// --- display.spec.ts ---

func TestPresetDisplayText(t *testing.T) {
	tr := func(key BuiltInPresetCopyKey) string { return "t:" + string(key) }
	eq(t, PresetDisplayTextFor(PresetDisplaySource{ID: "standard"}, tr),
		PresetDisplayText{Name: "t:presetStandardName", Description: strp("t:presetStandardDescription")})
	eq(t, PresetDisplayTextFor(PresetDisplaySource{ID: "mine", Name: strp("我的模式"), Description: strp("自述")}, tr),
		PresetDisplayText{Name: "我的模式", Description: strp("自述")})
	eq(t, PresetDisplayTextFor(PresetDisplaySource{ID: "future"}, tr), PresetDisplayText{Name: "future"})
	eq(t, PresetDisplayTextFor(PresetDisplaySource{ID: "bare"}, tr), PresetDisplayText{Name: "bare"})
}

// --- session.spec.ts ---

func selectedEvent(agentPreset string, seq int) session.SessionEvent {
	return session.SessionEvent{Type: SelectedEventType, Seq: session.SessionSeq(seq), Time: int64(seq), Data: sf.NewObject("agentPreset", agentPreset)}
}

func TestProjectionStartsFromHeaderAndKeepsLatestSelection(t *testing.T) {
	definition := AgentPresetProjectionDefinition()
	eq(t, *definition.Init(session.SessionHeader{AgentPreset: "standard"}, 0), "standard")
	if definition.Init(session.SessionHeader{}, 0) != nil {
		t.Fatal("a header without a preset started from one")
	}
	state := definition.Init(session.SessionHeader{AgentPreset: "standard"}, 0)
	state = definition.Apply(state, selectedEvent("minimal", 0))
	before := state
	state = definition.Apply(state, session.SessionEvent{Type: session.EventTurnEnd, Seq: 1, Time: 1, Data: sf.NewObject("turn", float64(1), "reason", sf.NewObject("kind", "completed"))})
	if state != before {
		t.Fatal("an unrelated event changed the state")
	}
	state = definition.Apply(state, selectedEvent("cordis", 2))
	eq(t, definition.Wire.View(state), "cordis")
	raw, _ := json.Marshal(definition.Wire.View(state))
	eq(t, *must(definition.StateSchema(raw)), "cordis")
	if must(definition.StateSchema(json.RawMessage(`null`))) != nil {
		t.Fatal("null did not parse as no preset")
	}
}

// Go-only: the entry-list YAML uses Include's options (single quotes, no
// folding) and Loader key order.
func TestStringifyEntryYAMLDialect(t *testing.T) {
	long := "process.getBuiltinModule('node:path').join(process.getBuiltinModule('node:path').dirname(process.getBuiltinModule('node:module').createRequire(baseUrl).resolve('@deepseek-ai/dsh-agent-preset/package.json')), 'skills')"
	got := stringifyEntryYAML([]any{
		map[string]any{"config": map[string]any{"prefix": "You are a coding agent powered by the {{model}} model."}, "name": "@deepseek-ai/dsh-persona", "id": "persona"},
		map[string]any{"id": "planning", "name": "cordis:group", "group": true, "isolate": map[string]any{"planMode": true}, "config": []any{
			map[string]any{"id": "skills", "name": "@deepseek-ai/dsh-skill-filesystem", "config": map[string]any{"customSkillDirs": []any{loader.JsExpr{Expr: long}}}},
		}},
	})
	want := "- id: persona\n  name: '@deepseek-ai/dsh-persona'\n  config:\n    prefix: You are a coding agent powered by the {{model}} model.\n" +
		"- id: planning\n  name: cordis:group\n  group: true\n  isolate:\n    planMode: true\n  config:\n" +
		"    - id: skills\n      name: '@deepseek-ai/dsh-skill-filesystem'\n      config:\n        customSkillDirs:\n          - !!js " + long + "\n"
	eq(t, got, want)
	eq(t, stringifyEntryYAML([]any{}), "[]\n")
}

func TestSelectionsForOneAgentRunInArrivalOrder(t *testing.T) {
	r := &AgentPresetRegistry{switches: map[session.SessionID]*switchLock{}}
	release := r.lockSwitch("agent")
	order := make(chan int, 16)
	for i := 0; i < 16; i++ {
		r.mu.Lock()
		before := r.switches["agent"].tail
		r.mu.Unlock()
		go func(i int) {
			unlock := r.lockSwitch("agent")
			order <- i
			unlock()
		}(i)
		// Wait until this selection has queued behind the previous one.
		for {
			r.mu.Lock()
			queued := r.switches["agent"].tail != before
			r.mu.Unlock()
			if queued {
				break
			}
			runtime.Gosched()
		}
	}
	release()
	for want := 0; want < 16; want++ {
		if got := <-order; got != want {
			t.Fatalf("selection %d ran in position %d", got, want)
		}
	}
	// The last selection releases right after it reports.
	for {
		r.mu.Lock()
		left := len(r.switches)
		r.mu.Unlock()
		if left == 0 {
			return
		}
		runtime.Gosched()
	}
}

// --- mount.spec.ts: profile compatibility and bundle selection ---

// profileMountFixture is one temporary profile tree plus its mounted results.
type profileMountFixture struct {
	t           *testing.T
	dir         string
	profileDir  string
	activations int
}

// writeProfileJSON writes one JSON document.
func writeProfileJSON(t *testing.T, target string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeProfileFile writes one text file.
func writeProfileFile(t *testing.T, target, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// moduleURL is `pathToFileURL(path).href`.
func moduleURL(target string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(target)}).String()
}

// mountResult is what one mount is judged on.
type mountResult struct {
	rows   []AgentPresetCompositionRow
	failed []string
}

// TestMountsAProfileDeniedRowDisabledAndActiveOnceExempted mirrors DSH "mounts
// a profile-denied row disabled and the same row active once exempted": the
// compatibility admission reads the profile's compatibility file, denies the
// conflicting row before its module is imported, and admits it once the exact
// plugin/runtime exemption exists.
func TestMountsAProfileDeniedRowDisabledAndActiveOnceExempted(t *testing.T) {
	h := newHarness(t, nil)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		dir = t.TempDir()
	}
	pluginDir := filepath.Join(dir, "plugin")
	writeProfileJSON(t, filepath.Join(pluginDir, "package.json"), map[string]any{
		"name": "incompatible-preset-plugin", "version": "1.0.0", "type": "module", "main": "index.mjs",
		"peerDependencies": map[string]any{"@deepseek-ai/dsh": "<0.0.0"},
	})
	writeProfileFile(t, filepath.Join(pluginDir, "index.mjs"), "export function apply() {}\n")
	profileDir := filepath.Join(dir, "profile")
	compatibility := filepath.Join(profileDir, "compatibility.json")
	writeProfileFile(t, compatibility, "{}\n")
	if _, err := h.root.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{
		Name: "test", Dir: profileDir, PatchPath: filepath.Join(profileDir, appboot.ProfilePatchFilename),
		Home: dir, Cwd: dir, InstallAnchor: filepath.Join(dir, "package.json"),
	}); err != nil {
		t.Fatal(err)
	}
	name := moduleURL(filepath.Join(pluginDir, "index.mjs"))
	h.lookups[name] = fixture(&funcPlugin{name: "incompatible-preset-plugin",
		activate: func(cordis.Context, cordis.Value) error { h.activations++; return nil }})

	results := []mountResult{}
	loadedWhileDenied := []int{}
	var failure error
	h.loader.Builtins["parent"] = fixture(&funcPlugin{name: "parent", inject: []string{"loader"},
		activate: func(owner cordis.Context, _ cordis.Value) error {
			rows := []any{map[string]any{"id": "row", "name": name}}
			deniedScope := must(scope.CreateScope(owner, new(int), nil))
			denied, err := MountPreset(deniedScope.Ctx, h.loader, nil, dir, "denied", rows)
			if err != nil {
				failure = err
				return nil
			}
			results = append(results, mountResult{MountedCompositionRows(denied.Tree), AuditRows(denied.Tree).Failed})
			loadedWhileDenied = append(loadedWhileDenied, h.activations)
			writeProfileJSON(t, compatibility, map[string]any{
				"incompatible-preset-plugin@1.0.0": []any{appboot.DshRuntimeVersion},
			})
			exemptedScope := must(scope.CreateScope(owner, new(int), nil))
			exempted, err := MountPreset(exemptedScope.Ctx, h.loader, nil, dir, "exempted", rows)
			if err != nil {
				failure = err
				return nil
			}
			results = append(results, mountResult{MountedCompositionRows(exempted.Tree), AuditRows(exempted.Tree).Failed})
			return nil
		}})
	must(0, h.loader.Root.Update([]any{map[string]any{"id": "parent", "name": "cordis:parent"}}))
	if failure != nil {
		t.Fatal(failure)
	}
	if len(results) != 2 {
		t.Fatalf("mounts = %+v", results)
	}
	if len(results[0].rows) != 1 || results[0].rows[0].EntryID == nil || *results[0].rows[0].EntryID != "row" ||
		results[0].rows[0].ModuleName != name || results[0].rows[0].Enabled != RowDisabled ||
		len(results[0].failed) != 0 {
		t.Fatalf("denied mount = %+v", results[0])
	}
	if len(loadedWhileDenied) != 1 || loadedWhileDenied[0] != 0 {
		t.Fatalf("the denied row's module ran: %v", loadedWhileDenied)
	}
	if len(results[1].rows) != 1 || results[1].rows[0].Enabled != RowEnabled || len(results[1].failed) != 0 {
		t.Fatalf("exempted mount = %+v", results[1])
	}
	if h.activations != 1 {
		t.Fatalf("activations = %d", h.activations)
	}
}

// TestMountsARowFromThePackageItsBundleSelects mirrors DSH "mounts a row that a
// bundle lists in its preset from the package that bundle selects": the
// admission reads the manifest of the package the profile's package service
// selects, so a bundle-selected compatible copy admits the row while the
// profile's own incompatible copy denies it.
//
// Deviation: the DSH case observes which copy's module ran. This build imports
// no JavaScript, so the port asserts the selected package's directory and the
// decision (PARITY.md).
func TestMountsARowFromThePackageItsBundleSelects(t *testing.T) {
	h := newHarness(t, nil)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		dir = t.TempDir()
	}
	install := filepath.Join(dir, "install", "node_modules")
	profileDir := filepath.Join(dir, "profiles", "web")
	writeProfileJSON(t, filepath.Join(install, "base", "package.json"), map[string]any{
		"name": "base", "version": "1.0.0", "dependencies": map[string]any{"schedule": "*"},
	})
	writeProfileJSON(t, filepath.Join(install, "schedule", "package.json"), map[string]any{
		"name": "schedule", "version": "1.0.0", "main": "index.js",
	})
	writeProfileJSON(t, filepath.Join(profileDir, "node_modules", "schedule", "package.json"), map[string]any{
		"name": "schedule", "version": "1.0.0", "main": "index.js",
		"peerDependencies": map[string]any{"@deepseek-ai/dsh": "<0.0.0"},
	})
	writeProfileFile(t, filepath.Join(profileDir, "compatibility.json"), "{}\n")
	writeProfileJSON(t, filepath.Join(profileDir, "package.json"), map[string]any{
		"name": "dsh-profile-web", "private": true, "dsh": map[string]any{
			"profile": map[string]any{"bundles": []any{"base"}},
		},
	})
	if _, err := h.root.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{
		Name: "web", Dir: profileDir, PatchPath: filepath.Join(profileDir, appboot.ProfilePatchFilename),
		Home: dir, Cwd: dir, InstallAnchor: filepath.Join(dir, "install", "package.json"),
	}); err != nil {
		t.Fatal(err)
	}
	h.lookups["schedule"] = fixture(&funcPlugin{name: "schedule",
		activate: func(cordis.Context, cordis.Value) error { h.activations++; return nil }})

	results := []mountResult{}
	var failure error
	h.loader.Builtins["parent"] = fixture(&funcPlugin{name: "parent", inject: []string{"loader"},
		activate: func(owner cordis.Context, _ cordis.Value) error {
			rows := []any{map[string]any{"id": "schedule", "name": "schedule"}}
			// Without a package service the row resolves through Node's lookup
			// order from the profile, which finds the incompatible copy.
			plainScope := must(scope.CreateScope(owner, new(int), nil))
			plain, err := MountPreset(plainScope.Ctx, h.loader, nil, profileDir, "plain", rows)
			if err != nil {
				failure = err
				return nil
			}
			results = append(results, mountResult{MountedCompositionRows(plain.Tree), AuditRows(plain.Tree).Failed})
			// The bundle that lists the row selects its own copy.
			packages := appboot.NewPluginPackages(profileDir, appboot.ProfileOptions{})
			packages.SelectBundle(appboot.PluginPackageSelection{
				Bundle: "base", Dir: filepath.Join(install, "base"), Packages: []string{"schedule"},
			})
			if _, err := h.root.Provide(appboot.PluginPackagesKey, packages); err != nil {
				failure = err
				return nil
			}
			selectedScope := must(scope.CreateScope(owner, new(int), nil))
			selected, err := MountPreset(selectedScope.Ctx, h.loader, nil, profileDir, "selected", rows)
			if err != nil {
				failure = err
				return nil
			}
			results = append(results, mountResult{MountedCompositionRows(selected.Tree), AuditRows(selected.Tree).Failed})
			return nil
		}})
	must(0, h.loader.Root.Update([]any{map[string]any{"id": "parent", "name": "cordis:parent"}}))
	if failure != nil {
		t.Fatal(failure)
	}
	if len(results) != 2 {
		t.Fatalf("mounts = %+v", results)
	}
	if len(results[0].rows) != 1 || results[0].rows[0].Enabled != RowDisabled {
		t.Fatalf("profile copy admitted: %+v", results[0])
	}
	if len(results[1].rows) != 1 || results[1].rows[0].Enabled != RowEnabled || len(results[1].failed) != 0 {
		t.Fatalf("bundle-selected copy denied: %+v", results[1])
	}
	if h.activations != 1 {
		t.Fatalf("activations = %d", h.activations)
	}
	packages, _ := h.root.Get(appboot.PluginPackagesKey)
	if packages == nil {
		t.Fatal("no package service")
	}
	pkg, ok := packages.PackageOf("schedule", moduleURL(profileDir)+"/")
	if !ok || pkg.Dir != filepath.Join(install, "schedule") {
		t.Fatalf("selected package = %+v (%v)", pkg, ok)
	}
}
