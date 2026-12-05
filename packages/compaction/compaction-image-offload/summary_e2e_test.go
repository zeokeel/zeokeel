// Port of the `summary image offload` suite of DSH
// packages/compaction/compaction-image-offload/tests/image-offload.spec.ts.
//
// These journeys drive compaction-basic's real manual-compaction transaction:
// the summarization request itself is rejected for exceeding the route's image
// budget, the `compaction/summary-error` listener records the durable omission,
// and the summarizer is retried against the offloaded history.
//
// Only the model is scripted; the plugins, the loop, the session log,
// compaction-basic's transaction and the image projections are real.

package compactionimageoffload_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	compactionbasic "github.com/zeokeel/zeokeel/packages/compaction/compaction-basic"
	offload "github.com/zeokeel/zeokeel/packages/compaction/compaction-image-offload"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// summaryAdapter is the scripted adapter plus DSH's `serializeSummary` hook:
// when a summarization request is dispatched it projects the already-offloaded
// placeholders and requires the request images to fit a tight inline budget, so
// the same deterministic `IMAGE_OFFLOAD_REQUIRED` failure a real DeepSeek
// adapter produces comes out of the real budget arithmetic.
type summaryAdapter struct {
	*agentlooptestkit.MockAdapter
	// budget, when set, applies to every summarization request.
	budget *llm.LlmImageRequestBudget

	mu       sync.Mutex
	recorded []*llm.GenerateOptions
}

// Stream records the request and applies the summary image budget before
// playing the script.
func (a *summaryAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.recorded = append(a.recorded, options)
	a.mu.Unlock()
	if a.budget != nil && options.Purpose == compactionbasic.LlmRequestPurposeCompaction {
		projected := llm.ProjectOffloadedImages(options.Messages, func(ref llm.ImageAttachmentRef) string {
			return llm.OffloadedImageText(ref, nil)
		})
		versions := map[llm.AttachmentID]llm.RequestImageAttachment{}
		for _, ref := range llm.UniqueRequestImageRefs(projected) {
			versions[ref.AttachmentID] = llm.RequestImageAttachment{Attachment: ref, Bytes: int(ref.Bytes)}
		}
		if failure := llm.RequestImageBudgetFailure(projected, versions, *a.budget,
			"summary request images exceed the route budget"); failure != nil {
			err := llm.LlmErrorFromFailure(*failure, nil)
			return func(yield func(llm.StreamChunk, error) bool) {
				yield(llm.StreamChunk{}, err)
			}
		}
	}
	return a.MockAdapter.Stream(options)
}

// PrepareCall keeps the prepare hook and returns this wrapper's stream (the
// embedded PrepareCall would return the bare MockAdapter's).
func (a *summaryAdapter) PrepareCall(c context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	if a.BeforePrepare != nil {
		a.BeforePrepare()
	}
	info, err := a.ResolveModel(c, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.Stream}, nil
}

// Requests returns every recorded request, oldest first.
func (a *summaryAdapter) Requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.recorded...)
}

// summaryBench is the real stack around both compaction plugins.
type summaryBench struct {
	root      cordis.Context
	adapter   *summaryAdapter
	harness   *agentlooptestkit.Harness
	engine    compaction.CompactionEngine
	lastAgent coreagent.Agent
}

// bootSummaryBench mounts the dependencies, image-offload, the token meter,
// compaction-basic and the real loop, in that order.
func bootSummaryBench(t *testing.T, entries ...agentlooptestkit.ScriptEntry) *summaryBench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	mountSummaryPlugin(t, root, &offload.Plugin{}, nil)
	mountSummaryPlugin(t, root, tokenmeter.Plugin{}, nil)
	mountSummaryPlugin(t, root, &compactionbasic.Plugin{}, map[string]any{
		"auto": false, "summarizationProvider": "mock", "summarizationModel": "summary",
		"headroomTokens": 0, "maxTokens": 8192,
	})
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &summaryAdapter{MockAdapter: agentlooptestkit.NewMockAdapter(entries...)}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	engine, ok := cordis.Get(root, compaction.Key)
	if !ok || engine == nil {
		t.Fatal("ctx.compaction is missing")
	}
	return &summaryBench{root: root, adapter: adapter, harness: harness, engine: engine}
}

// mountSummaryPlugin activates one plugin.
func mountSummaryPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
}

// create makes one real agent on the mock route.
func (b *summaryBench) create(t *testing.T, id string) coreagent.Agent {
	t.Helper()
	agent, err := b.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.lastAgent = agent
	return agent
}

