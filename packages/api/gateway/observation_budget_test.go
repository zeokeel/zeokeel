//go:build !race

package gateway

import "time"

// observationRaceFactor is 1 outside -race: the plain build observes the same
// interleavings with the case's own budget.
const observationRaceFactor = 1

// observationBudget scales one test-only wall-clock window.
func observationBudget(window time.Duration) time.Duration { return window * observationRaceFactor }
