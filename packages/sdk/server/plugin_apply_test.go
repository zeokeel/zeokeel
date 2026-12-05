// Port of DSH packages/sdk/server/tests/plugin-apply.spec.ts: the real plugin
// row over injected stdio, the startup wait, the request/notification framing,
// shutdown-before-exit exactly once, and bare-fiber disposal without exit.
//
// `Hooks` supplies the streams and the exit function the spec injects; the
// awaitStartup MCP case uses the Go-only settlement seam because Go's
// `mcpManager` service key is concrete (DSH's spec provides a duck-typed
// `{whenSettled}` object).

package sdkserver

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// lineSink collects the plugin's stdout lines and the exit observations.
type lineSink struct {
	mu     sync.Mutex
	frames []map[string]any
	exits  []int
	// flushErr is returned by Flush when set.
	flushErr error
	// pending holds a partial line between writes.
	pending string
}

// Write implements io.Writer.
func (s *lineSink) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending += string(data)
	for {
		newline := strings.IndexByte(s.pending, '\n')
		if newline < 0 {
			break
		}
		line := strings.TrimSpace(s.pending[:newline])
		s.pending = s.pending[newline+1:]
		if line == "" {
			continue
		}
		var frame map[string]any
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			continue
		}
		s.frames = append(s.frames, frame)
	}
	return len(data), nil
}

// Flush implements the transport's optional flush barrier.
func (s *lineSink) Flush() error { return s.flushErr }

// recorded returns the captured frames.
func (s *lineSink) recorded() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any{}, s.frames...)
}

// exits returns the recorded exit codes.
func (s *lineSink) exitCodes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int{}, s.exits...)
}

// waitForFrame waits for one frame with the given id.
func (s *lineSink) waitForFrame(t *testing.T, id any) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, frame := range s.recorded() {
			if matchesID(frame["id"], id) {
				return frame
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for frame %v", id)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// matchesID compares one JSON id with the expected value.
func matchesID(actual, expected any) bool {
	switch value := expected.(type) {
	case string:
		text, ok := actual.(string)
		return ok && text == value
	case float64:
		number, ok := actual.(float64)
		return ok && number == value
	}
	return false
}

// applyHarness is DSH's `ApplyHarness`.
type applyHarness struct {
	t       *testing.T
	ctx     cordis.Context
	fiber   *cordis.Fiber
	sink    *lineSink
	input   *io.PipeWriter
	events  []string
	adapter *agentlooptestkit.MockAdapter
	mu      sync.Mutex
}

// newApplyHarness mounts the real plugin over in-memory stdio.
func newApplyHarness(t *testing.T, config map[string]any, observation func(cordis.Context, io.Reader) (RuntimeObservation, error)) *applyHarness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("applied")),
		agentlooptestkit.HangEntry(),
	)
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("the llm service is missing")
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	sink := &lineSink{}
	h := &applyHarness{t: t, ctx: root, sink: sink, input: writer, adapter: adapter}
	hooks := &Hooks{
		Input:  reader,
		Output: sink,
		Exit: func(code int) {
			sink.mu.Lock()
			sink.exits = append(sink.exits, code)
			sink.mu.Unlock()
			h.record("exit")
		},
		ProcessEvents: observation,
	}
	if _, err := root.Effect(func() cordis.Effect {
		return cordis.Effect{func() { h.record("root-disposed") }}
	}); err != nil {
		t.Fatal(err)
	}
	if config == nil {
		config = map[string]any{}
	}
	fiber, err := root.Plugin(&Plugin{Hooks: hooks}, config)
	if err != nil {
		t.Fatalf("activate plugin: %v", err)
	}
	h.fiber = fiber
	if fiber.State() != cordis.Active {
		t.Fatalf("plugin fiber state = %v (%v)", fiber.State(), fiber.Error())
	}
	t.Cleanup(func() {
		_ = fiber.Dispose()
		_ = writer.Close()
	})
	return h
}

// record appends one lifecycle observation.
func (h *applyHarness) record(event string) {
	h.mu.Lock()
	h.events = append(h.events, event)
	h.mu.Unlock()
}

// observations returns the lifecycle events in order.
func (h *applyHarness) observations() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.events...)
}

// send writes one request frame.
func (h *applyHarness) send(t *testing.T, frame map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.input.Write(append(encoded, '\n')); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

// TestPluginServesInitializeOverInjectedStdio is DSH's `serves initialize over
// the injected stdio pair`. DSH's composition resolves `deepseek-official`
// through the lazily mounted route; this port registers the scripted `mock`
// route instead (the same plugin and transport path).
func TestPluginServesInitializeOverInjectedStdio(t *testing.T) {
	h := newApplyHarness(t, nil, nil)
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": "init-1", "method": "initialize",
		"params": map[string]any{"cwd": t.TempDir(), "provider": "mock", "model": "mock"},
	})
	frame := h.sink.waitForFrame(t, "init-1")
	result, _ := frame["result"].(map[string]any)
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != protocol.ServerName || info["version"] != protocol.ServerVersion {
		t.Fatalf("initialize result = %v", frame["result"])
	}
	if exits := h.sink.exitCodes(); len(exits) != 0 {
		t.Fatalf("exits = %v", exits)
	}
}

