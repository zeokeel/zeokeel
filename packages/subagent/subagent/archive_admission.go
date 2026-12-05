// Port of DSH packages/subagent/subagent/src/archive-admission.ts.
//
// The `subagent` family of the Workspace registry's archive admission: which
// subagent descendants of a Session are still inside a turn, and how they stop
// when the Session is archived with its work. Archived ancestors also block
// later model steps, including when their Sessions have been released.

package subagent

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// ActivitySubagent is the `subagent` SessionActivityKindMap key this package
// merges into the Workspace registry's archive admission.
const ActivitySubagent = "subagent"

// installSubagentArchiveAdmission answers `workspace/session-activity` with the
// running subagent descendants of the asked Session, answers
// `workspace/session-stop` by cancelling each of them as their parent would,
// and rejects subsequent steps beneath archived ancestors. All listeners live
// as long as ctx's fiber.
//
// residentAncestors returns the verified creation ancestors for an exact
// managed Agent (nil before publication or for unmanaged Agents); identityOf
// reads the service-owned descriptor identity.
func installSubagentArchiveAdmission(
	ctx cordis.Context,
	agents *coreagent.AgentRegistry,
	residentAncestors func(agent coreagent.Agent) ([]session.SessionID, bool),
	identityOf func(sess *session.Session) *IdentityProjection,
) error {
	ancestorsOf := func(agent coreagent.Agent) []session.SessionID {
		if ancestors, ok := residentAncestors(agent); ok {
			return ancestors
		}
		return headerAncestors(agents, agent)
	}
	runningDescendants := func(sessionID session.SessionID) []coreagent.Agent {
		var running []coreagent.Agent
		for _, agent := range agents.List() {
			if agent.Status() != coreagent.StatusRunning {
				continue
			}
			for _, ancestor := range ancestorsOf(agent) {
				if ancestor == sessionID {
					running = append(running, agent)
					break
				}
			}
		}
		return running
	}
	if _, err := workspace.OnSessionActivity(ctx, func(c context.Context, request workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		running := runningDescendants(request.SessionID)
		rest, nextErr := next()
		if nextErr != nil {
			return nil, nextErr
		}
		if len(running) == 0 {
			return rest, nil
		}
		items := make([]workspace.SessionActivityItem, 0, len(running))
		for _, child := range running {
			items = append(items, describeActivity(child, identityOf(child.Session())))
		}
		own := workspace.SessionActivity{Kind: ActivitySubagent, Items: items}
		return append([]workspace.SessionActivity{own}, rest...), nil
	}); err != nil {
		return err
	}
	if _, err := workspace.OnSessionStop(ctx, func(_ context.Context, request workspace.SessionActivityRequest) error {
		for _, child := range runningDescendants(request.SessionID) {
			if err := child.Cancel(session.AgentCancelCause{Kind: "parent"}, nil); err != nil {
				// One child refusing its cancel must not keep its siblings
				// running for an archived parent.
				ctx.Logger().Warn(fmt.Sprintf("subagent: cancelling \"%s\" for an archived Session failed: %v", child.ID(), err), nil)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	_, err := coreagent.OnPreStep(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		archived, ok := archivedSessionIDs(ctx)
		if ok {
			for _, ancestor := range ancestorsOf(payload.Agent) {
				for _, id := range archived {
					if id == ancestor {
						return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
					}
				}
			}
		}
		return next()
	})
	return err
}

// archivedSessionIDs reads the Workspace registry's archive set.
func archivedSessionIDs(ctx cordis.Context) ([]session.SessionID, bool) {
	registry, ok := cordis.Get(ctx, workspace.Key)
	if !ok || registry == nil {
		return nil, false
	}
	return registry.ArchivedSessionIDs(), true
}

// headerAncestors is header-only ancestry for Agents without a published
// Activation. It includes an offline direct creator; ordinary forks stop the
// chain and cycles terminate.
func headerAncestors(agents *coreagent.AgentRegistry, agent coreagent.Agent) []session.SessionID {
	ancestors := []session.SessionID{}
	visited := map[session.SessionID]struct{}{agent.ID(): {}}
	header := agent.Session().Header()
	for header.Origin == session.OriginSubagent && header.ParentSession != "" {
		if _, seen := visited[header.ParentSession]; seen {
			break
		}
		parentID := header.ParentSession
		ancestors = append(ancestors, parentID)
		visited[parentID] = struct{}{}
		parent, ok := agents.Get(parentID)
		if !ok || parent == nil {
			break
		}
		header = parent.Session().Header()
	}
	return ancestors
}

// describeActivity reports the child's current projected label only when its
// descriptor belongs to the child's own log; inherited, absent, or invalid
// identities yield the id alone.
func describeActivity(child coreagent.Agent, identity *IdentityProjection) workspace.SessionActivityItem {
	item := workspace.SessionActivityItem{ID: string(child.ID())}
	if identity != nil && child.Session().IsOwnSeq(identity.Seq) {
		item.Label = identity.Label
	}
	return item
}
