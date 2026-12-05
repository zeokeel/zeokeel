// Port of DSH packages/jobs/jobs/src/archive-admission.ts.
//
// The `job` family of the Workspace registry's archive admission: the
// background jobs a Session owns that have not settled, and their kill when
// the Session is archived with its work. Installed by every registry
// implementation through Provide, so it holds for each of them through the
// abstract List and Kill alone.

package jobs

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// InstallJobArchiveAdmission answers `workspace/session-activity` with the
// running or stopping jobs the asked Session owns, and
// `workspace/session-stop` by killing each of them. Both listeners live as
// long as ctx's fiber — the registry's own.
func InstallJobArchiveAdmission(ctx cordis.Context, registry JobRegistry) error {
	if _, err := workspace.OnSessionActivity(ctx, func(_ context.Context, request workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		jobs := runningJobs(registry, request.SessionID)
		rest, err := next()
		if err != nil || len(jobs) == 0 {
			return rest, err
		}
		items := make([]workspace.SessionActivityItem, 0, len(jobs))
		for _, job := range jobs {
			items = append(items, workspace.SessionActivityItem{ID: job.ID, Label: job.Label})
		}
		return append([]workspace.SessionActivity{{Kind: ActivityKind, Items: items}}, rest...), nil
	}); err != nil {
		return err
	}
	_, err := workspace.OnSessionStop(ctx, func(_ context.Context, request workspace.SessionActivityRequest) error {
		stopJobs(ctx, registry, request.SessionID)
		return nil
	})
	return err
}

// stopJobs kills every live job sessionID owns with the archive reason.
func stopJobs(ctx cordis.Context, registry JobRegistry, sessionID session.SessionID) {
	for _, job := range runningJobs(registry, sessionID) {
		// A producer failing on cancel must not keep the Session's other jobs
		// running once it is archived.
		if err := killContained(registry, job.ID, sessionID); err != nil {
			ctx.Logger().Warn(fmt.Sprintf(`jobs: killing "%s" for an archived Session failed: %s`, job.ID, jsString(err)), nil)
		}
	}
}

func killContained(registry JobRegistry, id JobID, owner session.SessionID) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	_, err = registry.Kill(id, &owner, "session archived")
	return err
}

// runningJobs lists the jobs the Session owns that have not settled; unowned
// jobs in the same listing belong to nobody.
func runningJobs(registry JobRegistry, owner session.SessionID) []JobView {
	var out []JobView
	for _, job := range registry.List(&owner) {
		if job.Owner != nil && *job.Owner == owner && (job.Status == StatusRunning || job.Status == StatusStopping) {
			out = append(out, job)
		}
	}
	return out
}

// jsString is JavaScript `String(error)`: `<name>: <message>`.
func jsString(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}
