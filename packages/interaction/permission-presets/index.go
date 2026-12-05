// Port of DSH packages/interaction/permission-presets/src/index.ts.
//
// User-facing permission presets over the independent sandbox-mode and
// approval-policy knobs. A switch records the selected preset, then writes
// changed knobs through their canonical setters. Execution, prompt narration,
// and replay keep reading their knob folds. The preset event preserves user
// intent when two presets share a bundle. The Auto review integration may
// publish one fixed, current-session-only preset with a synchronous admission
// check; settings defaults remain limited to the configured table. The read
// side exposes a process catalog plus the current-value-only `permissions`
// Session projection; the write side ships as the `/permission` command and
// the `set` Remote.

package permissionpresets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH Context property (`ctx.permissionPresets`).
const ServiceName = "permissionPresets"

// Key resolves `ctx.permissionPresets`.
var Key = cordis.NewServiceKey[*PermissionPresetService](ServiceName)

// EventPreset is the `permission/preset` Session event: the selected preset
// as durable, log-only user intent. The knob events follow in the same turn
// and control execution.
const EventPreset = "permission/preset"

// PresetData is the `permission/preset` payload.
type PresetData struct {
	Preset string `json:"preset"`
}

// PresetSpec is one preset's sandbox/approval bundle and optional client
// presentation.
type PresetSpec struct {
	// Sandbox is the `sandbox/mode` value the preset writes through.
	Sandbox sandbox.SandboxMode `json:"sandbox"`
	// Approval is the `approval/policy` value the preset writes through.
	Approval userapproval.ApprovalPolicy `json:"approval"`
	// Name is the display label; the raw table key when nil.
	Name *string `json:"name,omitempty"`
	// Description is one user-facing sentence; omitted when nil.
	Description *string `json:"description,omitempty"`
}

// CUSTOM_PRESET is returned when effective knob values match no available
// preset. It is never a switch target or event payload.
const CUSTOM_PRESET = "custom"

// AUTO_PRESET is the canonical identity of the experimental per-call review
// preset.
const AUTO_PRESET = "auto"

// autoPresetSpec is the fixed execution bundle for the live Auto
// integration. `ask` routes reviewer denials to the user; a stored Auto
// identity also matches `never`.
var autoPresetSpec = PresetSpec{Sandbox: sandbox.ModeDangerFullAccess, Approval: userapproval.PolicyAsk}

// KnobState is the projection unit's knob state: the last seen value of each
// knob event, nil before an override (composition defaults apply at view
// time).
type KnobState struct {
	// Preset is the last `permission/preset` payload, or nil.
	Preset *string `json:"preset"`
	// Sandbox is the last `sandbox/mode` payload, or nil.
	Sandbox *sandbox.SandboxMode `json:"sandbox"`
	// Approval is the last `approval/policy` payload, or nil.
	Approval *userapproval.ApprovalPolicy `json:"approval"`
}

// PermissionProjectionState is the projection state for permission
// overrides and constructor-seed status.
type PermissionProjectionState struct {
	KnobState
	// Seeded says whether the log contains a constructor-seed boundary.
	Seeded bool `json:"seeded"`
}

// decodePermissionState is DSH `permissionStateSchema` (a strict object).
func decodePermissionState(raw json.RawMessage) (*PermissionProjectionState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key := range fields {
		if !slices.Contains([]string{"preset", "sandbox", "approval", "seeded"}, key) {
			return nil, fmt.Errorf("permissions: unrecognized key %q", key)
		}
	}
	state := &PermissionProjectionState{}
	nullable := func(key string, out any, valid func() bool) error {
		value, ok := fields[key]
		if !ok {
			return fmt.Errorf("permissions: %s is required", key)
		}
		if string(value) == "null" {
			return nil
		}
		if err := json.Unmarshal(value, out); err != nil {
			return err
		}
		if !valid() {
			return fmt.Errorf("permissions: invalid %s", key)
		}
		return nil
	}
	var preset string
	var mode sandbox.SandboxMode
	var policy userapproval.ApprovalPolicy
	if err := nullable("preset", &preset, func() bool { state.Preset = &preset; return true }); err != nil {
		return nil, err
	}
	if err := nullable("sandbox", &mode, func() bool { state.Sandbox = &mode; return slices.Contains(sandboxpolicy.SANDBOX_MODES, mode) }); err != nil {
		return nil, err
	}
	if err := nullable("approval", &policy, func() bool {
		state.Approval = &policy
		return slices.Contains(userapproval.APPROVAL_POLICIES, policy)
	}); err != nil {
		return nil, err
	}
	seeded, ok := fields["seeded"]
	if !ok {
		return nil, errors.New("permissions: seeded is required")
	}
	if err := json.Unmarshal(seeded, &state.Seeded); err != nil {
		return nil, err
	}
	return state, nil
}

