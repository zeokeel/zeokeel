// Port of DSH apps/desktop-host/src/quit-inspection.ts.
//
// Quit-time inspection of interruptible work and armed scheduled reminders for
// the shell: what quitting the Host now would affect.

package desktophost

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// DesktopQuitInspection is what quitting the Host now would affect.
type DesktopQuitInspection struct {
	// ActiveTasks is work the shared update-restart check also counts:
	// running agents, queued messages, live jobs.
	ActiveTasks bool
	// ScheduledTasks is a loaded Session holding a scheduled reminder whose
	// timer is armed in this process.
	ScheduledTasks bool
}

// InstallDesktopQuitInspection registers the quit inspector on the owning Host
// context; disposal makes the inspector reject.
//
// The inspector reports active tasks together with armed reminders of the
// loaded sessions (the `schedule` family of `workspace/session-activity`);
// reminders in sessions that were never loaded during this run cannot fire and
// are not counted.
func InstallDesktopQuitInspection(ctx cordis.Context) (func(context.Context) (DesktopQuitInspection, error), error) {
	stopped := false
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { stopped = true }}
	}); err != nil {
		return nil, err
	}
	inspect := func(signal context.Context) (DesktopQuitInspection, error) {
		if stopped {
			return DesktopQuitInspection{}, errors.New("desktop quit: Host is stopping")
		}
		registry, hasAgents := ctx.Get(agent.Key)
		jobRegistry, hasJobs := ctx.Get(jobs.Key)
		if !hasAgents || !hasJobs {
			return DesktopQuitInspection{}, errors.New("desktop quit: task services are unavailable")
		}
		return QuitInspection(ctx, signal, registry.List(), jobRegistry)
	}
	return inspect, nil
}

// QuitInspection computes one inspection for a given roster. It is separate
// from the registered inspector so the counting rule is testable with fake
// agents and jobs.
func QuitInspection(ctx cordis.Context, signal context.Context, liveAgents []agent.Agent, registry jobs.JobRegistry) (DesktopQuitInspection, error) {
	inspection := DesktopQuitInspection{ActiveTasks: HasDesktopActiveTasks(liveAgents, registry)}
	for _, live := range liveAgents {
		if signal != nil {
			select {
			case <-signal.Done():
				return DesktopQuitInspection{}, signal.Err()
			default:
			}
		}
		activity, err := workspace.SessionActivityOf(ctx, live.ID())
		if err != nil {
			return DesktopQuitInspection{}, err
		}
		for _, entry := range activity {
			if entry.Kind == ActivitySchedule {
				inspection.ScheduledTasks = true
				break
			}
		}
		if inspection.ScheduledTasks {
			break
		}
	}
	return inspection, nil
}

// ActivitySchedule is the `schedule` provider family key of the Workspace
// registry's session activity (DSH `workspace/session-activity` kind).
const ActivitySchedule = "schedule"
