// Ports DSH packages/shell/bash-sandbox/tests/foreground-timeout.spec.ts: one
// foreground deadline covers sandbox preparation and native execution. DSH
// drives fake timers; Go uses short real deadlines.

package bashsandbox

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type controlled struct {
	env
	entered   chan context.Context
	prepared  chan error // nil: resolve with the wrap
	spawned   chan subprocess.SpawnSpec
	handle    *pendingHandle
	terminate func()
	confines  func() int
}

func controlledSetup(t *testing.T) *controlled {
	c := &controlled{
		entered:  make(chan context.Context, 1),
		prepared: make(chan error, 1),
		spawned:  make(chan subprocess.SpawnSpec, 1),
		handle:   &pendingHandle{done: make(chan struct{})},
	}
	wrap := sandbox.ConfinedArgv{Argv: []string{"fixture-runner"}, Enforcement: "full", DenialSignatures: []string{}, RunnerFailureRules: []sandbox.RunnerFailureRule{}}
	c.env = setup(t, map[string]any{"mode": "read-only"}, map[string]any{"timeoutMs": 100, "graceMs": 100}, func(ctx context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		c.entered <- ctx
		if err := <-c.prepared; err != nil {
			return sandbox.ConfinedArgv{}, err
		}
		return wrap, nil
	})
	var once sync.Once
	c.terminate = func() {
		once.Do(func() { c.handle.settle(subprocess.Outcome{Signal: "SIGTERM"}, nil) })
	}
	c.env.spawn.mock(func(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
		c.spawned <- spec
		if spec.Signal != nil {
			context.AfterFunc(spec.Signal, c.terminate)
		}
		return c.handle, nil
	})
	t.Cleanup(func() {
		select {
		case c.prepared <- nil:
		default:
		}
		c.terminate()
	})
	return c
}

type observed struct {
	result shell.ShellRunResult
	err    error
}

func (c *controlled) start(t *testing.T, timeoutMs float64, signal context.Context) chan observed {
	out := make(chan observed, 1)
	go func() {
		ex, err := c.bash.Execute(c.resolve(t, shell.ShellExecRequest{Command: "fixture command", TimeoutMs: &timeoutMs, Signal: signal}))
		if err != nil {
			out <- observed{err: err}
			return
		}
		result, err := ex.Result()
		out <- observed{result, err}
	}()
	return out
}

func wait(t *testing.T, ch chan observed) observed {
	t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("run did not settle")
		return observed{}
	}
}

func TestTimesOutPreparationAndPreventsALateOutcomeFromSpawning(t *testing.T) {
	for _, late := range []string{"success", "rejection"} {
		t.Run(late, func(t *testing.T) {
			c := controlledSetup(t)
			run := c.start(t, 30, nil)
			signal := <-c.entered
			o := wait(t, run)
			if signal.Err() == nil {
				t.Fatal("preparation signal not aborted")
			}
			want := shell.ShellRunResult{TimedOut: true, TimeoutMs: 30, Sandbox: &shell.ShellSandboxInfo{Mode: "read-only"}}
			if o.err != nil || !reflect.DeepEqual(o.result, want) {
				t.Fatalf("%+v %v", o.result, o.err)
			}
			if late == "success" {
				c.prepared <- nil
			} else {
				c.prepared <- errors.New("late preparation rejection")
			}
			time.Sleep(20 * time.Millisecond)
			if len(c.env.spawn.Specs()) != 0 {
				t.Fatal("late preparation spawned")
			}
		})
	}
}

func TestPassesTheRemainingDeadlineToNativeExecution(t *testing.T) {
	c := controlledSetup(t)
	began := time.Now()
	run := c.start(t, 300, nil)
	prepSignal := <-c.entered
	time.Sleep(150 * time.Millisecond)
	c.prepared <- nil
	spec := <-c.spawned
	if spec.Signal != prepSignal {
		t.Fatal("native execution got a different deadline signal")
	}
	o := wait(t, run)
	elapsed := time.Since(began)
	if elapsed > 600*time.Millisecond {
		t.Fatalf("deadline restarted: settled after %v", elapsed)
	}
	if o.err != nil || !o.result.TimedOut || o.result.Aborted || o.result.Signal != "SIGTERM" || o.result.Sandbox == nil || o.result.Sandbox.Enforcement != "full" {
		t.Fatalf("%+v %v", o.result, o.err)
	}
}

func TestPreservesUpstreamCancellationWhenItWinsDuringPreparation(t *testing.T) {
	c := controlledSetup(t)
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("caller stopped preparation")
	run := c.start(t, 1_000, signal)
	<-c.entered
	cancel(reason)
	if o := wait(t, run); o.err != reason {
		t.Fatalf("%+v %v", o.result, o.err)
	}
	c.prepared <- nil
	time.Sleep(20 * time.Millisecond)
	if len(c.env.spawn.Specs()) != 0 {
		t.Fatal("spawned after cancellation")
	}
}

func TestKeepsTimeoutAsTheFirstCauseWhenUpstreamCancellationFollows(t *testing.T) {
	c := controlledSetup(t)
	signal, cancel := context.WithCancelCause(context.Background())
	run := c.start(t, 30, signal)
	prepSignal := <-c.entered
	context.AfterFunc(prepSignal, func() { cancel(errors.New("later caller abort")) })
	o := wait(t, run)
	if o.err != nil || !o.result.TimedOut || o.result.Aborted {
		t.Fatalf("%+v %v", o.result, o.err)
	}
	if len(c.env.spawn.Specs()) != 0 {
		t.Fatal("spawned")
	}
}

func TestDoesNotPrepareAfterAPreExistingCallerCancellation(t *testing.T) {
	c := controlledSetup(t)
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("already cancelled")
	cancel(reason)
	if o := wait(t, c.start(t, 30, signal)); o.err != reason {
		t.Fatalf("%+v %v", o.result, o.err)
	}
	if len(c.env.fake.Calls()) != 0 || len(c.env.spawn.Specs()) != 0 {
		t.Fatal("prepared or spawned")
	}
}

func TestPreservesPreparationFailures(t *testing.T) {
	c := controlledSetup(t)
	run := c.start(t, 1_000, nil)
	<-c.entered
	failure := errors.New("confinement unavailable")
	c.prepared <- failure
	if o := wait(t, run); o.err != failure {
		t.Fatalf("%+v %v", o.result, o.err)
	}
	if len(c.env.spawn.Specs()) != 0 {
		t.Fatal("spawned")
	}
}
