// Port of DSH packages/llm/llm/tests/assistant-stream.spec.ts,
// assembler.spec.ts, content.spec.ts, retry-policy.spec.ts, message.spec.ts,
// call-config.spec.ts, attribution.spec.ts, and the error cases of
// service.spec.ts (selected cases).

package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func strPtr(value string) *string { return &value }

func mustJSONTest(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// describe('AssistantStreamAccumulator')

func TestAccumulatorKeepsDeltaBoundariesAndTimestamps(t *testing.T) {
	chunks := []TimedStreamChunk{
		{1000, TextDeltaChunk(0, "hel")},
		{1006, TextDeltaChunk(0, "lo")},
		{1008, ToolCallDeltaChunk(1, "call-1", strPtr("run_code"), "{")},
		{1011, ToolCallDeltaChunk(1, "call-1", strPtr("run_code"), "}")},
		{1020, FinishChunk(FinishReason{Kind: FinishStop}, nil)},
	}
	var accumulator AssistantStreamAccumulator
	for _, timed := range chunks {
		if _, err := accumulator.Push(timed); err != nil {
			t.Fatal(err)
		}
	}
	want := `[{"type":"text-chunks","time0":1000,"index":0,"dt":[6],"texts":["hel","lo"]},` +
		`{"type":"tool-call-chunks","time0":1008,"index":1,"dt":[3],"id":"call-1","name":"run_code","args":["{","}"]},` +
		`{"type":"chunk","time":1020,"chunk":{"type":"finish","reason":{"kind":"stop"}}}]`
	if got := mustJSONTest(t, accumulator.Snapshot()); got != want {
		t.Fatalf("got %s", got)
	}
	expanded, err := ExpandAssistantStream(accumulator.Snapshot())
	if err != nil || mustJSONTest(t, expanded) != mustJSONTest(t, chunks) {
		t.Fatalf("%v %s", err, mustJSONTest(t, expanded))
	}
	// The durable JSON round-trips through the validating decoder.
	parsed, err := ParseAssistantStream([]byte(want))
	if err != nil || mustJSONTest(t, parsed) != want {
		t.Fatalf("%v %s", err, mustJSONTest(t, parsed))
	}
}

func TestAccumulatorSnapshotsEachChunkAndDetachesEarlierViews(t *testing.T) {
	usage := TokenUsage{InputTokens: 3, OutputTokens: 2}
	chunk := UsageChunk(usage)
	var accumulator AssistantStreamAccumulator
	_, _ = accumulator.Push(TimedStreamChunk{10, TextDeltaChunk(0, "a")})
	_, _ = accumulator.Push(TimedStreamChunk{11, chunk})
	chunk.Usage.InputTokens = 99
	first := accumulator.Snapshot()
	_, _ = accumulator.Push(TimedStreamChunk{12, TextDeltaChunk(0, "b")})
	second := accumulator.Snapshot()
	expanded, _ := ExpandAssistantStream(first)
	if got := mustJSONTest(t, expanded); got != `[{"time":10,"chunk":{"type":"text-delta","index":0,"text":"a"}},{"time":11,"chunk":{"type":"usage","usage":{"inputTokens":3,"outputTokens":2}}}]` {
		t.Fatalf("first %s", got)
	}
	if expanded, _ := ExpandAssistantStream(second); len(expanded) != 3 {
		t.Fatalf("second %d", len(expanded))
	}
}

func TestAccumulatorKeepsIncompatibleRunsSeparate(t *testing.T) {
	chunks := []TimedStreamChunk{
		{1, ReasoningDeltaChunk(0, "r1")},
		{2, ReasoningDeltaChunk(0, "r2")},
		{3, TextDeltaChunk(0, "a")},
		{4, TextDeltaChunk(1, "b")},
		{5, ToolCallDeltaChunk(0, "one", nil, "{")},
		{6, ToolCallDeltaChunk(0, "one", nil, "}")},
		{7, ToolCallDeltaChunk(0, "one", strPtr("read"), "")},
		{8, ToolCallDeltaChunk(1, "two", strPtr("read"), "x")},
		{maxSafeInteger, TextDeltaChunk(1, "far")},
		{-maxSafeInteger, TextDeltaChunk(1, "apart")},
	}
	var accumulator AssistantStreamAccumulator
	for _, chunk := range chunks {
		if _, err := accumulator.Push(chunk); err != nil {
			t.Fatal(err)
		}
	}
	expanded, err := ExpandAssistantStream(accumulator.Snapshot())
	if err != nil || mustJSONTest(t, expanded) != mustJSONTest(t, chunks) {
		t.Fatalf("%v", err)
	}
	types := []string{}
	for _, record := range accumulator.Snapshot() {
		types = append(types, record.Type)
	}
	want := []string{"reasoning-chunks", "text-chunks", "text-chunks", "tool-call-chunks", "tool-call-chunks", "tool-call-chunks", "text-chunks", "text-chunks"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("%v", types)
	}
}

func TestAccumulatorRejectsUnsafeValuesAndKeepsEmptyIdentitiesRaw(t *testing.T) {
	var accumulator AssistantStreamAccumulator
	if _, err := accumulator.Push(TimedStreamChunk{maxSafeInteger + 1, TextDeltaChunk(0, "x")}); err == nil || err.Error() != "Assistant stream time must be a safe integer, got 9007199254740992" {
		t.Fatalf("%v", err)
	}
	if _, err := accumulator.Push(TimedStreamChunk{1, TextDeltaChunk(-1, "x")}); err == nil || err.Error() != "text-delta index must be a non-negative safe integer" {
		t.Fatalf("%v", err)
	}
	_, _ = accumulator.Push(TimedStreamChunk{1, ToolCallDeltaChunk(0, "", nil, "{")})
	_, _ = accumulator.Push(TimedStreamChunk{2, ToolCallDeltaChunk(0, "id", strPtr(""), "{")})
	if got := mustJSONTest(t, accumulator.Snapshot()); got != `[{"type":"chunk","time":1,"chunk":{"type":"tool-call-delta","index":0,"id":"","argumentsDelta":"{"}},{"type":"chunk","time":2,"chunk":{"type":"tool-call-delta","index":0,"id":"id","name":"","argumentsDelta":"{"}}]` {
		t.Fatalf("%s", got)
	}
}

func TestParseAssistantStreamValidatesDurableRecords(t *testing.T) {
	for input, message := range map[string]string{
		`[{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":[]}]`:                "text-chunks texts must be non-empty",
		`[{"type":"text-chunks","time0":1,"index":0,"dt":[1],"texts":["a"]}]`:            "text-chunks dt length must be one less than its members",
		`[{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["a"],"x":1}]`:       "text-chunks Assistant stream record must contain exactly type, time0, index, dt, texts",
		`[{"type":"tool-call-chunks","time0":1,"index":0,"dt":[],"id":"","args":["a"]}]`: "tool-call-chunks id must be a non-empty string",
		`[{"type":"chunk","time":1,"chunk":[]}]`:                                         "Assistant stream raw chunk must be a lossless JSON object",
		`[{"type":"other"}]`:                                                             `Unsupported Assistant stream record "other"`,
		`[1]`:                                                                            "Assistant stream record must be an object",
	} {
		if _, err := ParseAssistantStream([]byte(input)); err == nil || err.Error() != message {
			t.Fatalf("%s: %v", input, err)
		}
	}
}

func TestStreamChunkClassification(t *testing.T) {
	if !IsTokenDelta(TextDeltaChunk(0, "a")) || IsTokenDelta(TextDeltaChunk(0, "")) ||
		!IsTokenDelta(ToolCallDeltaChunk(0, "id", strPtr("n"), "")) || IsTokenDelta(ToolCallDeltaChunk(0, "id", nil, "")) {
		t.Fatal("token delta")
	}
	if IsVisibleChunk(TextDeltaChunk(0, " \n")) || !IsVisibleChunk(BlockStartChunk(0, BlockImage)) ||
		IsVisibleChunk(BlockStartChunk(0, BlockText)) || IsVisibleChunk(BlockEndChunk(0, ToolCallBlock("c", "n", "{}"))) {
		t.Fatal("visible")
	}
	if !ChunkHasVisibleText(BlockEndChunk(0, TextBlock("x"))) || ChunkHasVisibleText(BlockEndChunk(0, ReasoningBlock("x"))) {
		t.Fatal("visible text")
	}
}

func TestCompactStreamReaders(t *testing.T) {
	run := AssistantStreamRecord{Type: RecordTextChunks, Time0: 10, Dt: []int64{2, 3}, Texts: []string{"", " ", "x"}}
	if time, _ := RunFirstTokenTime(run); time != 12 {
		t.Fatalf("token %d", time)
	}
	if time, _ := RunFirstVisibleTime(run); time != 15 {
		t.Fatalf("visible %d", time)
	}
	usage := UsageChunk(TokenUsage{InputTokens: 1, OutputTokens: 1})
	stream := []AssistantStreamRecord{run, {Type: RecordChunk, Time: 20, Chunk: &usage}}
	if !AssistantStreamHasVisibleText(stream) || !AssistantStreamHasVisibleContent(stream) || JoinAssistantStreamText(stream) != " x" {
		t.Fatal("readers")
	}
	if last, ok := LastAssistantStreamChunk(stream, ChunkUsage); !ok || last.Usage.InputTokens != 1 {
		t.Fatal("last usage")
	}
	if len(AssistantStreamChunks(stream, ChunkFinish)) != 0 {
		t.Fatal("finish chunks")
	}
	assembler, err := AssembleAssistantStream(stream, nil)
	blocks, _ := assembler.Blocks()
	if err != nil || len(blocks) != 1 || blocks[0].Text != " x" || assembler.Usage().InputTokens != 1 {
		t.Fatalf("%+v %v", blocks, err)
	}
}

// describe('BlockAssembler')

func TestAssemblerAssemblesInterleavedDeltas(t *testing.T) {
	assembler := NewBlockAssembler()
	for _, chunk := range []StreamChunk{
		BlockStartChunk(0, BlockReasoning), ReasoningDeltaChunk(0, "think"),
		TextDeltaChunk(1, "Hel"), ToolCallDeltaChunk(2, "c1", strPtr("echo"), `{"a"`), TextDeltaChunk(1, "lo"),
		ToolCallDeltaChunk(2, "c1", nil, `:1}`), UsageChunk(TokenUsage{InputTokens: 5, OutputTokens: 3}),
		FinishChunk(FinishReason{Kind: FinishToolCalls}, nil),
	} {
		if err := assembler.Push(chunk); err != nil {
			t.Fatal(err)
		}
	}
	blocks, _ := assembler.Blocks()
	if got := mustJSONTest(t, blocks); got != `[{"type":"reasoning","text":"think"},{"type":"text","text":"Hello"},{"type":"tool-call","id":"c1","name":"echo","arguments":"{\"a\":1}"}]` {
		t.Fatalf("%s", got)
	}
	if assembler.Finish().Kind != FinishToolCalls || assembler.Usage().OutputTokens != 3 {
		t.Fatal("finish/usage")
	}
	message, _ := assembler.Message(AssistantProviderMetadata{Provider: "p", Model: "m"})
	if message.Role != RoleAssistant || message.Source.Kind != SourceModel || message.ID == "" {
		t.Fatalf("%+v", message)
	}
}

func TestAssemblerEdgeCases(t *testing.T) {
	assembler := NewBlockAssembler()
	_ = assembler.Push(ToolCallDeltaChunk(0, "", nil, "{}"))
	if blocks, _ := assembler.Blocks(); blocks[0].ID != "" {
		// DSH: an id was provided (the empty string), so no fallback.
		t.Fatalf("%+v", blocks)
	}
	fallback := NewBlockAssembler()
	_ = fallback.Push(BlockStartChunk(3, BlockToolCall))
	if blocks, _ := fallback.Blocks(); blocks[0].ID != "call-3" {
		t.Fatalf("fallback %+v", blocks)
	}
	if fallback.Usage() != nil || fallback.Finish().Kind != FinishStop {
		t.Fatal("defaults")
	}
	unknown := NewBlockAssembler()
	_ = unknown.Push(BlockStartChunk(0, "mystery"))
	if _, err := unknown.Blocks(); err == nil || err.Error() != `cannot assemble incomplete block of type "mystery"` {
		t.Fatalf("%v", err)
	}
	if err := unknown.Push(StreamChunk{Type: "bogus"}); err == nil || !strings.Contains(err.Error(), "unreachable variant in BlockAssembler.push") {
		t.Fatalf("%v", err)
	}
	// First close wins; stragglers are ignored.
	closed := NewBlockAssembler()
	_ = closed.Push(BlockEndChunk(0, TextBlock("first")))
	_ = closed.Push(BlockEndChunk(0, TextBlock("second")))
	_ = closed.Push(TextDeltaChunk(0, "late"))
	_ = closed.Push(BlockStartChunk(0, BlockText))
	if blocks, _ := closed.Blocks(); len(blocks) != 1 || blocks[0].Text != "first" || closed.PartialCount() != 1 {
		t.Fatalf("%+v", blocks)
	}
}

func TestAssemblerReplayMetadata(t *testing.T) {
	response := json.RawMessage(`{"responseId":"resp-1"}`)
	meta := func(values ...string) []json.RawMessage {
		out := []json.RawMessage{}
		for _, value := range values {
			out = append(out, json.RawMessage(`"`+value+`"`))
		}
		return out
	}
	pruned := NewBlockAssembler()
	_ = pruned.Push(BlockEndChunk(0, TextBlock("lead")))
	_ = pruned.Push(BlockEndChunk(1, ToolCallBlock("c1", "echo", `{"text":`)))
	_ = pruned.Push(BlockEndChunk(2, ReasoningBlock("tail")))
	_ = pruned.Push(FinishChunk(FinishReason{Kind: FinishMaxTokens}, &ReplayEnvelope{Response: response, Blocks: meta("meta-0", "meta-1", "meta-2")}))
	blocks, _ := pruned.Blocks()
	replay, _ := pruned.ReplayState()
	if mustJSONTest(t, blocks) != `[{"type":"text","text":"lead"},{"type":"reasoning","text":"tail"}]` ||
		mustJSONTest(t, replay) != `{"response":{"responseId":"resp-1"},"blocks":["meta-0","meta-2"]}` {
		t.Fatalf("%s %s", mustJSONTest(t, blocks), mustJSONTest(t, replay))
	}
	misaligned := NewBlockAssembler()
	_ = misaligned.Push(BlockEndChunk(0, TextBlock("one")))
	_ = misaligned.Push(BlockEndChunk(1, TextBlock("two")))
	_ = misaligned.Push(FinishChunk(FinishReason{Kind: FinishStop}, &ReplayEnvelope{Response: response, Blocks: meta("meta-0")}))
	if replay, _ := misaligned.ReplayState(); replay != nil {
		t.Fatal("misaligned kept")
	}
	envelope := &ReplayEnvelope{Response: response}
	noBlocks := NewBlockAssembler()
	_ = noBlocks.Push(BlockEndChunk(0, TextBlock("partial")))
	_ = noBlocks.Push(BlockEndChunk(1, ToolCallBlock("c1", "echo", "{")))
	_ = noBlocks.Push(FinishChunk(FinishReason{Kind: FinishMaxTokens}, envelope))
	if replay, _ := noBlocks.ReplayState(); replay != envelope {
		t.Fatal("block-free envelope not passed through")
	}
}

func TestAssemblerInterruptedBlocks(t *testing.T) {
	assembler := NewBlockAssembler()
	_ = assembler.Push(BlockEndChunk(0, TextBlock("closed")))
	_ = assembler.Push(ReasoningDeltaChunk(1, "open"))
	_ = assembler.Push(ToolCallDeltaChunk(2, "c", strPtr("n"), "{"))
	_ = assembler.Push(TextDeltaChunk(3, "  "))
	_ = assembler.Push(BlockStartChunk(4, "mystery"))
	if got := mustJSONTest(t, assembler.InterruptedBlocks()); got != `[{"type":"text","text":"closed"},{"type":"reasoning","text":"open"}]` {
		t.Fatalf("%s", got)
	}
}

// describe('projectToolUpdates')

func toolSchema(name string) ToolSchema {
	return ToolSchema{Name: name, Description: strings.ToUpper(name[:1]) + name[1:], Parameters: json.RawMessage(`{}`)}
}

func TestProjectToolUpdatesIdentityAndUndeclaredRoutes(t *testing.T) {
	search, fetch := toolSchema("search"), toolSchema("fetch")
	source := MessageSource{Kind: SourceUser}
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, source)
	messages := []Message{prompt}
	projected := ProjectToolUpdates(messages, []ToolSchema{search}, ToolUpdateInHistory, &ToolHistory{Tools: []ToolSchema{search}})
	if projected.MessagesChanged || !reflect.DeepEqual(projected.Tools, []ToolSchema{search}) {
		t.Fatalf("%+v", projected)
	}
	added := CreateDeveloperMessage([]ContentBlock{ToolAdditionBlock("fetch")}, source)
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{{MessageID: added.ID, Additions: []ToolSchema{fetch}}}}
	deferredFetch := fetch
	deferredFetch.DeferLoading = true
	stripped := ProjectToolUpdates([]Message{prompt, added, prompt}, []ToolSchema{search, deferredFetch}, "", history)
	if !reflect.DeepEqual(stripped.Tools, []ToolSchema{search, fetch}) || len(stripped.Messages) != 2 {
		t.Fatalf("%+v", stripped)
	}
}

