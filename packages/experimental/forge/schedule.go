// Port of DSH packages/experimental/forge/src/schedule.ts.
//
// Poll cadence for watched change requests.

package forge

// PollIntervals are the resolved intervals that pace polling, in
// milliseconds.
type PollIntervals struct {
	// ActiveIntervalMs is the delay while checks run, and once after a status
	// first reports an unknown mergeability.
	ActiveIntervalMs int64
	// IdleIntervalMs is the delay for a closed request or an open request
	// whose checks have settled.
	IdleIntervalMs int64
	// MaxBackoffMs is the largest delay after consecutive failures.
	MaxBackoffMs int64
}

// NextPollDelay chooses the delay before the poll after a status. Merged
// change requests stop polling, while closed ones use the idle cadence to
// detect reopening. An unknown mergeability, which a code host reports while it
// computes one, earns the active interval for one poll; a change request that
// reports it again waits the idle interval.
//
// The second result is false after a terminal state (no poll).
func NextPollDelay(status ChangeRequestBrief, intervals PollIntervals, unknownBefore bool) (int64, bool) {
	if status.State == StateMerged {
		return 0, false
	}
	if status.State == StateClosed {
		return intervals.IdleIntervalMs, true
	}
	computing := status.Mergeability == Unknown && !unknownBefore
	if status.ChecksRollup == RollupPending || computing {
		return intervals.ActiveIntervalMs, true
	}
	return intervals.IdleIntervalMs, true
}

// BackoffDelay chooses the delay before the poll after a failed one: the active
// interval doubled for each consecutive failure, up to MaxBackoffMs.
func BackoffDelay(failures int, intervals PollIntervals) int64 {
	delay := intervals.ActiveIntervalMs
	for i := 0; i < failures && delay < intervals.MaxBackoffMs; i++ {
		delay *= 2
	}
	if delay > intervals.MaxBackoffMs {
		return intervals.MaxBackoffMs
	}
	return delay
}
