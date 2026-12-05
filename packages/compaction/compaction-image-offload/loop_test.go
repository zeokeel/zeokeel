// Port of DSH packages/compaction/compaction-image-offload/tests/image-offload.spec.ts
// — the `compaction-image-offload` cases that assert loop behaviour. The
// `summary image offload` suite (which needs compaction-basic's transaction)
// lives in summary_e2e_test.go.
//
// Only the model is scripted (agent-loop-testkit.MockAdapter, DSH's
// `core/agent-loop/tests/mock-adapter.ts`); the plugin, the loop, the session
// log and the projection are real.

package compactionimageoffload

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// offloadRequired is DSH's `offloadRequired(n)`: the adapter rejects the
// request because `n` more of the oldest image occurrences must be offloaded.
func loopOffloadRequired(count int) error {
	images := count
	return llm.NewLlmError("request images exceed the route budget", llm.ImageOffloadRequiredCode, &llm.LlmErrorOptions{OffloadImages: &images})
}

// offloadBench boots the shared dependencies, the plugin and the real loop.
func offloadBench(t *testing.T, entries ...agentlooptestkit.ScriptEntry) (cordis.Context, *agentlooptestkit.MockAdapter, *agentlooptestkit.Harness) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	if fiber, err := root.Plugin(&Plugin{}, nil); err != nil {
		t.Fatal(err)
	} else if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	return root, adapter, harness
}

// offloadedNames is DSH's `offloadedNames(options)`.
func requestOffloadedNames(options *llm.GenerateOptions) []string {
	names := []string{}
	if options == nil {
		return names
	}
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage && block.Offloaded && block.Image != nil && block.Image.Name != nil {
				names = append(names, *block.Image.Name)
			}
		}
	}
	return names
}

// replacements are the surface replacement events as `[original, replacement]`
// seq pairs (DSH's `replacements(session)`).
func replacements(events []session.SessionEvent) [][2]session.SessionSeq {
	out := [][2]session.SessionSeq{}
	for _, event := range events {
		if len(event.SourceEventSeqs) == 0 {
			continue
		}
		switch event.Type {
		case session.EventUserMessage, session.EventDeveloperMessage, session.EventAssistantMessage,
			session.EventToolResult, session.EventSystemMessage:
			out = append(out, [2]session.SessionSeq{event.SourceEventSeqs[0], event.Seq})
		}
	}
	return out
}

// decisions are the durable `image/offload` events.
func decisions(events []session.SessionEvent) []ImageOffloadData {
	out := []ImageOffloadData{}
	for _, event := range events {
		if event.Type != EventImageOffload {
			continue
		}
		data, err := session.DecodeData[ImageOffloadData](event)
		if err != nil {
			panic(err)
		}
		out = append(out, data)
	}
	return out
}

// namedImage is DSH's `image(name)` content block.
func namedImage(name string) llm.ContentBlock {
	label := name
	ref := llm.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: "image/png", Bytes: 1, Width: 1, Height: 1, Name: &label,
	}
	return llm.ImageBlock(ref)
}

// runAgent creates the agent and drives one followup to idle.
func runAgent(t *testing.T, harness *agentlooptestkit.Harness, id string, content ...llm.ContentBlock) coreagent.Agent {
	t.Helper()
	agent, err := harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage(content, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)
	return agent
}

