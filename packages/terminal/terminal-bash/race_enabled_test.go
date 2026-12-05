//go:build race

package terminalbash

import "time"

// raceSlowdownFactor scales the wall-clock budgets the cases allow themselves
// under -race.
//
// The detector instruments every memory access and slows the hot paths by
// roughly an order of magnitude; on a loaded machine a goroutine the case
// expects to run "next" can additionally wait seconds for a CPU. Product
// defaults (Config.TimeoutMs as shipped) never scale; only the test
// configuration and the harness's own observation budgets do. Semantic
// assertions — which error settles an operation, which wait reason it reports,
// what was written in which order — never read this value.
const raceSlowdownFactor = 4

// scaledMillis multiplies a test-only millisecond budget by the race factor.
func scaledMillis(ms float64) float64 {
	return ms * raceSlowdownFactor
}

// scaledWallClock multiplies a test-only wall-clock budget by the race factor.
func scaledWallClock(budget time.Duration) time.Duration {
	return budget * raceSlowdownFactor
}
