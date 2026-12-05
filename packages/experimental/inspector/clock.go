// Source-clock timestamps for Inspector observations.
//
// DSH publishes `performance.timeOrigin` as the source time origin and
// `performance.now()` as each record's monotonic timestamp. Go keeps the same
// two readings against process start so a Host source's time base is comparable
// with a browser Client's.

package inspector

import "time"

// processStart is the Inspector's `performance.timeOrigin` basis.
var processStart = time.Now()

// NowMonotonicMs is `performance.now()` in milliseconds since process start.
func NowMonotonicMs() float64 {
	return float64(time.Since(processStart).Microseconds()) / 1000
}

// TimeOriginMs is `performance.timeOrigin`: the wall clock at process start.
func TimeOriginMs() float64 {
	return float64(processStart.UnixNano()) / float64(time.Millisecond)
}

func nowMonotonicMs() float64 { return NowMonotonicMs() }
