// Port of DSH packages/compaction/compaction-tool-result-pruner/tests/
// tool-result-pruner.spec.ts.

package compactiontoolresultpruner

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/compaction/compaction-image-offload"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const model = "test-model"

// small is the spec's 50/4/3 budget.
var small = ToolResultPruneConfig{ThresholdChars: ptr(50), HeadChars: ptr(4), TailChars: ptr(3)}

// pruner mounts the projection registry, the token meter and the pruner.
func pruner(t *testing.T, config ToolResultPruneConfig) *ToolResultPruner {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(sp.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(tokenmeter.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	return NewToolResultPruner(ctx, resolved)
}

// detached creates one store-less session with explicit projections.
func detached(t *testing.T, id string, seed []session.SessionEvent, projections []*session.SessionMessageProjection) *session.Session {
	t.Helper()
	s, err := session.NewSession(session.SessionID(id), seed, nil, nil, projections)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// appendToolStep logs one complete tool step and returns the tool/result seq.
func appendToolStep(t *testing.T, s *session.Session, turn int, call string, content []llm.ContentBlock, extra map[string]string) session.SessionSeq {
	t.Helper()
	callID := llm.ToolCallID(call)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: turn, Step: 1}, nil)
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{
			llm.ToolCallBlock(callID, "bash", "{}"),
		}, llm.AssistantProviderMetadata{Provider: model, Model: model}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventToolCall, session.ToolCallData{Turn: turn, Step: 1, CallID: callID, Name: "bash", Arguments: "{}"}, nil)
	_, hasError := extra["error"]
	isError := hasError
	result := llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: content, IsError: isError})
	// Build the payload in DSH member order so the replacement-preserves-data
	// assertions compare like with like (a Go map would sort its keys).
	payload := sf.NewObject("turn", turn, "step", 1, "message", jsonValue(t, result))
	for _, key := range []string{"isError", "error", "meta", "futureField"} {
		value, ok := extra[key]
		if !ok {
			continue
		}
		parsed, err := sf.ParseJSON([]byte(value))
		if err != nil {
			t.Fatal(err)
		}
		payload.Set(key, parsed)
	}
	event := mustAppend(t, s, session.EventToolResult, payload, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil)
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	return event.Seq
}

func mustAppend(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}

func ptr(value int) *int { return &value }

// jsonValue converts one Go value into its lossless JSON value.
func jsonValue(t *testing.T, value any) sf.Value {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := sf.ParseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestPruningPreservesALoggedImageOffload(t *testing.T) {
	s := detached(t, "prune-offloaded", nil, []*session.SessionMessageProjection{compactionimageoffload.ImageOffloadProjection})
	seq := appendToolStep(t, s, 1, "shot", []llm.ContentBlock{
		llm.TextBlock(strings.Repeat("x", 200)),
		llm.ImageBlock(llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: llm.ImagePNG, Bytes: 1, Width: 1, Height: 1}),
	}, nil)
	mustAppend(t, s, compactionimageoffload.EventImageOffload, compactionimageoffload.ImageOffloadData{
		Targets: []compactionimageoffload.ImageOffloadTarget{{Seq: seq, ImageIndexes: []int{0}}},
	}, nil)
	result, err := pruner(t, small).PruneSession(s)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(result.Pruned), 1)
	events := s.Events()
	replacement := events[len(events)-1]
	eq(t, replacement.Type, session.EventToolResult)
	projected, err := s.DeriveEventMessage(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonOf(t, projected), `"offloaded":true`) {
		t.Fatal("replacement lost the offloaded mark")
	}
	restored := detached(t, "restored-offloaded", s.Events(), []*session.SessionMessageProjection{compactionimageoffload.ImageOffloadProjection})
	messages, err := restored.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonOf(t, messages), `"offloaded":true`) {
		t.Fatal("replay lost the offloaded mark")
	}
	original, _ := s.EventAt(seq)
	if strings.Contains(jsonOf(t, original), "offloaded") {
		t.Fatal("the original event was rewritten")
	}
}

func TestResolveConfigDefaultsAndOverrides(t *testing.T) {
	resolved, err := ResolveConfig(ToolResultPruneConfig{ThresholdChars: ptr(100), HeadChars: ptr(20), TailChars: ptr(10)})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resolved, ResolvedConfig{ThresholdChars: 100, HeadChars: 20, TailChars: 10})
	eq(t, Defaults, ResolvedConfig{ThresholdChars: 8192, HeadChars: 4096, TailChars: 1024})
}