// TestPluginWaitsForTheMcpStartupBudget is DSH's `holds initialize within
// startupWaitMs until MCP manager servers leave their first connection
// attempt`.
func TestPluginWaitsForTheMcpStartupBudget(t *testing.T) {
	settled := make(chan []string, 1)
	var calls int
	var mu sync.Mutex
	dispose := setMcpSettlement(func(int) ([]string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return <-settled, nil
	})
	defer dispose()
	h := newApplyHarness(t, map[string]any{"startupWaitMs": 5000}, nil)
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": "init-mcp", "method": "initialize",
		"params": map[string]any{"cwd": t.TempDir(), "provider": "mock", "model": "mock"},
	})
	h.send(t, map[string]any{"jsonrpc": "2.0", "id": "probe-during-mcp", "method": "nope/unknown"})
	h.sink.waitForFrame(t, "probe-during-mcp")
	for _, frame := range h.sink.recorded() {
		if matchesID(frame["id"], "init-mcp") {
			t.Fatal("initialize answered before the startup work settled")
		}
	}
	mu.Lock()
	observed := calls
	mu.Unlock()
	if observed != 1 {
		t.Fatalf("settlement calls = %d", observed)
	}
	settled <- []string{}
	frame := h.sink.waitForFrame(t, "init-mcp")
	if _, ok := frame["result"]; !ok {
		t.Fatalf("initialize result = %v", frame)
	}
	if warnings := warnMessages(h.ctx); len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
}

// TestPluginNamesTheMcpServersStillConnecting is DSH's `answers initialize
// after startupWaitMs and names the MCP servers still connecting`.
func TestPluginNamesTheMcpServersStillConnecting(t *testing.T) {
	dispose := setMcpSettlement(func(int) ([]string, error) { return []string{"slow"}, nil })
	defer dispose()
	h := newApplyHarness(t, map[string]any{"startupWaitMs": 20}, nil)
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": "init-budget", "method": "initialize",
		"params": map[string]any{"cwd": t.TempDir(), "provider": "mock", "model": "mock"},
	})
	h.sink.waitForFrame(t, "init-budget")
	want := "sdk-jsonrpc-server: initialize continues after 20 ms while MCP servers are still connecting: slow"
	if warnings := warnMessages(h.ctx); len(warnings) != 1 || warnings[0] != want {
		t.Fatalf("warnings = %v", warnings)
	}
}

// TestPluginSkipsTheStartupWaitWithTheDefaultZero is DSH's `skips the startup
// wait with the default zero startupWaitMs`.
func TestPluginSkipsTheStartupWaitWithTheDefaultZero(t *testing.T) {
	calls := 0
	dispose := setMcpSettlement(func(int) ([]string, error) {
		calls++
		return nil, nil
	})
	defer dispose()
	h := newApplyHarness(t, nil, nil)
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": "init-default", "method": "initialize",
		"params": map[string]any{"cwd": t.TempDir(), "provider": "mock", "model": "mock"},
	})
	h.sink.waitForFrame(t, "init-default")
	if calls != 0 {
		t.Fatalf("the startup seam was consulted %d times", calls)
	}
}

// TestPluginForwardsPromptTurnNotifications is DSH's `drives a session/prompt
// turn end-to-end and forwards session notifications as output frames`.
func TestPluginForwardsPromptTurnNotifications(t *testing.T) {
	h := newApplyHarness(t, nil, nil)
	workspace := t.TempDir()
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": float64(1), "method": "initialize",
		"params": map[string]any{"cwd": workspace, "provider": "mock", "model": "mock"},
	})
	h.sink.waitForFrame(t, float64(1))
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": float64(2), "method": "session/prompt",
		"params": map[string]any{"sessionId": "main",
			"contentBlocks": []any{map[string]any{"type": "text", "text": "fix it"}}},
	})
	response := h.sink.waitForFrame(t, float64(2))
	result, _ := response["result"].(map[string]any)
	if messageID, _ := result["messageId"].(string); messageID == "" {
		t.Fatalf("prompt result = %v", response["result"])
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		idle := false
		for _, frame := range h.sink.recorded() {
			if frame["method"] != protocol.NotificationSessionStatus {
				continue
			}
			params, _ := frame["params"].(map[string]any)
			if params["status"] == "idle" {
				idle = true
			}
		}
		if idle {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no idle session status was forwarded")
		}
		time.Sleep(2 * time.Millisecond)
	}
	sawEvent := false
	for _, frame := range h.sink.recorded() {
		if _, hasID := frame["id"]; hasID {
			continue
		}
		if frame["method"] == protocol.NotificationSessionEvent {
			sawEvent = true
		}
	}
	if !sawEvent {
		t.Fatal("no session.event notification frame")
	}
}

// fakeObservation is the process-event observation the plugin's seam reports.
type fakeObservation struct {
	unloading bool
	event     *RuntimeProcessEvent
}

