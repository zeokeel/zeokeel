// Go-only tests for the `mcp-manager/status` gateway: a failing status listener
// is reported the way DSH reports it (one manager line, then one record per
// member), every other listener still runs, and the lifecycle never notices.

package mcpmanager

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// statusLine is DSH's catch-block text for one failed dispatch
// (`logger.error('mcp-manager: a mcp-manager/status listener failed for "x"')`).
func statusLine(name string) string {
	return fmt.Sprintf(`mcp-manager: a mcp-manager/status listener failed for %q`, name)
}

// messages returns the buffered log record messages, oldest first.
func messages(ctx cordis.Context) []string {
	records := ctx.LoggerService().Records()
	out := make([]string, 0, len(records))
	for _, record := range records {
		out = append(out, record.Message)
	}
	return out
}

// occurrences counts one exact message in a record list.
func occurrences(records []string, message string) int {
	count := 0
	for _, record := range records {
		if record == message {
			count++
		}
	}
	return count
}

// TestStatusListenerFailureIsLogged asserts the DSH shape: the manager line,
// then one record per failed listener in subscription order — never one record
// holding the aggregate — while a healthy listener keeps running and the
// manager keeps working.
func TestStatusListenerFailureIsLogged(t *testing.T) {
	composition := boot(t, map[string]any{"fake": stdioEntry("fake")})
	composition.waitFor(20*time.Second, connectedView("fake"), "the configured server to connect")

	var healthy atomic.Int64
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		healthy.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("subscribe healthy listener: %v", err)
	}
	// The slow listener is subscribed first but finishes last: the aggregate must
	// still be ordered by subscription (DSH's allSettled keeps the callback
	// order, not the completion order).
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		time.Sleep(40 * time.Millisecond)
		return errors.New("first observer boom")
	}); err != nil {
		t.Fatalf("subscribe the slow failing listener: %v", err)
	}
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		return errors.New("second observer boom")
	}); err != nil {
		t.Fatalf("subscribe the fast failing listener: %v", err)
	}

	composition.root.LoggerService().ClearBuffer()
	if err := composition.manager.Restart("fake"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	composition.waitFor(20*time.Second, connectedView("fake"), "the restarted server to connect")
	composition.manager.waitStatusEmits()

	records := messages(composition.root)
	line := statusLine("fake")
	dispatches := 0
	for index, message := range records {
		if message != line {
			continue
		}
		dispatches++
		if index+2 >= len(records) {
			t.Fatalf("truncated failure report at %d: %q", index, records[index:])
		}
		// One record per member, flattened, in subscription order.
		if records[index+1] != "first observer boom" || records[index+2] != "second observer boom" {
			t.Fatalf("failure report after %q = %q, want the two members in subscription order",
				message, records[index+1:index+3])
		}
	}
	if dispatches == 0 {
		t.Fatalf("no %q record; records = %q", line, records)
	}
	if got := occurrences(records, "first observer boom"); got != dispatches {
		t.Fatalf("first member records = %d, dispatches = %d", got, dispatches)
	}
	if got := occurrences(records, "second observer boom"); got != dispatches {
		t.Fatalf("second member records = %d, dispatches = %d", got, dispatches)
	}
	// The aggregate itself is never written as one record (DSH flattens it).
	for _, message := range records {
		if strings.HasPrefix(message, "one or more listeners of event") {
			t.Fatalf("aggregate written as a single record: %q", message)
		}
	}
	if healthy.Load() == 0 {
		t.Fatal("the healthy listener never ran")
	}
	// A failing listener must not interrupt the lifecycle.
	views := composition.manager.List()
	if len(views) != 1 || views[0].Status.State != "connected" {
		t.Fatalf("views after the failing dispatch = %+v", views)
	}
	if err := composition.manager.Restart("fake"); err != nil {
		t.Fatalf("restart after a failing dispatch: %v", err)
	}
	composition.waitFor(20*time.Second, connectedView("fake"), "the server after the second restart")
}

// TestStatusListenerPanicIsAggregated asserts the other failure lane DSH has
// (`async callback => Reflect.apply(...)` turns a synchronous throw into a
// rejection): a listener that panics is one member of the aggregate, and every
// other listener still runs.
func TestStatusListenerPanicIsAggregated(t *testing.T) {
	composition := boot(t, nil)
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		panic("listener boom")
	}); err != nil {
		t.Fatalf("subscribe panicking listener: %v", err)
	}
	var healthy atomic.Int64
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		healthy.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("subscribe healthy listener: %v", err)
	}
	failures := composition.manager.dispatchStatus("fake", StatusDisabled)
	if failures == nil {
		t.Fatal("dispatchStatus returned no failures")
	}
	members := failures.Errors()
	if len(members) != 1 || members[0].Error() != "listener boom" {
		t.Fatalf("members = %v", members)
	}
	if failures.Failures[0].Server != "fake" || failures.Failures[0].Index != 0 {
		t.Fatalf("failure = %+v", failures.Failures[0])
	}
	if healthy.Load() != 1 {
		t.Fatalf("healthy listener ran %d times", healthy.Load())
	}
}

