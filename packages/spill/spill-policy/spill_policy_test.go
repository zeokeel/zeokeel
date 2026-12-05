// Port of DSH packages/spill/spill-policy/tests/spill-policy.spec.ts and the
// native (non-PTC) cases of tests/multimodal.spec.ts. The DSH cases drive a
// real agent loop, the Node PTC runtime and MCP admission; the Go cases drive
// the same policy through the real tool pipeline with a stub agent and a stub
// spill backend (see PARITY.md).

package spillpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
)

// stubStore records saves; fail exercises the best-effort fallback.
type stubStore struct {
	saves []spill.SaveTextSpill
	fail  bool
	// gate, when set, runs at the start of every save (a slow backend); it
	// also makes `inFlight` observable to the gated tool.
	gate func()
	// inFlight is the number of saves currently inside the backend.
	inFlight int32
	// mu guards saves and fail against concurrent saves (a gated backend).
	mu sync.Mutex
}

func (s *stubStore) SaveText(_ context.Context, input spill.SaveTextSpill) (spill.SpillRef, error) {
	atomic.AddInt32(&s.inFlight, 1)
	defer atomic.AddInt32(&s.inFlight, -1)
	if s.gate != nil {
		s.gate()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return spill.SpillRef{}, errors.New("disk full")
	}
	s.saves = append(s.saves, input)
	return spill.SpillRef{
		Locator:       spill.SpillLocator("/spill/" + input.SuggestedName),
		Bytes:         len(input.Content),
		RetrievalHint: "Use the stub retrieval path.",
	}, nil
}

// world is the mounted spine plus the policy.
type world struct {
	root  cordis.Context
	tools *tools.ToolsService
	spill *stubStore
}

// spine mounts the core spine the policy needs (DSH mountRuntime minus the
// Node runtime, PTC registry and MCP).
func spine(t *testing.T) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, plugin := range []struct {
		p cordis.Plugin
		c cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&coreagent.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
	} {
		if _, err := mount(t, ctx, plugin.p, plugin.c); err != nil {
			t.Fatalf("%s: %v", plugin.p.Name(), err)
		}
	}
	svc, _ := ctx.Get(tools.Key)
	return &world{root: ctx, tools: svc}
}

// mount activates one plugin and surfaces its activation error.
func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		return nil, err
	}
	if fiber.State() != cordis.Active {
		return fiber, fiber.Error()
	}
	return fiber, nil
}

// setup mounts the spine, an optional stub spill backend, and the policy.
func setup(t *testing.T, config map[string]any, withSpill bool) (*world, error) {
	t.Helper()
	w := spine(t)
	if withSpill {
		w.spill = &stubStore{}
		if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mount(t, w.root, &Plugin{}, config); err != nil {
		return w, err
	}
	return w, nil
}

// register adds one content tool returning content.
func (w *world) register(t *testing.T, name string, content []llm.ContentBlock) {
	t.Helper()
	var failure error
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, []llm.ContentBlock]{
		Name: name, Description: name, Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, []llm.ContentBlock]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ map[string]any, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return content, failure
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.tools.Register(w.root, tool); err != nil {
		t.Fatal(err)
	}
}