func TestProjectToolUpdatesActivatesDeferredBaselineTools(t *testing.T) {
	source := MessageSource{Kind: SourceUser}
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, source)
	deferred := toolSchema("search")
	deferred.DeferLoading = true
	developer := func(content ContentBlock) Message { return CreateDeveloperMessage([]ContentBlock{content}, source) }
	added, duplicate := developer(ToolAdditionBlock("search")), developer(ToolAdditionBlock("search"))
	removed, restored := developer(ToolRemovalBlock("search")), developer(ToolAdditionBlock("search"))
	history := &ToolHistory{Tools: []ToolSchema{deferred}, Updates: []ToolHistoryUpdate{
		{added.ID, []ToolSchema{deferred}}, {duplicate.ID, []ToolSchema{deferred}}, {removed.ID, nil}, {restored.ID, []ToolSchema{deferred}},
	}}
	messages := []Message{prompt, added, duplicate, removed, restored}
	ids := func(list []Message) []MessageID {
		out := []MessageID{}
		for _, message := range list {
			out = append(out, message.ID)
		}
		return out
	}
	inHistory := ProjectToolUpdates(messages, []ToolSchema{deferred}, ToolUpdateInHistory, history)
	if !reflect.DeepEqual(inHistory.Tools, []ToolSchema{deferred}) || !reflect.DeepEqual(ids(inHistory.Messages), []MessageID{prompt.ID, added.ID, removed.ID, restored.ID}) {
		t.Fatalf("in-history %+v", inHistory)
	}
	additionOnly := ProjectToolUpdates(messages, []ToolSchema{deferred}, ToolUpdateAdditionOnly, history)
	if !reflect.DeepEqual(additionOnly.Tools, []ToolSchema{toolSchema("search")}) || !reflect.DeepEqual(ids(additionOnly.Messages), []MessageID{prompt.ID}) {
		t.Fatalf("addition-only %+v", additionOnly)
	}
}

func TestRequiredImageOffload(t *testing.T) {
	image := func(id string, offloaded bool) ContentBlock {
		block := ImageBlock(ImageAttachmentRef{AttachmentID: AttachmentID(id), MediaType: ImagePNG, Bytes: 3, Width: 1, Height: 1})
		block.Offloaded = offloaded
		return block
	}
	messages := []Message{{Role: RoleUser, Content: []ContentBlock{image("a", false), image("b", true), image("c", false), image("a", false)}}}
	two, quantum := int64(2), int64(4)
	budget := LlmImageRequestBudget{Representation: "base64", MaxBytes: &quantum}
	// Retained occurrences: a, c, a at 4 base64 bytes each = 12; excess 8.
	if got := RequiredImageOffload(messages, budget, func(ContentBlock) int64 { return 3 }); got != 2 {
		t.Fatalf("bytes %d", got)
	}
	if got := RequiredImageOffload(messages, LlmImageRequestBudget{Representation: "raw", MaxImages: &two}, func(ContentBlock) int64 { return 3 }); got != 1 {
		t.Fatalf("count %d", got)
	}
	if refs := UniqueRequestImageRefs(messages); len(refs) != 2 || refs[1].AttachmentID != "c" {
		t.Fatalf("%+v", refs)
	}
	failure := RequestImageBudgetFailure(messages, map[AttachmentID]RequestImageAttachment{"a": {Bytes: 3}, "c": {Bytes: 3}}, budget, "too many image bytes")
	if failure == nil || failure.Code != ImageOffloadRequiredCode || failure.Message != "too many image bytes; 2 more oldest occurrence(s) must be offloaded." || *failure.OffloadImages != 2 {
		t.Fatalf("%+v", failure)
	}
}

func TestImageHandleTexts(t *testing.T) {
	ref := ImageAttachmentRef{AttachmentID: "sha256:abcdef0123456789", MediaType: ImageJPEG, Bytes: 10, Width: 640, Height: 480, Name: new("cat.jpg")}
	access := &ImageAttachmentAccess{ReadonlyPath: "/ro/cat.jpg"}
	want := `Image "cat.jpg" (sha256:abcdef0123456789); request preview 320x240px. Normalized copy (read-only; may be resized or re-encoded): "/ro/cat.jpg" (640x480px, image/jpeg). Source dimensions, format, and byte size may differ. Copy to a writable path ending in .jpg before editing.`
	if got := RequestImageHandleText(ref, 320, 240, access); got != want {
		t.Fatalf("%s", got)
	}
	if got := OffloadedImageText(ref, nil); got != `[image omitted to fit request image limits; "cat.jpg" (sha256:abcdef0123456789). No local normalized image path is available; ask the user to attach it again if needed.]` {
		t.Fatalf("%s", got)
	}
}

// describe('provider retry policy')

func TestRetryPolicyResolution(t *testing.T) {
	policy, err := ResolveRetryPolicy(nil, "provider.retryPolicy")
	if err != nil || mustJSONTest(t, policy) != `{"mode":"normal","maxRetries":5,"retryableCodes":["EMPTY_RESPONSE","INVALID_TOOL_ARGUMENTS","RATE_LIMIT","SERVER","TIMEOUT","TRANSPORT"],"initialDelayMs":500,"maxDelayMs":10000,"jitterRatio":0.1}` {
		t.Fatalf("%v %s", err, mustJSONTest(t, policy))
	}
	codes := []any{"BUSY"}
	configured, err := ResolveRetryPolicy(map[string]any{"mode": "normal", "maxRetries": 4.0, "retryableCodes": codes,
		"backoff": map[string]any{"initialDelayMs": 25.0, "maxDelayMs": 100.0, "jitterRatio": 0.0}}, "provider.retryPolicy")
	codes[0] = "LATE"
	if err != nil || mustJSONTest(t, configured) != `{"mode":"normal","maxRetries":4,"retryableCodes":["BUSY"],"initialDelayMs":25,"maxDelayMs":100,"jitterRatio":0}` {
		t.Fatalf("%v %s", err, mustJSONTest(t, configured))
	}
	always, _ := ResolveRetryPolicy(map[string]any{"mode": "always", "maxRetries": 2.0}, "p")
	if mustJSONTest(t, always) != `{"mode":"always","initialDelayMs":500,"maxDelayMs":10000,"jitterRatio":0.1}` {
		t.Fatalf("%s", mustJSONTest(t, always))
	}
	for config, message := range map[string]string{
		`{"mode":"normal","extra":1}`:                                       `p: unknown key "extra"`,
		`{"mode":"normal","maxRetries":1.5}`:                                `p.maxRetries must be a non-negative safe integer`,
		`{"mode":"normal","retryableCodes":[]}`:                             `p.retryableCodes must not be empty`,
		`{"mode":"normal","retryableCodes":["A","A"]}`:                      `p.retryableCodes must not contain duplicates`,
		`{"mode":"normal","retryableCodes":[""]}`:                           `p.retryableCodes must contain only non-empty strings`,
		`{"mode":"always","backoff":{"initialDelayMs":20,"maxDelayMs":10}}`: `p.backoff.initialDelayMs must be less than or equal to maxDelayMs`,
		`{"mode":"always","backoff":{"jitterRatio":2}}`:                     `p.backoff.jitterRatio must be between 0 and 1`,
		`{"mode":"sometimes"}`:                                              `p.mode must be "normal" or "always"`,
	} {
		var decoded map[string]any
		_ = json.Unmarshal([]byte(config), &decoded)
		if _, err := ResolveRetryPolicy(decoded, "p"); err == nil || err.Error() != message {
			t.Fatalf("%s: %v", config, err)
		}
	}
}