// applyPermissionEvent is the one-event permission-state transition (the
// projection unit's `apply`). Unrelated events return the same pointer — the
// registry's change gate.
func applyPermissionEvent(state *PermissionProjectionState, event session.SessionEvent) *PermissionProjectionState {
	switch event.Type {
	case EventPreset:
		data, err := session.DecodeData[PresetData](event)
		if err != nil {
			return state
		}
		next := *state
		next.Preset = &data.Preset
		return &next
	case sandboxpolicy.EventMode:
		data, err := session.DecodeData[sandboxpolicy.ModeData](event)
		if err != nil {
			return state
		}
		next := *state
		next.Sandbox = &data.Mode
		return &next
	case userapproval.EventPolicy:
		data, err := session.DecodeData[userapproval.PolicyData](event)
		if err != nil {
			return state
		}
		next := *state
		next.Approval = &data.Policy
		return &next
	case session.EventEndSeed:
		next := *state
		next.Seeded = true
		return &next
	default:
		return state
	}
}

// PermissionSettings is the user setting resolved when a new session
// receives its initial permission.
type PermissionSettings struct {
	// DefaultPreset is the preset pinned into a newly created session.
	DefaultPreset string
}

// Config is the decoded plugin config: the preset table and the
// composition default.
type Config struct {
	// Presets is the preset table: name → knob bundle. The names `custom`
	// and `auto` are reserved.
	Presets map[string]PresetSpec `json:"presets"`
	// DefaultPreset is the live default for new sessions; absent infers the
	// preset matching the composed sandbox and approval defaults.
	DefaultPreset *cosmokit.Volatile `json:"defaultPreset"`
}

func modeUnion() *schemastery.Schema {
	return schemastery.Union(sandbox.ModeReadOnly, sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess)
}

// ConfigSchema is DSH `PermissionPresetService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("presets", schemastery.Dict(schemastery.Object(
		schemastery.Field("sandbox", modeUnion().Required()),
		schemastery.Field("approval", schemastery.Union("ask", "never").Required()),
		schemastery.Field("name", schemastery.String()),
		schemastery.Field("description", schemastery.String()),
	)).Default(sf.NewObject(
		// The schema default is a JavaScript object literal in DSH, so its
		// declaration order is the table order a deployment without its own
		// table gets.
		"workspace-write", sf.NewObject(
			"sandbox", "workspace-write", "approval", "ask",
			"name", "workspace-write", "description", "Write inside the workspace and permitted temporary directories; wider retries require approval.",
		),
		"danger-full-access", sf.NewObject(
			"sandbox", "danger-full-access", "approval", "never",
			"name", "danger-full-access", "description", "Full file access without approval prompts.",
		),
	))),
	schemastery.Field("defaultPreset", schemastery.String().Volatile()),
)

// PermissionPresetService owns the deployment's configured permission
// presets, the fixed Auto integration hook, and their write path. It
// requires a confining `ctx.shell` executor and `ctx.approval`; unmatched
// knob values are reported as CUSTOM_PRESET, not an error.
type PermissionPresetService struct {
	ctx      cordis.Context
	shell    shell.ShellExecutor
	approval *userapproval.ApprovalService
	sessions *session.SessionStore

	presets map[string]PresetSpec
	// order is the table's declaration order (see PARITY.md: Go config maps
	// carry no key order).
	order        []string
	defaultValue *cosmokit.Volatile
	inferred     string

	mu        sync.Mutex
	autoAdmit *func() error

	handle *sessionprojection.ProjectionHandle[*PermissionProjectionState]
}