// manualAgent is command-compact's view of a live agent.
func manualAgent(agent coreagent.Agent) compaction.ManualCompactAgentContext {
	options := compaction.CompactionAgentOptions{}
	if live := agent.Options(); live != nil {
		options.Provider, options.Model = live.Provider, live.Model
	}
	return compaction.ManualCompactAgentContext{
		CompactionAgentContext: compaction.CompactionAgentContext{Session: agent.Session(), Options: options},
		RunMaintenance:         agent.RunMaintenance,
	}
}

// seedImages drives one real turn whose user message carries the named images,
// returning the user/assistant surface span it produced.
func seedImages(t *testing.T, agent coreagent.Agent, names ...string) (start, end session.SessionSeq) {
	t.Helper()
	content := []llm.ContentBlock{llm.TextBlock(strings.Repeat("conversation details ", 400))}
	for _, name := range names {
		content = append(content, summaryNamedImage(name))
	}
	if err := agent.Followup(llm.CreateUserMessage(content, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitSummaryIdle(t, agent)
	nodes := agent.Session().Surface().Nodes()
	return nodes[len(nodes)-2], nodes[len(nodes)-1]
}

// waitSummaryIdle waits for quiescence.
func waitSummaryIdle(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(c); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

// summaryRequests are the adapter's recorded compaction requests.
func (b *summaryBench) summaryRequests() []*llm.GenerateOptions {
	out := []*llm.GenerateOptions{}
	for _, request := range b.adapter.Requests() {
		if request.Purpose == compactionbasic.LlmRequestPurposeCompaction {
			out = append(out, request)
		}
	}
	return out
}

// eventIndex finds the first index of one event type.
func eventIndex(t *testing.T, events []session.SessionEvent, eventType string) int {
	t.Helper()
	for index, event := range events {
		if event.Type == eventType {
			return index
		}
	}
	t.Fatalf("no %s event in the session log", eventType)
	return -1
}

// TestRecoversRealSummaryImagePreparationWithATighterBudget is DSH's `recovers
// real summary image preparation with a tighter budget and fresh pricing`.
func TestRecoversRealSummaryImagePreparationWithATighterBudget(t *testing.T) {
	bench := bootSummaryBench(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
	)
	maxBytes, byteQuantum := int64(1), int64(1)
	bench.adapter.budget = &llm.LlmImageRequestBudget{
		Representation: "base64", MaxBytes: &maxBytes, ByteQuantum: &byteQuantum,
	}
	agent := bench.create(t, "summary-offload")
	spanStart, _ := seedImages(t, agent, "first", "second")

	result, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		t.Fatal("summary image offload did not compact")
	}
	requests := bench.adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := summaryOffloadedNames(requests[0]); len(got) != 0 {
		t.Fatalf("the conversation request offloaded %v", got)
	}
	if got := summaryOffloadedNames(requests[1]); len(got) != 0 {
		t.Fatalf("the first summary request offloaded %v", got)
	}
	// The retried summary sees both omissions and reaches the model.
	if got := summaryOffloadedNames(requests[2]); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("the retried summary offloaded %v", got)
	}
	for _, request := range bench.summaryRequests() {
		if request.Model != "summary" {
			t.Fatalf("summary model = %q", request.Model)
		}
	}
	events := agent.Session().Events()
	types := []string{}
	for _, event := range events {
		types = append(types, event.Type)
	}
	if countOf(types, compaction.EventStart) != 1 || countOf(types, compaction.EventEnd) != 1 {
		t.Fatalf("bracket = %v", types)
	}
	found := summaryDecisions(events)
	if len(found) != 1 {
		t.Fatalf("decisions = %d", len(found))
	}
	if len(found[0].Targets) != 1 || found[0].Targets[0].Seq != spanStart ||
		!slices.Equal(found[0].Targets[0].ImageIndexes, []int{0, 1}) {
		t.Fatalf("decision targets = %+v", found[0].Targets)
	}
	decisionIndex := eventIndex(t, events, offload.EventImageOffload)
	if decisionIndex > eventIndex(t, events, compaction.EventSummary) {
		t.Fatal("the decision landed after the summary")
	}
	// The durable message keeps its images; only the projection omits them.
	original, ok := agent.Session().EventAt(spanStart)
	if !ok || original.Type != session.EventUserMessage {
		t.Fatalf("original node = %+v", original)
	}
	durable, err := session.DecodeData[llm.Message](original)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range durable.Content {
		if block.Offloaded {
			t.Fatalf("durable message mutated: %+v", durable.Content)
		}
	}
	if countOf(types, "compaction/prune") != 0 {
		t.Fatalf("prune events = %v", types)
	}
	if countOf(types, "llm/retry") != 0 {
		t.Fatalf("retry events = %v", types)
	}
}

// TestOffloadsOnlyTheSelectedSummarySpanAndStopsAfterExhaustion is DSH's
// `offloads only the selected summary span and stops after exhausting its
// images`.
func TestOffloadsOnlyTheSelectedSummarySpanAndStopsAfterExhaustion(t *testing.T) {
	bench := bootSummaryBench(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("before")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("selected")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("after")),
		agentlooptestkit.ThrowEntry(summaryOffloadRequired(1)),
		agentlooptestkit.ThrowEntry(summaryOffloadRequired(1)),
		agentlooptestkit.ThrowEntry(summaryOffloadRequired(1)),
	)
	agent := bench.create(t, "summary-offload-span")
	seedImages(t, agent, "outside-before")
	start, end := seedImages(t, agent, "first", "second")
	seedImages(t, agent, "outside-after")
	appendEventForTest(t, agent.Session(), session.EventTurnStart, session.TurnStartData{Turn: 4}, nil)

	_, err := bench.engine.CompactRegion(start, end, compaction.CompactionAgentContext{Session: agent.Session()}, context.Background())
	var llmError *llm.LlmError
	if !errors.As(err, &llmError) || llmError.Failure.Code != llm.ImageOffloadRequiredCode {
		t.Fatalf("exhaustion error = %v", err)
	}
	summaries := bench.summaryRequests()
	if len(summaries) != 3 {
		t.Fatalf("summary requests = %d", len(summaries))
	}
	got := []string{}
	for _, request := range summaries {
		got = append(got, strings.Join(summaryOffloadedNames(request), ","))
	}
	if !slices.Equal(got, []string{"", "first", "first,second"}) {
		t.Fatalf("progressively offloaded = %v", got)
	}
	found := summaryDecisions(agent.Session().Events())
	if len(found) != 2 {
		t.Fatalf("decisions = %+v", found)
	}
	want := [][]int{{0}, {1}}
	for index := range found {
		if len(found[index].Targets) != 1 || found[index].Targets[0].Seq != start ||
			!slices.Equal(found[index].Targets[0].ImageIndexes, want[index]) {
			t.Fatalf("decision %d = %+v", index, found[index].Targets)
		}
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 0 {
		t.Fatalf("replace generation = %d", generation)
	}
	events := agent.Session().Events()
	last := events[len(events)-1]
	if last.Type != compaction.EventEnd {
		t.Fatalf("last event = %s", last.Type)
	}
	endData, err := session.DecodeData[compaction.EndData](last)
	if err != nil {
		t.Fatal(err)
	}
	if endData.Error == nil || *endData.Error == "" {
		t.Fatal("the failed attempt was not recorded")
	}
}

// TestPreservesOmissionWhenASubsequentSummaryFailureIsTerminal is DSH's
// `preserves omission when a subsequent summary failure is terminal`.
func TestPreservesOmissionWhenASubsequentSummaryFailureIsTerminal(t *testing.T) {
	bench := bootSummaryBench(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
		agentlooptestkit.ThrowEntry(summaryOffloadRequired(1)),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("provider outage", "SERVER", nil)),
	)
	agent := bench.create(t, "summary-offload-terminal")
	seedImages(t, agent, "first")

	_, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	manual, ok := compaction.AsManualCompactionError(err)
	if !ok || manual.Code != compaction.ErrSummary {
		t.Fatalf("terminal failure = %v", err)
	}
	var cause *llm.LlmError
	if !errors.As(manual.Cause, &cause) || cause.Failure.Code != "SERVER" {
		t.Fatalf("cause = %v", manual.Cause)
	}
	if got := len(bench.adapter.Requests()); got != 3 {
		t.Fatalf("requests = %d", got)
	}
	if got := summaryDecisions(agent.Session().Events()); len(got) != 1 {
		t.Fatalf("decisions = %d", len(got))
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 0 {
		t.Fatalf("replace generation = %d", generation)
	}
}

// TestDoesNotRecordADecisionAfterCancellationDuringAFailedSummary is DSH's
// `does not record a decision after cancellation during a failed summary`.
func TestDoesNotRecordADecisionAfterCancellationDuringAFailedSummary(t *testing.T) {
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	reason := errors.New("cancel summary")
	bench := bootSummaryBench(t)
	bench.adapter.MockAdapter = agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
		agentlooptestkit.ScriptEntry{Compute: func(*llm.GenerateOptions) []llm.StreamChunk {
			cancel(reason)
			return nil
		}, Err: summaryOffloadRequired(1)},
	)
	agent := bench.create(t, "summary-offload-cancel")
	seedImages(t, agent, "first")

	_, err := bench.engine.CompactNow(manualAgent(agent), signal, "")
	if !errors.Is(err, reason) {
		t.Fatalf("cancellation = %v", err)
	}
	if got := len(bench.adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	if got := summaryDecisions(agent.Session().Events()); len(got) != 0 {
		t.Fatalf("decisions = %+v", got)
	}
}

// TestDoesNotRetryWhenCancellationFollowsADurableOmission is DSH's `does not
// retry when cancellation follows a durable omission`.
func TestDoesNotRetryWhenCancellationFollowsADurableOmission(t *testing.T) {
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	reason := errors.New("cancel after offload")
	bench := bootSummaryBench(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
		agentlooptestkit.ThrowEntry(summaryOffloadRequired(1)),
	)
	agent := bench.create(t, "summary-offload-cancel-after")
	seedImages(t, agent, "first")
	if _, err := session.OnEvent(bench.root, func(subject *session.Session, event session.SessionEvent) {
		if subject == agent.Session() && event.Type == offload.EventImageOffload {
			cancel(reason)
		}
	}); err != nil {
		t.Fatal(err)
	}

	_, err := bench.engine.CompactNow(manualAgent(agent), signal, "")
	if !errors.Is(err, reason) {
		t.Fatalf("cancellation = %v", err)
	}
	if got := len(bench.adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	if got := summaryDecisions(agent.Session().Events()); len(got) != 1 {
		t.Fatalf("decisions = %d", len(got))
	}
}

// TestRejectsAConcurrentlyChangedSelectionBeforeRecordingOmission is DSH's
// `rejects a concurrently changed selection before recording omission`.
func TestRejectsAConcurrentlyChangedSelectionBeforeRecordingOmission(t *testing.T) {
	bench := bootSummaryBench(t)
	var (
		start session.SessionSeq
		end   session.SessionSeq
	)
	var once sync.Once
	bench.adapter.MockAdapter = agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
		agentlooptestkit.ScriptEntry{Compute: func(*llm.GenerateOptions) []llm.StreamChunk {
			once.Do(func() {
				appendEventForTest(t, bench.lastAgent.Session(), session.EventUserMessage,
					llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("replacement")}, llm.MessageSource{Kind: llm.SourceUser}),
					&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(start, end), SourceEventSeqs: []session.SessionSeq{start, end}})
			})
			return nil
		}, Err: summaryOffloadRequired(1)},
	)
	agent := bench.create(t, "summary-offload-changed")
	bench.lastAgent = agent
	start, end = seedImages(t, agent, "first")

	_, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	manual, ok := compaction.AsManualCompactionError(err)
	if !ok || manual.Code != compaction.ErrChanged {
		t.Fatalf("concurrent replacement = %v", err)
	}
	if got := summaryDecisions(agent.Session().Events()); len(got) != 0 {
		t.Fatalf("decisions = %+v", got)
	}
}