// waitIdle blocks until the agent settles.
func waitIdle(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

// TestLogsOneExactImageSelectionAndRetriesWithoutReplacingTheMessage is DSH's
// `logs one exact image selection and retries without replacing the message`.
func TestLogsOneExactImageSelectionAndRetriesWithoutReplacingTheMessage(t *testing.T) {
	root, adapter, harness := offloadBench(t,
		agentlooptestkit.ThrowEntry(loopOffloadRequired(2)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("sent")),
	)
	delegated := []string{}
	if _, err := coreagent.OnRequestError(root, func(_ context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		delegated = append(delegated, payload.Failure.Code)
		return next()
	}); err != nil {
		t.Fatal(err)
	}

	agent := runAgent(t, harness, "offload-required", namedImage("a"), namedImage("b"), namedImage("c"))

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := requestOffloadedNames(requests[0]); len(got) != 0 {
		t.Fatalf("first request offloaded %v", got)
	}
	if got := requestOffloadedNames(requests[1]); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("second request offloaded %v", got)
	}
	if len(delegated) != 0 {
		t.Fatalf("delegated failures = %v", delegated)
	}
	events := agent.Session().SnapshotEvents(0, -1)
	types := []string{}
	for _, event := range events {
		types = append(types, event.Type)
	}
	count := func(eventType string) int {
		total := 0
		for _, candidate := range types {
			if candidate == eventType {
				total++
			}
		}
		return total
	}
	if count("llm/retry") != 0 {
		t.Fatalf("llm/retry = %d", count("llm/retry"))
	}
	if count(session.EventAssistantAttempt) != 1 {
		t.Fatalf("assistant/attempt = %d", count(session.EventAssistantAttempt))
	}
	if got := replacements(events); len(got) != 0 {
		t.Fatalf("surface replacements = %v", got)
	}
	if count("compaction/prune") != 0 {
		t.Fatalf("compaction/prune = %d", count("compaction/prune"))
	}
	found := decisions(events)
	if len(found) != 1 {
		t.Fatalf("image/offload decisions = %d", len(found))
	}
	var original *session.SessionEvent
	for index := range events {
		if events[index].Type == session.EventUserMessage {
			original = &events[index]
			break
		}
	}
	if original == nil {
		t.Fatal("no user/message")
	}
	want := ImageOffloadData{Targets: []ImageOffloadTarget{{Seq: original.Seq, ImageIndexes: []int{0, 1}}}}
	if len(found[0].Targets) != 1 || found[0].Targets[0].Seq != want.Targets[0].Seq ||
		!slices.Equal(found[0].Targets[0].ImageIndexes, []int{0, 1}) {
		t.Fatalf("decision = %+v", found[0])
	}
	if original.SurfaceOp == nil || *original.SurfaceOp != session.AppendOp {
		t.Fatalf("original surface op = %v", original.SurfaceOp)
	}
	var decisionSeq, attemptSeq, assistantSeq session.SessionSeq
	decisionSeq = events[indexOfType(t, events, EventImageOffload)].Seq
	attemptSeq = events[indexOfType(t, events, session.EventAssistantAttempt)].Seq
	assistantSeq = events[indexOfType(t, events, session.EventAssistantMessage)].Seq
	if !(attemptSeq < decisionSeq && decisionSeq < assistantSeq) {
		t.Fatalf("ordering attempt=%d decision=%d assistant=%d", attemptSeq, decisionSeq, assistantSeq)
	}
	nextHeader := (*session.SessionEvent)(nil)
	for index := range events {
		if events[index].Type == session.EventRequestHeader && events[index].Seq > decisionSeq {
			nextHeader = &events[index]
			break
		}
	}
	if nextHeader == nil {
		t.Fatal("no request/header after the decision")
	}
	header, err := session.DecodeData[session.RequestHeaderData](*nextHeader)
	if err != nil {
		t.Fatal(err)
	}
	if header.Reason != session.HeaderSeries {
		t.Fatalf("next header reason = %q", header.Reason)
	}
	durable, err := session.DecodeData[llm.Message](*original)
	if err != nil {
		t.Fatal(err)
	}
	if len(durable.Content) == 0 || durable.Content[0].Offloaded {
		t.Fatalf("durable message mutated: %+v", durable.Content)
	}
}

