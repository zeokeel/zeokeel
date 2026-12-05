// Port of DSH packages/core/agent-loop/tests/tool-calls.spec.ts (19 of the 24
// cases; the five "failure quiescence" cases and the PTC denial need harness
// seams Go does not expose — DSH spies on ToolExecutionPipeline.prototype,
// while Go creates the pipeline inside ToolsService.Execute — see PARITY.md).
// Each test names the spec case it translates.

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// --- fixtures ---

type callSpec struct {
	id   string
	name string
	args any
}

// multiToolCallResponse builds one assistant response carrying every call
// (DSH `multiCall`).
func multiToolCallResponse(calls ...callSpec) []llm.StreamChunk {
	var chunks []llm.StreamChunk
	for index, call := range calls {
		encoded, _ := json.Marshal(call.args)
		chunks = append(chunks,
			llm.BlockStartChunk(index, llm.BlockToolCall),
			llm.BlockEndChunk(index, llm.ToolCallBlock(llm.ToolCallID(call.id), call.name, string(encoded))),
		)
	}
	return append(chunks,
		llm.UsageChunk(llm.TokenUsage{InputTokens: 5, OutputTokens: 5}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	)
}

type gatedArgs struct {
	ID string `json:"id"`
}

// gatedTool is DSH's gatedTool: every body announces its id and blocks until
// the test releases it.
type gatedTool struct {
	name     string
	tool     *tools.ToolDefinition
	mu       sync.Mutex
	started  []string
	gates    map[string]chan struct{}
	parallel bool
}

func newGatedTool(t *testing.T, name string, parallel bool) *gatedTool {
	t.Helper()
	g := &gatedTool{name: name, gates: map[string]chan struct{}{}, parallel: parallel}
	tool, err := tools.DefineTool(tools.DefineToolOptions[gatedArgs, string]{
		Name: name, Description: "gated " + name,
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[gatedArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ gatedArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		IsConcurrencySafe: func(gatedArgs) bool { return parallel },
		Execute: func(args gatedArgs, _ *tools.ToolExecution) (string, error) {
			g.mu.Lock()
			g.started = append(g.started, args.ID)
			gate := make(chan struct{})
			g.gates[args.ID] = gate
			g.mu.Unlock()
			<-gate
			return "done-" + args.ID, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	g.tool = tool
	return g
}

func (g *gatedTool) release(id string) {
	g.mu.Lock()
	gate, ok := g.gates[id]
	delete(g.gates, id)
	g.mu.Unlock()
	if ok {
		close(gate)
	}
}

func (g *gatedTool) startedIDs() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.started)
}

func (g *gatedTool) pending() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for id := range g.gates {
		out = append(out, id)
	}
	return out
}

// releaseAll unblocks every pending body (test cleanup safety).
func (g *gatedTool) releaseAll() {
	for _, id := range g.pending() {
		g.release(id)
	}
}

func toolResultIDs(t *testing.T, s *session.Session) []string {
	t.Helper()
	var ids []string
	for _, event := range eventsOf(s, session.EventToolResult) {
		data := decode[session.ToolResultData](t, event)
		ids = append(ids, string(data.Message.ToolCallID))
	}
	return ids
}

func toolResultCodes(t *testing.T, s *session.Session) []string {
	t.Helper()
	var codes []string
	for _, event := range eventsOf(s, session.EventToolResult) {
		data := decode[session.ToolResultData](t, event)
		if data.Error == nil {
			codes = append(codes, "")
			continue
		}
		codes = append(codes, data.Error.Code)
	}
	return codes
}

// contextSourceMessage is a model-facing context message with a non-user
// source (DSH `source: { kind: 'p' }`).
func contextSourceMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "p"})
}

func waitStarted(t *testing.T, g *gatedTool, count int) {
	t.Helper()
	waitFor(t, "gated bodies", func() bool { return len(g.startedIDs()) >= count })
}