// TestStatusListenerFailuresAggregateEveryFailure asserts the aggregate object
// itself: DSH's message, every member in subscription order, and the
// `{errors:[...]}` shape (the members are also reachable through errors.Is/As).
func TestStatusListenerFailuresAggregateEveryFailure(t *testing.T) {
	composition := boot(t, nil)
	var ran atomic.Int64
	listener := func(failure error) StatusListener {
		return func(string, McpManagedServerStatus) error {
			ran.Add(1)
			return failure
		}
	}
	for _, subscribe := range []StatusListener{
		func(string, McpManagedServerStatus) error { ran.Add(1); return nil },
		listener(errors.New("boom one")),
		listener(errors.New("boom two")),
	} {
		if _, err := composition.manager.OnStatus(composition.root, subscribe); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	}
	failures := composition.manager.dispatchStatus("fake", StatusDisabled)
	if failures == nil {
		t.Fatal("dispatchStatus returned no failures")
	}
	if failures.Event != EventStatus || failures.Server != "fake" {
		t.Fatalf("failures = %+v", failures)
	}
	if want := `one or more listeners of event "mcp-manager/status" failed`; failures.Error() != want {
		t.Fatalf("Error() = %q, want %q", failures.Error(), want)
	}
	members := failures.Errors()
	if len(members) != 2 {
		t.Fatalf("members = %v", members)
	}
	if members[0].Error() != "boom one" || members[1].Error() != "boom two" {
		t.Fatalf("members out of subscription order: %v", members)
	}
	if len(failures.Failures) != 2 || failures.Failures[0].Index != 1 || failures.Failures[1].Index != 2 {
		t.Fatalf("failures = %+v", failures.Failures)
	}
	if got := ran.Load(); got != 3 {
		t.Fatalf("listeners that ran = %d, want 3 (no short-circuit)", got)
	}
	wrapped := fmt.Errorf("dispatch failed: %w", failures)
	var aggregate *StatusListenerFailures
	if !errors.As(wrapped, &aggregate) || aggregate != failures {
		t.Fatal("errors.As did not reach the aggregate")
	}
	if !errors.Is(wrapped, members[0]) || !errors.Is(wrapped, members[1]) {
		t.Fatalf("members are not unwrappable: %v", members)
	}
}

// TestStatusListenerPanicIsAContainedFailure asserts a panicking listener is one
// member of the same report (DSH: a synchronous throw is a rejection too), that
// the other listeners still run, and that the manager survives it.
func TestStatusListenerPanicIsAContainedFailure(t *testing.T) {
	composition := boot(t, nil)
	var healthy atomic.Int64
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		panic("status observer panicked")
	}); err != nil {
		t.Fatalf("subscribe the panicking listener: %v", err)
	}
	if _, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		healthy.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("subscribe the healthy listener: %v", err)
	}
	composition.root.LoggerService().ClearBuffer()
	composition.manager.notifyStatus("fake", StatusDisabled)
	composition.manager.waitStatusEmits()

	if healthy.Load() != 1 {
		t.Fatalf("healthy listener ran %d times, want 1", healthy.Load())
	}
	records := messages(composition.root)
	line := statusLine("fake")
	if occurrences(records, line) != 1 {
		t.Fatalf("manager line records = %q, want exactly one", records)
	}
	if occurrences(records, "status observer panicked") != 1 {
		t.Fatalf("panic member record missing: %q", records)
	}
	// The manager is still usable after a panicking listener.
	if _, ok := cordis.Get(composition.root, Key); !ok {
		t.Fatal("mcpManager is gone after a panicking listener")
	}
	if _, err := composition.manager.OnStatus(composition.root, nil); err == nil {
		t.Fatal("OnStatus accepted a nil listener")
	}
}

// TestKernelRegisteredStatusListenerStillReceivesTheEvent asserts the kernel
// lane is untouched: a listener registered straight on the context bus still
// receives every transition exactly once.
func TestKernelRegisteredStatusListenerStillReceivesTheEvent(t *testing.T) {
	composition := boot(t, nil)
	var hits atomic.Int64
	if _, err := composition.root.On(EventStatus, func(args []cordis.Value) cordis.EventResult {
		hits.Add(1)
		if len(args) != 2 || args[0] != any("fake") {
			t.Errorf("args = %v", args)
		}
		if _, ok := args[1].(McpManagedServerStatus); !ok {
			t.Errorf("status payload = %T", args[1])
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatalf("register the kernel listener: %v", err)
	}
	if failures := composition.manager.dispatchStatus("fake", StatusDisabled); failures != nil {
		t.Fatalf("failures without a gateway listener = %+v", failures)
	}
	if hits.Load() != 1 {
		t.Fatalf("kernel listener hits = %d, want 1", hits.Load())
	}
}

// statusObserverPlugin subscribes in its own fiber, so the subscription's
// lifetime is the fiber's.
type statusObserverPlugin struct {
	manager *McpServerManager
	hits    *atomic.Int64
}

func (statusObserverPlugin) Name() string { return "mcp-manager-status-observer" }

func (p statusObserverPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := p.manager.OnStatus(ctx, func(string, McpManagedServerStatus) error {
		p.hits.Add(1)
		return nil
	})
	return err
}

// TestStatusSubscriptionEndsWithItsContext asserts a subscription is withdrawn
// when the subscribing fiber unloads (DSH: the resolver is a ctx.effect) and
// when its disposer is used.
func TestStatusSubscriptionEndsWithItsContext(t *testing.T) {
	composition := boot(t, nil)
	var hits atomic.Int64
	fiber := mount(t, composition.root, statusObserverPlugin{manager: composition.manager, hits: &hits}, nil)
	composition.manager.dispatchStatus("fake", StatusDisabled)
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose the subscriber: %v", err)
	}
	composition.manager.dispatchStatus("fake", StatusDisabled)
	if hits.Load() != 1 {
		t.Fatalf("hits after the subscriber unloaded = %d, want 1", hits.Load())
	}

	var direct atomic.Int64
	disposer, err := composition.manager.OnStatus(composition.root, func(string, McpManagedServerStatus) error {
		direct.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("subscribe directly: %v", err)
	}
	composition.manager.dispatchStatus("fake", StatusDisabled)
	disposer.Dispose()
	composition.manager.dispatchStatus("fake", StatusDisabled)
	if direct.Load() != 1 {
		t.Fatalf("hits after the disposer = %d, want 1", direct.Load())
	}
}
