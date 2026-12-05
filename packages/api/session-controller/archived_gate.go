// Port of DSH packages/api/session-controller/src/archived-session-gate.ts.
//
// The controller's admission gate for archived Sessions: an archived Session,
// or a subagent descendant of one, must not run a model step until it is
// restored. The work a Session still runs is reported and stopped by its
// owners — the Agent registry (`turn`), the job registry seam (`job`), the
// Subagent runtime (`subagent`), and the Schedule plugin (`schedule`) —
// through the Workspace registry's archive-admission events. The Subagent
// runtime also checks its retained ancestry before each step, so a released
// intermediate Session cannot hide an archived ancestor.

package sessioncontroller

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// registerArchivedSessionGate installs the `agent/pre-step` admission gate when
// the Agent registry, Session store and Workspace registry are mounted (DSH
// `ctx.plugin(ArchivedSessionGate)`).
func (c *SessionController) registerArchivedSessionGate() error {
	if _, ok := cordis.Get(c.ctx, agent.Key); !ok {
		return nil
	}
	if _, ok := cordis.Get(c.ctx, session.Key); !ok {
		return nil
	}
	if _, ok := cordis.Get(c.ctx, workspace.Key); !ok {
		return nil
	}
	_, err := agent.OnPreStep(c.ctx, func(
		_ context.Context, payload agent.PreStepPayload, next func() (agent.PreStepDecision, error),
	) (agent.PreStepDecision, error) {
		if underArchivedSession(c.ctx, payload.Agent) {
			return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
		}
		return next()
	})
	return err
}

// underArchivedSession reports whether the Agent's Session, or a Session above
// it in its subagent lineage, is archived. This header-only check follows the
// durable fields through subagent-origin Sessions only: a fork of an archived
// Session is an independent conversation. The Subagent runtime separately
// checks managed ancestry when an intermediate Session is unavailable here.
func underArchivedSession(ctx cordis.Context, subject agent.Agent) bool {
	registry, ok := cordis.Get(ctx, workspace.Key)
	if !ok || registry == nil || subject == nil {
		return false
	}
	archived := registry.ArchivedSessionIDs()
	if len(archived) == 0 {
		return false
	}
	stores, ok := cordis.Get(ctx, session.Key)
	if !ok || stores == nil {
		return false
	}
	header := subject.Session().Header()
	visited := map[session.SessionID]struct{}{}
	for {
		if _, seen := visited[header.ID]; seen {
			return false
		}
		for _, id := range archived {
			if id == header.ID {
				return true
			}
		}
		visited[header.ID] = struct{}{}
		if header.Origin != session.OriginSubagent || header.ParentSession == "" {
			return false
		}
		parent, found := stores.Get(header.ParentSession)
		if !found || parent == nil {
			for _, id := range archived {
				if id == header.ParentSession {
					return true
				}
			}
			return false
		}
		header = parent.Header()
	}
}
