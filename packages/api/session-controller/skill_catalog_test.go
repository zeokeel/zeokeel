// Port of DSH packages/api/session-controller/tests/session-skills.host.spec.ts.
//
// `skills/list` over the composed Host: the Session's recorded working
// directory and Agent preset select the view, a cold Session never activates
// an Agent, and only user-invocable skills are listed.

package sessioncontroller

import (
	"context"
	"errors"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

// catalogProvider is a skill provider that records the lookup context and
// reports a fixed catalog, so the view's cwd and scope are observable.
type catalogProvider struct {
	cwd      *string
	observed []skill.SkillCandidate
	// failure makes the listing fail (DSH's rejected provider fixture).
	failure error
}

func (p *catalogProvider) Name() string { return "test-catalog" }

func (p *catalogProvider) List(options skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	if p.cwd != nil {
		*p.cwd = options.Cwd
	}
	if p.failure != nil {
		return skill.SkillProviderObservation{}, p.failure
	}
	return skill.CompleteObservation(p.observed...), nil
}

func (p *catalogProvider) Get(skill.SkillCandidate, skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	return nil, nil
}

// catalogHost is the fixture with working-directory and skills mounted.
type catalogHost struct {
	*testHost
	skills   *skill.SkillRegistry
	provider *catalogProvider
	dispose  func()
}

// newCatalogHost composes the fixture plus `working-directory` and `skills`.
func newCatalogHost(t *testing.T) *catalogHost {
	t.Helper()
	h := &catalogHost{testHost: newTestHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})}
	provider := &catalogProvider{cwd: new(string)}
	mount(t, h.root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mount(t, h.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	mount(t, h.root, skill.Plugin{}, nil)
	registry, ok := cordis.Get(h.root, skill.Key)
	if !ok || registry == nil {
		t.Fatal("skills service was not provided")
	}
	dispose, err := registry.RegisterProvider(h.root, func(skill.SkillProviderControl) (skill.SkillProvider, error) {
		return provider, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h.provider = provider
	h.skills = registry
	h.dispose = func() { dispose.Dispose() }
	return h
}

// catalogSession creates one Session with the given cwd and preset.
func (h *catalogHost) catalogSession(t *testing.T, id, cwd, preset string) *session.Session {
	t.Helper()
	created, err := h.sessions.Create(h.root, session.SessionID(id), &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: cwd, AgentPreset: preset},
	})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestSkillListFiltersUserInvocableSkills(t *testing.T) {
	h := newCatalogHost(t)
	defer h.dispose()
	cwd := t.TempDir()
	h.catalogSession(t, "skills-filter", cwd, "")
	h.provider.observed = []skill.SkillCandidate{
		{SkillSummary: skill.SkillSummary{
			Name: "beta-skill", Description: "Beta", Path: "/skills/beta/SKILL.md", WhenToUse: "when testing",
			Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
			Provider:   "test-catalog", Source: "runtime",
		}},
		{SkillSummary: skill.SkillSummary{
			Name: "model-only", Provider: "test-catalog", Source: "runtime", Description: "Model only",
			Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: false},
		}},
		{SkillSummary: skill.SkillSummary{Name: "alpha-skill", Description: "Alpha",
			Invocation: skill.SkillInvocationPolicy{ModelInvocable: false, UserInvocable: true},
			Provider:   "test-catalog", Source: "runtime",
		}},
	}
	value, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "skills-filter"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(value.Skills) != 2 {
		t.Fatalf("skills = %+v", value.Skills)
	}
	// The registry sorts by name, and the user-invocable filter drops
	// `model-only`.
	if value.Skills[0].Name != "alpha-skill" || value.Skills[1].Name != "beta-skill" {
		t.Fatalf("skills = %+v", value.Skills)
	}
	beta := value.Skills[1]
	if beta.Path != "/skills/beta/SKILL.md" || beta.Description != "Beta" ||
		beta.WhenToUse != "when testing" || !beta.ModelInvocable {
		t.Fatalf("beta = %+v", beta)
	}
	if value.Skills[0].ModelInvocable {
		t.Fatal("alpha-skill is not model-invocable")
	}
	if h.provider.cwd == nil || *h.provider.cwd != cwd {
		t.Fatalf("lookup cwd = %v, want the recorded Session directory %q", h.provider.cwd, cwd)
	}
	if len(h.agents.List()) != 0 {
		t.Fatal("a cold catalog read must not activate an Agent")
	}
}

func TestSkillListReportsAnUnknownSession(t *testing.T) {
	h := newCatalogHost(t)
	defer h.dispose()
	_, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "missing-session"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "session/not-found" ||
		remote.Message != `session "missing-session" not found` {
		t.Fatalf("err = %v", err)
	}
}

func TestSkillListUsesTheLiveAgentsEnsuredDirectory(t *testing.T) {
	h := newCatalogHost(t)
	defer h.dispose()
	recorded := t.TempDir()
	s := h.catalogSession(t, "skills-live", recorded, "")
	h.registerAgent(t, s, agent.StatusIdle)
	if _, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "skills-live"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	t.Logf("observed cwd=%v", h.provider.cwd)
	if h.provider.cwd == nil || *h.provider.cwd != recorded {
		t.Fatalf("lookup cwd = %v, want the live Agent's ensured directory %q", h.provider.cwd, recorded)
	}
}

// newCatalogHostWithoutSkills composes the fixture and the services
// `skills/list` needs, but no `skills` registry: a composition that mounts the
// namespace without the registry DSH's SessionSkillCatalog reads.
func newCatalogHostWithoutSkills(t *testing.T) *testHost {
	t.Helper()
	h := newTestHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	mount(t, h.root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mount(t, h.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	return h
}

func TestSkillListReportsAnAbsentRegistry(t *testing.T) {
	h := newCatalogHostWithoutSkills(t)
	if _, err := h.sessions.Create(h.root, "skills-absent", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: t.TempDir()},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "skills-absent"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" {
		t.Fatalf("err = %v", err)
	}
	if remote.Message != "skill registry is absent: neither this session's agent preset nor the host composition mounts @deepseek-ai/dsh-skill" {
		t.Fatalf("message = %q", remote.Message)
	}
}

// TestE2ESkillsListOverTheTransport asserts the wire shape through the real
// Gateway: namespace `skills`, method `list`, one `skills` array.
func TestE2ESkillsListOverTheTransport(t *testing.T) {
	provider := &catalogProvider{observed: []skill.SkillCandidate{{SkillSummary: skill.SkillSummary{
		Name: "wire-skill", Description: "Wire", Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
		Provider: "test-catalog", Source: "runtime",
	}}}}
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agent.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: llm.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &commands.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: fslocal.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &systemprompt.Plugin{}, Config: map[string]any{"personaPrefix": ""}},
		gatewaytest.Step{Plugin: &workingdirectory.Plugin{}, Config: map[string]any{"defaultDirectory": t.TempDir()}},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": defaultSelection.Provider, "model": defaultSelection.Model,
		}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(&testAttachmentStore{limits: testImageLimits}))
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}, Config: nil},
		gatewaytest.Step{Plugin: fileupload.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: skill.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-skill-provider", provide: func(ctx cordis.Context) error {
			registry, ok := cordis.Get(ctx, skill.Key)
			if !ok || registry == nil {
				return errors.New("skills service is absent")
			}
			_, err := registry.RegisterProvider(ctx, func(skill.SkillProviderControl) (skill.SkillProvider, error) {
				return provider, nil
			})
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &Plugin{}, Config: nil},
	)
	status, body := host.Call(t, "skills/list", `{"request":{"sessionId":"absent"}}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	wantFailure := `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"session/not-found","message":"session \"absent\" not found","details":{"sessionId":"absent"}}}}`
	if body != wantFailure {
		t.Fatalf("body = %s, want %s", body, wantFailure)
	}
	sessions, ok := cordis.Get(host.Root, session.Key)
	if !ok || sessions == nil {
		t.Fatal("session store is not mounted")
	}
	if _, err := sessions.Create(host.Root, "skills-wire", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: t.TempDir()},
	}); err != nil {
		t.Fatal(err)
	}
	status, body = host.Call(t, "skills/list", `{"request":{"sessionId":"skills-wire"}}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	want := gatewaytest.Value(`{"skills":[{"name":"wire-skill","description":"Wire","modelInvocable":true}]}`)
	if body != want {
		t.Fatalf("body = %s, want %s", body, want)
	}
}

// TestSkillListPrefersTheRecordedWorkingDirectoryProjection covers the
// projection over the immutable header: a `workspace-root/change` event moves
// the Session's directory.
func TestSkillListPrefersTheRecordedWorkingDirectoryProjection(t *testing.T) {
	h := newCatalogHost(t)
	defer h.dispose()
	original := t.TempDir()
	moved := t.TempDir()
	s := h.catalogSession(t, "skills-moved", original, "")
	if _, err := s.Append(workingdirectory.EventWorkspaceRootChange,
		workingdirectory.WorkspaceRootChangeData{Cwd: moved}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.controller.SkillList(&gateway.Invocation{Signal: context.Background()},
		SkillListRequest{SessionID: "skills-moved"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if h.provider.cwd == nil || *h.provider.cwd != moved {
		t.Fatalf("lookup cwd = %v, want the recorded projection %q", h.provider.cwd, moved)
	}
}
