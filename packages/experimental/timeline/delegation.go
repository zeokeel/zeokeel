// Port of DSH packages/experimental/timeline/src/delegation.ts.

package timeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// EventInstallation collects the Timeline installations that can manage one
// Agent (scope-filtered emit; args: [*[]*TimelineInstallation]).
const EventInstallation = "timeline/installation"

var planningTools = []string{ToolTree, ToolTasks, ToolPull, ToolRead, ToolReply}

// isWorker: Session ancestry alone also describes user forks; only origin
// identifies delegated work.
func isWorker(agent coreagent.Agent) bool {
	return agent != nil && agent.Session() != nil && agent.Session().Header().Origin == session.OriginSubagent
}

// OwnsAgent reports whether this installation owns an agent's planning tools.
type OwnsAgent func(agent coreagent.Agent) bool

// TimelineInstallation is one Timeline installation and the scope it
// registered its tools in; nil is the unscoped context.
type TimelineInstallation struct {
	Scope scope.ScopeKey
}

// planningOwner: the nearest installation in an Agent's scope chain owns the
// Agent, so an enclosing installation cannot also manage an Agent under a
// scoped one.
func planningOwner(ctx cordis.Context) (OwnsAgent, error) {
	own := &TimelineInstallation{Scope: scope.ScopeOf(ctx)}
	if _, err := scope.On(ctx, EventInstallation, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if installations, ok := args[0].(*[]*TimelineInstallation); ok && installations != nil {
				*installations = append(*installations, own)
			}
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	return func(agent coreagent.Agent) bool {
		if agent == nil {
			return false
		}
		installations := []*TimelineInstallation{}
		scope.Emit(ctx, scope.ScopeTarget(agent, agent), EventInstallation, &installations)
		for _, key := range append(scope.ScopeChainOf(agent), nil) {
			for _, installation := range installations {
				if installation.Scope == key {
					return installation == own
				}
			}
		}
		return false
	}, nil
}

// delegationContext reads loaded ancestry only. IDs are assignment
// references, never cross-session capabilities.
func delegationContext(ctx cordis.Context, agent coreagent.Agent, storage *TimelineStorage) string {
	header := agent.Session().Header()
	if header.ParentSession == "" {
		return "Report assigned work to the delegating agent."
	}
	parent := string(header.ParentSession)
	store, _ := cordis.Get(ctx, session.Key)
	get := func(id string) *session.Session {
		if store == nil {
			return nil
		}
		s, ok := store.Get(session.SessionID(id))
		if !ok {
			return nil
		}
		return s
	}
	seen := map[string]bool{string(agent.Session().ID()): true}
	owner := get(parent)
	for owner != nil && owner.Header().Origin == session.OriginSubagent {
		if seen[string(owner.ID())] {
			return fmt.Sprintf("Report assigned work to parent %s.", parent)
		}
		seen[string(owner.ID())] = true
		next := owner.Header().ParentSession
		if next == "" {
			owner = nil
		} else {
			owner = get(string(next))
		}
	}
	var tree *Tree
	if owner != nil && storage.Available(owner) {
		view := storage.StateOf(owner).View
		if view != nil {
			for index := range view.Trees {
				if Ref(view.Trees[index].ID) == view.ActiveTreeID {
					tree = &view.Trees[index]
					break
				}
			}
		}
	}
	text := "Timeline delegation: parent " + parent
	if owner != nil {
		text += "; plan owner " + string(owner.ID())
	}
	if tree != nil {
		text += "; current tree " + tree.ID + ": " + stringify(tree.Title)
	}
	return text + ". These are references, not assignments. Use the tree/task IDs in the latest assignment message; report missing IDs to the parent."
}

// installDelegation: workers report to their parent; only managers can use
// Timeline's session-local tools.
func installDelegation(ctx cordis.Context, owns OwnsAgent) error {
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return errors.New("timeline: the tools service is not available")
	}
	var mu sync.Mutex
	masks := map[coreagent.Agent]*cordis.Disposer{}
	attach := func(agent coreagent.Agent) {
		if !isWorker(agent) || !owns(agent) {
			return
		}
		mu.Lock()
		_, exists := masks[agent]
		mu.Unlock()
		if exists {
			return
		}
		mask, err := service.Restrict(agent.Ctx(), tools.ToolRestriction{Deny: slices.Clone(planningTools)})
		if err != nil {
			ctx.Logger().Warn("Timeline could not mask delegated planning tools: "+err.Error(), nil)
			return
		}
		mu.Lock()
		if _, exists := masks[agent]; exists {
			mu.Unlock()
			mask.Dispose()
			return
		}
		masks[agent] = mask
		mu.Unlock()
	}
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		attach(payload.Agent)
		return nil
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		mu.Lock()
		mask := masks[payload.Agent]
		delete(masks, payload.Agent)
		mu.Unlock()
		if mask != nil {
			mask.Dispose()
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("timeline: delegated planning masks", func() cordis.Effect {
		return cordis.Effect{func() {
			mu.Lock()
			current := masks
			masks = map[coreagent.Agent]*cordis.Disposer{}
			mu.Unlock()
			for _, mask := range current {
				mask.Dispose()
			}
		}}
	}); err != nil {
		return err
	}
	// Also deny stale calls and explicit agent-local overrides, which bypass inherited masks.
	if _, err := service.Guard(ctx, func(exec *tools.ToolExecution) *tools.ToolGuardDenial {
		if exec.Agent != nil && isWorker(exec.Agent) && owns(exec.Agent) && slices.Contains(planningTools, exec.Name) {
			return &tools.ToolGuardDenial{
				Reason: "The delegating agent owns the shared task tree. Report assigned IDs, progress, blockers, and results to your parent instead.",
				Info:   &tools.ToolErrorInfo{Name: "TimelineError", Code: CodeToolUnavailable},
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if registry, ok := cordis.Get(ctx, coreagent.Key); ok && registry != nil {
		for _, agent := range registry.List() {
			attach(agent)
		}
	}
	return nil
}