// --- grouping and barriers ---

// "runs parallel-safe siblings concurrently (all start before any completes)".
func TestToolCallsRunsParallelSafeSiblingsConcurrently(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
			callSpec{"c3", "p", map[string]any{"id": "3"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 3)
	// Concurrent bodies announce themselves on their own goroutines; only the
	// set of started ids is portable, not the JS start order.
	if got := sortedCopy(gated.startedIDs()); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("started %v", got)
	}
	for _, id := range []string{"1", "2", "3"} {
		gated.release(id)
	}
	waitIdle(t, a)
}

// "an exclusive call between two parallel-safe calls forms a barrier (3
// groups)".
func TestToolCallsExclusiveCallFormsABarrier(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "r", map[string]any{"id": "A1"}},
			callSpec{"c2", "w", map[string]any{"id": "A2"}},
			callSpec{"c3", "r", map[string]any{"id": "A3"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	var mu sync.Mutex
	var order []string
	appendOrder := func(entry string) { mu.Lock(); order = append(order, entry); mu.Unlock() }
	read, err := tools.DefineTool(tools.DefineToolOptions[gatedArgs, string]{
		Name: "r", Description: "read",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[gatedArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ gatedArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		IsConcurrencySafe: func(gatedArgs) bool { return true },
		Execute: func(args gatedArgs, _ *tools.ToolExecution) (string, error) {
			appendOrder("r-start-" + args.ID)
			appendOrder("r-end-" + args.ID)
			return "r", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	write, err := tools.DefineTool(tools.DefineToolOptions[gatedArgs, string]{
		Name: "w", Description: "write",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[gatedArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ gatedArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(args gatedArgs, _ *tools.ToolExecution) (string, error) {
			appendOrder("w-" + args.ID)
			return "w", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, read); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, write); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"r-start-A1", "r-end-A1", "w-A2", "r-start-A3", "r-end-A3"}; !slices.Equal(order, want) {
		t.Fatalf("order %v", order)
	}
}

// "rejects pending calls whose original registration was replaced".
func TestToolCallsRejectsPendingCallsAfterReplacement(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "replace", map[string]any{"id": "0"}},
			callSpec{"c2", "x", map[string]any{"id": "1"}},
			callSpec{"c3", "x", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	replacement := newGatedTool(t, "x", false)
	t.Cleanup(replacement.releaseAll)
	oldSafe, err := tools.DefineTool(tools.DefineToolOptions[gatedArgs, string]{
		Name: "x", Description: "initially safe",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[gatedArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ gatedArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		IsConcurrencySafe: func(gatedArgs) bool { return true },
		Execute: func(args gatedArgs, _ *tools.ToolExecution) (string, error) {
			return "old-" + args.ID, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	disposeSafe, err := h.tools.Register(h.root, oldSafe)
	if err != nil {
		t.Fatal(err)
	}
	replace, err := tools.DefineTool(tools.DefineToolOptions[gatedArgs, string]{
		Name: "replace", Description: "replace x",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[gatedArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ gatedArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(gatedArgs, *tools.ToolExecution) (string, error) {
			disposeSafe.Dispose()
			if _, err := h.tools.Register(h.root, replacement.tool); err != nil {
				t.Errorf("register replacement: %v", err)
			}
			return "replaced", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, replace); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)

	if got := replacement.startedIDs(); len(got) != 0 {
		t.Fatalf("replacement ran %v", got)
	}
	codes := toolResultCodes(t, a.Session())
	if len(codes) != 3 || codes[1] != "UNKNOWN_TOOL" || codes[2] != "UNKNOWN_TOOL" {
		t.Fatalf("codes %v", codes)
	}
}

// "drains started calls and rejects unstarted calls after replacement".
func TestToolCallsDrainsStartedAndRejectsUnstarted(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "x", map[string]any{"id": "1"}},
			callSpec{"c2", "x", map[string]any{"id": "2"}},
			callSpec{"c3", "x", map[string]any{"id": "3"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(2)})
	initial := newGatedTool(t, "x", true)
	replacement := newGatedTool(t, "x", false)
	t.Cleanup(initial.releaseAll)
	t.Cleanup(replacement.releaseAll)
	disposeInitial, err := h.tools.Register(h.root, initial.tool)
	if err != nil {
		t.Fatal(err)
	}
	// The tool/result observer replaces the tool once c1 settles.
	if _, err := tools.OnResult(h.root, func(exec *tools.ToolExecution, _ tools.ToolExecutionResult) error {
		if exec.CallID != "c1" {
			return nil
		}
		disposeInitial.Dispose()
		if _, err := h.tools.Register(h.root, replacement.tool); err != nil {
			t.Errorf("register replacement: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, initial, 2)
	initial.release("1")
	waitFor(t, "c1's result", func() bool {
		return slices.Contains(toolResultIDs(t, a.Session()), "c1")
	})
	time.Sleep(5 * time.Millisecond)
	if got := replacement.startedIDs(); len(got) != 0 {
		t.Fatalf("replacement ran %v", got)
	}
	initial.release("2")
	waitIdle(t, a)
	if got := replacement.startedIDs(); len(got) != 0 {
		t.Fatalf("replacement ran %v", got)
	}
	codes := toolResultCodes(t, a.Session())
	if codes[len(codes)-1] != "UNKNOWN_TOOL" {
		t.Fatalf("codes %v", codes)
	}
}

// --- model order ---

// "commits tool/result in model order even when a later call settles first".
func TestToolCallsCommitsResultsInModelOrder(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 2)
	gated.release("2")
	time.Sleep(5 * time.Millisecond)
	if got := toolResultIDs(t, a.Session()); len(got) != 0 {
		t.Fatalf("results before the first call settled: %v", got)
	}
	gated.release("1")
	waitIdle(t, a)
	if got := toolResultIDs(t, a.Session()); !slices.Equal(got, []string{"c1", "c2"}) {
		t.Fatalf("results %v", got)
	}
}

// "derived history pairs calls in model order regardless of tool/call log
// interleaving".
func TestToolCallsDerivedHistoryPairsCallsInModelOrder(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 2)
	gated.release("2")
	gated.release("1")
	waitIdle(t, a)

	messages, err := a.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	var pairs []string
	for _, message := range messages {
		if message.Role == llm.RoleTool {
			pairs = append(pairs, string(message.ToolCallID))
		}
	}
	if !slices.Equal(pairs, []string{"c1", "c2"}) {
		t.Fatalf("pairs %v", pairs)
	}
}

// --- rolling pool ---

// "uses $expected parallel calls with loop limit $loopLimit" (it.each
// 2/2, 1/1, undefined/10).
func TestToolCallsRollingPoolHonorsTheLoopLimit(t *testing.T) {
	for _, config := range []struct {
		name  string
		limit any
		peak  int
	}{{"loop-limit-2", 2.0, 2}, {"loop-limit-1", 1.0, 1}, {"default-limit", nil, 10}} {
		t.Run(config.name, func(t *testing.T) {
			calls := make([]callSpec, 12)
			for n := range calls {
				calls[n] = callSpec{"c" + itoa(n), "overlap", map[string]any{}}
			}
			adapter := newMockAdapter(chunksEntry(multiToolCallResponse(calls...)), chunksEntry(textResponse("done")))
			var loopConfig map[string]any = map[string]any{"agents": []any{}}
			if config.limit != nil {
				loopConfig["maxParallelToolCalls"] = config.limit
			}
			h := newHarness(t, adapter, loopConfig)
			var mu sync.Mutex
			active, peak := 0, 0
			started := make(chan struct{}, len(calls))
			release := make(chan struct{})
			overlap, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
				Name: "overlap", Description: "Observe simultaneous tool bodies.",
				Parameters: tools.ParameterSchemaSpec{},
				Output: tools.DefineToolOutput[map[string]any, string]{
					Schema: tools.ValueSchemaSpec{Type: "string"},
					Render: func(_ map[string]any, value string) []llm.ContentBlock {
						return []llm.ContentBlock{llm.TextBlock(value)}
					},
				},
				IsConcurrencySafe: func(map[string]any) bool { return true },
				Execute: func(map[string]any, *tools.ToolExecution) (string, error) {
					mu.Lock()
					active++
					if active > peak {
						peak = active
					}
					mu.Unlock()
					started <- struct{}{}
					<-release
					mu.Lock()
					active--
					mu.Unlock()
					return "done", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.tools.Register(h.root, overlap); err != nil {
				t.Fatal(err)
			}
			a := h.create(t, "override", nil)
			send(t, a, "go")
			// Wait until the cap is saturated (or every call started), then let
			// the parked bodies settle.
			for n := 0; n < config.peak && n < len(calls); n++ {
				select {
				case <-started:
				case <-time.After(scaledWallClock(3 * time.Second)):
					t.Fatalf("only %d bodies started", n)
				}
			}
			close(release)
			waitIdle(t, a)
			mu.Lock()
			defer mu.Unlock()
			if peak != config.peak || active != 0 {
				t.Fatalf("peak %d active %d, want peak %d", peak, active, config.peak)
			}
			if got := len(eventsOf(a.Session(), session.EventToolResult)); got != 12 {
				t.Fatalf("results %d", got)
			}
		})
	}
}

// sortedCopy returns a sorted copy of ids.
func sortedCopy(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

func itoa(n int) string {
	const digits = "0123456789"
	if n < 10 {
		return digits[n : n+1]
	}
	return itoa(n/10) + digits[n%10:n%10+1]
}

// "rejects an invalid per-call concurrency override %s" (it.each 0, 1.5).
// Go's batch input documents 0 as "use DefaultMaxParallelToolCalls", so the
// portable half of this case is the rejection of a negative override; a
// non-integer cannot reach the Go API at all (int field).
func TestToolCallsRejectsAnInvalidPerCallConcurrencyOverride(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	if _, err := h.tools.Execute(tools.ToolBatchInput{Calls: nil, Signal: context.Background(), MaxParallelToolCalls: 0}); err != nil {
		t.Fatalf("zero override is the documented default: %v", err)
	}
	if _, err := h.tools.Execute(tools.ToolBatchInput{Calls: nil, Signal: context.Background(), MaxParallelToolCalls: -1}); err == nil ||
		err.Error() != "maxParallelToolCalls must be a positive integer" {
		t.Fatalf("negative override: %v", err)
	}
}

// "rejects invalid global maxParallelToolCalls config at plugin load".
func TestToolCallsRejectsInvalidGlobalMaxParallelConfig(t *testing.T) {
	for _, invalid := range []float64{0, 1.5} {
		root := cordis.Root()
		t.Cleanup(func() { _ = root.DisposeAll() })
		// The loop plugin needs its injected services before Activate runs.
		mountHarnessServices(t, root, nil)
		fiber, err := root.Plugin(&Plugin{}, map[string]any{"agents": []any{}, "maxParallelToolCalls": invalid})
		if err == nil {
			err = fiber.AwaitSettled()
		}
		if err == nil || fiber.State() == cordis.Active {
			t.Fatalf("config %v was accepted: %v (%v)", invalid, err, fiber.State())
		}
	}
}

// "starts at most the cap, replenishing as calls settle".
func TestToolCallsStartsAtMostTheCapAndReplenishes(t *testing.T) {
	calls := make([]callSpec, 4)
	for n := 1; n <= 4; n++ {
		calls[n-1] = callSpec{"c" + itoa(n), "p", map[string]any{"id": itoa(n)}}
	}
	adapter := newMockAdapter(chunksEntry(multiToolCallResponse(calls...)), chunksEntry(textResponse("done")))
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(2)})
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 2)
	time.Sleep(5 * time.Millisecond)
	if got := sortedCopy(gated.startedIDs()); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("started %v", got)
	}
	gated.release("1")
	waitStarted(t, gated, 3)
	if got := sortedCopy(gated.startedIDs()); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("started %v", got)
	}
	var interleaved []string
	for _, event := range a.Session().Events() {
		switch event.Type {
		case session.EventToolCall:
			interleaved = append(interleaved, "tool/call:"+string(decode[session.ToolCallData](t, event).CallID))
		case session.EventToolResult:
			interleaved = append(interleaved, "tool/result:"+string(decode[session.ToolResultData](t, event).Message.ToolCallID))
		}
	}
	if len(interleaved) < 4 || !slices.Equal(interleaved[:4], []string{"tool/call:c1", "tool/call:c2", "tool/result:c1", "tool/call:c3"}) {
		t.Fatalf("interleaving %v", interleaved)
	}
	gated.release("2")
	gated.release("3")
	waitStarted(t, gated, 4)
	gated.release("4")
	waitIdle(t, a)
	if got := toolResultIDs(t, a.Session()); !slices.Equal(got, []string{"c1", "c2", "c3", "c4"}) {
		t.Fatalf("results %v", got)
	}
}

// "maxParallelToolCalls: 1 is fully serial (no second start before the first
// settles)".
func TestToolCallsSerialCapStartsOneAtATime(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(1)})
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 1)
	time.Sleep(5 * time.Millisecond)
	if got := gated.startedIDs(); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("started %v", got)
	}
	gated.release("1")
	waitStarted(t, gated, 2)
	gated.release("2")
	waitIdle(t, a)
}

// "applies the configured cap to every factory-created agent".
func TestToolCallsAppliesTheCapToFactoryCreatedAgents(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(1)})
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID: "factory-cap", AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := handle.Agent
	send(t, a, "go")
	waitStarted(t, gated, 1)
	time.Sleep(5 * time.Millisecond)
	if got := gated.startedIDs(); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("started %v", got)
	}
	gated.release("1")
	waitStarted(t, gated, 2)
	gated.release("2")
	waitIdle(t, a)
}

// --- ordered middleware and additional contexts ---

// "tools/pre-execute and tools/post-execute observe model call order".
func TestToolCallsPreAndPostExecuteObserveModelOrder(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
			callSpec{"c3", "p", map[string]any{"id": "3"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var pre, post []string
	if _, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		mu.Lock()
		pre = append(pre, string(exec.CallID))
		mu.Unlock()
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		mu.Lock()
		post = append(post, string(exec.CallID))
		mu.Unlock()
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 3)
	for _, id := range []string{"3", "2", "1"} {
		gated.release(id)
	}
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"c1", "c2", "c3"}; !slices.Equal(pre, want) || !slices.Equal(post, want) {
		t.Fatalf("pre %v post %v", pre, post)
	}
}

// "injects additional contexts in model call order, not settlement order".
func TestToolCallsInjectsAdditionalContextsInModelOrder(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(2)})
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		decision.AdditionalContexts = append(decision.AdditionalContexts, contextSourceMessage("ctx-"+string(exec.CallID)))
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 2)
	gated.release("2")
	gated.release("1")
	waitIdle(t, a)

	var contextTexts []string
	lastResult, firstContext := -1, -1
	for index, event := range a.Session().Events() {
		if event.Type == session.EventToolResult {
			lastResult = index
		}
		if event.Type == session.EventUserMessage {
			message := decode[llm.Message](t, event)
			if message.Source.Kind == llm.SourceUser {
				continue
			}
			if firstContext < 0 {
				firstContext = index
			}
			contextTexts = append(contextTexts, message.Content[0].Text)
		}
	}
	if !slices.Equal(contextTexts, []string{"ctx-c1", "ctx-c2"}) {
		t.Fatalf("contexts %v", contextTexts)
	}
	if !(lastResult < firstContext) {
		t.Fatalf("context admitted before the last result: %d < %d", lastResult, firstContext)
	}
}