func TestRetryPolicySchemaPublishesTheRetryChoices(t *testing.T) {
	encoded := string(RetryPolicySchema().ToJSON())
	for _, code := range RetryCodeChoices {
		if !strings.Contains(encoded, `"value":"`+code+`"`) {
			t.Fatalf("schema lacks %s: %s", code, encoded)
		}
	}
	if !reflect.DeepEqual(RetryCodeChoices, []string{"EMPTY_RESPONSE", "INVALID_TOOL_ARGUMENTS", "MALFORMED_RESPONSE", "QUOTA", "RATE_LIMIT", "SERVER", "STREAM_CLOSED", "TIMEOUT", "TRANSPORT"}) {
		t.Fatalf("%v", RetryCodeChoices)
	}
	parsed, err := RetryPolicySchema().Parse(map[string]any{"mode": "normal"})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustJSONTest(t, parsed); !strings.Contains(got, `"maxRetries":5`) || !strings.Contains(got, `"jitterRatio":0.1`) {
		t.Fatalf("%s", got)
	}
}

// describe('message')

func TestExtractTextContentAndSummaries(t *testing.T) {
	content := []ContentBlock{TextBlock(" a "), ReasoningBlock("r"), TextBlock(""), TextBlock("b")}
	if got := ExtractTextContent(content); got != " a b" {
		t.Fatalf("%q", got)
	}
	if got := ExtractTextContent(content, ExtractTextOptions{Separator: "|", Trim: true}); got != "a|b" {
		t.Fatalf("%q", got)
	}
	exact := strings.Repeat("x", ContextSummaryMaxChars)
	if BoundContextSummary(exact) != exact || BoundContextSummary(exact+"y") != strings.Repeat("x", ContextSummaryMaxChars-1)+"…" {
		t.Fatal("bound")
	}
}

func TestMessageConstructionAndJSON(t *testing.T) {
	system := CreateSystemMessage("")
	if system.Role != RoleSystem || len(system.Content) != 0 || system.Source.Kind != SourceSystemPrompt {
		t.Fatalf("%+v", system)
	}
	content := []ContentBlock{TextBlock("result")}
	result := CreateToolResultMessage(ToolResultMessageInput{CallID: "c1", Content: content, IsError: false})
	content[0].Text = "mutated"
	if result.Content[0].Text != "result" || result.ToolCallID != "c1" || result.Source.CallID != "c1" {
		t.Fatalf("%+v", result)
	}
	encoded := mustJSONTest(t, result)
	want := fmt.Sprintf(`{"role":"tool","id":%q,"content":[{"type":"text","text":"result"}],"source":{"kind":"tool","callId":"c1"},"toolCallId":"c1","isError":false}`, result.ID)
	if encoded != want {
		t.Fatalf("%s", encoded)
	}
	var decoded Message
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil || mustJSONTest(t, decoded) != encoded {
		t.Fatalf("%v", err)
	}
	// A producer kind dsh-llm does not own round-trips verbatim.
	custom := `{"role":"user","id":"m1","content":[{"type":"x-widget","payload":{"b":1,"a":2}}],"source":{"kind":"goal","form":"notice","summary":"s"}}`
	if err := json.Unmarshal([]byte(custom), &decoded); err != nil || mustJSONTest(t, decoded) != custom {
		t.Fatalf("%v %s", err, mustJSONTest(t, decoded))
	}
	if CreateUserMessage(nil, MessageSource{Kind: SourceUser}).ID == CreateUserMessage(nil, MessageSource{Kind: SourceUser}).ID {
		t.Fatal("identities repeat")
	}
}

func TestCallConfigEqualsAndLoopIdentity(t *testing.T) {
	temperature := 0.5
	a := LlmCallConfig{Provider: "p", Model: "m", LlmCallControls: LlmCallControls{Temperature: &temperature, Stop: []string{"x"}}}
	b := a.Clone()
	if !CallConfigEquals(a, b) {
		t.Fatal("equal")
	}
	b.Stop = []string{"y"}
	if CallConfigEquals(a, b) {
		t.Fatal("stop differs")
	}
	b.Stop = nil
	if CallConfigEquals(a, b) {
		t.Fatal("stop absent")
	}
	request := &GenerateOptions{Provider: "p"}
	copied := *request
	if MarkAgentLoopRequest(request) != request || !IsAgentLoopRequest(request) || IsAgentLoopRequest(&copied) {
		t.Fatal("loop identity")
	}
}

func TestAttribution(t *testing.T) {
	t.Setenv("DSH_USER_AGENT_SUFFIX", "")
	if agent, _ := UserAgent(nil); agent != "deepseek-harness/0.2.3-alpha.3 (+https://github.com/deepseek-ai/deepseek-harness)" {
		t.Fatalf("%s", agent)
	}
	t.Setenv("DSH_USER_AGENT_SUFFIX", "dsh-profile/web")
	if headers, _ := AttributionHeaders(nil); headers["user-agent"] != "deepseek-harness/0.2.3-alpha.3 (+https://github.com/deepseek-ai/deepseek-harness) dsh-profile/web" || len(headers) != 1 {
		t.Fatalf("%v", headers)
	}
	t.Setenv("DSH_USER_AGENT_SUFFIX", "bad value")
	if _, err := UserAgent(nil); err == nil || err.Error() != `DSH_USER_AGENT_SUFFIX must be an RFC 9110 product token; got "bad value"` {
		t.Fatalf("%v", err)
	}
	custom := &AppIdentity{Product: "acme", Version: "1.0", URL: "https://acme.example"}
	if agent, _ := UserAgent(custom); agent != "acme/1.0 (+https://acme.example)" {
		t.Fatalf("%s", agent)
	}
}

// describe('LlmRuntime') error helpers

func TestFailureClassifiers(t *testing.T) {
	for _, detail := range []string{"context_length_exceeded", "This model's maximum context length is 8192 tokens", "Request too large for the model's context window", "prompt is too long for this model", "input exceeds the context window"} {
		if !IsContextWindowExceededError(detail) {
			t.Fatalf("missed %q", detail)
		}
	}
	for _, detail := range []string{"invalid input: missing field", "context was cancelled"} {
		if IsContextWindowExceededError(detail) {
			t.Fatalf("false positive %q", detail)
		}
	}
	if !IsQuotaExceededError("insufficient_quota") || !IsQuotaExceededError("You exceeded your current quota") || IsQuotaExceededError("rate limit reached for requests") {
		t.Fatal("quota")
	}
}

type wrapped struct {
	msg   string
	cause error
}

func (e *wrapped) Error() string { return e.msg }
func (e *wrapped) Unwrap() error { return e.cause }

func TestErrorChain(t *testing.T) {
	transport := &wrapped{"fetch failed", errors.New("connect ECONNREFUSED 127.0.0.1:443")}
	if got := ErrorChain(transport); got != "fetch failed: connect ECONNREFUSED 127.0.0.1:443" {
		t.Fatalf("%s", got)
	}
	// Go's fmt.Errorf("…: %w") already carries its cause.
	if got := ErrorChain(fmt.Errorf("request: %w", errors.New("timeout"))); got != "request: timeout" {
		t.Fatalf("%s", got)
	}
	aggregate := &wrapped{"fetch failed", errors.Join(errors.New("a refused"), errors.New("b refused"))}
	if got := ErrorChain(aggregate); got != "fetch failed: joinError [a refused; b refused]" && !strings.Contains(got, "[a refused; b refused]") {
		t.Fatalf("%s", got)
	}
	cyclic := &wrapped{msg: "loop"}
	cyclic.cause = cyclic
	if got := ErrorChain(cyclic); got != "loop: <circular cause>" {
		t.Fatalf("%s", got)
	}
	if got := ErrorChain(42); got != "42" {
		t.Fatalf("%s", got)
	}
}

func TestNormalizeLlmFailure(t *testing.T) {
	if failure := NormalizeLlmFailure(""); failure.Message != "LLM adapter failed" || failure.Code != "UNKNOWN" {
		t.Fatalf("%+v", failure)
	}
	if failure := NormalizeLlmFailure(errors.New("")); failure.Message != "LLM adapter failed" {
		t.Fatalf("%+v", failure)
	}
	harness := NewLlmError("bad key", "AUTH", nil)
	if failure := NormalizeLlmFailure(harness); failure.Code != "AUTH" {
		t.Fatalf("%+v", failure)
	}
	tampered := NewLlmError("bad key", "AUTH", nil)
	tampered.Failure.Code = "OTHER"
	if failure := NormalizeLlmFailure(tampered); failure.Code != "AUTH" || failure.Message != "bad key" {
		t.Fatalf("disagreeing snapshot trusted: %+v", failure)
	}
}

func TestContentBlockAndChunkJSONRoundTrip(t *testing.T) {
	for _, encoded := range []string{
		`{"type":"image","attachment":{"attachmentId":"sha256:x","mediaType":"image/png","width":1,"height":1,"bytes":1},"offloaded":true}`,
		`{"type":"file","attachment":{"attachmentId":"sha256:y","name":"a.txt","bytes":3}}`,
		`{"type":"tool-addition","toolName":"search"}`,
		`{"type":"plugin-block","z":1,"a":[2]}`,
	} {
		var block ContentBlock
		if err := json.Unmarshal([]byte(encoded), &block); err != nil || mustJSONTest(t, block) != encoded {
			t.Fatalf("%s: %v %s", encoded, err, mustJSONTest(t, block))
		}
	}
	for _, encoded := range []string{
		`{"type":"block-start","index":0,"blockType":"text"}`,
		`{"type":"tool-call-delta","index":1,"id":"c","name":"n","argumentsDelta":"{"}`,
		`{"type":"block-end","index":0,"block":{"type":"text","text":"x"}}`,
		`{"type":"usage","usage":{"inputTokens":1,"outputTokens":2,"totalTokens":3,"cacheReadTokens":0}}`,
		`{"type":"finish","reason":{"kind":"error","failure":{"message":"m","code":"SERVER","status":500}},"replayState":{"response":{"id":"r"},"blocks":[]}}`,
		`{"type":"finish","reason":{"kind":"content-filter","category":"x"}}`,
	} {
		var chunk StreamChunk
		if err := json.Unmarshal([]byte(encoded), &chunk); err != nil || mustJSONTest(t, chunk) != encoded {
			t.Fatalf("%s: %v %s", encoded, err, mustJSONTest(t, chunk))
		}
	}
}

// ---------------------------------------------------------------------------
// tests/properties.spec.ts — BlockAssembler properties
// ---------------------------------------------------------------------------

// randomAssemblerChunk draws one chunk over the small index pool the DSH
// property test uses, valid and malformed mixes included (duplicate indices,
// stragglers after block-end, missing block-start, delta-only).
func randomAssemblerChunk(random *rand.Rand) StreamChunk {
	index := random.Intn(5)
	switch random.Intn(11) {
	case 0:
		return BlockStartChunk(index, BlockText)
	case 1:
		return BlockStartChunk(index, BlockReasoning)
	case 2:
		return BlockStartChunk(index, BlockToolCall)
	case 3:
		return TextDeltaChunk(index, randomText(random))
	case 4:
		return ReasoningDeltaChunk(index, randomText(random))
	case 5:
		return ToolCallDeltaChunk(index, ToolCallID("id-"+strconv.Itoa(random.Intn(3))), nil, randomText(random))
	case 6:
		return BlockEndChunk(index, TextBlock(randomText(random)))
	case 7:
		return BlockEndChunk(index, ReasoningBlock(randomText(random)))
	case 8:
		return BlockEndChunk(index, ToolCallBlock(ToolCallID("call-"+strconv.Itoa(random.Intn(3))), randomText(random), randomText(random)))
	case 9:
		return UsageChunk(TokenUsage{InputTokens: 1, OutputTokens: 1})
	default:
		switch random.Intn(3) {
		case 0:
			return FinishChunk(FinishReason{Kind: FinishStop}, nil)
		case 1:
			return FinishChunk(FinishReason{Kind: FinishToolCalls}, nil)
		default:
			return FinishChunk(FinishReason{Kind: FinishError, Failure: &LlmFailure{Message: "failed", Code: "UNKNOWN"}}, nil)
		}
	}
}

func randomText(random *rand.Rand) string {
	const alphabet = " ab{}"
	length := random.Intn(4)
	out := make([]byte, length)
	for i := range out {
		out[i] = alphabet[random.Intn(len(alphabet))]
	}
	return string(out)
}

func chunkCarriesIndex(chunk StreamChunk) bool {
	switch chunk.Type {
	case ChunkBlockStart, ChunkTextDelta, ChunkReasoningDelta, ChunkToolCallDelta, ChunkBlockEnd:
		return true
	}
	return false
}

