// Port of DSH packages/api/job-controller/src/observe.ts.
//
// Per-job observation generations: anchor, coalesced output, terminal status.

package jobcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sync"

	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// ObserveJobOptions bounds one observation generation's cadence and framing.
type ObserveJobOptions struct {
	FlushMs int64
	// MaxFrameBytes is the soft byte budget per output frame; one larger
	// chunk ships whole.
	MaxFrameBytes int64
}

func isTerminal(status string) bool { return status != "running" && status != "stopping" }

const maxSafeInteger = 1<<53 - 1

// observeJobOutput streams one job's retained output from an absolute
// offset: one `opened` anchor, coalesced `output` frames as the ring
// advances, then one terminal `status` after the settled job is drained. A
// removal announced mid-generation closes it with the removed job's terminal
// projection.
func observeJobOutput(registry JobRegistry, request JobFollowRequest, options ObserveJobOptions, signal context.Context, yield func(JobFollowFrame) error) error {
	if from := request.From; from != nil && (*from != math.Trunc(*from) || math.Abs(*from) > maxSafeInteger || *from < 0) {
		encoded, _ := json.Marshal(*from)
		return fmt.Errorf("invalid observe offset: expected a non-negative safe integer, got %s", encoded)
	}
	if err := context.Cause(signal); err != nil {
		return err
	}
	id := request.JobID
	waiter := NewOutputWaiter()
	var mu sync.Mutex
	var removed *JobView
	unsubscribe := registry.Events().Subscribe(jobs.JobEventFilter{Owners: "all"}, func(event JobEvent) {
		changed := event.ID
		if event.Type != "output" && event.Job != nil {
			changed = event.Job.ID
		}
		if changed != id {
			return
		}
		if event.Type == "removed" && event.Job != nil {
			job := *event.Job
			mu.Lock()
			removed = &job
			mu.Unlock()
		}
		waiter.Wake()
	})
	defer unsubscribe()
	job, err := registry.Get(id, request.SessionID)
	if err != nil {
		return err
	}
	cursor := job.Output.Earliest
	if request.From != nil {
		cursor = int64(*request.From)
	}
	if err := yield(OpenedFrame{Type: "opened", Job: job, From: cursor}); err != nil {
		return err
	}
	for signal.Err() == nil {
		mu.Lock()
		gone := removed
		mu.Unlock()
		if gone != nil {
			return yield(StatusFrame{Type: "status", Job: *gone})
		}
		read, err := registry.ReadAt(id, cursor, request.SessionID)
		if err != nil {
			return err
		}
		if len(read.Chunks) > 0 || read.Lossy {
			for _, frame := range outputFrames(read.Chunks, read.Next, read.Lossy, options.MaxFrameBytes) {
				if err := yield(frame); err != nil {
					return err
				}
			}
		}
		cursor = read.Next
		job, err = registry.Get(id, request.SessionID)
		if err != nil {
			return err
		}
		if isTerminal(job.Status) && cursor >= job.Output.Total {
			return yield(StatusFrame{Type: "status", Job: job})
		}
		waiter.Wait(signal)
		// Let a burst accumulate so producer chatter becomes bounded frames.
		sleep(options.FlushMs, signal)
	}
	return nil
}

// outputFrames splits one read into frames along the soft per-frame byte budget.
func outputFrames(chunks []JobChunk, next int64, lossy bool, maxFrameBytes int64) []JobFollowFrame {
	var frames []JobFollowFrame
	batch := []JobChunk{}
	var batchBytes int64
	flaggedLossy := lossy
	for _, chunk := range chunks {
		batch = append(batch, chunk)
		batchBytes += int64(len(chunk.Text))
		if batchBytes >= maxFrameBytes {
			last := batch[len(batch)-1]
			frames = append(frames, OutputFrame{Type: "output", Chunks: batch, Next: last.At + int64(len(last.Text)), Lossy: flaggedLossy})
			flaggedLossy = false
			batch = []JobChunk{}
			batchBytes = 0
		}
	}
	if len(batch) > 0 || flaggedLossy {
		frames = append(frames, OutputFrame{Type: "output", Chunks: batch, Next: next, Lossy: flaggedLossy})
	}
	return frames
}