// presetTableOrder is the preset table's declaration order, which DSH reads as
// `Object.keys(this.presets)`: JavaScript own-key order. The loader hands the
// config over as an ordered session-format object that keeps the YAML member
// order (D12), so the table's own order is the answer. A plain Go map carries
// no order at all; such a table falls back to the declaration order of the
// schema default (the object literal DSH's Config declares), then to
// session-format's canonical key order for any name that literal does not
// cover.
func presetTableOrder(value cordis.Value, presets map[string]PresetSpec) []string {
	if object, ok := value.(*sf.Object); ok && object != nil {
		if table, ok := object.At("presets").(*sf.Object); ok {
			return presetOrder(presets, table.Keys())
		}
	}
	return presetOrder(presets, defaultPresetTableOrder())
}

// rawOrderValue prefers the caller's raw config for member-order questions: a
// Cordis fiber validates the config against the plugin schema before it
// activates, and that validated value is a Go map. The raw value keeps the
// ordered object the YAML file produced (D12).
func rawOrderValue(ctx cordis.Context, value cordis.Value) cordis.Value {
	if fiber := ctx.Fiber(); fiber != nil {
		if raw := fiber.RawConfig(); raw != nil {
			return raw
		}
	}
	return value
}

// defaultPresetTableOrder is the declaration order of the schema default table
// (the object literal DSH's `Config` declares as the dict default), which is
// what a deployment without its own table gets.
func defaultPresetTableOrder() []string {
	if table, ok := ConfigSchema.Dict["presets"]; ok {
		if object, ok := table.Meta().Default().(*sf.Object); ok {
			return object.Keys()
		}
	}
	return nil
}

// presetOrder lists the table's names: the declared ones first, then any name
// the schema added that the declaration did not cover.
func presetOrder(presets map[string]PresetSpec, declared []string) []string {
	order := make([]string, 0, len(presets))
	seen := make(map[string]bool, len(presets))
	for _, name := range declared {
		if _, ok := presets[name]; ok && !seen[name] {
			seen[name] = true
			order = append(order, name)
		}
	}
	rest := make([]string, 0, len(presets)-len(order))
	for name := range presets {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	return append(order, sf.SortedKeys(rest)...)
}

func newService(ctx cordis.Context, config Config, order []string) (*PermissionPresetService, error) {
	s := &PermissionPresetService{ctx: ctx, presets: config.Presets, defaultValue: config.DefaultPreset}
	if s.presets == nil {
		s.presets = map[string]PresetSpec{}
	}
	s.order = presetOrder(s.presets, order)
	if _, ok := s.presets[CUSTOM_PRESET]; ok {
		return nil, fmt.Errorf(`permission: "%s" is reserved for the derived not-a-preset state and cannot name a table entry`, CUSTOM_PRESET)
	}
	if _, ok := s.presets[AUTO_PRESET]; ok {
		return nil, fmt.Errorf(`permission: "%s" is reserved and cannot name a configured preset`, AUTO_PRESET)
	}
	var ok bool
	if s.shell, ok = ctx.Get(shell.Key); !ok || s.shell == nil {
		return nil, errors.New("permission: ctx.shell is unavailable")
	}
	if s.approval, ok = ctx.Get(userapproval.Key); !ok || s.approval == nil {
		return nil, errors.New("permission: ctx.approval is unavailable")
	}
	s.sessions, _ = ctx.Get(session.Key)
	if s.shell.SandboxMode() == "" {
		return nil, errors.New("permission: the mounted bash executor does not confine (no sandboxMode) — presets bundle a sandbox mode, so composing this plugin over an unconfined executor is a misconfiguration")
	}
	s.inferred = s.derive(KnobState{})
	defaultPreset := s.configuredDefault()
	if defaultPreset == CUSTOM_PRESET {
		return nil, errors.New("permission: composed sandbox and approval defaults match no preset; configure defaultPreset explicitly")
	}
	if _, err := s.Resolve(defaultPreset); err != nil {
		return nil, err
	}
	return s, nil
}

// configuredDefault is `config.defaultPreset.get() ?? inferredDefault`.
func (s *PermissionPresetService) configuredDefault() string {
	if s.defaultValue != nil {
		if value, ok := s.defaultValue.Get().(string); ok {
			return value
		}
	}
	return s.inferred
}

// defaultSettings resolves the default for future sessions.
func (s *PermissionPresetService) defaultSettings() (PermissionSettings, error) {
	defaultPreset := s.configuredDefault()
	if _, ok := s.presets[defaultPreset]; !ok {
		return PermissionSettings{}, fmt.Errorf(`permission: unknown default preset "%s"`, defaultPreset)
	}
	return PermissionSettings{DefaultPreset: defaultPreset}, nil
}

// Names is the advertised preset names: configured entries in declaration
// order, followed by Auto while its integration is live.
func (s *PermissionPresetService) Names() []string {
	names := slices.Clone(s.order)
	if s.autoLive() {
		names = append(names, AUTO_PRESET)
	}
	return names
}

func (s *PermissionPresetService) autoLive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.autoAdmit != nil
}

