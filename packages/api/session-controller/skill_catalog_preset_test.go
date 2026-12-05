// Port of DSH packages/api/session-controller/tests/session-skills.host.spec.ts,
// the preset-scope branches: a live Agent addresses the `skills` registry its
// preset composition owns, a cold Session reads inside the recorded preset's
// retained scope, and an unavailable recorded preset falls back to the global
// registry.
//
// DSH's spec stubs `ctx.agentPresets`; here the whole chain is real: a Loader
// row declares the preset, `agent-preset-registry` mounts it, and the preset's
// isolated group row provides the `skills` registry the Agent reads.

package sessioncontroller

import (
	"context"
	"errors"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	presets "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// presetSkills is the preset row's `skills` registry: it provides its own
// registry in the row's isolated realm and registers one provider, so a
// Session reading that composition sees only its catalog.
type presetSkills struct {
	provider *catalogProvider
}

func (*presetSkills) Name() string { return "preset-skills" }

func (p *presetSkills) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, err := skill.NewSkillRegistry(ctx, skill.Config{})
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(skill.Key, registry); err != nil {
		return err
	}
	_, err = registry.RegisterProvider(ctx, func(skill.SkillProviderControl) (skill.SkillProvider, error) {
		return p.provider, nil
	})
	return err
}

// declarePreset registers one declaration from a plugin of its own, so the
// registry's lifecycle owns it.
type declarePreset struct{ definition presets.PresetDefinition }

func (*declarePreset) Name() string     { return "declare-preset" }
func (*declarePreset) Inject() []string { return []string{presets.ServiceName} }

func (p *declarePreset) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, ok := cordis.Get(ctx, presets.Key)
	if !ok || registry == nil {
		return errPresetsAbsent
	}
	unregister, err := registry.Register(ctx, p.definition)
	if err != nil {
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{func() { _ = unregister() }} })
	return err
}

// errPresetsAbsent is the fixture's missing-service failure.
var errPresetsAbsent = errors.New("preset: the agentPresets service is missing")

// presetCatalogHost is the catalog fixture plus the real preset registry.
type presetCatalogHost struct {
	*catalogHost
	presets  *presets.AgentPresetRegistry
	scoped   *catalogProvider
	scopedPL *presetSkills
}

func newPresetCatalogHost(t *testing.T) *presetCatalogHost {
	t.Helper()
	h := &presetCatalogHost{catalogHost: newCatalogHost(t)}
	h.scoped = &catalogProvider{cwd: new(string)}
	h.scoped.observed = []skill.SkillCandidate{{SkillSummary: skill.SkillSummary{
		Name: "preset-owned", Description: "Composed for this Agent.",
		Invocation: skill.SkillInvocationPolicy{ModelInvocable: false, UserInvocable: true},
		Provider:   "test-catalog", Source: "runtime",
	}}}
	h.scopedPL = &presetSkills{provider: h.scoped}
	if _, _, err := loader.Start(h.root, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"group":         loader.NewGroup,
			"preset-skills": func() cordis.Plugin { return h.scopedPL },
		},
	}); err != nil {
		t.Fatal(err)
	}
	mount(t, h.root, &presets.Plugin{}, map[string]any{"default": "minimal"})
	service, ok := cordis.Get(h.root, presets.Key)
	if !ok || service == nil {
		t.Fatal("agentPresets service is missing")
	}
	h.presets = service
	mount(t, h.root, &declarePreset{definition: presets.PresetDefinition{ID: "minimal", Plugins: []any{
		map[string]any{
			"name": "cordis:group", "group": true, "isolate": map[string]any{"skills": true},
			"config": []any{map[string]any{"name": "cordis:preset-skills"}},
		},
	}}}, nil)
	return h
}

// presetAgent is the plain Agent shape whose scoped context is the preset's.
type presetAgent struct {
	id      session.SessionID
	session *session.Session
	status  agent.AgentStatus
	ctx     cordis.Context
}

func (a *presetAgent) ID() session.SessionID                                       { return a.id }
func (a *presetAgent) Session() *session.Session                                   { return a.session }
func (a *presetAgent) Status() agent.AgentStatus                                   { return a.status }
func (a *presetAgent) Options() *agent.AgentOptions                                { return &agent.AgentOptions{} }
func (a *presetAgent) Model() agent.Model                                          { return nil }
func (a *presetAgent) Inbox() agent.Inbox                                          { return nil }
func (a *presetAgent) Ctx() cordis.Context                                         { return a.ctx }
func (a *presetAgent) Cancel(session.AgentCancelCause, *agent.CancelOptions) error { return nil }
func (a *presetAgent) WhenIdle(context.Context) error                              { return nil }
func (a *presetAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, nil
}
func (a *presetAgent) Send(llm.Message, agent.InboxTarget, bool) error { return nil }
func (a *presetAgent) Followup(llm.Message) error                      { return nil }
func (a *presetAgent) Steer(llm.Message) error                         { return nil }
func (a *presetAgent) Inject(llm.Message) error                        { return nil }

