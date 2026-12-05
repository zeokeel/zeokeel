// Go-only file: DSH reads `ctx.agents`, `ctx.agentDefaultModel`,
// `ctx.agentPresets`, `ctx.permissionPresets`, `ctx.sessionTitle` and
// `ctx.workspaceRegistry` directly off the Cordis context, and its specs inject
// stubs through `ctx.provide(...)`. Go service keys are concrete service types
// (e.g. `*agent.AgentRegistry`), so a test double cannot be mounted under the
// same key. This file moves the double one level down: the runtime depends on
// narrow interfaces that the real services satisfy through thin adapters, and
// tests supply fakes of those interfaces. See PARITY.md "偏差".

package webhook

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// AgentHandle is the created Agent's capability subset: its Session, the
// follow-up admission, and disposal.
type AgentHandle interface {
	// Session is the live Session the Agent drives.
	Session() *session.Session
	// Followup queues an ordinary follow-up turn and wakes the driver.
	Followup(message llm.Message) error
	// Dispose tears the Agent down.
	Dispose() error
}

// AgentCreator creates the webhook Session's Agent (`ctx.agents`).
type AgentCreator interface {
	CreateAgent(owner cordis.Context, options agent.CreateAgentOptions) (AgentHandle, error)
}

// AgentDefaultModelReader reads the current default model selection
// (`ctx.agentDefaultModel`).
type AgentDefaultModelReader interface {
	CurrentSelection() agent.ModelSelection
}

// ScopeLease retains an Agent preset's registrations while the Session is
// created (`acquireScope`'s async-disposable lease).
type ScopeLease interface {
	Dispose() error
}

// AgentPresets resolves, scopes, and mounts Agent compositions
// (`ctx.agentPresets`).
type AgentPresets interface {
	Resolve(id string) (agentpresetregistry.AgentPreset, error)
	AcquireScope(id string) (ScopeLease, error)
	Mount(ctx cordis.Context, id string) (agentpresetregistry.AgentPreset, error)
}

// PermissionPresets resolves and applies permission presets
// (`ctx.permissionPresets`).
type PermissionPresets interface {
	Resolve(name string) (permissionpresets.PresetSpec, error)
	Set(target *session.Session, name string) error
}

// SessionTitles renames the created Session (`ctx.sessionTitle`).
type SessionTitles interface {
	Rename(target *session.Session, title string) (*sessiontitle.SessionTitleSnapshot, error)
}

// WebhookWorkspace is the created Workspace's capability subset.
type WebhookWorkspace interface {
	// Path is the canonical directory path.
	Path() string
	// AttachSession prepends the Session to the Workspace's account.
	AttachSession(sessionID session.SessionID) error
	// DetachSession removes the Session from the Workspace's account.
	DetachSession(sessionID session.SessionID) error
}

// WorkspaceRegistry creates or reuses the Workspace for a directory
// (`ctx.workspaceRegistry`).
type WorkspaceRegistry interface {
	Create(path string, title string) (WebhookWorkspace, error)
}

// Deps are the six host services one webhook Session creation needs.
type Deps struct {
	Agents            AgentCreator
	AgentDefaultModel AgentDefaultModelReader
	AgentPresets      AgentPresets
	PermissionPresets PermissionPresets
	SessionTitle      SessionTitles
	WorkspaceRegistry WorkspaceRegistry
}

// RuntimeDeps binds the real host services mounted on ctx.
func RuntimeDeps(ctx cordis.Context) (Deps, error) {
	agents, err := ctx.Require(agent.Key)
	if err != nil {
		return Deps{}, err
	}
	defaultModel, err := ctx.Require(agentdefaultmodel.Key)
	if err != nil {
		return Deps{}, err
	}
	presets, err := ctx.Require(agentpresetregistry.Key)
	if err != nil {
		return Deps{}, err
	}
	permissions, err := ctx.Require(permissionpresets.Key)
	if err != nil {
		return Deps{}, err
	}
	titles, err := ctx.Require(sessiontitle.Key)
	if err != nil {
		return Deps{}, err
	}
	workspaces, err := ctx.Require(workspace.Key)
	if err != nil {
		return Deps{}, err
	}
	return Deps{
		Agents:            registryAgents{registry: agents},
		AgentDefaultModel: defaultModelService{config: defaultModel},
		AgentPresets:      registryPresets{registry: presets},
		PermissionPresets: permissionService{service: permissions},
		SessionTitle:      titleService{service: titles},
		WorkspaceRegistry: workspaceRegistry{registry: workspaces},
	}, nil
}

// registryAgents adapts *agent.AgentRegistry to AgentCreator.
type registryAgents struct{ registry *agent.AgentRegistry }

func (a registryAgents) CreateAgent(owner cordis.Context, options agent.CreateAgentOptions) (AgentHandle, error) {
	handle, err := a.registry.Create(owner, options)
	if err != nil {
		return nil, err
	}
	return agentHandle{handle: handle}, nil
}

// agentHandle adapts one *agent.AgentHandle.
type agentHandle struct{ handle *agent.AgentHandle }

func (h agentHandle) Session() *session.Session { return h.handle.Agent.Session() }

func (h agentHandle) Followup(message llm.Message) error {
	return h.handle.Agent.Followup(message)
}

func (h agentHandle) Dispose() error { return h.handle.Dispose() }

// defaultModelService adapts *agentdefaultmodel.AgentDefaultModelConfig.
type defaultModelService struct {
	config *agentdefaultmodel.AgentDefaultModelConfig
}

func (d defaultModelService) CurrentSelection() agent.ModelSelection {
	return d.config.CurrentSelection()
}

// registryPresets adapts *agentpresetregistry.AgentPresetRegistry.
type registryPresets struct {
	registry *agentpresetregistry.AgentPresetRegistry
}

func (p registryPresets) Resolve(id string) (agentpresetregistry.AgentPreset, error) {
	return p.registry.Resolve(id)
}

func (p registryPresets) AcquireScope(id string) (ScopeLease, error) {
	lease, err := p.registry.AcquireScope(id)
	if err != nil {
		return nil, err
	}
	return lease, nil
}

func (p registryPresets) Mount(ctx cordis.Context, id string) (agentpresetregistry.AgentPreset, error) {
	return p.registry.Mount(ctx, id)
}

// permissionService adapts *permissionpresets.PermissionPresetService.
type permissionService struct {
	service *permissionpresets.PermissionPresetService
}

func (p permissionService) Resolve(name string) (permissionpresets.PresetSpec, error) {
	return p.service.Resolve(name)
}

func (p permissionService) Set(target *session.Session, name string) error {
	return p.service.Set(target, name)
}

// titleService adapts *sessiontitle.SessionTitleService.
type titleService struct {
	service *sessiontitle.SessionTitleService
}

func (t titleService) Rename(target *session.Session, title string) (*sessiontitle.SessionTitleSnapshot, error) {
	return t.service.Rename(target, title)
}

// workspaceRegistry adapts *workspace.WorkspaceRegistry.
type workspaceRegistry struct{ registry *workspace.WorkspaceRegistry }

func (w workspaceRegistry) Create(path string, title string) (WebhookWorkspace, error) {
	created, err := w.registry.Create(path, title)
	if err != nil {
		return nil, err
	}
	return created, nil
}
