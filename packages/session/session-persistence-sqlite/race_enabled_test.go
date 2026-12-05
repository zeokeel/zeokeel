//go:build race

package sessionpersistencesqlite

import "time"

// raceSlowdownFactor scales the wall-clock budgets the cases allow themselves
// under -race.
//
// The detector instruments every memory access and slows the hot paths by
// roughly an order of magnitude; on a loaded machine a goroutine the case
// expects to run "next" can additionally wait seconds for a CPU. The deadlines
// the cases pin are product values (commitCoalesceMax and the archiver's
// staging window) and never scale, but the *budget the harness allows itself*
// to observe them (poll grace, cleanup window, case deadline) is an artifact of
// the build and scales here. Semantic assertions — how many commits, which
// events, in what order — never read this value.
const raceSlowdownFactor = 4

// scaledWallClock multiplies a test-only wall-clock budget by the race factor,
// so the same case pins the same product deadline while tolerating the build's
// slower observation and scheduling.
func scaledWallClock(budget time.Duration) time.Duration {
	return budget * raceSlowdownFactor
}