// TestBlockAssemblerProperties rewrites the four fast-check invariants of
// properties.spec.ts as a deterministic seeded property run. (DSH uses
// fast-check; Go has no shrinking generator worth porting, so the same
// invariants run over a fixed seed with a high iteration count.)
func TestBlockAssemblerProperties(t *testing.T) {
	random := rand.New(rand.NewSource(20261203))
	allowed := map[ContentBlockType]bool{BlockText: true, BlockReasoning: true, BlockToolCall: true, "tool-result": true}
	for iteration := 0; iteration < 2000; iteration++ {
		chunks := make([]StreamChunk, 0, 30)
		distinct := map[int]bool{}
		for count := random.Intn(31); count > 0; count-- {
			chunk := randomAssemblerChunk(random)
			chunks = append(chunks, chunk)
			if chunkCarriesIndex(chunk) {
				distinct[chunk.Index] = true
			}
		}
		assembler := NewBlockAssembler()
		partialsExceeded, assembles := false, true
		for _, chunk := range chunks {
			if err := assembler.Push(chunk); err != nil {
				t.Fatalf("push %+v: %v", chunk, err)
			}
			// partials never exceed the number of distinct indices seen so far.
			if assembler.PartialCount() > len(distinct) {
				partialsExceeded = true
			}
		}
		if partialsExceeded {
			t.Fatalf("iteration %d: partials %d exceed distinct indices %d: %+v", iteration, assembler.PartialCount(), len(distinct), chunks)
		}
		first, err := assembler.Blocks()
		if err != nil {
			assembles = false
		}
		second, secondErr := assembler.Blocks()
		if err != nil || secondErr != nil {
			t.Fatalf("iteration %d: blocks error %v %v: %+v", iteration, err, secondErr, chunks)
		}
		if !assembles || mustJSONTest(t, first) != mustJSONTest(t, second) {
			t.Fatalf("iteration %d: blocks not stable: %s vs %s", iteration, mustJSONTest(t, first), mustJSONTest(t, second))
		}
		message, err := assembler.Message(AssistantProviderMetadata{Provider: "mock", Model: "mock"})
		if err != nil || mustJSONTest(t, message.Content) != mustJSONTest(t, first) {
			t.Fatalf("iteration %d: message content %v %s", iteration, err, mustJSONTest(t, message.Content))
		}
		for _, block := range first {
			if !allowed[block.Type] {
				t.Fatalf("iteration %d: unexpected block %q in %+v", iteration, block.Type, chunks)
			}
		}
		finishes := []FinishReason{}
		for _, chunk := range chunks {
			if chunk.Type == ChunkFinish {
				finishes = append(finishes, *chunk.Reason)
			}
		}
		want := FinishReason{Kind: FinishStop}
		if len(finishes) > 0 {
			want = finishes[len(finishes)-1]
		}
		if got := assembler.Finish(); mustJSONTest(t, got) != mustJSONTest(t, want) {
			t.Fatalf("iteration %d: finish %s want %s", iteration, mustJSONTest(t, got), mustJSONTest(t, want))
		}
	}
}

// decodeAssemblerChunks turns one fuzz script into the chunk interleavings the
// property test explores: each byte selects a chunk kind and an index.
func decodeAssemblerChunks(script []byte) []StreamChunk {
	chunks := make([]StreamChunk, 0, len(script))
	for _, op := range script {
		index := int(op>>4) % 5
		switch int(op & 0x0f) {
		case 0:
			chunks = append(chunks, BlockStartChunk(index, BlockText))
		case 1:
			chunks = append(chunks, BlockStartChunk(index, BlockToolCall))
		case 2:
			chunks = append(chunks, TextDeltaChunk(index, "t"))
		case 3:
			chunks = append(chunks, ReasoningDeltaChunk(index, "r"))
		case 4:
			chunks = append(chunks, ToolCallDeltaChunk(index, "c", nil, "{"))
		case 5:
			chunks = append(chunks, BlockEndChunk(index, TextBlock("t")))
		case 6:
			chunks = append(chunks, BlockEndChunk(index, ReasoningBlock("r")))
		case 7:
			chunks = append(chunks, BlockEndChunk(index, ToolCallBlock("c", "n", "{}")))
		case 8:
			chunks = append(chunks, UsageChunk(TokenUsage{InputTokens: 1, OutputTokens: 1}))
		case 9:
			chunks = append(chunks, FinishChunk(FinishReason{Kind: FinishStop}, nil))
		case 10:
			chunks = append(chunks, FinishChunk(FinishReason{Kind: FinishToolCalls}, nil))
		default:
			chunks = append(chunks, FinishChunk(FinishReason{Kind: FinishMaxTokens}, nil))
		}
	}
	return chunks
}

// FuzzBlockAssemblerInvariants is the Go-native property front end: `go test
// -fuzz` explores the same interleaving space from a seeded corpus.
func FuzzBlockAssemblerInvariants(f *testing.F) {
	f.Add([]byte{0x02, 0x05})
	f.Add([]byte{0x10, 0x24, 0x2a})
	f.Add([]byte{0x05, 0x16, 0x0b})
	f.Fuzz(func(t *testing.T, script []byte) {
		chunks := decodeAssemblerChunks(script)
		assembler := NewBlockAssembler()
		distinct := map[int]bool{}
		for _, chunk := range chunks {
			if chunkCarriesIndex(chunk) {
				distinct[chunk.Index] = true
			}
			if err := assembler.Push(chunk); err != nil {
				t.Fatalf("push %+v: %v", chunk, err)
			}
			if assembler.PartialCount() > len(distinct) {
				t.Fatalf("partials %d exceed distinct indices %d", assembler.PartialCount(), len(distinct))
			}
		}
		first, err := assembler.Blocks()
		if err != nil {
			t.Fatalf("blocks: %v", err)
		}
		second, _ := assembler.Blocks()
		if mustJSONTest(t, first) != mustJSONTest(t, second) {
			t.Fatalf("blocks not idempotent")
		}
		message, err := assembler.Message(AssistantProviderMetadata{Provider: "p", Model: "m"})
		if err != nil || mustJSONTest(t, message.Content) != mustJSONTest(t, first) {
			t.Fatalf("message content %v", err)
		}
	})
}

func TestAssemblerReplayMetadataPassedThroughWhenNothingDropped(t *testing.T) {
	response := json.RawMessage(`{"responseId":"resp-1"}`)
	meta := func(values ...string) []json.RawMessage {
		out := []json.RawMessage{}
		for _, value := range values {
			out = append(out, json.RawMessage(`"`+value+`"`))
		}
		return out
	}
	// A tool-calls finish drops nothing, so the envelope is the very object
	// handed in (identity, not a deep-equal copy).
	envelope := &ReplayEnvelope{Response: response, Blocks: meta("meta-0", "meta-1")}
	untouched := NewBlockAssembler()
	_ = untouched.Push(BlockEndChunk(0, TextBlock("partial")))
	_ = untouched.Push(BlockEndChunk(1, ToolCallBlock("c1", "echo", "{}")))
	_ = untouched.Push(FinishChunk(FinishReason{Kind: FinishToolCalls}, envelope))
	if blocks, _ := untouched.Blocks(); mustJSONTest(t, blocks) != `[{"type":"text","text":"partial"},{"type":"tool-call","id":"c1","name":"echo","arguments":"{}"}]` {
		t.Fatalf("%s", mustJSONTest(t, blocks))
	}
	if replay, _ := untouched.ReplayState(); replay != envelope {
		t.Fatalf("envelope not passed through: %+v", replay)
	}
	// A text-only max-tokens response keeps both blocks and metadata intact.
	textOnly := &ReplayEnvelope{Response: response, Blocks: meta("meta-0")}
	truncated := NewBlockAssembler()
	_ = truncated.Push(BlockEndChunk(0, TextBlock("partial")))
	_ = truncated.Push(FinishChunk(FinishReason{Kind: FinishMaxTokens}, textOnly))
	if blocks, _ := truncated.Blocks(); mustJSONTest(t, blocks) != `[{"type":"text","text":"partial"}]` {
		t.Fatalf("%s", mustJSONTest(t, blocks))
	}
	if replay, _ := truncated.ReplayState(); replay != textOnly {
		t.Fatalf("text-only envelope not passed through: %+v", replay)
	}
}

// ---------------------------------------------------------------------------
// tests/assistant-stream.spec.ts — packed run boundaries and compact readers
// ---------------------------------------------------------------------------

func textRun(time0 int64, dt []int64, texts []string, index int) AssistantStreamRecord {
	return AssistantStreamRecord{Type: RecordTextChunks, Time0: time0, Index: index, Dt: dt, Texts: texts}
}

func reasoningRun(time0 int64, dt []int64, texts []string, index int) AssistantStreamRecord {
	return AssistantStreamRecord{Type: RecordReasoningChunks, Time0: time0, Index: index, Dt: dt, Texts: texts}
}

func toolRun(time0 int64, dt []int64, args []string, name *string) AssistantStreamRecord {
	return AssistantStreamRecord{Type: RecordToolCallChunks, Time0: time0, Index: 0, Dt: dt, ID: "call", Name: name, Args: args}
}

func rawRecord(time int64, chunk StreamChunk) AssistantStreamRecord {
	return AssistantStreamRecord{Type: RecordChunk, Time: time, Chunk: &chunk}
}

func TestPackedRunBoundariesReconstructMemberTimes(t *testing.T) {
	name := "read"
	firstToken := []struct {
		run  AssistantStreamRecord
		want int64
		ok   bool
	}{
		{textRun(1000, []int64{5, -3, 10}, []string{"", "", "x", "y"}, 0), 1002, true},
		{textRun(1000, []int64{5}, []string{"a", "b"}, 0), 1000, true},
		{reasoningRun(7, []int64{1, 1}, []string{"", "", ""}, 0), 0, false},
		{toolRun(50, []int64{2, 2}, []string{"", "", "{"}, nil), 54, true},
		{toolRun(50, []int64{2}, []string{"", ""}, nil), 0, false},
		{toolRun(50, []int64{2}, []string{"", ""}, &name), 50, true},
	}
	for _, fixture := range firstToken {
		got, ok := RunFirstTokenTime(fixture.run)
		if got != fixture.want || ok != fixture.ok {
			t.Fatalf("token %+v: got %d %v want %d %v", fixture.run, got, ok, fixture.want, fixture.ok)
		}
	}
	firstVisible := []struct {
		run  AssistantStreamRecord
		want int64
		ok   bool
	}{
		{textRun(1000, []int64{5, 1, 1}, []string{"", "   ", "\t", "answer"}, 0), 1007, true},
		{reasoningRun(20, []int64{3}, []string{" ", "think"}, 0), 23, true},
		{textRun(20, []int64{3}, []string{" ", "\n"}, 0), 0, false},
		{toolRun(20, []int64{3}, []string{"{\"x\":", "1}"}, &name), 0, false},
	}
	for _, fixture := range firstVisible {
		got, ok := RunFirstVisibleTime(fixture.run)
		if got != fixture.want || ok != fixture.ok {
			t.Fatalf("visible %+v: got %d %v want %d %v", fixture.run, got, ok, fixture.want, fixture.ok)
		}
	}
}

// TestRunScansStopAtTheFirstQualifyingMember rewrites
// `stops reading fragments at the first qualifying member`. DSH observes the
// early exit through a Proxy that counts index reads; a Go slice has no such
// hook, so the observable half — the first qualifying member's time, with
// later members present that would change a last-match answer — is asserted.
func TestRunScansStopAtTheFirstQualifyingMember(t *testing.T) {
	if got, ok := RunFirstTokenTime(textRun(0, []int64{1, 1, 1}, []string{"", "x", "unread", "unread"}, 0)); got != 1 || !ok {
		t.Fatalf("token boundary %d", got)
	}
	// time0=0, gaps 1,1,1 → members at 0,1,2,3; the first non-blank is index 2.
	if got, ok := RunFirstVisibleTime(reasoningRun(0, []int64{1, 1, 1}, []string{" ", " ", "v", "unread"}, 0)); got != 2 || !ok {
		t.Fatalf("visible boundary %d", got)
	}
	name := "read"
	if got, ok := RunFirstTokenTime(toolRun(9, nil, []string{"unread"}, &name)); got != 9 || !ok {
		t.Fatalf("named tool boundary %d", got)
	}
}

