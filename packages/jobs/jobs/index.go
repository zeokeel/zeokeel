// Port of DSH packages/jobs/jobs/src/index.ts.
//
// The background-job Service Definition (`ctx.jobs`). It owns the contract
// for job ids, session-scoped access, lifecycle state, the per-job output
// ring — one bounded stream that the model consumes through a registry-kept
// cursor and that any number of observers read at absolute byte offsets —
// and the event stream announcing every commit, while producers retain their
// execution resources.

package jobs

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// ServiceName is the Cordis service name (`ctx.jobs`).
const ServiceName = "jobs"

// Key is the typed handle of the `jobs` service.
var Key = cordis.NewServiceKey[JobRegistry](ServiceName)

// Kill outcomes.
const (
	KillRequested       = "requested"
	KillAlreadyFinished = "already-finished"
)

// JobRegistry is the abstract background job registry (DSH abstract class
// `JobRegistry`). An implementation registers itself with Provide, which also
// installs the archive admission every implementation carries.
//
// Implementations must honor the DSH semantics: registrations outlive
// producer and controller fibers; owned-job access is fenced by the owner's
// session id; settlement is first-wins; a settled record stays listed until
// its owner's disposal, service disposal, or an explicit Remove; Start
// refuses work while no attached controller serves the spec's owner; every
// job owns one bounded output ring. A nil caller is an unowned read.
type JobRegistry interface {
	// Events is the lifecycle and output event stream.
	Events() JobEvents
	// Start preflights and atomically registers work; returns the
	// registry-issued `<kind>-<short-uuid>` id.
	Start(spec JobSpec) (JobID, error)
	// List lists caller-owned and unowned jobs in registration order.
	List(caller *session.SessionID) []JobView
	// Get projects one job without changing its cursor.
	Get(id JobID, caller *session.SessionID) (JobView, error)
	// Read consumes the ring from the model cursor.
	Read(id JobID, caller *session.SessionID) (JobRead, error)
	// ReadAt reads retained output without moving the model cursor.
	ReadAt(id JobID, from int64, caller *session.SessionID) (JobOutputRead, error)
	// Kill requests cancellation, then marks the job stopping; reason ""
	// means absent. Returns KillRequested or KillAlreadyFinished.
	Kill(id JobID, caller *session.SessionID, reason string) (string, error)
	// Wait waits for settlement or timeout without cancelling the job;
	// signal cancels the wait itself.
	Wait(signal context.Context, id JobID, timeoutMs float64, caller *session.SessionID) (JobView, error)
	// Remove drops one settled job's record and announces `removed`.
	Remove(id JobID, caller *session.SessionID) error
	// AttachController attaches an effect-scoped controller that can read
	// and stop jobs; the returned disposer detaches it.
	AttachController(name string) func()
}

// Provide registers registry as `ctx.jobs` on ctx and installs its archive
// admission (DSH: the abstract constructor's `super(ctx, 'jobs')` and
// `installJobArchiveAdmission(ctx, this)`). Loading a second implementation
// fails with the kernel's duplicate-service error.
func Provide(ctx cordis.Context, registry JobRegistry) (*cordis.Disposer, error) {
	if err := InstallJobArchiveAdmission(ctx, registry); err != nil {
		return nil, err
	}
	return ctx.Provide(Key, registry)
}
