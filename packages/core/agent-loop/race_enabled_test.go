//go:build race

package agentloop

import "time"

// raceSlowdownFactor scales the wall-clock budgets the cases allow themselves
// under -race.
//
// The detector instruments every memory access and slows the hot paths by
// roughly an order of magnitude; on a loaded machine (make race-hot runs the
// hot packages in parallel on a handful of cores) a goroutine the case expects
// to run "next" can additionally wait seconds for a CPU. Product values
// (disposalQuiescenceTimeout as shipped, the loop's own teardown bounds) never
// scale, but the *budget the harness allows itself* to observe them — poll
// windows and hang guards — is an artifact of the build and scales here.
// Semantic assertions — did the reloaded agent appear, which status it
// reports, what the history holds — never read this value, so the scaled
// budget can only delay a verdict, never change it.
const raceSlowdownFactor = 4

// scaledWallClock multiplies a test-only wall-clock budget by the race factor,
// so the same case pins the same expectation while tolerating the build's
// slower observation and scheduling.
func scaledWallClock(budget time.Duration) time.Duration {
	return budget * raceSlowdownFactor
}