func TestRejectsStaleKeysAndInvalidScalars(t *testing.T) {
	cases := []struct {
		config ToolResultPruneConfig
		want   string
	}{
		{ToolResultPruneConfig{ThresholdChars: ptr(0)}, "thresholdChars (0) must be a positive integer"},
		{ToolResultPruneConfig{HeadChars: ptr(-1)}, "headChars (-1) must be a non-negative integer"},
		{ToolResultPruneConfig{TailChars: ptr(-2)}, "tailChars (-2) must be a non-negative integer"},
		{ToolResultPruneConfig{ThresholdChars: ptr(50), HeadChars: ptr(20), TailChars: ptr(20)}, "headChars + marker + tailChars"},
	}
	for _, testCase := range cases {
		_, err := ResolveConfig(testCase.config)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Fatalf("config %+v: %v", testCase.config, err)
		}
	}
	if err := CheckConfigKeys([]string{"threshold"}); err == nil ||
		!strings.Contains(err.Error(), `unknown key "threshold"`) {
		t.Fatalf("unknown key: %v", err)
	}
	if err := (&Plugin{}).Activate(newTestContext(t), map[string]any{"threshold": 10}); err == nil ||
		!strings.Contains(err.Error(), `unknown key "threshold"`) {
		t.Fatalf("unknown key through Activate: %v", err)
	}
}

func TestMeasuresTextCodePointsOnly(t *testing.T) {
	p := pruner(t, small)
	blocks := []llm.ContentBlock{llm.TextBlock("a😀b"), llm.ReasoningBlock("not measured")}
	eq(t, p.MeasureContent(blocks), 3)
	pruned, err := p.PruneContent(blocks)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != nil {
		t.Fatal("within-threshold content was pruned")
	}
	eq(t, CodePointLength("a😀b"), 3)
}

func TestKeepsConfiguredHeadAndTailWithoutSplittingSurrogates(t *testing.T) {
	p := pruner(t, small)
	pruned, err := p.PruneContent([]llm.ContentBlock{llm.TextBlock(strings.Repeat("😀", 60))})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, pruned, []llm.ContentBlock{llm.TextBlock(strings.Repeat("😀", 4) + PruneMarker + strings.Repeat("😀", 3))})
	if p.MeasureContent(pruned) > 50 {
		t.Fatalf("pruned content is %d code points", p.MeasureContent(pruned))
	}
	if strings.Contains(pruned[0].Text, "\uFFFD") {
		t.Fatal("replacement contains a replacement character")
	}
}

func TestPreservesNonTextBlocksAndTheirOrder(t *testing.T) {
	p := pruner(t, small)
	reasoning := llm.ReasoningBlock("private-rich-block")
	call := llm.ToolCallBlock("nested", "nested", "{}")
	pruned, err := p.PruneContent([]llm.ContentBlock{
		llm.TextBlock(strings.Repeat("A", 40)), reasoning, llm.TextBlock(strings.Repeat("B", 30)),
		call, llm.TextBlock(strings.Repeat("C", 30)),
	})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, pruned, []llm.ContentBlock{
		llm.TextBlock("AAAA" + PruneMarker), reasoning, call, llm.TextBlock("CCC"),
	})
	if p.MeasureContent(pruned) > 50 {
		t.Fatalf("pruned content is %d code points", p.MeasureContent(pruned))
	}
}

func TestSupportsZeroSizedHeadAndTail(t *testing.T) {
	p := pruner(t, ToolResultPruneConfig{ThresholdChars: ptr(CodePointLength(PruneMarker)), HeadChars: ptr(0), TailChars: ptr(0)})
	pruned, err := p.PruneContent([]llm.ContentBlock{llm.TextBlock(strings.Repeat("x", 100))})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, pruned, []llm.ContentBlock{llm.TextBlock(PruneMarker)})
	eq(t, p.MeasureContent(pruned), p.Config.ThresholdChars)
}