// "orders pre-execute denials and errors without dispatching them".
func TestToolCallsOrdersDenialsAndErrorsWithoutDispatching(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
			callSpec{"c3", "p", map[string]any{"id": "3"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var post []string
	if _, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		switch string(exec.CallID) {
		case "c2":
			return tools.DenyDecision("blocked by policy", &tools.ToolErrorInfo{Name: "AutoReviewDeniedError", Code: "AUTO_REVIEW_DENIED", Reason: "exact scope was not authorized"}), nil
		case "c3":
			return tools.PreToolDecision{}, errPreExploded
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		mu.Lock()
		post = append(post, string(exec.CallID))
		mu.Unlock()
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 1)
	gated.release("1")
	waitIdle(t, a)

	if got := gated.startedIDs(); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("started %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(post, []string{"c1", "c2"}) {
		t.Fatalf("post %v", post)
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 3 {
		t.Fatalf("results %d", len(results))
	}
	if ids := toolResultIDs(t, a.Session()); !slices.Equal(ids, []string{"c1", "c2", "c3"}) {
		t.Fatalf("ids %v", ids)
	}
	denied := decode[session.ToolResultData](t, results[1])
	if denied.Error == nil || denied.Error.Name != "AutoReviewDeniedError" || denied.Error.Code != "AUTO_REVIEW_DENIED" || denied.Error.Reason != "exact scope was not authorized" {
		t.Fatalf("denied %+v", denied.Error)
	}
	if text := denied.Message.Content[0].Text; text == "" || !contains(text, "blocked by policy") {
		t.Fatalf("denied text %q", text)
	}
	exploded := decode[session.ToolResultData](t, results[2])
	if text := exploded.Message.Content[0].Text; !contains(text, "pre exploded") {
		t.Fatalf("error text %q", text)
	}
}

// --- abort handling ---

// "starts no calls when the signal is already aborted before a parallel group".
func TestToolCallsStartsNothingWhenAlreadyAborted(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("should never be requested")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	var once sync.Once
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if subject == a.Session() && event.Type == session.EventAssistantMessage {
			once.Do(func() { _ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	if got := gated.startedIDs(); len(got) != 0 {
		t.Fatalf("started %v", got)
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 2 {
		t.Fatalf("results %d", len(results))
	}
	for _, event := range results {
		data := decode[session.ToolResultData](t, event)
		if data.Error == nil || data.Error.Name != "AbortError" || data.Error.Code != tools.ToolAbortedBeforeDispatch || data.Message.IsError == nil || !*data.Message.IsError {
			t.Fatalf("result %+v %+v", data.Message, data.Error)
		}
	}
	if ids := toolResultIDs(t, a.Session()); !slices.Equal(ids, []string{"c1", "c2"}) {
		t.Fatalf("ids %v", ids)
	}
}

// "skips dispatch and stops starting siblings when abort fires during ordered
// pre-execute".
func TestToolCallsAbortDuringPreExecuteSkipsDispatch(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
		)),
		chunksEntry(textResponse("should never be requested")),
	)
	h := newHarness(t, adapter, nil)
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	if _, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec.CallID == "c1" {
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	if got := gated.startedIDs(); len(got) != 0 {
		t.Fatalf("started %v", got)
	}
	codes := toolResultCodes(t, a.Session())
	if !slices.Equal(codes, []string{tools.ToolAbortedBeforeDispatch, tools.ToolAbortedBeforeDispatch}) {
		t.Fatalf("codes %v", codes)
	}
}

// "stops replenishing after abort, commits started results, and parks accepted
// additional contexts".
func TestToolCallsAbortStopsReplenishingAndParksContexts(t *testing.T) {
	calls := make([]callSpec, 4)
	for n := 1; n <= 4; n++ {
		calls[n-1] = callSpec{"c" + itoa(n), "p", map[string]any{"id": itoa(n)}}
	}
	adapter := newMockAdapter(chunksEntry(multiToolCallResponse(calls...)), chunksEntry(textResponse("after wake")))
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(2)})
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		decision.AdditionalContexts = append(decision.AdditionalContexts, contextSourceMessage("ctx-"+string(exec.CallID)))
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 2)
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	gated.release("1")
	gated.release("2")
	waitIdle(t, a)

	if got := sortedCopy(gated.startedIDs()); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("started %v", got)
	}
	codes := toolResultCodes(t, a.Session())
	if len(codes) != 4 || codes[2] != tools.ToolAbortedBeforeDispatch || codes[3] != tools.ToolAbortedBeforeDispatch {
		t.Fatalf("codes %v", codes)
	}
	// Accepted contexts stay parked in next-step until a later turn admits them.
	next := a.Inbox().NextStep()
	if len(next) != 2 {
		t.Fatalf("next-step %v", next)
	}
	for index, want := range []string{"ctx-c1", "ctx-c2"} {
		if next[index].Content[0].Text != want {
			t.Fatalf("next-step[%d] %q", index, next[index].Content[0].Text)
		}
	}
	send(t, a, "wake")
	waitIdle(t, a)
	var logged []string
	for _, event := range eventsOf(a.Session(), session.EventUserMessage) {
		message := decode[llm.Message](t, event)
		if message.Source.Kind != llm.SourceUser {
			logged = append(logged, message.Content[0].Text)
		}
	}
	if !slices.Equal(logged, []string{"ctx-c1", "ctx-c2"}) {
		t.Fatalf("logged contexts %v", logged)
	}
}

// "does not run an exclusive barrier after a parallel group aborts".
func TestToolCallsNoExclusiveBarrierAfterGroupAbort(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "p", map[string]any{"id": "1"}},
			callSpec{"c2", "p", map[string]any{"id": "2"}},
			callSpec{"c3", "x", map[string]any{"id": "3"}},
		)),
		chunksEntry(textResponse("should never be requested")),
	)
	h := newHarness(t, adapter, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(2)})
	gated := newGatedTool(t, "p", true)
	t.Cleanup(gated.releaseAll)
	var mu sync.Mutex
	var exclusive []string
	if _, err := h.tools.Register(h.root, gated.tool); err != nil {
		t.Fatal(err)
	}
	exclusiveTool, err := tools.DefineTool(tools.DefineToolOptions[gatedArgs, string]{
		Name: "x", Description: "exclusive",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[gatedArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ gatedArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(args gatedArgs, _ *tools.ToolExecution) (string, error) {
			mu.Lock()
			exclusive = append(exclusive, args.ID)
			mu.Unlock()
			return "x", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, exclusiveTool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitStarted(t, gated, 2)
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	gated.release("1")
	gated.release("2")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if len(exclusive) != 0 {
		t.Fatalf("exclusive ran %v", exclusive)
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 3 {
		t.Fatalf("results %d", len(results))
	}
	last := decode[session.ToolResultData](t, results[2])
	if last.Error == nil || last.Error.Name != "AbortError" || last.Error.Code != tools.ToolAbortedBeforeDispatch {
		t.Fatalf("last result %+v %+v", last.Message, last.Error)
	}
	if last.Message.Content[0].Text != "Error: tool call aborted before dispatch" || last.Message.IsError == nil || !*last.Message.IsError {
		t.Fatalf("last text %q", last.Message.Content[0].Text)
	}
}

var errPreExploded = errors.New("pre exploded")

// cordisRoot creates a bare root context for plugin-load validation.
func cordisRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for index := 0; index+len(needle) <= len(haystack); index++ {
		if haystack[index:index+len(needle)] == needle {
			return index
		}
	}
	return -1
}
