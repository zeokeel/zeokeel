//go:build race

package gateway

import "time"

// observationRaceFactor scales the wall-clock windows the cases allow
// themselves under the detector. -race instruments every memory access and
// make race-hot runs many packages in parallel on a few cores, so an
// interleaving the case just arranged can need seconds to become visible.
// Semantic assertions never read this value: the budget only ever delays a
// verdict, never changes it.
const observationRaceFactor = 8

// observationBudget scales one test-only wall-clock window.
func observationBudget(window time.Duration) time.Duration { return window * observationRaceFactor }