// Catalog reads the complete process-level catalog exposed to
// current-session UI (the `permissionPresets/catalog` Remote).
func (s *PermissionPresetService) Catalog() (PermissionCatalog, error) {
	catalog := PermissionCatalog{Options: []PresetOption{}, DefaultOptions: []PresetOption{}}
	for _, name := range s.Names() {
		option, err := s.OptionOf(name)
		if err != nil {
			return PermissionCatalog{}, err
		}
		catalog.Options = append(catalog.Options, option)
	}
	for _, name := range s.order {
		option, err := s.OptionOf(name)
		if err != nil {
			return PermissionCatalog{}, err
		}
		catalog.DefaultOptions = append(catalog.DefaultOptions, option)
	}
	settings, err := s.defaultSettings()
	if err != nil {
		return PermissionCatalog{}, err
	}
	catalog.DefaultPreset = settings.DefaultPreset
	return catalog, nil
}

// SetPreset switches one live Session to another preset (the
// `permissionPresets/set` Remote). The switch writes the approval knob
// directly, so no Agent notice is queued. An unknown preset name or a
// Session this process does not hold live fails with `gateway/bad-request`;
// neither call writes.
func (s *PermissionPresetService) SetPreset(request PermissionPresetSetRequest) (PermissionSelection, error) {
	return s.switchPreset(request, func(sess *session.Session, policy userapproval.ApprovalPolicy) error {
		return userapproval.SetApprovalPolicy(sess, policy)
	})
}

func (s *PermissionPresetService) switchPreset(request PermissionPresetSetRequest, setApproval func(*session.Session, userapproval.ApprovalPolicy) error) (PermissionSelection, error) {
	sess, err := s.callSession(request.SessionID)
	if err != nil {
		return PermissionSelection{}, err
	}
	if err := s.apply(sess, request.Preset, func(policy userapproval.ApprovalPolicy) error { return setApproval(sess, policy) }); err != nil {
		remote := gateway.NewRemoteError("gateway/bad-request", err.Error(), map[string]any{})
		remote.Cause = err
		return PermissionSelection{}, remote
	}
	current, err := s.Current(sess)
	if err != nil {
		return PermissionSelection{}, err
	}
	return PermissionSelection{CurrentValue: current}, nil
}

func (s *PermissionPresetService) callSession(id session.SessionID) (*session.Session, error) {
	var sess *session.Session
	if s.sessions != nil {
		sess, _ = s.sessions.Get(id)
	}
	if sess == nil {
		return nil, gateway.NewRemoteError("gateway/bad-request", fmt.Sprintf(`permission: no live session "%s"`, id), map[string]any{})
	}
	return sess, nil
}

// RegisterAuto publishes the fixed current-session Auto preset for the
// calling integration's effect lifetime (owner's fiber). admit is the
// synchronous gate run before live Auto selection or restore.
func (s *PermissionPresetService) RegisterAuto(owner cordis.Context, admit func() error) (*cordis.Disposer, error) {
	s.mu.Lock()
	if s.autoAdmit != nil {
		s.mu.Unlock()
		return nil, errors.New(`permission: preset "auto" is already registered`)
	}
	handle := &admit
	s.autoAdmit = handle
	s.mu.Unlock()
	disposer, err := owner.EffectLabeled("permissionPresets.registerAuto()", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			if s.autoAdmit == handle {
				s.autoAdmit = nil
			}
			s.mu.Unlock()
			s.emitCatalogChanged()
		})}
	})
	if err != nil {
		s.mu.Lock()
		if s.autoAdmit == handle {
			s.autoAdmit = nil
		}
		s.mu.Unlock()
		return nil, err
	}
	s.emitCatalogChanged()
	return disposer, nil
}

// DefaultPreset is the preset currently selected as the default for future
// sessions.
func (s *PermissionPresetService) DefaultPreset() (string, error) {
	settings, err := s.defaultSettings()
	return settings.DefaultPreset, err
}