func TestCompactStreamReadersReportAbsence(t *testing.T) {
	silent := []AssistantStreamRecord{
		rawRecord(1, BlockStartChunk(0, BlockToolCall)),
		toolRun(2, []int64{1}, []string{"", ""}, strPtr("read")),
		rawRecord(4, BlockEndChunk(0, ToolCallBlock("call", "read", ""))),
		textRun(5, []int64{1}, []string{" ", "\t"}, 1),
		reasoningRun(7, nil, []string{"  "}, 2),
		rawRecord(8, BlockEndChunk(1, TextBlock(" \t"))),
	}
	if time, ok := AssistantStreamFirstTokenTime(nil); ok {
		t.Fatalf("empty stream first token %d", time)
	}
	if time, ok := AssistantStreamFirstTokenTime(silent); time != 2 || !ok {
		t.Fatalf("silent first token %d", time)
	}
	if AssistantStreamHasVisibleContent(nil) || AssistantStreamHasVisibleContent(silent) {
		t.Fatal("visible content")
	}
	if AssistantStreamHasVisibleText(nil) || AssistantStreamHasVisibleText(silent) {
		t.Fatal("visible text")
	}
	if chunk, ok := LastAssistantStreamChunk(silent, ChunkUsage); ok {
		t.Fatalf("usage %+v", chunk)
	}
	if chunk, ok := LastAssistantStreamChunk(nil, ChunkFinish); ok {
		t.Fatalf("finish %+v", chunk)
	}
	if chunks := AssistantStreamChunks(silent, ChunkUsage); len(chunks) != 0 {
		t.Fatalf("usage chunks %+v", chunks)
	}
	if got := JoinAssistantStreamText(silent); got != " \t" {
		t.Fatalf("joined %q", got)
	}
	if got := JoinAssistantStreamText(nil); got != "" {
		t.Fatalf("empty joined %q", got)
	}
}

func TestCompactStreamReadersReadRawDeltas(t *testing.T) {
	degenerate := []AssistantStreamRecord{
		rawRecord(1, ToolCallDeltaChunk(0, "", nil, "")),
		rawRecord(2, ToolCallDeltaChunk(0, "call", strPtr(""), "")),
		rawRecord(3, TextDeltaChunk(1, " ")),
		rawRecord(4, TextDeltaChunk(1, "raw")),
	}
	if time, ok := AssistantStreamFirstTokenTime(degenerate); time != 2 || !ok {
		t.Fatalf("first token %d", time)
	}
	if !AssistantStreamHasVisibleContent(degenerate) || AssistantStreamHasVisibleContent(degenerate[:3]) {
		t.Fatal("visible content")
	}
	if !AssistantStreamHasVisibleText(degenerate) || AssistantStreamHasVisibleText(degenerate[:3]) {
		t.Fatal("visible text")
	}
	if got := JoinAssistantStreamText(degenerate); got != " raw" {
		t.Fatalf("joined %q", got)
	}
}

// TestCompactStreamReadersStopAtTheFirstQualifyingRecord rewrites
// `stops at the first qualifying record`; DSH's Proxy record has no Go
// counterpart, so each scan is asserted to answer from the qualifying prefix.
func TestCompactStreamReadersStopAtTheFirstQualifyingRecord(t *testing.T) {
	if time, ok := AssistantStreamFirstTokenTime([]AssistantStreamRecord{textRun(5, nil, []string{"x"}, 0)}); time != 5 || !ok {
		t.Fatalf("first token %d", time)
	}
	if time, ok := AssistantStreamFirstTokenTime([]AssistantStreamRecord{rawRecord(6, ToolCallDeltaChunk(0, "call", strPtr(""), ""))}); time != 6 || !ok {
		t.Fatalf("tool-call token %d", time)
	}
	if !AssistantStreamHasVisibleContent([]AssistantStreamRecord{rawRecord(1, BlockStartChunk(0, BlockImage))}) {
		t.Fatal("image block start")
	}
	if !AssistantStreamHasVisibleContent([]AssistantStreamRecord{reasoningRun(1, nil, []string{"r"}, 0)}) {
		t.Fatal("reasoning run")
	}
	if !AssistantStreamHasVisibleText([]AssistantStreamRecord{textRun(1, nil, []string{"t"}, 0)}) {
		t.Fatal("text run")
	}
	if !AssistantStreamHasVisibleText([]AssistantStreamRecord{rawRecord(1, BlockEndChunk(0, TextBlock("t")))}) {
		t.Fatal("text block end")
	}
	if chunk, ok := LastAssistantStreamChunk([]AssistantStreamRecord{rawRecord(9, FinishChunk(FinishReason{Kind: FinishStop}, nil))}, ChunkFinish); !ok || chunk.Type != ChunkFinish {
		t.Fatalf("last finish %+v", chunk)
	}
}

// ---------------------------------------------------------------------------
// tests/content.spec.ts
// ---------------------------------------------------------------------------

func testSource() MessageSource { return MessageSource{Kind: "test"} }

func testImage(bytes int, offloaded bool) ContentBlock {
	block := ImageBlock(ImageAttachmentRef{
		AttachmentID: AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: ImagePNG, Bytes: bytes, Width: 1, Height: 1,
	})
	block.Offloaded = offloaded
	return block
}

func testFileBlock(name string) ContentBlock {
	return FileBlock(FileAttachmentRef{
		AttachmentID: AttachmentID("sha256:" + strings.Repeat("ab", 32)), Name: name, Bytes: 42,
	})
}

func messageIDsOf(messages []Message) []MessageID {
	out := []MessageID{}
	for _, message := range messages {
		out = append(out, message.ID)
	}
	return out
}

func TestRequiredImageOffloadVisitsOccurrencesInMessageOrder(t *testing.T) {
	seen := []int64{}
	messages := []Message{
		CreateUserMessage([]ContentBlock{TextBlock("before"), testImage(1, false)}, testSource()),
		CreateToolResultMessage(ToolResultMessageInput{CallID: "shot", Content: []ContentBlock{TextBlock("x"), testImage(2, false)}}),
		CreateToolResultMessage(ToolResultMessageInput{CallID: "second", Content: []ContentBlock{testImage(4, false)}}),
		CreateUserMessage([]ContentBlock{testImage(3, false)}, testSource()),
	}
	offload := RequiredImageOffload(messages, LlmImageRequestBudget{Representation: "raw", MaxImages: new(int64(0))}, func(block ContentBlock) int64 {
		seen = append(seen, int64(block.Image.Bytes))
		return int64(block.Image.Bytes)
	})
	if offload != 4 || !reflect.DeepEqual(seen, []int64{1, 2, 4, 3}) {
		t.Fatalf("offload %d seen %v", offload, seen)
	}
}

func TestProjectOffloadedImages(t *testing.T) {
	// A request-only input is projected to detached placeholder text.
	input := Message{Role: RoleUser, Content: []ContentBlock{testImage(3, true)}}
	projected := ProjectOffloadedImages([]Message{input}, func(ImageAttachmentRef) string { return "[omitted]" })
	if mustJSONTest(t, projected) != `[{"role":"user","content":[{"type":"text","text":"[omitted]"}]}]` {
		t.Fatalf("%s", mustJSONTest(t, projected))
	}
	if mustJSONTest(t, ProjectImagesForTextModel([]Message{input})) != `[{"role":"user","content":[{"type":"text","text":"[image omitted because this model accepts text only; attachment sha256:aaaaaaaa]"}]}]` {
		t.Fatalf("%s", mustJSONTest(t, ProjectImagesForTextModel([]Message{input})))
	}
	if input.Content[0].Type != BlockImage || !input.Content[0].Offloaded {
		t.Fatal("request-only input mutated")
	}
	// Messages without offloaded occurrences keep their identity.
	retained := []Message{CreateUserMessage([]ContentBlock{testImage(300, false)}, testSource())}
	if out := ProjectOffloadedImages(retained, func(ImageAttachmentRef) string { return "[omitted]" }); len(out) != 1 || out[0].ID != retained[0].ID {
		t.Fatalf("%+v", out)
	}
	// Marked user and tool occurrences are replaced with route placeholders.
	marked := []Message{
		CreateToolResultMessage(ToolResultMessageInput{CallID: "shot", Content: []ContentBlock{testImage(3, true)}}),
		CreateUserMessage([]ContentBlock{testImage(3, true), testImage(3, false)}, testSource()),
	}
	replaced := ProjectOffloadedImages(marked, func(ref ImageAttachmentRef) string {
		return "[omitted]:" + strconv.Itoa(ref.Bytes)
	})
	if mustJSONTest(t, replaced[0].Content) != `[{"type":"text","text":"[omitted]:3"}]` {
		t.Fatalf("%s", mustJSONTest(t, replaced[0].Content))
	}
	if mustJSONTest(t, replaced[1].Content) != `[{"type":"text","text":"[omitted]:3"},{"type":"image","attachment":{"attachmentId":"sha256:`+strings.Repeat("a", 64)+`","mediaType":"image/png","width":1,"height":1,"bytes":3}}]` {
		t.Fatalf("%s", mustJSONTest(t, replaced[1].Content))
	}
	if !marked[1].Content[0].Offloaded {
		t.Fatal("durable message mutated")
	}
	// Unchanged tool content keeps its identity while a later image is replaced.
	unchanged := CreateToolResultMessage(ToolResultMessageInput{CallID: "text-only", Content: []ContentBlock{TextBlock("kept")}})
	later := []Message{unchanged, CreateUserMessage([]ContentBlock{testImage(3, true)}, testSource())}
	projectedLater := ProjectOffloadedImages(later, func(ImageAttachmentRef) string { return "[omitted]" })
	if projectedLater[0].ID != unchanged.ID || mustJSONTest(t, projectedLater[1].Content) != `[{"type":"text","text":"[omitted]"}]` {
		t.Fatalf("%s", mustJSONTest(t, projectedLater))
	}
}

func TestRequiredImageOffloadBudgets(t *testing.T) {
	request := func(lengths []int64, offloaded ...int) []Message {
		content := make([]ContentBlock, len(lengths))
		for index, bytes := range lengths {
			content[index] = testImage(int(bytes), slices.Contains(offloaded, index))
		}
		return []Message{CreateUserMessage(content, testSource())}
	}
	bytesOf := func(block ContentBlock) int64 { return int64(block.Image.Bytes) }
	raw := LlmImageRequestBudget{Representation: "raw"}
	fourEach := []int64{4, 4, 4, 4}
	if got := RequiredImageOffload(request(fourEach), raw, bytesOf); got != 0 {
		t.Fatalf("unbounded %d", got)
	}
	if got := RequiredImageOffload(request(fourEach), LlmImageRequestBudget{Representation: "raw", MaxBytes: new(int64(16))}, bytesOf); got != 0 {
		t.Fatalf("exact bytes %d", got)
	}
	if got := RequiredImageOffload(request(fourEach), LlmImageRequestBudget{Representation: "raw", MaxImages: new(int64(4))}, bytesOf); got != 0 {
		t.Fatalf("exact count %d", got)
	}
	// One excess image rounds up to the whole count quantum.
	if got := RequiredImageOffload(request([]int64{4, 4, 4, 4, 4}), LlmImageRequestBudget{
		Representation: "raw", MaxImages: new(int64(4)), CountQuantum: new(int64(2)),
	}, bytesOf); got != 2 {
		t.Fatalf("count quantum %d", got)
	}
	// One excess byte removes a whole byte quantum, crossing the second image.
	if got := RequiredImageOffload(request([]int64{4, 4, 4, 4, 1}), LlmImageRequestBudget{
		Representation: "raw", MaxBytes: new(int64(16)), ByteQuantum: new(int64(5)),
	}, bytesOf); got != 2 {
		t.Fatalf("byte quantum %d", got)
	}
	// 129 one-mebibyte images under a 128 MiB bound with a 64 MiB quantum
	// offload the oldest 65.
	const mib = int64(1024 * 1024)
	many := make([]int64, 129)
	for index := range many {
		many[index] = mib
	}
	if got := RequiredImageOffload(request(many), LlmImageRequestBudget{
		Representation: "raw", MaxBytes: new(128 * mib), ByteQuantum: new(64 * mib),
	}, bytesOf); got != 65 {
		t.Fatalf("mib quantum %d", got)
	}
	// Offloaded occurrences are skipped and inline bytes count by base64 length.
	if got := RequiredImageOffload(request([]int64{3, 3, 3}), LlmImageRequestBudget{Representation: "base64", MaxBytes: new(int64(8))}, bytesOf); got != 1 {
		t.Fatalf("base64 %d", got)
	}
	if got := RequiredImageOffload(request([]int64{3, 3, 3}, 0), LlmImageRequestBudget{Representation: "base64", MaxBytes: new(int64(8))}, bytesOf); got != 0 {
		t.Fatalf("skipped offloaded %d", got)
	}
}

