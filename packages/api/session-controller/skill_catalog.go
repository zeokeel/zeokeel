// Port of DSH packages/api/session-controller/src/skill-catalog.ts.
//
// Session-addressed, cold-readable skill catalog Remote: it reads one
// Session's composition (its recorded working directory and Agent preset)
// without activating a cold Agent, then lists the user-invocable skills that
// composition makes visible.

package sessioncontroller

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	presets "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

// serviceSessionSkillCatalog is DSH's `sessionSkillCatalog` service: the Host
// owner of the Session-addressed `skills` Remote namespace.
const serviceSessionSkillCatalog = "sessionSkillCatalog"

// SessionSkillCatalogKey resolves the `sessionSkillCatalog` service.
var SessionSkillCatalogKey = cordis.NewServiceKey[*SessionSkillCatalog](serviceSessionSkillCatalog)

// SkillsNamespace is the Remote namespace (`ctx.remote.skills`).
const SkillsNamespace = "skills"

// SkillListRequest is DSH `SkillListRequest`: the Session whose cwd and preset
// select the catalog view.
type SkillListRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// SkillListEntry is one user-invocable skill without its body.
type SkillListEntry struct {
	// Path is the absolute SKILL.md path when a filesystem provider supplied it.
	Path string `json:"path,omitempty"`
	// Name is the kebab-case identifier referenced as `/name`.
	Name string `json:"name"`
	// Description is the short routing description.
	Description string `json:"description"`
	// WhenToUse is optional extra routing guidance.
	WhenToUse string `json:"whenToUse,omitempty"`
	// ModelInvocable is whether the same skill is also advertised to the model.
	ModelInvocable bool `json:"modelInvocable"`
}

// SkillListValue is DSH `SkillListValue`.
type SkillListValue struct {
	Skills []SkillListEntry `json:"skills"`
}

// SessionSkillCatalog is DSH's SessionSkillCatalog: the Host service backing
// `ctx.remote.skills` without activating a cold Agent.
type SessionSkillCatalog struct {
	controller *SessionController
}

// SkillList is `skills/list` on the owning service.
func (s *SessionSkillCatalog) SkillList(
	inv *gateway.Invocation, request SkillListRequest,
) (SkillListValue, error) {
	return s.controller.SkillList(inv, request)
}

// SkillList is `skills/list`: list the user-invocable skills visible to one
// Session composition.
func (c *SessionController) SkillList(
	inv *gateway.Invocation, request SkillListRequest,
) (SkillListValue, error) {
	signal := invocationSignal(inv)
	sessionID := request.SessionID
	cwd, agentPreset, err := c.sessionCatalogContext(sessionID, signal)
	if err != nil {
		return SkillListValue{}, err
	}

	agents, _ := cordis.Get(c.ctx, agent.Key)
	var live agent.Agent
	if agents != nil {
		live, _ = agents.Get(sessionID)
	}
	registry, lease, err := c.skillRegistryFor(live, agentPreset)
	if err != nil {
		return SkillListValue{}, err
	}
	if lease != nil {
		defer func() { _ = lease.Dispose() }()
	}

	// The view scope is the live Agent, or the retained cold preset scope.
	var viewScope scope.ScopeKey
	if live != nil {
		viewScope = scope.ScopeKey(live)
	} else if lease != nil {
		viewScope = lease.Key
	}
	listed, err := registry.List(skill.SkillViewOptions{
		SkillLookupOptions: skill.SkillLookupOptions{Cwd: cwd, Signal: signal},
		Scope:              viewScope,
	})
	if err != nil {
		return SkillListValue{}, gateway.NewRemoteError("gateway/internal",
			"skill listing failed: "+stringOfError(err), map[string]any{})
	}
	skills := make([]SkillListEntry, 0, len(listed))
	for _, candidate := range listed {
		if !skill.IsUserInvocable(candidate.Invocation) {
			continue
		}
		skills = append(skills, SkillListEntry{
			Path:           candidate.Path,
			Name:           candidate.Name,
			Description:    candidate.Description,
			WhenToUse:      candidate.WhenToUse,
			ModelInvocable: candidate.Invocation.ModelInvocable,
		})
	}
	return SkillListValue{Skills: skills}, nil
}

