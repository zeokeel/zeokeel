// Port of DSH packages/api/job-controller/src/rows.ts.
//
// Per-session roster generations: the caller-visible job set, replaced whole
// after every lifecycle change.

package jobcontroller

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// RowsOptions bounds one roster generation's cadence.
type RowsOptions struct {
	// FlushMs is the coalescing window after a lifecycle event.
	FlushMs int64
}

// streamJobRows streams the jobs one session can see: one frame on open,
// then one after every lifecycle commit touching a visible job, coalesced
// over FlushMs. Output appends never refresh the roster.
func streamJobRows(registry JobRegistry, request JobListRequest, options RowsOptions, signal context.Context, yield func(JobListFrame) error) error {
	if err := context.Cause(signal); err != nil {
		return err
	}
	waiter := NewOutputWaiter()
	// Subscribe before the first read so a commit between the read and the
	// wait cannot be missed.
	unsubscribe := registry.Events().Subscribe(jobs.JobEventFilter{Owners: "all"}, func(event JobEvent) {
		if event.Type == "output" || event.Job == nil {
			return
		}
		if owner := event.Job.Owner; owner == nil || *owner == request.SessionID {
			waiter.Wake()
		}
	})
	defer unsubscribe()
	caller := request.SessionID
	if err := yield(JobListFrame{Type: "rows", Jobs: nonNil(registry.List(&caller))}); err != nil {
		return err
	}
	for {
		waiter.Wait(signal)
		// Let a burst of commits settle into one frame.
		sleep(options.FlushMs, signal)
		if signal.Err() != nil {
			return nil
		}
		if err := yield(JobListFrame{Type: "rows", Jobs: nonNil(registry.List(&caller))}); err != nil {
			return err
		}
	}
}

func nonNil(jobs []JobView) []JobView {
	if jobs == nil {
		return []JobView{}
	}
	return jobs
}
