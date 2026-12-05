// Port of DSH packages/subagent/subagent/tests/factory-settlement.spec.ts.
//
// An activation settles when the Agent loop factory unloads under it, even with
// child input still queued: clearing the queue is a session append DSH can veto
// through `internal/dispatch`; Go installs the same pre-commit veto with
// Session.AddAppendVeto, so a refused clear keeps the queue and turns the
// settlement into an error.

package subagent_test

import (
	"context"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// TestFactoryUnloadSettlesAnActivation proves a factory unload settles the
// activation with its captured output, releases the slot, and emits exactly one
// end edge — whatever the queue clear did.
func TestFactoryUnloadSettlesAnActivation(t *testing.T) {
	for _, rejectQueueClear := range []bool{false, true} {
		name := "cleared"
		if rejectQueueClear {
			name = "rejected"
		}
		t.Run(name, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			parent := h.createAgent(t, session.SessionID("session-factory-unload-"+name), t.TempDir())
			h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}

			var ends []subagent.RunEndInfo
			var endsMu sync.Mutex
			if _, err := scope.On(h.root, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
				if len(args) > 0 {
					if info, ok := args[0].(subagent.RunEndInfo); ok {
						endsMu.Lock()
						ends = append(ends, info)
						endsMu.Unlock()
					}
				}
				return cordis.Continue()
			}); err != nil {
				t.Fatal(err)
			}

			started, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "child",
				Prompt: []llm.ContentBlock{llm.TextBlock("task")},
				Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
			})
			if err != nil {
				t.Fatal(err)
			}
			child, ok := h.agents.Get(started.ChildID)
			if !ok {
				t.Fatal("the child must be live")
			}
			// Hold the child's durability checkpoint: its turn is committed,
			// but the epoch has not settled, exactly where DSH's flush gate
			// places the race.
			flushing := make(chan struct{})
			releaseFlush := make(chan struct{})
			var flushingOnce, releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseFlush) }) }
			t.Cleanup(release)
			if _, err := session.OnFlush(h.root, func(_ context.Context, target *session.Session) error {
				if target.Header().ParentSession != parent.ID() {
					return nil
				}
				// Only the checkpoint after a committed turn parks: an
				// earlier per-step flush must not hold the model call.
				if !contains(eventTypes(target), session.EventTurnEnd) {
					return nil
				}
				flushingOnce.Do(func() { close(flushing) })
				<-releaseFlush
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-flushing:
			case <-time.After(20 * time.Second):
				t.Fatal("the child never reached its flush checkpoint")
			}
			if rejectQueueClear {
				// Queue one more message so teardown has input to clear.
				if err := child.Inject(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("pending")},
					llm.MessageSource{Kind: llm.SourceUser})); err != nil {
					t.Fatalf("inject: %v", err)
				}
				child.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
					if event.Type == coreagent.EventInboxSpliced {
						if data, err := session.DecodeData[coreagent.InboxSplicedData](event); err == nil &&
							data.RemovedCount != nil && *data.RemovedCount > 0 {
							return errQueueClearRejected
						}
					}
					return nil
				})
			}

			// The factory unload disposes every live agent under it.
			disposed := make(chan error, 1)
			go func() { disposed <- h.loopRow.Dispose() }()
			if !waitFor(t, 20*time.Second, func() bool {
				_, live := h.agents.Get(started.ChildID)
				return !live
			}) {
				t.Fatal("the disposed child stayed in the live registry")
			}
			queued := len(child.Inbox().NextStep()) + len(child.Inbox().NextTurn())
			if queued > 0 != rejectQueueClear {
				t.Fatalf("queued input = %d after the unload (rejected=%v)", queued, rejectQueueClear)
			}
			release()
			// Go surfaces a refused cleanup through the kernel's dispose
			// aggregate (DSH only reports it); the settlement is what the
			// activation contract is about.
			if disposeErr := <-disposed; disposeErr != nil && !rejectQueueClear {
				t.Fatalf("factory disposal: %v", disposeErr)
			}
			stopReason := subagent.StopCompleted
			if rejectQueueClear {
				stopReason = subagent.StopError
			}
			result, err := started.Result.Wait(waitContext(t, 30*time.Second))
			if err != nil {
				t.Fatalf("settled result: %v", err)
			}
			if result.StopReason != stopReason {
				t.Fatalf("stop = %q, want %q", result.StopReason, stopReason)
			}
			if len(result.Output) != 1 || result.Output[0].Text != "answer" {
				t.Fatalf("output = %+v", result.Output)
			}
			// The tree no longer lists a live child: the slot accounting is
			// exercised by the capacity suite, which needs its root alive.
			rows, err := subagent.ListDescendants(h.root, parent.ID(), context.Background())
			if err != nil {
				t.Fatalf("descendants: %v", err)
			}
			for _, row := range rows {
				if row.Activity == "running" {
					t.Fatalf("a torn-down child still reports running: %+v", row)
				}
			}
			endsMu.Lock()
			collected := append([]subagent.RunEndInfo(nil), ends...)
			endsMu.Unlock()
			if len(collected) != 1 {
				t.Fatalf("subagent/end edges = %d", len(collected))
			}
			if collected[0].StopReason != stopReason {
				t.Fatalf("end edge stop = %q", collected[0].StopReason)
			}
		})
	}
}

// errQueueClearRejected is the veto's refusal of an inbox-clearing splice.
var errQueueClearRejected = &queueClearRejected{}

// queueClearRejected is the refusal error one test's veto returns.
type queueClearRejected struct{}

// Error implements error.
func (*queueClearRejected) Error() string { return "queue clear rejected" }
