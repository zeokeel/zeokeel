//go:build !race

package sessionpersistencesqlite

import "time"

// raceSlowdownFactor is 1 outside -race: the plain build observes the same
// wall-clock budgets at full speed (see race_enabled_test.go).
const raceSlowdownFactor = 1

// scaledWallClock is the identity outside -race.
func scaledWallClock(budget time.Duration) time.Duration {
	return budget * raceSlowdownFactor
}