// execute is DSH executeToolFixture: one call through the real pipeline.
func (w *world) execute(t *testing.T, agent coreagent.Agent, name string) tools.ToolExecutionResult {
	t.Helper()
	pipeline, err := tools.NewToolExecutionPipeline(w.root, tools.ToolExecutionSource{
		Get: func(toolName string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(toolName, viewing)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := tools.ToolExecutionInput{
		CallID: llm.ToolCallID("call-" + name), Name: name, Arguments: json.RawMessage(`{}`),
		Agent: agent, Signal: context.Background(),
	}
	prepared := pipeline.Prepare(input)
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// textOf flattens a result's text blocks.
func textOf(content []llm.ContentBlock) string {
	var builder strings.Builder
	for _, block := range content {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// agent builds one stub agent whose session id is the spill owner.
func (w *world) agent(t *testing.T, id string) *agenttest.Stub {
	t.Helper()
	return agenttest.New(w.root, id, "")
}

func TestDisabledModeRegistersNoListener(t *testing.T) {
	w, err := setup(t, map[string]any{}, true)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 1000)
	w.register(t, "big", []llm.ContentBlock{llm.TextBlock(body)})
	result := w.execute(t, w.agent(t, "s1"), "big")
	eq(t, textOf(result.Content), body)
	eq(t, result.IsError, false)
	eq(t, len(w.spill.saves), 0)
}

func TestConfigValidationRejectsNegativeAndFractional(t *testing.T) {
	if _, err := setup(t, map[string]any{"maxInlineTokens": -1}, true); err == nil ||
		!strings.Contains(err.Error(), "non-negative integer") {
		t.Fatalf("negative cap: %v", err)
	}
	if _, err := setup(t, map[string]any{"maxInlineTokens": 1.5}, true); err == nil ||
		!strings.Contains(err.Error(), "non-negative integer") {
		t.Fatalf("fractional cap: %v", err)
	}
}

func TestOversizedPlainTextIsSpilledAndReplaced(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 64}, true)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("HEAD", 200) + strings.Repeat("TAIL", 200)
	w.register(t, "big", []llm.ContentBlock{llm.TextBlock(body)})
	result := w.execute(t, w.agent(t, "s1"), "big")

	eq(t, result.IsError, false)
	eq(t, len(w.spill.saves), 1)
	saved := w.spill.saves[0]
	eq(t, saved.Content, body)
	eq(t, saved.Source.ToolName, "big")
	eq(t, saved.SuggestedName, "big.txt")
	eq(t, string(saved.Owner.SessionID), "s1")

	text := textOf(result.Content)
	if text == body {
		t.Fatal("content was not replaced")
	}
	if !strings.HasPrefix(text, "HEAD") {
		t.Fatalf("preview lost the head: %q", text[:20])
	}
	if !strings.Contains(text, "Full formatted result stored at: /spill/big.txt") {
		t.Fatalf("locator missing: %s", text)
	}
	if !strings.Contains(text, "Use the stub retrieval path.") || !strings.Contains(text, "Omitted") {
		t.Fatalf("notice missing: %s", text)
	}
	if got := tokenmeter.EstimateContent(result.Content); got > 64 {
		t.Fatalf("replacement priced %d > 64", got)
	}
	if len(text) >= len(body) {
		t.Fatalf("replacement %d bytes is not smaller than %d", len(text), len(body))
	}
}

func TestKeepsInlineWhenTheNoticeAloneExceedsTheCap(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 4}, true)
	if err != nil {
		t.Fatal(err)
	}
	body := "xxxxx"
	w.register(t, "big", []llm.ContentBlock{llm.TextBlock(body)})
	result := w.execute(t, w.agent(t, "s1"), "big")
	eq(t, textOf(result.Content), body)
	// DSH saves the artifact before pricing the notice, then keeps the inline
	// content when no within-cap replacement exists.
	eq(t, len(w.spill.saves), 1)
}

func TestLeavesSmallAndNonTextResultsUnchanged(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 1000}, true)
	if err != nil {
		t.Fatal(err)
	}
	w.register(t, "small", []llm.ContentBlock{llm.TextBlock("tiny")})
	eq(t, textOf(w.execute(t, w.agent(t, "s1"), "small").Content), "tiny")
	eq(t, len(w.spill.saves), 0)

	narrow, err := setup(t, map[string]any{"maxInlineTokens": 5}, true)
	if err != nil {
		t.Fatal(err)
	}
	narrow.register(t, "mixed", []llm.ContentBlock{llm.TextBlock(strings.Repeat("x", 100)), llm.ReasoningBlock("why")})
	result := narrow.execute(t, narrow.agent(t, "s1"), "mixed")
	eq(t, len(narrow.spill.saves), 0)
	eq(t, len(result.Content), 2)
}

func TestReadToolIsNeverSpilled(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 10}, true)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 1000)
	w.register(t, "read", []llm.ContentBlock{llm.TextBlock(body)})
	eq(t, textOf(w.execute(t, w.agent(t, "s1"), "read").Content), body)
	eq(t, len(w.spill.saves), 0)
}

func TestSaveFailureKeepsTheInlineContent(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 10}, true)
	if err != nil {
		t.Fatal(err)
	}
	w.spill.fail = true
	body := strings.Repeat("x", 1000)
	w.register(t, "big", []llm.ContentBlock{llm.TextBlock(body)})
	result := w.execute(t, w.agent(t, "s1"), "big")
	eq(t, textOf(result.Content), body)
	eq(t, result.IsError, false)
}