func TestPrunesAStableSnapshotAndCitesTheReplacedResult(t *testing.T) {
	s := detached(t, "preserve", nil, nil)
	originalSeq := appendToolStep(t, s, 1, "one", []llm.ContentBlock{llm.TextBlock(strings.Repeat("x", 100))}, map[string]string{
		"isError":     `true`,
		"error":       `{"name":"ExitError","code":"EXIT_1"}`,
		"meta":        `{"diff":["a","b"]}`,
		"futureField": `{"nested":true}`,
	})
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)

	parser := pruner(t, small)
	result, err := parser.PruneSession(s)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(result.Pruned), 1)
	if result.CharsRemoved <= 0 {
		t.Fatal("nothing removed")
	}
	entry := result.Pruned[0]
	eq(t, entry.OriginalSeq, originalSeq)
	eq(t, entry.CallID, llm.ToolCallID("one"))
	eq(t, entry.CharsBefore, 100)
	if entry.CharsAfter > 50 {
		t.Fatalf("replacement is %d code points", entry.CharsAfter)
	}

	events := s.Events()
	original := events[originalSeq]
	eq(t, original.Type, session.EventToolResult)
	if !strings.Contains(jsonOf(t, original.Data), strings.Repeat("x", 100)) {
		t.Fatal("the original was mutated")
	}
	replacement := events[entry.ReplacementSeq]
	eq(t, replacement.Type, session.EventToolResult)
	payload := jsonOf(t, replacement.Data)
	for _, fragment := range []string{
		`"turn":1`, `"step":1`, `"isError":true`, `"isError":true`,
		`"source":{"kind":"tool","callId":"one"}`, `"role":"tool"`, `"toolCallId":"one"`,
		`"error":{"name":"ExitError","code":"EXIT_1"}`, `"meta":{"diff":["a","b"]}`,
		`"futureField":{"nested":true}`,
	} {
		if !strings.Contains(payload, fragment) {
			t.Fatalf("replacement payload lacks %s: %s", fragment, payload)
		}
	}
	eq(t, replacement.SurfaceOp, &session.SurfaceOp{Replace: true, StartSeq: originalSeq, EndSeq: originalSeq})
	eq(t, replacement.SourceEventSeqs, []session.SessionSeq{originalSeq})
	for _, node := range s.Surface().Nodes() {
		if node == originalSeq {
			t.Fatal("the original is still a current surface node")
		}
	}

	// Shadow-price protocol: the metering event sits directly before the
	// replacement and prices the shadowed node with the shared estimator.
	meterEvent := events[entry.ReplacementSeq-1]
	eq(t, meterEvent.Type, compaction.EventPrune)
	message, err := s.DeriveEventMessage(original)
	if err != nil {
		t.Fatal(err)
	}
	wantPrice := tokenmeter.EstimateMessage(*message)
	pruneData, err := session.DecodeData[compaction.PruneData](meterEvent)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, pruneData.ShadowedRange, compaction.ShadowedRange{Start: originalSeq, End: originalSeq})
	eq(t, pruneData.ShadowedSeqs, []session.SessionSeq{originalSeq})
	eq(t, int(pruneData.ShadowedTokenCount), wantPrice)
}

func TestPrunesMultipleResultsSkipsShortOnesAndConverges(t *testing.T) {
	s := detached(t, "multiple", nil, nil)
	appendToolStep(t, s, 1, "a", []llm.ContentBlock{llm.TextBlock(strings.Repeat("A", 100))}, nil)
	appendToolStep(t, s, 2, "b", []llm.ContentBlock{llm.TextBlock("short")}, nil)
	appendToolStep(t, s, 3, "c", []llm.ContentBlock{llm.TextBlock(strings.Repeat("C", 80))}, nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 4}, nil)

	p := pruner(t, small)
	first, err := p.PruneSession(s)
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.PruneSession(s)
	if err != nil {
		t.Fatal(err)
	}
	callIDs := []llm.ToolCallID{}
	sum := 0
	for _, entry := range first.Pruned {
		callIDs = append(callIDs, entry.CallID)
		sum += entry.CharsBefore - entry.CharsAfter
	}
	eq(t, callIDs, []llm.ToolCallID{"a", "c"})
	eq(t, first.CharsRemoved, sum)
	eq(t, second, PruneResult{Pruned: []PrunedEntry{}})
}

func TestReplaysToTheIdenticalPrunedModelMessages(t *testing.T) {
	s := detached(t, "replay", nil, nil)
	appendToolStep(t, s, 1, "a", []llm.ContentBlock{llm.TextBlock(strings.Repeat("A", 100))}, nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
	if _, err := pruner(t, small).PruneSession(s); err != nil {
		t.Fatal(err)
	}
	replay := detached(t, "replay", s.Events(), nil)
	want, err := s.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	got, err := replay.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	eq(t, jsonOf(t, got), jsonOf(t, want))
	eq(t, replay.Surface().ReplaceGeneration(), s.Surface().ReplaceGeneration())
}

// newTestContext creates a bare Cordis root.
func newTestContext(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	return ctx
}

// jsonOf renders a value as JSON.
func jsonOf(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var _ = schemastery.Object
