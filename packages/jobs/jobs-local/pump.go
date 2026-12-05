// Port of DSH packages/jobs/jobs-local/src/pump.ts.
//
// The registry-owned pull pump: copies a job's JobOutputSources into its ring
// at a bounded cadence and drains them once more after the producer settles,
// so the ring holds every byte before settlement trims and closes it. A lossy
// source read lands as a gap chunk; the spill file a source keeps is reported
// to the sink on every read, because that reference outlives any chunk. Pure
// utility — no cordis, no timers retained past settlement.

package jobslocal

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// PumpHandle is one pump run; Done closes after the final post-settlement
// drain.
type PumpHandle struct {
	Done <-chan struct{}
}

// PumpSink is where a pump delivers what it reads.
type PumpSink struct {
	// Append appends copied text to the ring.
	Append func(text string, options jobs.JobAppendOptions)
	// Spill records the spill file source index advertised on its latest
	// read; called on every read, with "" when the source keeps none or
	// withdrew it.
	Spill func(index int, path string)
}

// StartPump drains every source in slice order, sleeps pollMs or until
// `until` closes, repeats, then drains one final time. A lossy source read
// appends its surviving tail with GapBefore. Sources drain in slice order each
// round, so cross-source reordering is bounded by pollMs. The wait holds
// constant resources however long the job runs: one pending timer at a time.
func StartPump(sources []jobs.JobOutputSource, sink PumpSink, pollMs float64, until <-chan struct{}) (PumpHandle, error) {
	if math.IsNaN(pollMs) || math.IsInf(pollMs, 0) || pollMs <= 0 {
		encoded, _ := json.Marshal(pollMs)
		if math.IsNaN(pollMs) || math.IsInf(pollMs, 0) {
			encoded = []byte("null")
		}
		return PumpHandle{}, fmt.Errorf("invalid pump pollMs: expected a positive finite number of milliseconds, got %s", encoded)
	}
	cursors := make([]int64, len(sources))
	drain := func() {
		for index, source := range sources {
			read := source.Read(cursors[index])
			cursors[index] = read.NextOffset
			sink.Spill(index, read.SpillPath)
			if len(read.Text) == 0 {
				continue
			}
			sink.Append(read.Text, jobs.JobAppendOptions{Channel: source.Channel, GapBefore: read.Lossy})
		}
	}
	done := make(chan struct{})
	interval := time.Duration(pollMs * float64(time.Millisecond))
	// The first round runs synchronously, as DSH's async body does up to its
	// first await.
	drain()
	timer := time.NewTimer(interval)
	go func() {
		defer close(done)
		defer timer.Stop()
		for {
			select {
			case <-until:
				drain()
				return
			case <-timer.C:
				drain()
				timer.Reset(interval)
			}
		}
	}()
	return PumpHandle{Done: done}, nil
}