// Unloading implements RuntimeObservation.
func (o fakeObservation) Unloading() bool { return o.unloading }

// LastProcessEvent implements RuntimeObservation.
func (o fakeObservation) LastProcessEvent() *RuntimeProcessEvent { return o.event }

// observationFunc adapts a function to the observation interface.
type observationFunc func() fakeObservation

// Unloading implements RuntimeObservation.
func (f observationFunc) Unloading() bool { return f().unloading }

// LastProcessEvent implements RuntimeObservation.
func (f observationFunc) LastProcessEvent() *RuntimeProcessEvent { return f().event }

// TestPluginAnswersShutdownBeforeExitingOnce is DSH's `answers shutdown before
// exiting 0 exactly once, even against a racing second shutdown`.
func TestPluginAnswersShutdownBeforeExitingOnce(t *testing.T) {
	h := newApplyHarness(t, nil, nil)
	first := map[string]any{"jsonrpc": "2.0", "id": "sd-1", "method": "shutdown"}
	second := map[string]any{"jsonrpc": "2.0", "id": "sd-2", "method": "shutdown"}
	encodedFirst, _ := json.Marshal(first)
	encodedSecond, _ := json.Marshal(second)
	if _, err := h.input.Write(append(append(encodedFirst, '\n'), append(encodedSecond, '\n')...)); err != nil {
		t.Fatalf("write frames: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(h.sink.exitCodes()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no exit was recorded")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if exits := h.sink.exitCodes(); len(exits) != 1 || exits[0] != 0 {
		t.Fatalf("exits = %v", exits)
	}
	// The first shutdown answer is written before the root is disposed; a
	// racing second request is dropped with the transport, which is Go's
	// observable outcome for the same race (see PARITY.md).
	if _, ok := h.sink.waitForFrame(t, "sd-1")["result"]; !ok {
		t.Fatal("the first shutdown was not answered")
	}
	if events := h.observations(); len(events) != 2 || events[0] != "root-disposed" || events[1] != "exit" {
		t.Fatalf("lifecycle = %v", events)
	}
	before := len(h.sink.recorded())
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": "after-exit", "method": "initialize",
		"params": map[string]any{"cwd": t.TempDir(), "provider": "mock", "model": "mock"},
	})
	time.Sleep(50 * time.Millisecond)
	if after := len(h.sink.recorded()); after != before {
		t.Fatalf("frames after exit = %d, want %d", after, before)
	}
}

// TestPluginDisposesAndExitsOnceWhenFlushFails is DSH's `still disposes and
// exits once when the flush callback fails`. Go's transport returns the flush
// failure to its caller (the plugin discards it), so the observable contract is
// the single dispose + exit.
func TestPluginDisposesAndExitsOnceWhenFlushFails(t *testing.T) {
	h := newApplyHarness(t, nil, nil)
	h.sink.flushErr = errors.New("flush callback failed")
	h.send(t, map[string]any{"jsonrpc": "2.0", "id": "sd-fail", "method": "shutdown"})
	deadline := time.Now().Add(10 * time.Second)
	for len(h.sink.exitCodes()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no exit after the flush failure")
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if exits := h.sink.exitCodes(); len(exits) != 1 || exits[0] != 0 {
		t.Fatalf("exits = %v", exits)
	}
	if events := h.observations(); len(events) != 2 || events[0] != "root-disposed" || events[1] != "exit" {
		t.Fatalf("lifecycle = %v", events)
	}
}

// TestPluginStopsServingOnBareFiberDispose is DSH's `stops serving on a bare
// fiber dispose (HMR-style unload) without calling exit`.
func TestPluginStopsServingOnBareFiberDispose(t *testing.T) {
	h := newApplyHarness(t, nil, nil)
	h.send(t, map[string]any{"jsonrpc": "2.0", "id": "probe-1", "method": "nope/unknown"})
	frame := h.sink.waitForFrame(t, "probe-1")
	body, _ := frame["error"].(map[string]any)
	if body["message"] != "unknown DeepSeek Harness SDK runtime method: nope/unknown" {
		t.Fatalf("probe error = %v", frame["error"])
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatalf("dispose fiber: %v", err)
	}
	if events := h.observations(); len(events) != 0 {
		t.Fatalf("a bare fiber dispose disposed the root: %v", events)
	}
	before := len(h.sink.recorded())
	h.send(t, map[string]any{
		"jsonrpc": "2.0", "id": "probe-2", "method": "initialize",
		"params": map[string]any{"cwd": t.TempDir(), "provider": "mock", "model": "mock"},
	})
	time.Sleep(50 * time.Millisecond)
	if after := len(h.sink.recorded()); after != before {
		t.Fatalf("frames after disposal = %d, want %d", after, before)
	}
	if exits := h.sink.exitCodes(); len(exits) != 0 {
		t.Fatalf("exits = %v", exits)
	}
}

// keep bufio imported for the line reader used by the sink helpers.
var _ = bufio.NewReader