func TestMissingBackendOrOwnerKeepsTheInlineContent(t *testing.T) {
	noBackend, err := setup(t, map[string]any{"maxInlineTokens": 10}, false)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 1000)
	noBackend.register(t, "big", []llm.ContentBlock{llm.TextBlock(body)})
	eq(t, textOf(noBackend.execute(t, noBackend.agent(t, "s1"), "big").Content), body)

	withBackend, err := setup(t, map[string]any{"maxInlineTokens": 10}, true)
	if err != nil {
		t.Fatal(err)
	}
	withBackend.register(t, "big", []llm.ContentBlock{llm.TextBlock(body)})
	// No agent carries the owner identity.
	eq(t, textOf(withBackend.execute(t, nil, "big").Content), body)
	eq(t, len(withBackend.spill.saves), 0)
	_ = session.SessionID("")
}

func TestImageResultRetainsOrderedEndsAndSavesImageAddresses(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 1000}, true)
	if err != nil {
		t.Fatal(err)
	}
	// The route declares per-occurrence pricing and the attachment/fs doubles
	// give every image a readable sandbox path.
	routeSpine(t, w)
	first, last := multimodalImage("sha256:"+strings.Repeat("1", 64)), multimodalImage("sha256:"+strings.Repeat("2", 64))
	w.register(t, "inspect", []llm.ContentBlock{
		llm.TextBlock("A"), first, llm.TextBlock(strings.Repeat("B", 20000)), last, llm.TextBlock("C"),
	})
	owner := w.agent(t, "mixed-spill")
	owner.Options().Provider = "vision"
	owner.Options().Model = "vision"
	result := w.execute(t, owner, "inspect")
	eq(t, result.IsError, false)
	types := []string{}
	for _, block := range result.Content {
		types = append(types, block.Type)
	}
	eq(t, types, []string{"text", "image", "text", "image", "text"})
	if len(w.spill.saves) != 1 {
		t.Fatalf("saves: %d", len(w.spill.saves))
	}
	full := w.spill.saves[0].Content
	if !strings.HasPrefix(full, "A\n[Image: \"/sandbox/") {
		t.Fatalf("full text lost the image address: %q", full[:40])
	}
	if !strings.Contains(full, "Use read_image to view it.]\n") {
		t.Fatal("full text lost the retrieval guidance")
	}
	if !strings.Contains(textOf(result.Content), "Full formatted result stored at: /spill/inspect.txt") {
		t.Fatal("locator missing from the preview")
	}
}

// multimodalImage builds one durable image block.
func multimodalImage(id string) llm.ContentBlock {
	ref := llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID(id), MediaType: llm.ImagePNG, Width: 1, Height: 1, Bytes: 1}
	return llm.ImageBlock(ref)
}

// executeParented runs one call as a nested dispatch of parent (DSH's
// `{ ...exec('nested'), parent: token }`).
func (w *world) executeParented(t *testing.T, agent coreagent.Agent, name string, parent tools.ToolExecutionToken) tools.ToolExecutionResult {
	t.Helper()
	pipeline, err := tools.NewToolExecutionPipeline(w.root, tools.ToolExecutionSource{
		Get: func(toolName string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(toolName, viewing)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := tools.ToolExecutionInput{
		CallID: llm.ToolCallID("call-" + name), Name: name, Arguments: json.RawMessage(`{}`),
		Agent: agent, Signal: context.Background(), Parent: parent,
	}
	prepared := pipeline.Prepare(input)
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// TestLeavesNestedCompositeResultsCompleteAndSpillableOnlyThroughTheirOuterCall
// is DSH's `leaves nested composite results complete and spillable only
// through their outer call`.
func TestLeavesNestedCompositeResultsCompleteAndSpillableOnlyThroughTheirOuterCall(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 10}, true)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 1000)
	var parent tools.ToolExecutionToken
	outer, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, []llm.ContentBlock]{
		Name: "outer", Description: "outer", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, []llm.ContentBlock]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ map[string]any, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
			parent = exec.Token
			return []llm.ContentBlock{llm.TextBlock("outer")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.tools.Register(w.root, outer); err != nil {
		t.Fatal(err)
	}
	w.register(t, "nested", []llm.ContentBlock{llm.TextBlock(body)})
	agent := w.agent(t, "s1")
	if result := w.execute(t, agent, "outer"); result.IsError || parent == nil {
		t.Fatalf("outer execution = %+v, token = %v", result.Error, parent)
	}
	result := w.executeParented(t, agent, "nested", parent)
	eq(t, textOf(result.Content), body)
	eq(t, len(w.spill.saves), 0)
}