// TestSkillListUsesALiveAgentsPresetOwnedRegistry is DSH's `uses a live Agent
// to address a preset-owned registry`.
func TestSkillListUsesALiveAgentsPresetOwnedRegistry(t *testing.T) {
	h := newPresetCatalogHost(t)
	defer h.dispose()
	directory := t.TempDir()
	s := h.catalogSession(t, "live-skills", directory, "")
	// The Agent's scope key is the Agent itself (DSH's create({setup}) gives the
	// same identity), which is what `skills.list({ scope })` names.
	live := &presetAgent{id: s.ID(), session: s, status: agent.StatusIdle}
	scoped, err := scope.CreateScope(h.root, live, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = scoped.Dispose() })
	live.ctx = scoped.Ctx
	if _, err := h.presets.Mount(scoped.Ctx, "minimal"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	value, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "live-skills"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(value.Skills) != 1 || value.Skills[0].Name != "preset-owned" || value.Skills[0].ModelInvocable {
		t.Fatalf("skills = %+v", value.Skills)
	}
	if h.scoped.cwd == nil || *h.scoped.cwd != directory {
		t.Fatalf("scoped lookup cwd = %v, want the live Session's directory %q", h.scoped.cwd, directory)
	}
	if h.provider.cwd == nil || *h.provider.cwd != "" {
		t.Fatal("the global registry served a preset-owned Session")
	}
	if s.Header().Cwd != directory {
		t.Fatalf("header cwd = %q", s.Header().Cwd)
	}
}

// TestSkillListUsesTheRecordedPresetStandingScope is DSH's `uses the recorded
// preset standing scope for a cold Session`.
func TestSkillListUsesTheRecordedPresetStandingScope(t *testing.T) {
	h := newPresetCatalogHost(t)
	defer h.dispose()
	cold := t.TempDir()
	h.provider.observed = []skill.SkillCandidate{{SkillSummary: skill.SkillSummary{
		Name: "global-skill", Description: "Host composition.",
		Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
		Provider:   "test-catalog", Source: "runtime",
	}}}
	h.catalogSession(t, "standing-skills", cold, "minimal")
	value, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "standing-skills"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(value.Skills) != 1 || value.Skills[0].Name != "global-skill" {
		t.Fatalf("skills = %+v", value.Skills)
	}
	if h.provider.cwd == nil || *h.provider.cwd != cold {
		t.Fatalf("host lookup cwd = %v, want the recorded directory %q", h.provider.cwd, cold)
	}
	// DSH queries the host composition's registry for a cold Session; the view
	// scope is the retained preset scope, which a Go skill provider cannot
	// observe (it receives cwd only), so the selected registry and directory
	// are what this asserts.
	if h.scoped.cwd == nil || *h.scoped.cwd != "" {
		t.Fatal("a cold Session queried the preset-owned registry")
	}
	if len(h.agents.List()) != 0 {
		t.Fatal("a cold catalog read activated an Agent")
	}
}

// TestSkillListFallsBackToTheGlobalRegistryForAnUnavailablePreset is DSH's
// `falls back to the global registry when the recorded preset is unavailable`.
func TestSkillListFallsBackToTheGlobalRegistryForAnUnavailablePreset(t *testing.T) {
	h := newPresetCatalogHost(t)
	defer h.dispose()
	h.provider.observed = []skill.SkillCandidate{{SkillSummary: skill.SkillSummary{
		Name: "global-skill", Description: "Host composition.",
		Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
		Provider:   "test-catalog", Source: "runtime",
	}}}
	directory := t.TempDir()
	h.catalogSession(t, "gone-preset", directory, "gone")
	value, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "gone-preset"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(value.Skills) != 1 || value.Skills[0].Name != "global-skill" {
		t.Fatalf("skills = %+v", value.Skills)
	}
	if h.provider.cwd == nil || *h.provider.cwd != directory {
		t.Fatalf("global lookup cwd = %v, want the recorded directory %q", h.provider.cwd, directory)
	}

	if len(h.agents.List()) != 0 {
		t.Fatal("a cold catalog read activated an Agent")
	}
}