// sessionCatalogContext reads the Session's recorded working directory and
// Agent preset, substituting the live Agent's ensured directory when one
// exists. Cold Sessions keep the recorded projection, then the header, then
// the deployment default, exactly as DSH does.
func (c *SessionController) sessionCatalogContext(
	sessionID session.SessionID, signal context.Context,
) (string, string, error) {
	engine, ok := cordis.Get(c.ctx, sessionquery.Key)
	if !ok || engine == nil {
		return "", "", gateway.NewRemoteError("gateway/internal",
			"session query is unavailable", map[string]any{})
	}
	observation, err := engine.ObserveSession(sessionID, sessionquery.SessionObservationOptions{Signal: signal})
	if err != nil {
		var queryError *sessionquery.SessionQueryError
		if errors.As(err, &queryError) && queryError.Code == sessionquery.CodeSessionNotFound {
			return "", "", gateway.NewRemoteError("session/not-found",
				`session "`+string(sessionID)+`" not found`, map[string]any{"sessionId": string(sessionID)})
		}
		return "", "", gateway.NewRemoteError("gateway/internal",
			`session "`+string(sessionID)+`" could not be inspected: `+err.Error(), map[string]any{})
	}
	defer observation.Dispose()
	if observation.Projections == nil {
		return "", "", gateway.NewRemoteError("gateway/internal",
			`session "`+string(sessionID)+`" could not be inspected: `+
				"skill catalog requires a projected Session observation", map[string]any{})
	}
	var cwd string
	if recorded, ok := projectionText(observation.Projections.Values[workingdirectory.ProjectionKey]); ok {
		cwd = recorded
	}
	if cwd == "" {
		cwd = observation.Header.Cwd
	}
	var agentPreset string
	if recorded, ok := projectionText(observation.Projections.Values[presets.ProjectionKey]); ok {
		agentPreset = recorded
	}
	if directory, ok := cordis.Get(c.ctx, workingdirectory.Key); ok && directory != nil {
		if cwd == "" {
			cwd = directory.DefaultDirectory
		}
	}
	if agents, ok := cordis.Get(c.ctx, agent.Key); ok && agents != nil {
		if live, found := agents.Get(sessionID); found && live != nil {
			if directory, ok := cordis.Get(c.ctx, workingdirectory.Key); ok && directory != nil {
				ensured, err := directory.Ensure(signal, live)
				if err != nil {
					return "", "", gateway.NewRemoteError("gateway/internal",
						`session "`+string(sessionID)+`" could not be inspected: `+err.Error(), map[string]any{})
				}
				cwd = ensured
			}
		}
	}
	return cwd, agentPreset, nil
}

// skillRegistryFor picks the registry one composition reads: a live Agent's
// preset-scoped `skills` service, otherwise a retained (or the global)
// registry. The returned lease must be released after the read.
func (c *SessionController) skillRegistryFor(
	live agent.Agent, agentPreset string,
) (*skill.SkillRegistry, *presets.ScopeLease, error) {
	registry := c.globalSkills()
	if live != nil {
		if scoped, ok := c.presetService(live.Ctx(), "skills"); ok {
			if concrete, ok := scoped.(*skill.SkillRegistry); ok {
				registry = concrete
			}
		}
		return registry, nil, c.requireSkillRegistry(registry)
	}
	// A cold Session reads the global registry inside the recorded preset's
	// retained scope; an unknown or unusable preset falls back to no scope.
	if presets := c.presets(); presets != nil {
		if lease, err := presets.AcquireScope(agentPreset); err == nil {
			if err := c.requireSkillRegistry(registry); err != nil {
				_ = lease.Dispose()
				return nil, nil, err
			}
			return registry, lease, nil
		}
	}
	return registry, nil, c.requireSkillRegistry(registry)
}

// requireSkillRegistry reports DSH's absence diagnostic.
func (c *SessionController) requireSkillRegistry(registry *skill.SkillRegistry) error {
	if registry == nil {
		return gateway.NewRemoteError("gateway/internal",
			"skill registry is absent: neither this session's agent preset nor the host composition mounts "+
				"@deepseek-ai/dsh-skill", map[string]any{})
	}
	return nil
}

// globalSkills resolves `ctx.skills`.
func (c *SessionController) globalSkills() *skill.SkillRegistry {
	service, ok := cordis.Get(c.ctx, skill.Key)
	if !ok || service == nil {
		return nil
	}
	return service
}

// presets resolves `ctx.agentPresets`.
func (c *SessionController) presets() *presets.AgentPresetRegistry {
	service, ok := cordis.Get(c.ctx, presets.Key)
	if !ok || service == nil {
		return nil
	}
	return service
}

// presetService reads a service supplied inside an Agent's isolated preset
// revision (DSH `agentPresets.serviceFor(agent, name)`).
func (c *SessionController) presetService(agentCtx cordis.Context, name string) (any, bool) {
	registry := c.presets()
	if registry == nil {
		return nil, false
	}
	return registry.ServiceFor(agentCtx, name)
}

// registerSkillCatalog contributes the `skills` Remote namespace when the
// services DSH's SessionSkillCatalog injects are mounted (`agents`,
// `sessionQuery`, `workingDirectory`; the registry itself is resolved per
// call, because a preset scope may own the one that serves a Session).
func (c *SessionController) registerSkillCatalog() error {
	if _, ok := cordis.Get(c.ctx, agent.Key); !ok {
		return nil
	}
	if _, ok := cordis.Get(c.ctx, sessionquery.Key); !ok {
		return nil
	}
	if _, ok := cordis.Get(c.ctx, workingdirectory.Key); !ok {
		return nil
	}
	catalog := &SessionSkillCatalog{controller: c}
	if _, err := c.ctx.Provide(SessionSkillCatalogKey, catalog); err != nil {
		return err
	}
	_, err := gateway.Register(c.ctx, skillCatalogMethods...)
	return err
}

// stringOfError is DSH `String(error)`: `<name>: <message>`, where a plain
// Error's name is "Error" (JS prints the constructor name beside the message).
func stringOfError(err error) string {
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		name = named.ErrorName()
	}
	return name + ": " + err.Error()
}

// projectionText reads a projection view value as text: the projection
// definitions view a `*string` (nil = absent), while a test may store a plain
// string.
func projectionText(value any) (string, bool) {
	switch recorded := value.(type) {
	case *string:
		if recorded == nil {
			return "", false
		}
		return *recorded, true
	case string:
		return recorded, true
	}
	return "", false
}
