// Port of DSH packages/core/agent/src/archive-admission.ts.
//
// The `turn` family of the Workspace registry's archive admission: whether a
// Session's own Agent is inside a turn, and its cancel when the Session is
// archived with its work. Installed by the registry's activation, so it
// answers for every Agent the registry publishes.

package agent

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// installTurnArchiveAdmission answers `workspace/session-activity` with the
// `turn` family while the Session's Agent is running, and
// `workspace/session-stop` by cancelling that turn the way the user's own
// stop does — Cancel({kind: 'user'}), but without the stop button's
// KeepInbox, so queued input is discarded with a logged inbox splice instead
// of waking the archived Session later. Both listeners live as long as ctx's
// fiber.
func installTurnArchiveAdmission(ctx cordis.Context, lookup func(sessionID session.SessionID) Agent) error {
	if _, err := workspace.OnSessionActivity(ctx, func(_ context.Context, request workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		agent := lookup(request.SessionID)
		running := agent != nil && agent.Status() == StatusRunning
		rest, err := next()
		if err != nil || !running {
			return rest, err
		}
		return append([]workspace.SessionActivity{{Kind: ActivityTurn}}, rest...), nil
	}); err != nil {
		return err
	}
	_, err := workspace.OnSessionStop(ctx, func(_ context.Context, request workspace.SessionActivityRequest) error {
		if agent := lookup(request.SessionID); agent != nil && agent.Status() == StatusRunning {
			return agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return nil
	})
	return err
}