func (s *PermissionPresetService) permissionState(sess *session.Session) (*PermissionProjectionState, error) {
	if s.handle == nil {
		return nil, errors.New("permission: presets are not ready; await plugin activation before creating or restoring a session")
	}
	return s.handle.StateOf(sess), nil
}

// Current resolves the preset matching the effective knob values. A
// still-matching last selection wins shared-bundle ties, and a
// still-selected Auto also matches the `never` approval policy; otherwise the
// first configured match wins, else CUSTOM_PRESET.
func (s *PermissionPresetService) Current(sess *session.Session) (string, error) {
	state, err := s.permissionState(sess)
	if err != nil {
		return "", err
	}
	return s.derive(state.KnobState), nil
}

func (s *PermissionPresetService) defaultSandbox() sandbox.SandboxMode { return s.shell.SandboxMode() }

func (s *PermissionPresetService) defaultApproval() userapproval.ApprovalPolicy {
	if policy := s.approval.Config().Policy; policy != "" {
		return policy
	}
	return userapproval.PolicyAsk
}

// derive resolves the preset for one folded knob state.
func (s *PermissionPresetService) derive(state KnobState) string {
	mode := s.defaultSandbox()
	if state.Sandbox != nil {
		mode = *state.Sandbox
	}
	approval := s.defaultApproval()
	if state.Approval != nil {
		approval = *state.Approval
	}
	matches := func(spec PresetSpec) bool { return spec.Sandbox == mode && spec.Approval == approval }
	if state.Preset != nil {
		spec, ok := s.specOf(*state.Preset)
		if ok && matches(spec) {
			return *state.Preset
		}
		if *state.Preset == AUTO_PRESET && ok && spec.Sandbox == mode && approval == userapproval.PolicyNever {
			return AUTO_PRESET
		}
	}
	for _, name := range s.order {
		if matches(s.presets[name]) {
			return name
		}
	}
	return CUSTOM_PRESET
}

// Resolve resolves an available preset's knob bundle; it fails when name is
// neither configured nor the currently live Auto preset.
func (s *PermissionPresetService) Resolve(name string) (PresetSpec, error) {
	spec, ok := s.specOf(name)
	if !ok {
		return PresetSpec{}, fmt.Errorf(`permission: unknown preset "%s" (known: %s)`, name, strings.Join(s.Names(), ", "))
	}
	return spec, nil
}

// OptionOf builds the client option for an available preset or
// CUSTOM_PRESET. A missing label falls back to the preset key.
func (s *PermissionPresetService) OptionOf(name string) (PresetOption, error) {
	if name == CUSTOM_PRESET {
		description := "Current sandbox and approval settings do not match a preset."
		return PresetOption{Value: CUSTOM_PRESET, Name: "Custom", Description: &description}, nil
	}
	spec, err := s.Resolve(name)
	if err != nil {
		return PresetOption{}, err
	}
	option := PresetOption{Value: name, Name: name, Description: spec.Description}
	if spec.Name != nil {
		option.Name = *spec.Name
	}
	return option, nil
}

// Set records a changed preset, then updates each changed knob through its
// own setter. Selecting the effective preset again appends nothing.
func (s *PermissionPresetService) Set(sess *session.Session, name string) error {
	return s.apply(sess, name, func(policy userapproval.ApprovalPolicy) error {
		return userapproval.SetApprovalPolicy(sess, policy)
	})
}

// apply applies one preset through its durable identity and canonical knob
// setters.
func (s *PermissionPresetService) apply(sess *session.Session, name string, setApproval func(userapproval.ApprovalPolicy) error) error {
	spec, err := s.Resolve(name)
	if err != nil {
		return err
	}
	if name == AUTO_PRESET {
		if err := s.admitAuto(); err != nil {
			return err
		}
	}
	current, err := s.Current(sess)
	if err != nil {
		return err
	}
	knobs, err := s.permissionState(sess)
	if err != nil {
		return err
	}
	if current != name {
		if _, err := sess.Append(EventPreset, PresetData{Preset: name}, nil); err != nil {
			return err
		}
	}
	mode := s.defaultSandbox()
	if knobs.Sandbox != nil {
		mode = *knobs.Sandbox
	}
	if spec.Sandbox != mode {
		if err := sandboxpolicy.SetSandboxMode(sess, spec.Sandbox); err != nil {
			return err
		}
	}
	approval := s.defaultApproval()
	if knobs.Approval != nil {
		approval = *knobs.Approval
	}
	if spec.Approval != approval {
		return setApproval(spec.Approval)
	}
	return nil
}

