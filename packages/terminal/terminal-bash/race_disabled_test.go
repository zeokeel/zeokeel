//go:build !race

package terminalbash

import "time"

// raceSlowdownFactor is 1 outside -race: the plain build observes the same
// budgets at full speed (see race_enabled_test.go).
const raceSlowdownFactor = 1

// scaledMillis is the identity outside -race.
func scaledMillis(ms float64) float64 {
	return ms * raceSlowdownFactor
}

// scaledWallClock is the identity outside -race.
func scaledWallClock(budget time.Duration) time.Duration {
	return budget * raceSlowdownFactor
}
