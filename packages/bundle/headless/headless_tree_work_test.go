// Port of the `ctx.subagents.waitForTreeWork` cases of DSH
// packages/bundle/headless/tests/headless.spec.ts. DSH replaces the service
// with `ctx.provide('subagents', {waitForTreeWork})`; the Go key is the
// concrete `*subagent.Runtime`, so the runner exposes the same joint as the
// test-only `treeWorkWait` seam (`index.go`) and these cases script it.
//
// Cases:
//   - `waits for later child batches started after settlement wakes the parent`
//   - `rechecks children after a parent turn completes during the child wait`

package headless

import (
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TestWaitsForLaterChildBatchesStartedAfterSettlementWakesTheParent is DSH's
// `waits for later child batches started after settlement wakes the parent`.
func TestWaitsForLaterChildBatchesStartedAfterSettlementWakesTheParent(t *testing.T) {
	waiting := make(chan int, 2)
	released := []chan struct{}{make(chan struct{}), make(chan struct{})}
	var mu sync.Mutex
	checks := 0
	turns := 0
	bench := newBench(t, &specScript{
		afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			mu.Lock()
			turns++
			turn := turns
			mu.Unlock()
			text := "waiting for children"
			if turn == 3 {
				text = "all children complete"
			}
			appendTurn(live, turn, message, &text, true)
		},
	}, benchOptions{})
	treeWorkWait = func(_ cordis.Context, agent coreagent.Agent) (bool, error) {
		mu.Lock()
		batch := checks
		checks++
		mu.Unlock()
		if batch == 2 {
			return false, nil
		}
		waiting <- batch
		<-released[batch]
		text := "child batch 1 complete"
		if batch == 1 {
			text = "child batch 2 complete"
		}
		if err := agent.Followup(benchPromptMessage(text)); err != nil {
			return false, err
		}
		return true, nil
	}
	t.Cleanup(func() { treeWorkWait = nil })

	var code int
	var out string
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, out, _, _ = bench.run()
	}()
	// The first observation blocks until released, so the run cannot finish.
	if first := <-waiting; first != 0 {
		t.Fatalf("first observation = %d", first)
	}
	if text := bench.out.String(); text != "" {
		t.Fatalf("the run wrote output while a child batch was pending: %q", text)
	}
	close(released[0])
	if second := <-waiting; second != 1 {
		t.Fatalf("second observation = %d", second)
	}
	mu.Lock()
	if turns != 2 {
		t.Fatalf("turns = %d before the second batch settled", turns)
	}
	mu.Unlock()
	close(released[1])
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run never finished")
	}
	if code != 0 || out != "all children complete\n" {
		t.Fatalf("code = %d out = %q", code, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if checks != 3 {
		t.Fatalf("observations = %d", checks)
	}
}

// TestRechecksChildrenAfterAParentTurnCompletesDuringTheChildWait is DSH's
// `rechecks children after a parent turn completes during the child wait`: the
// first observation missed a released child, so the parent starts another batch
// inside the wait and the loop must observe it again.
func TestRechecksChildrenAfterAParentTurnCompletesDuringTheChildWait(t *testing.T) {
	var mu sync.Mutex
	checks := 0
	turns := 0
	bench := newBench(t, &specScript{
		afterPrompt: func(live *session.Session, message llm.Message, _ coreagent.Agent) {
			mu.Lock()
			turns++
			turn := turns
			mu.Unlock()
			text := "waiting for batch"
			if turn == 3 {
				text = "all batches complete"
			}
			appendTurn(live, turn, message, &text, true)
		},
	}, benchOptions{})
	treeWorkWait = func(_ cordis.Context, agent coreagent.Agent) (bool, error) {
		mu.Lock()
		check := checks
		checks++
		mu.Unlock()
		if check == 2 {
			return false, nil
		}
		if err := agent.Followup(benchPromptMessage("batch complete")); err != nil {
			return false, err
		}
		if err := agent.WhenIdle(t.Context()); err != nil {
			return false, err
		}
		return check != 0, nil
	}
	t.Cleanup(func() { treeWorkWait = nil })

	code, out, _, _ := bench.run()
	if code != 0 || strings.TrimSpace(out) != "all batches complete" {
		t.Fatalf("code = %d out = %q", code, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if checks != 3 {
		t.Fatalf("observations = %d", checks)
	}
}