// TestCancellingAtFailedAttemptSettlementPreservesImages is DSH's `cancelling
// at failed-attempt settlement preserves images for later turns`.
func TestCancellingAtFailedAttemptSettlementPreservesImages(t *testing.T) {
	root, adapter, harness := offloadBench(t,
		agentlooptestkit.ThrowEntry(loopOffloadRequired(1)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("continued")),
	)
	agent, err := harness.Create("offload-cancel-before-record", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnEvent(root, func(subject *session.Session, event session.SessionEvent) {
		if subject == agent.Session() && event.Type == session.EventAssistantAttempt {
			_ = agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{namedImage("original")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)

	events := agent.Session().SnapshotEvents(0, -1)
	end, err := session.DecodeData[session.TurnEndData](events[indexOfType(t, events, session.EventTurnEnd)])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "aborted" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
	if len(adapter.Requests()) != 1 {
		t.Fatalf("requests = %d", len(adapter.Requests()))
	}
	if got := decisions(events); len(got) != 0 {
		t.Fatalf("decisions = %+v", got)
	}

	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("continue")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := requestOffloadedNames(requests[1]); len(got) != 0 {
		t.Fatalf("second request offloaded %v", got)
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	hasImage := false
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage && !block.Offloaded {
				hasImage = true
			}
		}
	}
	if !hasImage {
		t.Fatal("the original image no longer reaches the model")
	}
}

// TestCancellingAfterAnImageOmissionStopsRetry is DSH's `cancelling after an
// image omission stops retry and retains the committed selection`.
func TestCancellingAfterAnImageOmissionStopsRetry(t *testing.T) {
	root, adapter, harness := offloadBench(t,
		agentlooptestkit.ThrowEntry(loopOffloadRequired(1)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("continued")),
	)
	agent, err := harness.Create("offload-cancel-after-record", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnEvent(root, func(subject *session.Session, event session.SessionEvent) {
		if subject == agent.Session() && event.Type == EventImageOffload {
			_ = agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{namedImage("original")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)

	events := agent.Session().SnapshotEvents(0, -1)
	end, err := session.DecodeData[session.TurnEndData](events[indexOfType(t, events, session.EventTurnEnd)])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "aborted" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
	if len(adapter.Requests()) != 1 {
		t.Fatalf("requests = %d", len(adapter.Requests()))
	}
	if got := decisions(events); len(got) != 1 {
		t.Fatalf("decisions = %+v", got)
	}

	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("continue")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := requestOffloadedNames(requests[1]); !slices.Equal(got, []string{"original"}) {
		t.Fatalf("second request offloaded %v", got)
	}
	if got := decisions(agent.Session().SnapshotEvents(0, -1)); len(got) != 1 {
		t.Fatalf("decisions = %d", len(got))
	}
}

// indexOfType finds the first event of a type.
func indexOfType(t *testing.T, events []session.SessionEvent, eventType string) int {
	t.Helper()
	for index, event := range events {
		if event.Type == eventType {
			return index
		}
	}
	t.Fatalf("no %s event in the session log", eventType)
	return -1
}

// TestOffloadsAToolResultImageAndLeavesLaterImagesUntouched is DSH's `offloads
// a tool-result image and leaves later images untouched`: a tool result is a
// legal target, the empty result and the later image stay untouched, and the
// durable tool-result message is not replaced.
func TestOffloadsAToolResultImageAndLeavesLaterImagesUntouched(t *testing.T) {
	root, adapter, harness := offloadBench(t,
		agentlooptestkit.ThrowEntry(loopOffloadRequired(1)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("sent")),
	)
	delegated := []string{}
	if _, err := coreagent.OnRequestError(root, func(_ context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		delegated = append(delegated, payload.Failure.Code)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("offload-tool-result", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := agent.Session()
	emptyCallID, callID, innerCallID := llm.ToolCallID("empty"), llm.ToolCallID("shot"), llm.ToolCallID("inner")
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 0}, nil)
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 0, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{
			llm.ToolCallBlock(emptyCallID, "read_image", "{}"),
			llm.ToolCallBlock(callID, "read_image", "{}"),
			llm.ToolCallBlock(innerCallID, "read_image", "{}"),
		}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventToolCall, session.ToolCallData{Turn: 0, Step: 1, CallID: emptyCallID, Name: "read_image", Arguments: "{}"}, nil)
	mustAppend(t, s, session.EventToolResult, session.ToolResultData{Turn: 0, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: emptyCallID, Content: []llm.ContentBlock{llm.TextBlock("no image")},
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventToolCall, session.ToolCallData{Turn: 0, Step: 1, CallID: callID, Name: "read_image", Arguments: "{}"}, nil)
	result := mustAppend(t, s, session.EventToolResult, session.ToolResultData{Turn: 0, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: callID, Content: []llm.ContentBlock{namedImage("first")},
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventToolCall, session.ToolCallData{Turn: 0, Step: 1, CallID: innerCallID, Name: "read_image", Arguments: "{}"}, nil)
	mustAppend(t, s, session.EventToolResult, session.ToolResultData{Turn: 0, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: innerCallID, Content: []llm.ContentBlock{namedImage("second")},
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 0, Reason: session.TurnEndReason{Kind: "completed"}}, nil)

	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("send")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := requestOffloadedNames(requests[1]); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("second request offloaded %v", got)
	}
	events := s.SnapshotEvents(0, -1)
	if got := replacements(events); len(got) != 0 {
		t.Fatalf("surface replacements = %v", got)
	}
	found := decisions(events)
	if len(found) != 1 || len(found[0].Targets) != 1 || found[0].Targets[0].Seq != result.Seq ||
		!slices.Equal(found[0].Targets[0].ImageIndexes, []int{0}) {
		t.Fatalf("decisions = %+v", found)
	}
	if len(delegated) != 0 {
		t.Fatalf("delegated failures = %v", delegated)
	}
	durable, ok := s.EventAt(result.Seq)
	if !ok {
		t.Fatal("tool result missing from the log")
	}
	message, err := session.DecodeData[session.ToolResultData](durable)
	if err != nil {
		t.Fatal(err)
	}
	derived, err := s.DeriveEventMessage(durable)
	if err != nil {
		t.Fatal(err)
	}
	if derived == nil || !reflect.DeepEqual(derived.Source, message.Message.Source) {
		t.Fatalf("derived source = %+v, durable source = %+v", derived, message.Message.Source)
	}
}

// TestAdvancesAcrossConsecutiveFailuresAtTheLoop is DSH's `advances across
// consecutive failures and preserves the first request snapshot`: each retry
// offloads one more image in original request order without rewriting the
// surface.
func TestAdvancesAcrossConsecutiveFailuresAtTheLoop(t *testing.T) {
	_, adapter, harness := offloadBench(t,
		agentlooptestkit.ThrowEntry(loopOffloadRequired(1)),
		agentlooptestkit.ThrowEntry(loopOffloadRequired(1)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("sent")),
	)
	agent := runAgent(t, harness, "offload-repeat", namedImage("first"), namedImage("second"), namedImage("third"))

	requests := adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	want := [][]string{{}, {"first"}, {"first", "second"}}
	for index, request := range requests {
		if got := requestOffloadedNames(request); !slices.Equal(got, want[index]) {
			t.Fatalf("request %d offloaded %v, want %v", index, got, want[index])
		}
	}
	found := decisions(agent.Session().SnapshotEvents(0, -1))
	if len(found) != 2 || !slices.Equal(found[0].Targets[0].ImageIndexes, []int{0}) ||
		!slices.Equal(found[1].Targets[0].ImageIndexes, []int{1}) {
		t.Fatalf("decisions = %+v", found)
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 0 {
		t.Fatalf("replace generation = %d", generation)
	}
	if generation := agent.Session().Surface().ContentGeneration(); generation != 2 {
		t.Fatalf("content generation = %d", generation)
	}
}

// mustAppend appends one fixture event, failing the test on rejection.
func mustAppend(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}
