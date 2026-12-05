// Port of DSH packages/experimental/liveshare/src/owner-gateway/retry-backoff.ts.
//
// Delay schedule for one connection that keeps failing. The owner host's worker
// supervisor and the gateway's per-share Relay socket both reconnect rather
// than give up, and both treat a connection that stayed up long enough as
// healthy, so the failure after one starts the delays over instead of
// continuing the previous run's growth.

package liveshare

import "time"

// RetryBackoff is the progress of one reconnect sequence.
type RetryBackoff struct {
	// DelayMs is the delay to wait before the next attempt.
	DelayMs time.Duration
	// Attempt counts attempts since the last stable connection.
	Attempt int
}

// initialRetryDelay is the delay before the first reconnect in a sequence.
const initialRetryDelay = 500 * time.Millisecond

// InitialRetryBackoff is the schedule of a connection that has not (yet)
// proven itself stable.
var InitialRetryBackoff = RetryBackoff{DelayMs: initialRetryDelay}

// RetryBackoffMax is the ceiling for the doubling delay of one share's Relay
// connection.
const RetryBackoffMax = 180 * time.Second

// RestartBackoffMax is the ceiling for the supervisor's delay before it
// replaces a crashed worker.
const RestartBackoffMax = 10 * time.Second

// RetryStable is how long a connection must stay up to count as healthy.
const RetryStable = 30 * time.Second

// RetryBackoffNext advances the schedule after one failed attempt.
func RetryBackoffNext(state RetryBackoff, maxDelay time.Duration) RetryBackoff {
	delay := state.DelayMs * 2
	if delay > maxDelay {
		delay = maxDelay
	}
	return RetryBackoff{DelayMs: delay, Attempt: state.Attempt + 1}
}

// RetryBackoffSettled is the schedule for a connection that has proven itself
// stable.
func RetryBackoffSettled() RetryBackoff { return InitialRetryBackoff }