// fakeAttachmentStore / fakePathMapper are the two structural service faces
// the runtime consults for file handle paths.
type fakeAttachmentStore struct {
	imageHostPath func(ImageAttachmentRef) (string, bool, error)
	fileHostPath  func(FileAttachmentRef) (string, bool, error)
}

func (s fakeAttachmentStore) ImageHostPath(ref ImageAttachmentRef) (string, bool, error) {
	if s.imageHostPath == nil {
		return "", false, nil
	}
	return s.imageHostPath(ref)
}

func (s fakeAttachmentStore) FileHostPath(ref FileAttachmentRef) (string, bool, error) {
	if s.fileHostPath == nil {
		return "", false, nil
	}
	return s.fileHostPath(ref)
}

type fakePathMapper func(string) (string, bool)

func (m fakePathMapper) ProcessPathFromHostPath(hostPath string) (string, bool) { return m(hostPath) }

func TestResolveImageAttachmentAccessBridgesHostPath(t *testing.T) {
	ref := testImage(1, false).Image
	mapped := func(hostPath string) (string, bool) {
		if hostPath == "/host/.dsh/attachments/object" {
			return "/workspace/.attachments/object", true
		}
		return "", false
	}
	access, err := ResolveImageAttachmentAccess(fakeAttachmentStore{imageHostPath: func(ImageAttachmentRef) (string, bool, error) {
		return "/host/.dsh/attachments/object", true, nil
	}}, mapped, *ref)
	if err != nil || access == nil || access.ReadonlyPath != "/workspace/.attachments/object" {
		t.Fatalf("%+v %v", access, err)
	}
	// An unmapped host path and a provider without one both degrade to nil.
	if access, err := ResolveImageAttachmentAccess(fakeAttachmentStore{imageHostPath: func(ImageAttachmentRef) (string, bool, error) {
		return "/host/.dsh/attachments/object", true, nil
	}}, func(string) (string, bool) { return "", false }, *ref); err != nil || access != nil {
		t.Fatalf("unmapped %+v %v", access, err)
	}
	if access, err := ResolveImageAttachmentAccess(fakeAttachmentStore{imageHostPath: func(ImageAttachmentRef) (string, bool, error) {
		return "", false, nil
	}}, mapped, *ref); err != nil || access != nil {
		t.Fatalf("no host path %+v %v", access, err)
	}
}

func TestRequestImageHandleTextNamesTheOccurrenceOwnReference(t *testing.T) {
	// One prepared request version may serve occurrences whose names differ;
	// the handle names the occurrence's own reference.
	attachment := ImageAttachmentRef{
		AttachmentID: AttachmentID("sha256:" + strings.Repeat("b", 64)), MediaType: ImagePNG,
		Bytes: 4000, Width: 8, Height: 8, Name: new("second.png"),
	}
	occurrence := attachment
	occurrence.Name = new("first.png")
	text := RequestImageHandleText(occurrence, 8, 8, nil)
	if !strings.Contains(text, `"first.png"`) || strings.Contains(text, "second.png") {
		t.Fatalf("%s", text)
	}
}

func TestOffloadedImageTextOmissionIdentity(t *testing.T) {
	ref := ImageAttachmentRef{
		AttachmentID: AttachmentID("sha256:" + strings.Repeat("d", 64)), MediaType: ImageJPEG,
		Bytes: 10, Width: 10, Height: 5, Name: new("photo.jpg"),
	}
	if text := OffloadedImageText(ref, nil); !strings.Contains(text, "No local normalized image path is available") {
		t.Fatalf("%s", text)
	}
	access := &ImageAttachmentAccess{ReadonlyPath: "/tmp/object"}
	want := `[image omitted to fit request image limits; "photo.jpg" (sha256:` + strings.Repeat("d", 64) + `).` +
		` Normalized copy (read-only; may be resized or re-encoded): "/tmp/object" (10x5px, image/jpeg).` +
		` Source dimensions, format, and byte size may differ.` +
		` Copy to a writable path ending in .jpg before editing.]`
	if got := OffloadedImageText(ref, access); got != want {
		t.Fatalf("%s", got)
	}
	// Every closed-union media type names its writable extension.
	for mediaType, suffix := range map[ImageMediaType]string{
		ImagePNG: ".png", ImageJPEG: ".jpg", ImageWebP: ".webp", ImageGIF: ".gif",
	} {
		candidate := ref
		candidate.MediaType = mediaType
		if text := OffloadedImageText(candidate, access); !strings.Contains(text, "writable path ending in "+suffix) {
			t.Fatalf("%s: %s", mediaType, text)
		}
	}
	// A media type that escaped the closed union fails the same way DSH's
	// assertNever does.
	escaped := ref
	escaped.MediaType = ImageMediaType("image/tiff")
	defer func() {
		recovered := recover()
		if recovered == nil || !strings.Contains(fmt.Sprint(recovered), `unreachable variant in image extension: "image/tiff"`) {
			t.Fatalf("recovered %v", recovered)
		}
	}()
	_ = OffloadedImageText(escaped, access)
}

func TestProjectImagesForTextModelKeepsImageFreeHistory(t *testing.T) {
	messages := []Message{CreateUserMessage([]ContentBlock{TextBlock("plain")}, testSource())}
	if projected := ProjectImagesForTextModel(messages); len(projected) != 1 || projected[0].ID != messages[0].ID {
		t.Fatalf("%+v", projected)
	}
	results := []Message{CreateToolResultMessage(ToolResultMessageInput{CallID: "plain-result", Content: messages[0].Content})}
	if projected := ProjectImagesForTextModel(results); len(projected) != 1 || projected[0].ID != results[0].ID {
		t.Fatalf("%+v", projected)
	}
}

func TestProjectImagesForTextModelRetainsUnaffectedMessages(t *testing.T) {
	plain := CreateUserMessage([]ContentBlock{TextBlock("plain")}, testSource())
	unchangedTool := CreateToolResultMessage(ToolResultMessageInput{CallID: "text-only", Content: []ContentBlock{TextBlock("unchanged")}})
	visual := CreateUserMessage([]ContentBlock{TextBlock("lead"), testImage(3, false)}, testSource())
	visualTool := CreateToolResultMessage(ToolResultMessageInput{CallID: "nested-image", Content: []ContentBlock{
		TextBlock("before"), testImage(3, false), TextBlock("after"),
	}})
	projected := ProjectImagesForTextModel([]Message{plain, visual, unchangedTool, visualTool})
	if len(projected) != 4 || projected[0].ID != plain.ID || projected[2].ID != unchangedTool.ID {
		t.Fatalf("%+v", projected)
	}
	placeholder := `[image omitted because this model accepts text only; attachment sha256:aaaaaaaa]`
	if mustJSONTest(t, projected[1].Content) != `[{"type":"text","text":"lead"},{"type":"text","text":"`+placeholder+`"}]` {
		t.Fatalf("%s", mustJSONTest(t, projected[1].Content))
	}
	if mustJSONTest(t, projected[3].Content) != `[{"type":"text","text":"before"},{"type":"text","text":"`+placeholder+`"},{"type":"text","text":"after"}]` {
		t.Fatalf("%s", mustJSONTest(t, projected[3].Content))
	}
}

func TestFileProjection(t *testing.T) {
	// Request-only inputs are projected without identities.
	block := testFileBlock("review.txt")
	input := Message{Role: RoleUser, Content: []ContentBlock{block}}
	projected := ProjectFilesToText([]Message{input}, func(FileAttachmentRef) (string, bool) { return "/copies/review.txt", true })
	want := FileHandleText(*block.File, "/copies/review.txt", true)
	if mustJSONTest(t, projected) != `[{"role":"user","content":[{"type":"text","text":`+mustJSONTest(t, want)+`}]}]` {
		t.Fatalf("%s", mustJSONTest(t, projected))
	}
	if input.Content[0].Type != BlockFile {
		t.Fatal("request-only input mutated")
	}
	// File blocks anywhere in message content are detected.
	if ContentHasFile([]ContentBlock{TextBlock("x")}) || !ContentHasFile([]ContentBlock{testFileBlock("a.txt")}) {
		t.Fatal("contentHasFile")
	}
	// The handle names the read path, or the explicit no-path fallback.
	withPath := FileHandleText(*testFileBlock("notes.pdf").File, "/home/.dsh/attachments/v1/files/ab/x/notes.pdf", true)
	for _, fragment := range []string{
		`"notes.pdf"`, "42 bytes", "sha256:abababab", `"/home/.dsh/attachments/v1/files/ab/x/notes.pdf"`,
		"include this saved path in the delegation prompt", "only subagents sharing this execution environment can read it",
	} {
		if !strings.Contains(withPath, fragment) {
			t.Fatalf("missing %q in %s", fragment, withPath)
		}
	}
	withoutPath := FileHandleText(*testFileBlock("notes.pdf").File, "", false)
	for _, fragment := range []string{
		"current execution environment cannot access a readable path", "do not claim to have read it",
	} {
		if !strings.Contains(withoutPath, fragment) {
			t.Fatalf("missing %q in %s", fragment, withoutPath)
		}
	}
	// Every file occurrence is replaced; file-free history keeps its identity.
	plain := []Message{CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())}
	if out := ProjectFilesToText(plain, func(FileAttachmentRef) (string, bool) { return "/p", true }); len(out) != 1 || out[0].ID != plain[0].ID {
		t.Fatalf("%+v", out)
	}
	messages := []Message{
		plain[0],
		CreateUserMessage([]ContentBlock{testFileBlock("top.csv"), TextBlock("keep")}, testSource()),
		CreateToolResultMessage(ToolResultMessageInput{CallID: "call-3", Content: []ContentBlock{testFileBlock("nested.csv")}}),
	}
	resolved := ProjectFilesToText(messages, func(ref FileAttachmentRef) (string, bool) { return "/copies/" + ref.Name, true })
	if len(resolved) != 3 || resolved[0].ID != messages[0].ID {
		t.Fatalf("%+v", resolved)
	}
	if content := resolved[1].Content; content[0].Type != BlockText ||
		content[0].Text != FileHandleText(*testFileBlock("top.csv").File, "/copies/top.csv", true) ||
		content[1].Text != "keep" {
		t.Fatalf("%+v", content)
	}
	if content := resolved[2].Content; content[0].Text != FileHandleText(*testFileBlock("nested.csv").File, "/copies/nested.csv", true) {
		t.Fatalf("%+v", content)
	}
	if messages[1].Content[0].Type != BlockFile || messages[2].Content[0].Type != BlockFile {
		t.Fatal("durable message mutated")
	}
}

// --- tests/content.spec.ts :: projectToolUpdates ---

func devMessage(content ...ContentBlock) Message {
	return CreateDeveloperMessage(content, testSource())
}

func developerRoles(messages []Message) [][]ContentBlock {
	out := [][]ContentBlock{}
	for _, message := range messages {
		if message.Role == RoleDeveloper {
			out = append(out, message.Content)
		}
	}
	return out
}

func toolsJSON(t *testing.T, tools []ToolSchema) string {
	t.Helper()
	return mustJSONTest(t, tools)
}

func TestProjectToolUpdatesReturnsInputsWhenNothingIsProjected(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search := toolSchema("search")
	messages, tools := []Message{prompt}, []ToolSchema{search}
	projected := ProjectToolUpdates(messages, tools, ToolUpdateInHistory, &ToolHistory{Tools: tools, Updates: []ToolHistoryUpdate{}})
	if projected.MessagesChanged || !reflect.DeepEqual(projected.Tools, tools) {
		t.Fatalf("%+v", projected)
	}
	if other := ProjectToolUpdates(messages, tools, "", nil); other.MessagesChanged {
		t.Fatalf("%+v", other)
	}
}

func TestProjectToolUpdatesStripsDeferredLoadingWithoutAMode(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	added := devMessage(ToolAdditionBlock("fetch"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{{MessageID: added.ID, Additions: []ToolSchema{fetch}}}}
	deferredFetch := fetch
	deferredFetch.DeferLoading = true
	projected := ProjectToolUpdates([]Message{prompt, added, prompt}, []ToolSchema{search, deferredFetch}, "", history)
	if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{search, fetch}) ||
		mustJSONTest(t, messageIDsOf(projected.Messages)) != mustJSONTest(t, messageIDsOf([]Message{prompt, prompt})) {
		t.Fatalf("%+v", projected)
	}
	plain := []ToolSchema{search, fetch}
	if got := ProjectToolUpdates([]Message{prompt}, plain, "", history).Tools; got != nil && toolsJSON(t, got) != toolsJSON(t, plain) {
		t.Fatalf("%s", toolsJSON(t, got))
	}
	if got := ProjectToolUpdates([]Message{prompt}, nil, "", history).Tools; got != nil {
		t.Fatalf("%+v", got)
	}
}

