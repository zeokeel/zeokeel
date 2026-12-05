// Port of DSH packages/interaction/permission-presets/tests/permission-presets.spec.ts
// (and the catalog cases of tests/resources.host.spec.ts), plus a Gateway
// end-to-end test. The DSH `agents.create({ seed })` path is driven as a
// store-created Session registered as a stub Agent (agenttest), which fires
// the same `agent/created` serial event.

package permissionpresets

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// fakeShell is the spec's `ctx.shell` stand-in: only sandboxMode is read.
type fakeShell struct{ mode sandbox.SandboxMode }

func (f fakeShell) SandboxMode() sandbox.SandboxMode { return f.mode }
func (fakeShell) Resolve(shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return shell.ShellExecSpec{}, errors.New("permission tests do not execute bash")
}
func (fakeShell) Execute(shell.ShellExecSpec) (shell.ShellExecution, error) {
	return nil, errors.New("permission tests do not execute bash")
}

type shellPlugin struct{ mode sandbox.SandboxMode }

func (shellPlugin) Name() string { return "test-shell" }
func (p shellPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(shell.Key, shell.ShellExecutor(fakeShell{p.mode}))
	return err
}

type options struct {
	config         cordis.Value
	bashDefault    sandbox.SandboxMode
	approval       string
	noProjection   bool
	beforePresets  func(h *harness)
	expectActivate bool
}

type harness struct {
	t        *testing.T
	root     cordis.Context
	sessions *session.SessionStore
	agents   *coreagent.AgentRegistry
	presets  *PermissionPresetService
	fiber    *cordis.Fiber
}

func plugin(t *testing.T, root cordis.Context, p cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", p.Name(), err)
	}
	return fiber
}

func compose(t *testing.T, o options) (*harness, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &harness{t: t, root: root}
	plugin(t, root, session.Plugin{}, nil)
	if !o.noProjection {
		plugin(t, root, sessionprojection.Plugin{}, nil)
	}
	plugin(t, root, &coreagent.Plugin{}, nil)
	mode := o.bashDefault
	if mode == "none" {
		mode = ""
	} else if mode == "" {
		mode = sandbox.ModeWorkspaceWrite
	}
	plugin(t, root, shellPlugin{mode}, nil)
	approval := map[string]any{}
	if o.approval != "" {
		approval["policy"] = o.approval
	}
	if !o.noProjection {
		plugin(t, root, &userapproval.Plugin{}, approval)
	}
	h.sessions, _ = root.Get(session.Key)
	h.agents, _ = root.Get(coreagent.Key)
	if o.beforePresets != nil {
		o.beforePresets(h)
	}
	config := cordis.Value(map[string]any{})
	if o.config != nil {
		config = o.config
	}
	fiber, err := root.Plugin(&Plugin{}, config)
	if err == nil && fiber.State() == cordis.Failed {
		err = fiber.Error()
	}
	h.fiber = fiber
	h.presets, _ = root.Get(Key)
	return h, err
}

