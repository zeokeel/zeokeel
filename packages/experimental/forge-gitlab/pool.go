// Port of DSH packages/experimental/forge-gitlab/src/pool.ts.
//
// Bounded concurrency for independent GitLab reads.

package forgegitlab

import "sync"

// Pool runs task on every item, at most limit at a time. It settles once every
// task settled, so no task outlives a failure, and returns the first failure by
// item order (DSH `settled.find(rejected)`).
func Pool[T any](items []T, limit int, task func(T) error) error {
	if len(items) == 0 {
		return nil
	}
	if limit < 1 {
		limit = 1
	}
	if limit > len(items) {
		limit = len(items)
	}
	failures := make([]error, len(items))
	var next int
	var mu sync.Mutex
	var workers sync.WaitGroup
	workers.Add(limit)
	for worker := 0; worker < limit; worker++ {
		go func() {
			defer workers.Done()
			for {
				mu.Lock()
				if next >= len(items) {
					mu.Unlock()
					return
				}
				index := next
				next++
				mu.Unlock()
				failures[index] = task(items[index])
			}
		}()
	}
	workers.Wait()
	for _, failure := range failures {
		if failure != nil {
			return failure
		}
	}
	return nil
}