// appendEventForTest appends one fixture event to a live session.
func appendEventForTest(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}

// countOf counts one event type.
func countOf(types []string, eventType string) int {
	total := 0
	for _, candidate := range types {
		if candidate == eventType {
			total++
		}
	}
	return total
}

// summaryNamedImage is DSH's `image(name)` content block.
func summaryNamedImage(name string) llm.ContentBlock {
	label := name
	ref := llm.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		MediaType:    "image/png", Bytes: 1, Width: 1, Height: 1, Name: &label,
	}
	return llm.ImageBlock(ref)
}

// summaryOffloadRequired is DSH's `offloadRequired(n)`.
func summaryOffloadRequired(count int) error {
	images := count
	return llm.NewLlmError("request images exceed the route budget", llm.ImageOffloadRequiredCode,
		&llm.LlmErrorOptions{OffloadImages: &images})
}

// summaryOffloadedNames lists the offloaded image names of one request.
func summaryOffloadedNames(options *llm.GenerateOptions) []string {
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

// summaryDecisions are the durable `image/offload` decisions.
func summaryDecisions(events []session.SessionEvent) []offload.ImageOffloadData {
	out := []offload.ImageOffloadData{}
	for _, event := range events {
		if event.Type != offload.EventImageOffload {
			continue
		}
		data, err := session.DecodeData[offload.ImageOffloadData](event)
		if err != nil {
			panic(err)
		}
		out = append(out, data)
	}
	return out
}