func TestProjectToolUpdatesRebuildsWhenAddingTheFirstToolsToAnEmptySet(t *testing.T) {
	for _, removed := range []bool{false, true} {
		prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
		search, fetch := toolSchema("search"), toolSchema("fetch")
		removal := devMessage(ToolRemovalBlock("search"))
		added := devMessage(ToolAdditionBlock("fetch"), TextBlock("Keep this guidance."))
		later := devMessage(ToolAdditionBlock("search"))
		updates := []ToolHistoryUpdate{}
		baseTools := []ToolSchema{}
		if removed {
			baseTools = append(baseTools, search)
			updates = append(updates, ToolHistoryUpdate{MessageID: removal.ID})
		}
		updates = append(updates,
			ToolHistoryUpdate{MessageID: added.ID, Additions: []ToolSchema{fetch}},
			ToolHistoryUpdate{MessageID: later.ID, Additions: []ToolSchema{search}})
		history := &ToolHistory{Tools: baseTools, Updates: updates}
		messages := []Message{prompt}
		if removed {
			messages = append(messages, removal)
		}
		messages = append(messages, added, prompt, later)
		projected := ProjectToolUpdates(messages, []ToolSchema{fetch, search}, ToolUpdateAdditionOnly, history)
		deferredSearch := search
		deferredSearch.DeferLoading = true
		if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{fetch, deferredSearch}) {
			t.Fatalf("removed=%v tools %s", removed, toolsJSON(t, projected.Tools))
		}
		if got := mustJSONTest(t, developerRoles(projected.Messages)); got != mustJSONTest(t, [][]ContentBlock{
			{TextBlock("Keep this guidance.")}, {ToolAdditionBlock("search")},
		}) {
			t.Fatalf("removed=%v roles %s", removed, got)
		}
		inHistory := ProjectToolUpdates(messages, []ToolSchema{fetch, search}, ToolUpdateInHistory, history)
		found := false
		for _, content := range developerRoles(inHistory.Messages) {
			if mustJSONTest(t, content) == mustJSONTest(t, added.Content) {
				found = true
			}
		}
		if !found {
			t.Fatalf("removed=%v in-history lost the guidance message", removed)
		}
	}
}

func TestProjectToolUpdatesKeepsAdditionsDeferredBehindAnInactiveDeclaration(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	deferred := search
	deferred.DeferLoading = true
	added := devMessage(ToolAdditionBlock("fetch"))
	messages := []Message{prompt, added}
	projected := ProjectToolUpdates(messages, []ToolSchema{deferred, fetch}, ToolUpdateAdditionOnly, &ToolHistory{
		Tools: []ToolSchema{deferred}, Updates: []ToolHistoryUpdate{{MessageID: added.ID, Additions: []ToolSchema{fetch}}},
	})
	deferredFetch := fetch
	deferredFetch.DeferLoading = true
	if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{deferred, deferredFetch}) || projected.MessagesChanged {
		t.Fatalf("%+v", projected)
	}
}