// admitAuto runs the live Auto admission gate (a panic is its error).
func (s *PermissionPresetService) admitAuto() (err error) {
	s.mu.Lock()
	handle := s.autoAdmit
	s.mu.Unlock()
	if handle == nil {
		return nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return (*handle)()
}

// pinInitialPermission fills every missing permission fact during Agent
// creation. A genuinely fresh session uses the current user default; seeded
// or partially initialized sessions preserve their effective knob values and
// only gain the missing durable facts. A stored Auto identity requires its
// live integration and passes its admission check.
func (s *PermissionPresetService) pinInitialPermission(sess *session.Session) error {
	state, err := s.permissionState(sess)
	if err != nil {
		return err
	}
	if state.Preset != nil && *state.Preset == AUTO_PRESET {
		if !s.autoLive() {
			return errors.New(`permission: cannot restore preset "auto" without its active integration`)
		}
		if err := s.admitAuto(); err != nil {
			return err
		}
	}
	if state.Preset == nil && state.Sandbox == nil && state.Approval == nil && !state.Seeded {
		name, err := s.DefaultPreset()
		if err != nil {
			return err
		}
		spec, err := s.Resolve(name)
		if err != nil {
			return err
		}
		if _, err := sess.Append(EventPreset, PresetData{Preset: name}, nil); err != nil {
			return err
		}
		if err := sandboxpolicy.SetSandboxMode(sess, spec.Sandbox); err != nil {
			return err
		}
		return userapproval.SetApprovalPolicy(sess, spec.Approval)
	}
	effective := s.derive(state.KnobState)
	if state.Preset == nil && effective != CUSTOM_PRESET {
		if _, err := sess.Append(EventPreset, PresetData{Preset: effective}, nil); err != nil {
			return err
		}
	}
	if state.Sandbox == nil {
		if err := sandboxpolicy.SetSandboxMode(sess, s.defaultSandbox()); err != nil {
			return err
		}
	}
	if state.Approval == nil {
		return userapproval.SetApprovalPolicy(sess, s.defaultApproval())
	}
	return nil
}

// emitCatalogChanged publishes a non-vetoing payload-free catalog
// invalidation.
func (s *PermissionPresetService) emitCatalogChanged() {
	s.ctx.Emit(EventCatalogChanged)
}

// specOf resolves one configured or currently live fixed preset.
func (s *PermissionPresetService) specOf(name string) (PresetSpec, bool) {
	if spec, ok := s.presets[name]; ok {
		return spec, true
	}
	if name == AUTO_PRESET && s.autoLive() {
		return autoPresetSpec, true
	}
	return PresetSpec{}, false
}

// ProjectionDefinition is the `permissions` projection unit: knob overrides
// folded over the log, viewed as the derived current selection.
func (s *PermissionPresetService) ProjectionDefinition() sessionprojection.ProjectionDefinition[*PermissionProjectionState] {
	return sessionprojection.ProjectionDefinition[*PermissionProjectionState]{
		Key:          ProjectionKey,
		StateVersion: 2,
		StateSchema:  decodePermissionState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *PermissionProjectionState {
			return &PermissionProjectionState{}
		},
		Apply: applyPermissionEvent,
		Wire: &sessionprojection.Wire[*PermissionProjectionState]{
			ViewSchema: func(view any) error {
				selection, ok := view.(*PermissionSelection)
				if !ok || selection == nil || selection.CurrentValue == "" {
					return errors.New("permissions: invalid view")
				}
				return nil
			},
			// A fresh object per state, as DSH's view (identity-compared).
			View: func(state *PermissionProjectionState) any {
				return &PermissionSelection{CurrentValue: s.derive(state.KnobState)}
			},
		},
	}
}

type setArgs struct {
	Request PermissionPresetSetRequest `remote:"request"`
}

// onAgentCreated registers the prepended `agent/created` listener (DSH
// `{ prepend: true }`) that pins the initial permission; an error rolls the
// unpublished Agent back.
func (s *PermissionPresetService) onAgentCreated(ctx cordis.Context) error {
	_, err := ctx.OnAsyncWith(coreagent.EventCreated, true, false, func(_ context.Context, args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if carrier, ok := args[0].(*scope.Scoped); ok {
				if carrier != nil && !carrier.Filter(ctx) {
					return cordis.Continue()
				}
				args = args[1:]
			}
		}
		if len(args) == 0 {
			return cordis.Continue()
		}
		payload, ok := args[0].(coreagent.CreatedPayload)
		if !ok || payload.Agent == nil {
			return cordis.Continue()
		}
		if err := s.pinInitialPermission(payload.Agent.Session()); err != nil {
			return cordis.Bail(err)
		}
		return cordis.Continue()
	})
	return err
}