func mounted(t *testing.T, o options) *harness {
	t.Helper()
	h, err := compose(t, o)
	if err != nil {
		t.Fatal(err)
	}
	if h.presets == nil {
		t.Fatal("permissionPresets not provided")
	}
	return h
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func fresh(t *testing.T, id string) *session.Session {
	return must(session.NewSession(session.SessionID(id), nil, nil, nil, nil))
}

func typesData(s *session.Session) [][2]string {
	var out [][2]string
	for _, event := range s.SnapshotEvents(0, -1) {
		out = append(out, [2]string{event.Type, string(must(sf.MarshalJS(event.Data)))})
	}
	return out
}

func types(s *session.Session) []string {
	var out []string
	for _, event := range s.SnapshotEvents(0, -1) {
		out = append(out, event.Type)
	}
	return out
}

func (h *harness) current(s *session.Session) string {
	return must(h.presets.Current(s))
}

func (h *harness) set(s *session.Session, name string) {
	h.t.Helper()
	if err := h.presets.Set(s, name); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) mountAuto(admit func() error) *cordis.Fiber {
	h.t.Helper()
	return plugin(h.t, h.root, autoPlugin{admit}, nil)
}

type autoPlugin struct{ admit func() error }

func (autoPlugin) Name() string     { return "test-auto" }
func (autoPlugin) Inject() []string { return []string{ServiceName} }
func (p autoPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	presets, _ := ctx.Get(Key)
	_, err := presets.RegisterAuto(ctx, p.admit)
	return err
}

// create is DSH `agents.create({ sessionId, seed })`: a live Session plus
// the `agent/created` announcement.
func (h *harness) create(id string, seed []session.SessionEvent) (*session.Session, error) {
	var options *session.CreateSessionOptions
	if seed != nil {
		options = &session.CreateSessionOptions{Seed: seed}
	}
	s, err := h.sessions.Create(h.root, session.SessionID(id), options)
	if err != nil {
		return nil, err
	}
	if _, err := h.agents.Register(h.root, agenttest.WithSession(h.root, s)); err != nil {
		return nil, err
	}
	return s, nil
}

func (h *harness) setDefault(value string) {
	v := must(cosmokit.CreateVolatile(value))
	if h.presets.defaultValue == nil {
		h.t.Fatal("defaultPreset is not volatile")
	}
	cosmokit.UpdateVolatile(h.presets.defaultValue, v)
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func errMatch(t *testing.T, err error, fragment string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("want error containing %q, got %v", fragment, err)
	}
}

// threePresets is one config value whose table declares `read-only`,
// `workspace-write`, `danger-full-access`, in the order the DSH spec's object
// literal declares them (own-key order, D12).
func threePresets() cordis.Value {
	return sf.NewObject("presets", sf.NewObject(
		"read-only", sf.NewObject("sandbox", "read-only", "approval", "ask"),
		"workspace-write", sf.NewObject("sandbox", "workspace-write", "approval", "ask"),
		"danger-full-access", sf.NewObject("sandbox", "danger-full-access", "approval", "never"),
	))
}

func TestFoldsLatestPresetSelection(t *testing.T) {
	h := mounted(t, options{})
	s := fresh(t, "sess-fold")
	state := func() *PermissionProjectionState { return h.presets.handle.StateOf(s) }
	if state().Preset != nil {
		t.Fatal(state())
	}
	must(s.Append(EventPreset, PresetData{"danger-full-access"}, nil))
	must(s.Append(EventPreset, PresetData{"workspace-write"}, nil))
	if *state().Preset != "workspace-write" {
		t.Fatal(*state().Preset)
	}
	must(s.Append("sandbox/mode", map[string]any{"mode": "read-only"}, nil))
	if *state().Preset != "workspace-write" {
		t.Fatal(*state().Preset)
	}
	seeded := must(session.NewSession("sess-fold-seeded", []session.SessionEvent{}, nil, nil, nil))
	if !h.presets.handle.StateOf(seeded).Seeded {
		t.Fatal("not seeded")
	}
}

func TestDoesNotActivateWithoutProjections(t *testing.T) {
	h, _ := compose(t, options{noProjection: true})
	if h.presets != nil {
		t.Fatal("activated")
	}
}

func TestAdvertisesTableAndResolves(t *testing.T) {
	h := mounted(t, options{})
	eq(t, h.presets.Names(), []string{"workspace-write", "danger-full-access"})
	spec := must(h.presets.Resolve("danger-full-access"))
	if spec.Sandbox != "danger-full-access" || spec.Approval != "never" {
		t.Fatal(spec)
	}
	_, err := h.presets.Resolve("plan")
	errMatch(t, err, `unknown preset "plan"`)
}

func TestAutoIsEffectScoped(t *testing.T) {
	h := mounted(t, options{})
	changes := 0
	must(h.root.On(EventCatalogChanged, func([]cordis.Value) cordis.EventResult { changes++; return cordis.Continue() }))
	fiber := h.mountAuto(func() error { return nil })
	eq(t, h.presets.Names(), []string{"workspace-write", "danger-full-access", AUTO_PRESET})
	eq(t, must(h.presets.Resolve(AUTO_PRESET)), PresetSpec{Sandbox: "danger-full-access", Approval: "ask"})
	eq(t, must(h.presets.OptionOf(AUTO_PRESET)), PresetOption{Value: AUTO_PRESET, Name: AUTO_PRESET})
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	eq(t, h.presets.Names(), []string{"workspace-write", "danger-full-access"})
	_, err := h.presets.Resolve(AUTO_PRESET)
	errMatch(t, err, `unknown preset "auto"`)
	if changes != 2 {
		t.Fatal(changes)
	}
}

func TestRejectsDuplicateAuto(t *testing.T) {
	h := mounted(t, options{})
	must(h.presets.RegisterAuto(h.root, func() error { return nil }))
	_, err := h.presets.RegisterAuto(h.root, func() error { return nil })
	errMatch(t, err, "already registered")
}

func TestAutoAdmissionRunsBeforeEveryWrite(t *testing.T) {
	h := mounted(t, options{})
	admissions := 0
	h.mountAuto(func() error { admissions++; return nil })
	s := fresh(t, "sess-auto-admit")
	h.set(s, AUTO_PRESET)
	if admissions != 1 {
		t.Fatal(admissions)
	}
	eq(t, typesData(s), [][2]string{{"permission/preset", `{"preset":"auto"}`}, {"sandbox/mode", `{"mode":"danger-full-access"}`}})
	if h.current(s) != AUTO_PRESET {
		t.Fatal(h.current(s))
	}
	h.set(s, AUTO_PRESET)
	if admissions != 2 || len(types(s)) != 2 {
		t.Fatal(admissions, types(s))
	}
}

func TestRejectedAdmissionLeavesSessionUntouched(t *testing.T) {
	h := mounted(t, options{})
	h.mountAuto(func() error { return errors.New("auto review is closing") })
	s := fresh(t, "sess-auto-closed")
	errMatch(t, h.presets.Set(s, AUTO_PRESET), "closing")
	if len(types(s)) != 0 {
		t.Fatal(types(s))
	}
}

func TestSwitchesBetweenAutoAndFullAccess(t *testing.T) {
	h := mounted(t, options{config: threePresets()})
	h.mountAuto(func() error { return nil })
	s := fresh(t, "shared-bundle-switch")
	h.set(s, AUTO_PRESET)
	base := len(types(s))
	h.set(s, "danger-full-access")
	eq(t, typesData(s)[base:], [][2]string{{"permission/preset", `{"preset":"danger-full-access"}`}, {"approval/policy", `{"policy":"never"}`}})
	if h.current(s) != "danger-full-access" {
		t.Fatal(h.current(s))
	}
	h.set(s, AUTO_PRESET)
	eq(t, typesData(s)[base+2:], [][2]string{{"permission/preset", `{"preset":"auto"}`}, {"approval/policy", `{"policy":"ask"}`}})
	if h.current(s) != AUTO_PRESET {
		t.Fatal(h.current(s))
	}
	must(s.Append("approval/policy", map[string]any{"policy": "never"}, nil))
	if h.current(s) != AUTO_PRESET {
		t.Fatal(h.current(s))
	}
}

func TestCurrentDerivesFromEffectiveKnobs(t *testing.T) {
	h := mounted(t, options{})
	s := fresh(t, "sess-current")
	if h.current(s) != "workspace-write" {
		t.Fatal(h.current(s))
	}
	h.set(s, "danger-full-access")
	if h.current(s) != "danger-full-access" {
		t.Fatal(h.current(s))
	}
}

func TestUnmatchedKnobsDeriveCustom(t *testing.T) {
	h := mounted(t, options{})
	s := fresh(t, "sess-custom")
	must(s.Append("sandbox/mode", map[string]any{"mode": "read-only"}, nil))
	if h.current(s) != CUSTOM_PRESET {
		t.Fatal(h.current(s))
	}
	h.set(s, "danger-full-access")
	if h.current(s) != "danger-full-access" {
		t.Fatal(h.current(s))
	}
	_, err := h.presets.Resolve(CUSTOM_PRESET)
	errMatch(t, err, "unknown preset")
}

func TestExplicitDefaultWithCustomComposition(t *testing.T) {
	h := mounted(t, options{approval: "never", config: map[string]any{"defaultPreset": "workspace-write"}})
	if h.current(fresh(t, "sess-defaults-custom")) != CUSTOM_PRESET {
		t.Fatal("not custom")
	}
}

func TestFoldBreaksBundleTies(t *testing.T) {
	// The DSH spec declares this table as an object literal in this order; two
	// entries share a bundle, so the table's order decides which one a stored
	// selection folds to.
	h := mounted(t, options{config: sf.NewObject("presets", sf.NewObject(
		"workspace-write", sf.NewObject("sandbox", "workspace-write", "approval", "ask"),
		"agentish", sf.NewObject("sandbox", "workspace-write", "approval", "ask"),
		"danger-full-access", sf.NewObject("sandbox", "danger-full-access", "approval", "never"),
	))})
	eq(t, h.presets.Names(), []string{"workspace-write", "agentish", "danger-full-access"})
	s := fresh(t, "sess-tie")
	h.set(s, "agentish")
	if h.current(s) != "agentish" {
		t.Fatal(h.current(s))
	}
	must(s.Append("approval/policy", map[string]any{"policy": "never"}, nil))
	must(s.Append("sandbox/mode", map[string]any{"mode": "danger-full-access"}, nil))
	if h.current(s) != "danger-full-access" {
		t.Fatal(h.current(s))
	}
}

func TestSetWritesThrough(t *testing.T) {
	h := mounted(t, options{})
	s := fresh(t, "sess-set")
	h.set(s, "danger-full-access")
	eq(t, typesData(s), [][2]string{
		{"permission/preset", `{"preset":"danger-full-access"}`},
		{"sandbox/mode", `{"mode":"danger-full-access"}`},
		{"approval/policy", `{"policy":"never"}`},
	})
}

func TestSetCurrentIsNoop(t *testing.T) {
	h := mounted(t, options{})
	s := fresh(t, "sess-noop")
	h.set(s, "workspace-write")
	if len(types(s)) != 0 {
		t.Fatal(types(s))
	}
}

func TestReassertFromDriftRepairsKnob(t *testing.T) {
	h := mounted(t, options{})
	s := fresh(t, "sess-drift")
	h.set(s, "danger-full-access")
	must(s.Append("sandbox/mode", map[string]any{"mode": "read-only"}, nil))
	h.set(s, "danger-full-access")
	eq(t, typesData(s)[4:], [][2]string{{"permission/preset", `{"preset":"danger-full-access"}`}, {"sandbox/mode", `{"mode":"danger-full-access"}`}})
}

func TestRejectsUnconfinedExecutor(t *testing.T) {
	_, err := compose(t, options{bashDefault: "none"})
	errMatch(t, err, "does not confine")
}

func TestOptionOf(t *testing.T) {
	h := mounted(t, options{})
	description := "Full file access without approval prompts."
	eq(t, must(h.presets.OptionOf("danger-full-access")), PresetOption{Value: "danger-full-access", Name: "danger-full-access", Description: &description})
	custom := "Current sandbox and approval settings do not match a preset."
	eq(t, must(h.presets.OptionOf("custom")), PresetOption{Value: "custom", Name: "Custom", Description: &custom})
	bare := mounted(t, options{config: map[string]any{"presets": map[string]any{"plain": map[string]any{"sandbox": "workspace-write", "approval": "ask"}}}})
	eq(t, must(bare.presets.OptionOf("plain")), PresetOption{Value: "plain", Name: "plain"})
	_, err := h.presets.OptionOf("plan")
	errMatch(t, err, "unknown preset")
}

func TestReservedNames(t *testing.T) {
	_, err := compose(t, options{config: map[string]any{"presets": map[string]any{"custom": map[string]any{"sandbox": "read-only", "approval": "ask"}}}})
	errMatch(t, err, "reserved for the derived not-a-preset state")
	_, err = compose(t, options{config: map[string]any{"presets": map[string]any{"auto": map[string]any{"sandbox": "danger-full-access", "approval": "never"}}}})
	errMatch(t, err, `"auto" is reserved`)
}

func TestRequiresExplicitDefault(t *testing.T) {
	_, err := compose(t, options{approval: "never"})
	errMatch(t, err, "configure defaultPreset explicitly")
}

func seedOf(t *testing.T, id string, events ...[2]any) []session.SessionEvent {
	s := fresh(t, id)
	for _, e := range events {
		must(s.Append(e[0].(string), e[1], nil))
	}
	return s.SnapshotEvents(0, -1)
}

func autoSeed(t *testing.T, id string) []session.SessionEvent {
	return seedOf(t, id,
		[2]any{"permission/preset", map[string]any{"preset": AUTO_PRESET}},
		[2]any{"sandbox/mode", map[string]any{"mode": "danger-full-access"}},
		[2]any{"approval/policy", map[string]any{"policy": "never"}})
}

func TestRejectsPersistedAutoWithoutIntegration(t *testing.T) {
	h := mounted(t, options{})
	_, err := h.create("auto-without-integration", autoSeed(t, "auto-source"))
	errMatch(t, err, `cannot restore preset "auto"`)
	if _, ok := h.agents.Get("auto-without-integration"); ok {
		t.Fatal("agent published")
	}
}

func TestAdmitsPersistedAuto(t *testing.T) {
	h := mounted(t, options{})
	admissions := 0
	h.mountAuto(func() error { admissions++; return nil })
	resumed := must(h.create("auto-with-integration", autoSeed(t, "auto-source-present")))
	if admissions != 1 || h.current(resumed) != AUTO_PRESET {
		t.Fatal(admissions, h.current(resumed))
	}
	count := 0
	for _, kind := range types(resumed) {
		if kind == EventPreset {
			count++
		}
	}
	if count != 1 {
		t.Fatal(types(resumed))
	}
}

func TestPinsCurrentSettingIntoEachNewSession(t *testing.T) {
	h := mounted(t, options{})
	var observed [][]string
	must(coreagent.OnCreated(h.root, func(_ context.Context, payload coreagent.CreatedPayload) error {
		observed = append(observed, types(payload.Agent.Session()))
		return nil
	}))
	first := must(h.create("first", nil))
	eq(t, observed, [][]string{{"permission/preset", "sandbox/mode", "approval/policy"}})
	eq(t, typesData(first), [][2]string{
		{"permission/preset", `{"preset":"workspace-write"}`},
		{"sandbox/mode", `{"mode":"workspace-write"}`},
		{"approval/policy", `{"policy":"ask"}`},
	})
	h.setDefault("danger-full-access")
	if must(h.presets.DefaultPreset()) != "danger-full-access" {
		t.Fatal("default not live")
	}
	second := must(h.create("second", nil))
	if h.current(first) != "workspace-write" || h.current(second) != "danger-full-access" {
		t.Fatal(h.current(first), h.current(second))
	}
	eq(t, types(second), []string{"permission/preset", "sandbox/mode", "approval/policy"})
}

func TestPreservesSeededLegacySession(t *testing.T) {
	h := mounted(t, options{})
	h.setDefault("danger-full-access")
	legacy := seedOf(t, "legacy-source",
		[2]any{"turn/start", map[string]any{"turn": 1}},
		[2]any{"turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}})
	resumed := must(h.create("legacy-resumed", legacy))
	if h.current(resumed) != "workspace-write" {
		t.Fatal(h.current(resumed))
	}
	all := types(resumed)
	eq(t, all[len(all)-3:], []string{"permission/preset", "sandbox/mode", "approval/policy"})
}

func TestPreservesDefaultsForEmptyStoredSession(t *testing.T) {
	h := mounted(t, options{})
	h.setDefault("danger-full-access")
	resumed := must(h.create("empty-resumed", []session.SessionEvent{}))
	if h.current(resumed) != "workspace-write" {
		t.Fatal(h.current(resumed))
	}
	eq(t, types(resumed), []string{"session/end-seed", "permission/preset", "sandbox/mode", "approval/policy"})
}

func TestPinsExistingSessionsOnRemount(t *testing.T) {
	var existing, knobs *session.Session
	h := mounted(t, options{beforePresets: func(h *harness) {
		existing = must(h.create("existing-before-permission", nil))
		knobs = must(h.create("existing-knobs", nil))
		must(knobs.Append("sandbox/mode", map[string]any{"mode": "read-only"}, nil))
		must(knobs.Append("approval/policy", map[string]any{"policy": "never"}, nil))
	}})
	eq(t, types(existing), []string{"permission/preset", "sandbox/mode", "approval/policy"})
	if h.current(existing) != "workspace-write" {
		t.Fatal(h.current(existing))
	}
	eq(t, types(knobs), []string{"sandbox/mode", "approval/policy"})
	if h.current(knobs) != CUSTOM_PRESET {
		t.Fatal(h.current(knobs))
	}
}

func TestFillsOnlyMissingLegacyFacts(t *testing.T) {
	h := mounted(t, options{})
	partial := seedOf(t, "partial-source",
		[2]any{"sandbox/mode", map[string]any{"mode": "workspace-write"}},
		[2]any{"approval/policy", map[string]any{"policy": "ask"}})
	resumed := must(h.create("partial-resumed", partial))
	all := typesData(resumed)
	eq(t, all[len(all)-1], [2]string{"permission/preset", `{"preset":"workspace-write"}`})

	custom := seedOf(t, "custom-source",
		[2]any{"sandbox/mode", map[string]any{"mode": "read-only"}},
		[2]any{"approval/policy", map[string]any{"policy": "never"}})
	unmatched := must(h.create("custom-resumed", custom))
	if h.current(unmatched) != CUSTOM_PRESET {
		t.Fatal(h.current(unmatched))
	}
	kinds := types(unmatched)
	if kinds[len(kinds)-1] != "session/end-seed" {
		t.Fatal(kinds)
	}
}

func TestStoredDefaultOutsideTableFails(t *testing.T) {
	h := mounted(t, options{})
	h.mountAuto(func() error { return nil })
	h.setDefault(AUTO_PRESET)
	_, err := h.presets.DefaultPreset()
	errMatch(t, err, "unknown default preset")
	h.setDefault("workspace-write")
	if must(h.presets.DefaultPreset()) != "workspace-write" {
		t.Fatal("not repaired")
	}
}

func code(err error) string {
	if remote := protocol.RemoteErrorOf(err); remote != nil {
		return remote.Code
	}
	return ""
}

func TestSetPreset(t *testing.T) {
	h := mounted(t, options{})
	s := must(h.create("set-preset-live", nil))
	eq(t, must(h.presets.SetPreset(PermissionPresetSetRequest{SessionID: s.ID(), Preset: "danger-full-access"})), PermissionSelection{CurrentValue: "danger-full-access"})
	all := typesData(s)
	eq(t, all[len(all)-1], [2]string{"approval/policy", `{"policy":"never"}`})
	for _, event := range all {
		if strings.Contains(event[1], "changed the approval policy") {
			t.Fatal("agent notice queued")
		}
	}

	same := must(h.create("set-preset-same", nil))
	before := len(types(same))
	eq(t, must(h.presets.SetPreset(PermissionPresetSetRequest{SessionID: same.ID(), Preset: "workspace-write"})), PermissionSelection{CurrentValue: "workspace-write"})
	if len(types(same)) != before {
		t.Fatal(types(same))
	}

	_, err := h.presets.SetPreset(PermissionPresetSetRequest{SessionID: same.ID(), Preset: "plan"})
	if code(err) != "gateway/bad-request" || len(types(same)) != before {
		t.Fatal(err)
	}
	_, err = h.presets.SetPreset(PermissionPresetSetRequest{SessionID: "set-preset-absent", Preset: "workspace-write"})
	if code(err) != "gateway/bad-request" {
		t.Fatal(err)
	}
}

func TestProjectionView(t *testing.T) {
	h := mounted(t, options{})
	s := must(h.create("view", nil))
	projections, _ := h.root.Get(sessionprojection.Key)
	snapshot := must(projections.Snapshot(s, sessionprojection.KeySelection(ProjectionKey)))
	eq(t, snapshot.Values[ProjectionKey], &PermissionSelection{CurrentValue: "workspace-write"})
}

// TestCatalogEndToEnd drives `permissionPresets/catalog` and
// `permissionPresets/set` through the real Gateway with the base bundle's
// table, and matches the DSH reference trace for an empty home.
func TestCatalogEndToEnd(t *testing.T) {
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: shellPlugin{sandbox.ModeWorkspaceWrite}},
		gatewaytest.Step{Plugin: &userapproval.Plugin{}, Config: map[string]any{"policy": "ask"}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: threePresets()},
	)
	status, body := host.Call(t, "permissionPresets/catalog", `{}`)
	want := gatewaytest.Value(`{"options":[{"value":"read-only","name":"read-only"},{"value":"workspace-write","name":"workspace-write"},{"value":"danger-full-access","name":"danger-full-access"}],"defaultOptions":[{"value":"read-only","name":"read-only"},{"value":"workspace-write","name":"workspace-write"},{"value":"danger-full-access","name":"danger-full-access"}],"defaultPreset":"workspace-write"}`)
	if status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
	sessions, _ := host.Root.Get(session.Key)
	must(sessions.Create(host.Root, "e2e-session", nil))
	status, body = host.Call(t, "permissionPresets/set", `{"request":{"sessionId":"e2e-session","preset":"read-only"}}`)
	if status != 200 || body != gatewaytest.Value(`{"currentValue":"read-only"}`) {
		t.Fatalf("%d %s", status, body)
	}
	_, body = host.Call(t, "permissionPresets/set", `{"request":{"sessionId":"e2e-session","preset":"plan"}}`)
	if !strings.Contains(body, `"gateway/bad-request"`) || !strings.Contains(body, `unknown preset \"plan\"`) {
		t.Fatal(body)
	}
}

// notingAgent records Inject (the approval switch notice).
type notingAgent struct {
	*agenttest.Stub
	injected []llm.Message
}

func (a *notingAgent) Inject(message llm.Message) error {
	a.injected = append(a.injected, message)
	return nil
}

// Port of tests/projection.spec.ts `/permission command`.
func TestPermissionCommand(t *testing.T) {
	h := mounted(t, options{beforePresets: func(h *harness) { plugin(t, h.root, &commands.Plugin{}, nil) }})
	runtime, _ := h.root.Get(commands.Key)
	s := must(h.sessions.Create(h.root, "command", nil))
	agent := &notingAgent{Stub: agenttest.WithSession(h.root, s)}
	must(h.agents.Register(h.root, agent))
	execute := func(line string) commands.CommandResult {
		t.Helper()
		return must(runtime.Execute(nil, agent, line, nil)).Result
	}
	text := func(r commands.CommandResult) string { return r.Kind + ":" + *r.Text }

	if got := text(execute("/permission")); got != "success:current preset workspace-write (available: workspace-write, danger-full-access)" {
		t.Fatal(got)
	}
	before := len(types(s))
	if got := text(execute("/permission yolo")); got != `error:unknown preset "yolo" (available: workspace-write, danger-full-access)` {
		t.Fatal(got)
	}
	for _, kind := range types(s)[before:] {
		if kind != "command/run" && kind != "command/done" {
			t.Fatal(types(s))
		}
	}
	if got := text(execute("/permission danger-full-access")); got != "success:preset danger-full-access" {
		t.Fatal(got)
	}
	if h.current(s) != "danger-full-access" || len(agent.injected) != 1 {
		t.Fatal(h.current(s), agent.injected)
	}
	notice := string(must(json.Marshal(agent.injected[0])))
	if !strings.Contains(notice, `The user changed the approval policy from \"ask the user for approval\" to \"never ask the user for approval\".`) {
		t.Fatal(notice)
	}

	h.mountAuto(func() error { return nil })
	if got := text(execute("/permission")); got != "success:current preset danger-full-access (available: workspace-write, danger-full-access, auto)" {
		t.Fatal(got)
	}
	if got := text(execute("/permission auto")); got != "success:preset auto" || h.current(s) != AUTO_PRESET {
		t.Fatal(got, h.current(s))
	}
}
