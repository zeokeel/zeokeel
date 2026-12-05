// Port of DSH tests/pool.spec.ts.

package forgegitlab

import (
	"errors"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestRunsEveryItemWithAtMostTheLimitAtOnce(t *testing.T) {
	var mu sync.Mutex
	running, peak := 0, 0
	done := []int{}
	err := Pool([]int{1, 2, 3, 4, 5}, 2, func(item int) error {
		mu.Lock()
		running++
		if running > peak {
			peak = running
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		done = append(done, item)
		running--
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("Pool: %v", err)
	}
	sort.Ints(done)
	if len(done) != 5 || done[0] != 1 || done[4] != 5 {
		t.Errorf("done = %v", done)
	}
	if peak != 2 {
		t.Errorf("peak concurrency = %d; want 2", peak)
	}
}

func TestFinishesEveryTaskThenReportsTheFirstFailure(t *testing.T) {
	var mu sync.Mutex
	done := []int{}
	err := Pool([]int{1, 2, 3}, 3, func(item int) error {
		if item == 2 {
			return errors.New("second failed")
		}
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		done = append(done, item)
		mu.Unlock()
		return nil
	})
	if err == nil || err.Error() != "second failed" {
		t.Fatalf("Pool error = %v; want second failed", err)
	}
	sort.Ints(done)
	if len(done) != 2 || done[0] != 1 || done[1] != 3 {
		t.Errorf("done = %v", done)
	}
}

func TestReportsTheFirstFailureByItemOrder(t *testing.T) {
	err := Pool([]int{1, 2, 3}, 3, func(item int) error {
		switch item {
		case 1:
			time.Sleep(10 * time.Millisecond)
			return errors.New("first failed")
		case 2:
			return errors.New("second failed")
		}
		return nil
	})
	if err == nil || err.Error() != "first failed" {
		t.Fatalf("Pool error = %v; want first failed", err)
	}
}

func TestDoesNothingWithoutItems(t *testing.T) {
	if err := Pool([]int{}, 4, func(int) error { return errors.New("not run") }); err != nil {
		t.Fatalf("Pool error = %v", err)
	}
}