// registerCommand registers `/permission` while a command registry is
// composed: the one write path a web client uses.
func (s *PermissionPresetService) registerCommand(ctx cordis.Context) error {
	_, err := ctx.Inject([]string{commands.ServiceName}, func(commandCtx cordis.Context) error {
		registry, ok := commandCtx.Get(commands.Key)
		if !ok || registry == nil {
			return nil
		}
		_, err := registry.Register(commandCtx, commands.CommandDefinition{
			DefinitionID: commands.CommandDefinitionId(PackageName),
			Name:         "permission",
			Description:  "Switch the permission preset (sandbox mode + approval policy)",
			Input:        &commands.CommandInputDescriptor{Hint: "<preset>"},
			// No settlement text labels its value with this command's own name.
			Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
				name := strings.TrimSpace(invocation.RawInput)
				names := s.Names()
				sess := invocation.Agent.Session()
				if name == "" {
					current, err := s.Current(sess)
					if err != nil {
						return commands.CommandResult{}, err
					}
					return commands.Success(fmt.Sprintf("current preset %s (available: %s)", current, strings.Join(names, ", "))), nil
				}
				if !slices.Contains(names, name) {
					return commands.Failure(fmt.Sprintf(`unknown preset "%s" (available: %s)`, name, strings.Join(names, ", "))), nil
				}
				if err := s.apply(sess, name, func(policy userapproval.ApprovalPolicy) error {
					return s.approval.SetPolicy(invocation.Agent, policy)
				}); err != nil {
					return commands.CommandResult{}, err
				}
				return commands.Success("preset " + name), nil
			},
		})
		return err
	})
	return err
}

// Plugin is the `@deepseek-ai/dsh-permission-presets` Loader row: it
// provides `ctx.permissionPresets` and the `permissionPresets/*` Remote
// methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "permission-presets" }

// Inject is DSH `static inject = ['shell', 'approval', 'sessions', 'agents',
// 'sessionProjections']`.
func (*Plugin) Inject() []string {
	return []string{shell.ServiceName, userapproval.ServiceName, session.ServiceName, coreagent.ServiceName, sessionprojection.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (the constructor plus `[Service.init]`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	service, err := newService(ctx, config, presetTableOrder(rawOrderValue(ctx, value), config.Presets))
	if err != nil {
		return err
	}
	if err := service.onAgentCreated(ctx); err != nil {
		return err
	}
	handle, err := sessionprojection.Register(ctx, service.ProjectionDefinition())
	if err != nil {
		return err
	}
	service.handle = handle
	if agents, ok := ctx.Get(coreagent.Key); ok && agents != nil {
		for _, agent := range agents.List() {
			if err := service.pinInitialPermission(agent.Session()); err != nil {
				return err
			}
		}
	}
	if err := service.registerCommand(ctx); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, permissionPresetMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// permissionPresetOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func permissionPresetOf(inv *gateway.Invocation) *PermissionPresetService {
	return gateway.MustReceiver[*PermissionPresetService](inv)
}

// permissionPresetMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
// permissionPresetService is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var permissionPresetService = gateway.WithService(ServiceName)

var permissionPresetMethods = []gateway.Method{
	gateway.Unary(ServiceName, "catalog", func(inv *gateway.Invocation, _ struct{}) (PermissionCatalog, error) {
		return permissionPresetOf(inv).Catalog()
	}, permissionPresetService),
	gateway.Unary(ServiceName, "set", func(inv *gateway.Invocation, args setArgs) (PermissionSelection, error) {
		return permissionPresetOf(inv).SetPreset(args.Request)
	}, permissionPresetService),
}

func init() { gateway.Declare(PackageName, permissionPresetMethods...) }