func TestProjectToolUpdatesUsesCurrentDeclarationsWithoutUpdates(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	added := devMessage(ToolAdditionBlock("fetch"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{{MessageID: added.ID, Additions: []ToolSchema{fetch}}}}
	tools := []ToolSchema{search, fetch}
	missing := ProjectToolUpdates([]Message{prompt, added}, tools, ToolUpdateInHistory, nil)
	if toolsJSON(t, missing.Tools) != toolsJSON(t, tools) || mustJSONTest(t, messageIDsOf(missing.Messages)) != mustJSONTest(t, messageIDsOf([]Message{prompt})) {
		t.Fatalf("missing history %+v", missing)
	}
	prefix := ProjectToolUpdates([]Message{prompt}, tools, ToolUpdateInHistory, history)
	if toolsJSON(t, prefix.Tools) != toolsJSON(t, tools) || mustJSONTest(t, messageIDsOf(prefix.Messages)) != mustJSONTest(t, messageIDsOf([]Message{prompt})) {
		t.Fatalf("omitted update %+v", prefix)
	}
}

func TestProjectToolUpdatesOmitsEarlierDeclarationSeries(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	earlier := devMessage(ToolAdditionBlock("search"))
	current := devMessage(ToolAdditionBlock("fetch"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{{MessageID: current.ID, Additions: []ToolSchema{fetch}}}}
	projected := ProjectToolUpdates([]Message{prompt, earlier, current}, []ToolSchema{search, fetch}, ToolUpdateInHistory, history)
	if got := mustJSONTest(t, messageIDsOf(projected.Messages)); got != mustJSONTest(t, messageIDsOf([]Message{prompt, current})) {
		t.Fatalf("messages %s", got)
	}
	deferredFetch := fetch
	deferredFetch.DeferLoading = true
	if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{search, deferredFetch}) {
		t.Fatalf("tools %s", toolsJSON(t, projected.Tools))
	}
}

func TestProjectToolUpdatesDefersHistoricalAdditionsForInHistory(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	added := devMessage(ToolAdditionBlock("fetch"), TextBlock("fetch is available"))
	removed := devMessage(ToolRemovalBlock("search"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{
		{MessageID: added.ID, Additions: []ToolSchema{fetch}}, {MessageID: removed.ID},
	}}
	projected := ProjectToolUpdates([]Message{prompt, added, prompt, removed, prompt}, []ToolSchema{fetch}, ToolUpdateInHistory, history)
	deferredFetch := fetch
	deferredFetch.DeferLoading = true
	if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{search, deferredFetch}) {
		t.Fatalf("tools %s", toolsJSON(t, projected.Tools))
	}
	if projected.Messages[1].ID != added.ID {
		t.Fatal("addition message lost its identity")
	}
	if got := mustJSONTest(t, developerRoles(projected.Messages)); got != mustJSONTest(t, [][]ContentBlock{added.Content, removed.Content}) {
		t.Fatalf("roles %s", got)
	}
}

func TestProjectToolUpdatesOmitsRemovalsForAdditionOnlyRoutes(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	swapped := devMessage(ToolAdditionBlock("fetch"), ToolRemovalBlock("search"))
	removed := devMessage(ToolRemovalBlock("fetch"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{
		{MessageID: swapped.ID, Additions: []ToolSchema{fetch}}, {MessageID: removed.ID},
	}}
	projected := ProjectToolUpdates([]Message{prompt, swapped, prompt, removed, prompt}, nil, ToolUpdateAdditionOnly, history)
	if projected.Tools == nil || len(projected.Tools) != 0 {
		t.Fatalf("tools %s", toolsJSON(t, projected.Tools))
	}
	if got := mustJSONTest(t, messageIDsOf(projected.Messages)); got != mustJSONTest(t, messageIDsOf([]Message{prompt, prompt, prompt})) {
		t.Fatalf("messages %s", got)
	}
	partial := ProjectToolUpdates([]Message{prompt, swapped, prompt}, []ToolSchema{fetch}, ToolUpdateAdditionOnly, &ToolHistory{
		Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{history.Updates[0]},
	})
	if toolsJSON(t, partial.Tools) != toolsJSON(t, []ToolSchema{fetch}) {
		t.Fatalf("partial tools %s", toolsJSON(t, partial.Tools))
	}
	if got := mustJSONTest(t, messageIDsOf(partial.Messages)); got != mustJSONTest(t, messageIDsOf([]Message{prompt, prompt})) {
		t.Fatalf("partial messages %s", got)
	}
}

func TestProjectToolUpdatesReoffersARestoredToolThroughItsBlocks(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	removed := devMessage(ToolRemovalBlock("search"))
	restored := devMessage(ToolAdditionBlock("search"))
	history := &ToolHistory{Tools: []ToolSchema{search, fetch}, Updates: []ToolHistoryUpdate{
		{MessageID: removed.ID}, {MessageID: restored.ID, Additions: []ToolSchema{search}},
	}}
	messages := []Message{prompt, removed, prompt, restored, prompt}
	inHistory := ProjectToolUpdates(messages, []ToolSchema{search, fetch}, ToolUpdateInHistory, history)
	if toolsJSON(t, inHistory.Tools) != toolsJSON(t, []ToolSchema{search, fetch}) {
		t.Fatalf("in-history tools %s", toolsJSON(t, inHistory.Tools))
	}
	if got := mustJSONTest(t, developerRoles(inHistory.Messages)); got != mustJSONTest(t, [][]ContentBlock{
		{ToolRemovalBlock("search")}, {ToolAdditionBlock("search")},
	}) {
		t.Fatalf("in-history roles %s", got)
	}
	additionOnly := ProjectToolUpdates(messages, []ToolSchema{search, fetch}, ToolUpdateAdditionOnly, history)
	deferredSearch := search
	deferredSearch.DeferLoading = true
	if toolsJSON(t, additionOnly.Tools) != toolsJSON(t, []ToolSchema{fetch, deferredSearch}) {
		t.Fatalf("addition-only tools %s", toolsJSON(t, additionOnly.Tools))
	}
	if got := mustJSONTest(t, developerRoles(additionOnly.Messages)); got != mustJSONTest(t, [][]ContentBlock{{ToolAdditionBlock("search")}}) {
		t.Fatalf("addition-only roles %s", got)
	}
}

func TestProjectToolUpdatesDeclaresADeferredToolOnce(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	added := devMessage(ToolAdditionBlock("fetch"))
	removed := devMessage(ToolRemovalBlock("fetch"))
	restored := devMessage(ToolAdditionBlock("fetch"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{
		{MessageID: added.ID, Additions: []ToolSchema{fetch}}, {MessageID: removed.ID},
		{MessageID: restored.ID, Additions: []ToolSchema{fetch}},
	}}
	messages := []Message{prompt, added, prompt, removed, prompt, restored, prompt}
	inHistory := ProjectToolUpdates(messages, []ToolSchema{search, fetch}, ToolUpdateInHistory, history)
	deferredFetch := fetch
	deferredFetch.DeferLoading = true
	if toolsJSON(t, inHistory.Tools) != toolsJSON(t, []ToolSchema{search, deferredFetch}) {
		t.Fatalf("in-history tools %s", toolsJSON(t, inHistory.Tools))
	}
	if roles := developerRoles(inHistory.Messages); len(roles) != 3 {
		t.Fatalf("in-history roles %s", mustJSONTest(t, roles))
	}
	additionOnly := ProjectToolUpdates(messages, []ToolSchema{search, fetch}, ToolUpdateAdditionOnly, history)
	if got := mustJSONTest(t, developerRoles(additionOnly.Messages)); got != mustJSONTest(t, [][]ContentBlock{{ToolAdditionBlock("fetch")}}) {
		t.Fatalf("addition-only roles %s", got)
	}
}

func TestProjectToolUpdatesRebasesOnABaselineRemoval(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch := toolSchema("search"), toolSchema("fetch")
	later := toolSchema("later")
	added := devMessage(ToolAdditionBlock("fetch"), TextBlock("Keep this guidance."))
	removed := devMessage(ToolRemovalBlock("search"), TextBlock("Keep this too."))
	next := devMessage(ToolAdditionBlock("later"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{
		{MessageID: added.ID, Additions: []ToolSchema{fetch}}, {MessageID: removed.ID},
		{MessageID: next.ID, Additions: []ToolSchema{later}},
	}}
	messages := []Message{prompt, added, prompt, removed, prompt, next}
	projected := ProjectToolUpdates(messages, []ToolSchema{fetch, later}, ToolUpdateAdditionOnly, history)
	deferredLater := later
	deferredLater.DeferLoading = true
	if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{fetch, deferredLater}) {
		t.Fatalf("tools %s", toolsJSON(t, projected.Tools))
	}
	if got := mustJSONTest(t, developerRoles(projected.Messages)); got != mustJSONTest(t, [][]ContentBlock{
		{TextBlock("Keep this guidance.")}, {TextBlock("Keep this too.")}, {ToolAdditionBlock("later")},
	}) {
		t.Fatalf("roles %s", got)
	}
	if projected.Messages[len(projected.Messages)-1].ID != next.ID {
		t.Fatal("trailing addition message lost its identity")
	}
}

func TestProjectToolUpdatesRebuildsAfterRemovingALaterActivatedTool(t *testing.T) {
	for _, replace := range []bool{false, true} {
		prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
		search := toolSchema("search")
		replacement, retained, later := toolSchema("replacement"), toolSchema("retained"), toolSchema("later")
		fetch := toolSchema("fetch")
		added := devMessage(ToolAdditionBlock("fetch"), ToolAdditionBlock("retained"))
		swappedContent := []ContentBlock{ToolRemovalBlock("fetch")}
		if replace {
			swappedContent = append([]ContentBlock{ToolAdditionBlock("replacement")}, swappedContent...)
		}
		swapped := devMessage(swappedContent...)
		next := devMessage(ToolAdditionBlock("later"))
		swapAdditions := []ToolSchema{}
		if replace {
			swapAdditions = []ToolSchema{replacement}
		}
		history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{
			{MessageID: added.ID, Additions: []ToolSchema{fetch, retained}},
			{MessageID: swapped.ID, Additions: swapAdditions},
			{MessageID: next.ID, Additions: []ToolSchema{later}},
		}}
		active := []ToolSchema{search, retained}
		if replace {
			active = append(active, replacement)
		}
		active = append(active, later)
		projected := ProjectToolUpdates([]Message{prompt, added, prompt, swapped, next}, active, ToolUpdateAdditionOnly, history)
		wantTools := append([]ToolSchema{search, retained}, swapAdditions...)
		deferredLater := later
		deferredLater.DeferLoading = true
		wantTools = append(wantTools, deferredLater)
		if toolsJSON(t, projected.Tools) != toolsJSON(t, wantTools) {
			t.Fatalf("replace=%v tools %s want %s", replace, toolsJSON(t, projected.Tools), toolsJSON(t, wantTools))
		}
		if projected.Messages[0].ID != prompt.ID {
			t.Fatalf("replace=%v leading prompt lost", replace)
		}
		if got := mustJSONTest(t, developerRoles(projected.Messages)); got != mustJSONTest(t, [][]ContentBlock{{ToolAdditionBlock("later")}}) {
			t.Fatalf("replace=%v roles %s", replace, got)
		}
	}
}

func TestProjectToolUpdatesPreservesDeferredBaselineActivationAcrossAReset(t *testing.T) {
	for _, activated := range []bool{false, true} {
		prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
		search, fetch := toolSchema("search"), toolSchema("fetch")
		pending := toolSchema("pending")
		pending.DeferLoading = true
		activate := devMessage(ToolAdditionBlock("pending"))
		swapped := devMessage(ToolRemovalBlock("search"), ToolAdditionBlock("fetch"))
		updates := []ToolHistoryUpdate{}
		if activated {
			updates = append(updates, ToolHistoryUpdate{MessageID: activate.ID, Additions: []ToolSchema{pending}})
		}
		updates = append(updates, ToolHistoryUpdate{MessageID: swapped.ID, Additions: []ToolSchema{fetch}})
		history := &ToolHistory{Tools: []ToolSchema{search, pending}, Updates: updates}
		messages := []Message{prompt}
		if activated {
			messages = append(messages, activate)
		}
		messages = append(messages, swapped)
		projected := ProjectToolUpdates(messages, []ToolSchema{fetch, pending}, ToolUpdateAdditionOnly, history)
		wantPending := pending
		wantPending.DeferLoading = !activated
		if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{wantPending, fetch}) {
			t.Fatalf("activated=%v tools %s", activated, toolsJSON(t, projected.Tools))
		}
		if roles := developerRoles(projected.Messages); len(roles) != 0 {
			t.Fatalf("activated=%v roles %s", activated, mustJSONTest(t, roles))
		}
		reoffered := devMessage(ToolAdditionBlock("pending"))
		laterHistory := &ToolHistory{Tools: history.Tools, Updates: append(append([]ToolHistoryUpdate{}, history.Updates...),
			ToolHistoryUpdate{MessageID: reoffered.ID, Additions: []ToolSchema{pending}})}
		later := ProjectToolUpdates(append(append([]Message{}, messages...), reoffered), []ToolSchema{fetch, pending}, ToolUpdateAdditionOnly, laterHistory)
		if toolsJSON(t, later.Tools) != toolsJSON(t, projected.Tools) {
			t.Fatalf("activated=%v later tools %s", activated, toolsJSON(t, later.Tools))
		}
		wantRoles := [][]ContentBlock{}
		if !activated {
			wantRoles = append(wantRoles, []ContentBlock{ToolAdditionBlock("pending")})
		}
		if got := mustJSONTest(t, developerRoles(later.Messages)); got != mustJSONTest(t, wantRoles) {
			t.Fatalf("activated=%v later roles %s", activated, got)
		}
	}
}

func TestProjectToolUpdatesUsesEachRebuiltBaselineToDetectReplacements(t *testing.T) {
	prompt := CreateUserMessage([]ContentBlock{TextBlock("hi")}, testSource())
	search, fetch, replacement := toolSchema("search"), toolSchema("fetch"), toolSchema("replacement")
	first := devMessage(ToolRemovalBlock("search"), ToolAdditionBlock("fetch"))
	second := devMessage(ToolRemovalBlock("fetch"), ToolAdditionBlock("replacement"))
	history := &ToolHistory{Tools: []ToolSchema{search}, Updates: []ToolHistoryUpdate{
		{MessageID: first.ID, Additions: []ToolSchema{fetch}},
		{MessageID: second.ID, Additions: []ToolSchema{replacement}},
	}}
	projected := ProjectToolUpdates([]Message{prompt, first, prompt, second}, []ToolSchema{replacement}, ToolUpdateAdditionOnly, history)
	if toolsJSON(t, projected.Tools) != toolsJSON(t, []ToolSchema{replacement}) {
		t.Fatalf("tools %s", toolsJSON(t, projected.Tools))
	}
	if roles := developerRoles(projected.Messages); len(roles) != 0 {
		t.Fatalf("roles %s", mustJSONTest(t, roles))
	}
}

// ---------------------------------------------------------------------------
// tests/message.spec.ts — extractTextContent edge cases
// ---------------------------------------------------------------------------

func TestExtractTextContentEmptyBlocksKeepSeparators(t *testing.T) {
	if got := ExtractTextContent(nil); got != "" {
		t.Fatalf("empty %q", got)
	}
	if got := ExtractTextContent([]ContentBlock{ReasoningBlock("not plain text")}, ExtractTextOptions{Separator: "\n"}); got != "" {
		t.Fatalf("reasoning only %q", got)
	}
	if got := ExtractTextContent([]ContentBlock{TextBlock(""), ReasoningBlock("ignored"), TextBlock("")}, ExtractTextOptions{Separator: "\n"}); got != "\n" {
		t.Fatalf("empty text blocks %q", got)
	}
}

// ---------------------------------------------------------------------------
// tests/retry-policy.spec.ts — remaining cases
// ---------------------------------------------------------------------------

func TestRetryPolicyIgnoresNormalOnlyFieldsInAlwaysMode(t *testing.T) {
	// Layered configuration retains normal-only fields after switching modes.
	policy, err := ResolveRetryPolicy(map[string]any{
		"mode": "always", "maxRetries": 5.0, "retryableCodes": []any{"SERVER"},
	}, "provider.retryPolicy")
	if err != nil || mustJSONTest(t, policy) != `{"mode":"always","initialDelayMs":500,"maxDelayMs":10000,"jitterRatio":0.1}` {
		t.Fatalf("%v %s", err, mustJSONTest(t, policy))
	}
}

func TestRetryPolicySchemaAcceptsTheSmallestValuesAndDefaultsTheCodes(t *testing.T) {
	parsed, err := RetryPolicySchema().Parse(map[string]any{
		"mode": "normal", "retryableCodes": []any{"X"},
		"backoff": map[string]any{"initialDelayMs": math.SmallestNonzeroFloat64},
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded := mustJSONTest(t, parsed)
	if !strings.Contains(encoded, `"retryableCodes":["X"]`) || !strings.Contains(encoded, `"initialDelayMs":5e-324`) {
		t.Fatalf("%s", encoded)
	}
	defaulted, err := RetryPolicySchema().Parse(map[string]any{"mode": "normal"})
	if err != nil {
		t.Fatal(err)
	}
	want := `"retryableCodes":["EMPTY_RESPONSE","INVALID_TOOL_ARGUMENTS","RATE_LIMIT","SERVER","TIMEOUT","TRANSPORT"]`
	if got := mustJSONTest(t, defaulted); !strings.Contains(got, want) {
		t.Fatalf("%s", got)
	}
	// A zero delay is outside the schema's bound even though the resolver also
	// rejects it.
	if _, err := RetryPolicySchema().Parse(map[string]any{"mode": "always", "backoff": map[string]any{"initialDelayMs": 0.0}}); err == nil {
		t.Fatal("schema accepted a zero delay")
	}
	if _, err := RetryPolicySchema().Parse(map[string]any{"mode": "normal", "retryableCodes": []any{}}); err == nil {
		t.Fatal("schema accepted an empty code list")
	}
	if _, err := RetryPolicySchema().Parse(map[string]any{"mode": "normal", "retryableCodes": []any{""}}); err == nil {
		t.Fatal("schema accepted a blank code")
	}
	// The schema publishes the choices and still admits codes outside them.
	// (DSH restores a schema from its own serialized JSON; the Go port has no
	// schema-from-JSON constructor, so the same acceptance is asserted on the
	// built schema.)
	if _, err := RetryPolicySchema().Parse(map[string]any{"mode": "normal", "retryableCodes": []any{"SERVER", "Overloaded_529"}}); err != nil {
		t.Fatalf("custom code: %v", err)
	}
}

// --- tests/service.spec.ts :: errorChain remaining halves ---

type namedEmptyError struct{}

func (namedEmptyError) Error() string     { return "" }
func (namedEmptyError) ErrorName() string { return "TypeError" }

type emptyAggregate struct{}

func (emptyAggregate) Error() string   { return "all failed" }
func (emptyAggregate) Unwrap() []error { return nil }

func TestErrorChainFallsBackToTheNameAndSkipsEmptyAggregates(t *testing.T) {
	if got := ErrorChain(namedEmptyError{}); got != "TypeError" {
		t.Fatalf("%q", got)
	}
	if got := ErrorChain(emptyAggregate{}); got != "all failed" {
		t.Fatalf("%q", got)
	}
}

func TestErrorChainRendersNonErrorsAndSharedCauses(t *testing.T) {
	if got := ErrorChain("plain string"); got != "plain string" {
		t.Fatalf("%q", got)
	}
	// A diamond-shared (non-cyclic) cause renders in full on both paths.
	shared := errors.New("shared")
	diamond := &wrapped{"agg", errors.Join(&wrapped{"a", shared}, &wrapped{"b", shared})}
	if got := ErrorChain(diamond); !strings.Contains(got, "a: shared") || !strings.Contains(got, "b: shared") {
		t.Fatalf("%q", got)
	}
}

// TestHandleTextJSONQuotesLikeJSONStringify guards the model-visible handle
// text: DSH builds it with JSON.stringify, which leaves <, >, & and the
// U+2028/U+2029 line separators literal, while Go's encoding/json escapes them
// by default.
func TestHandleTextJSONQuotesLikeJSONStringify(t *testing.T) {
	name := "a<b>&c\u2028d\u2029e.txt"
	ref := FileAttachmentRef{AttachmentID: AttachmentID("sha256:" + strings.Repeat("ab", 32)), Name: name, Bytes: 1}
	text := FileHandleText(ref, "", false)
	if !strings.Contains(text, `File "a<b>&c`+"\u2028"+`d`+"\u2029"+`e.txt"`) {
		t.Fatalf("%s", text)
	}
	if strings.Contains(text, `\u003c`) || strings.Contains(text, `\u0026`) || strings.Contains(text, `\u2028`) {
		t.Fatalf("escaped JSON.stringify-safe characters: %s", text)
	}
	image := ImageAttachmentRef{AttachmentID: AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: ImagePNG, Bytes: 1, Width: 1, Height: 1, Name: &name}
	if got := RequestImageHandleText(image, 1, 1, nil); !strings.Contains(got, `Image "a<b>&c`+"\u2028"+`d`+"\u2029"+`e.txt" (sha256:`) {
		t.Fatalf("%s", got)
	}
	// Quotes and backslashes still escape exactly as JSON.stringify does.
	quotedName := `q"b\s.txt`
	quotedRef := FileAttachmentRef{AttachmentID: AttachmentID("sha256:" + strings.Repeat("ab", 32)), Name: quotedName, Bytes: 1}
	if got := FileHandleText(quotedRef, "", false); !strings.Contains(got, `File "q\"b\\s.txt"`) {
		t.Fatalf("%s", got)
	}
}
