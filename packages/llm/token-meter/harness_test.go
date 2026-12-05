// Shared fixtures for the token-meter ports of DSH
// packages/llm/token-meter/tests/*.spec.ts.

package tokenmeter

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// harness is the DSH `new Context(); await ctx.plugin(SessionStore);
// await ctx.plugin(SessionProjectionRegistry); await ctx.plugin(TokenMeter)`
// fixture with one freshly created session.
type harness struct {
	ctx     cordis.Context
	meter   *TokenMeter
	store   *session.SessionStore
	reg     *sp.SessionProjectionRegistry
	session *session.Session
}

// newHarness mounts the session store, the projection registry and the meter.
func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(sp.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	store, ok := ctx.Get(session.Key)
	if !ok {
		t.Fatal("sessions service missing")
	}
	registry, ok := ctx.Get(sp.Key)
	if !ok {
		t.Fatal("sessionProjections service missing")
	}
	meter, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("tokenMeter service missing")
	}
	s, err := store.Create(ctx, "harness", nil)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{ctx: ctx, meter: meter, store: store, reg: registry, session: s}
}

// detached creates a store-less session the way DSH `Session.create` does.
func detached(t *testing.T, id string, seed []session.SessionEvent) *session.Session {
	t.Helper()
	s, err := session.NewSession(session.SessionID(id), seed, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// eq compares two values for deep equality.
func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func mustAppend(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}

// header builds a canonical envelope for one mock route.
func header(provider, model string) session.EpochHeader {
	return session.CanonicalHeader(session.EpochHeader{Config: llm.LlmCallConfig{Provider: provider, Model: model}})
}

// textMessage builds a user or assistant text message.
func textMessage(text, role string) llm.Message {
	if role == llm.RoleAssistant {
		return llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text)},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	}
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "user"})
}

// appendHeader logs one request/header snapshot.
func appendHeader(t *testing.T, s *session.Session, value session.EpochHeader) {
	t.Helper()
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{Header: value, Reason: session.HeaderInitial}, nil)
}

// appendSystem appends the rendered system prompt as a surface node.
func appendSystem(t *testing.T, s *session.Session, text string) session.SessionSeq {
	t.Helper()
	event := mustAppend(t, s, session.EventSystemMessage, session.SystemMessageData{
		Turn: 1, Step: 1, Message: llm.CreateSystemMessage(text),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	return event.Seq
}

// replaceSystem replaces one system node in place.
func replaceSystem(t *testing.T, s *session.Session, node session.SessionSeq, text string) session.SessionSeq {
	t.Helper()
	event := mustAppend(t, s, session.EventSystemMessage, session.SystemMessageData{
		Turn: 1, Step: 1, Message: llm.CreateSystemMessage(text),
	}, &session.SurfaceIntent{SurfaceOp: session.ReplaceOp(node, node), SourceEventSeqs: []session.SessionSeq{node}})
	return event.Seq
}

// appendUser appends one model-visible user message.
func appendUser(t *testing.T, s *session.Session, text string) session.SessionSeq {
	t.Helper()
	event := mustAppend(t, s, session.EventUserMessage, textMessage(text, llm.RoleUser), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	return event.Seq
}

// replaceUser replaces one surface node with a `test`-source user message.
func replaceUser(t *testing.T, s *session.Session, node session.SessionSeq, text string) session.SessionSeq {
	t.Helper()
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "test"})
	event := mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(node, node), SourceEventSeqs: []session.SessionSeq{node},
	})
	return event.Seq
}

// chunkStream builds a durable raw-chunk stream (one record per chunk).
func chunkStream(chunks ...llm.StreamChunk) []llm.AssistantStreamRecord {
	records := make([]llm.AssistantStreamRecord, 0, len(chunks))
	for index, chunk := range chunks {
		value := chunk
		records = append(records, llm.AssistantStreamRecord{Type: llm.RecordChunk, Time: int64(index), Chunk: &value})
	}
	return records
}

// successfulCallOptions mirrors the DSH appendSuccessfulCall options.
type successfulCallOptions struct {
	Turn         int
	Step         int
	ProviderText string
	DurableText  string
	Usage        *llm.TokenUsage
	// AllowEmpty keeps an explicitly empty provider/durable text instead of
	// defaulting to the DSH sample text.
	AllowEmpty bool
}

// appendSuccessfulCall logs step/start, a request header, one assistant
// message with its provider stream and optional usage, and step/end.
func appendSuccessfulCall(t *testing.T, s *session.Session, value session.EpochHeader, options successfulCallOptions) session.SessionSeq {
	t.Helper()
	turn, step := options.Turn, options.Step
	if turn == 0 {
		turn = 1
	}
	if step == 0 {
		step = 1
	}
	providerText := options.ProviderText
	if !options.AllowEmpty && providerText == "" && options.DurableText == "" && options.Usage == nil {
		providerText = "provider answer"
	}
	durableText := options.DurableText
	if durableText == "" {
		durableText = providerText
	}
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: turn, Step: step}, nil)
	appendHeader(t, s, value)
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, providerText),
		llm.BlockEndChunk(0, llm.TextBlock(providerText)),
	}
	if options.Usage != nil {
		chunks = append(chunks, llm.UsageChunk(*options.Usage))
	}
	chunks = append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil))
	content := []llm.ContentBlock{}
	if durableText != "" {
		content = append(content, llm.TextBlock(durableText))
	}
	message := llm.CreateAssistantMessage(content,
		llm.AssistantProviderMetadata{Provider: value.Config.Provider, Model: value.Config.Model})
	event := mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: turn, Step: step, Stream: chunkStream(chunks...), Message: message, Usage: options.Usage,
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: step}, nil)
	return event.Seq
}

// appendSummaryMeter meters one upcoming replacement the way
// compaction-basic does: price the replaced span from the measurement
// service's own nodes and log the shadow-price event directly before it.
func appendSummaryMeter(t *testing.T, h *harness, start, end session.SessionSeq) session.SessionEvent {
	t.Helper()
	measurement, err := h.meter.Measure(h.session, nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes := measurement.Nodes
	startIdx, endIdx := -1, -1
	var shadowed []session.SessionSeq
	total := 0
	for index, node := range nodes {
		if node.Seq == start {
			startIdx = index
		}
		if node.Seq == end {
			endIdx = index
		}
	}
	if startIdx < 0 || endIdx < startIdx {
		t.Fatalf("summary range %d-%d is not on the surface", start, end)
	}
	for _, node := range nodes[startIdx : endIdx+1] {
		shadowed = append(shadowed, node.Seq)
		total += node.Tokens
	}
	return mustAppend(t, h.session, compaction.EventSummary, compaction.SummaryData{
		CompactionID:       compaction.CompactionId("test-summary"),
		Summary:            []llm.ContentBlock{llm.TextBlock("summary")},
		ShadowedRange:      compaction.ShadowedRange{Start: start, End: end},
		ShadowedSeqs:       shadowed,
		ShadowedTokenCount: float64(total),
		Provider:           "mock",
		Model:              "mock",
	}, nil)
}

// projectedTokenUsage reads the tokenUsage view from a snapshot.
func projectedTokenUsage(t *testing.T, h *harness, s *session.Session) TokenUsageProjection {
	t.Helper()
	snapshot, err := h.reg.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := snapshot.Values[KeyTokenUsage]
	if !ok {
		t.Fatal("tokenUsage projection is not registered")
	}
	return value.(TokenUsageProjection)
}

// projectedPressure reads the contextPressure view from a snapshot.
func projectedPressure(t *testing.T, h *harness, s *session.Session) ContextPressureWire {
	t.Helper()
	snapshot, err := h.reg.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := snapshot.Values[KeyContextPressure]
	if !ok {
		t.Fatal("contextPressure projection is not registered")
	}
	return value.(ContextPressureWire)
}

// projectedBreakdown reads the contextBreakdown view from a snapshot.
func projectedBreakdown(t *testing.T, h *harness, s *session.Session) ContextBreakdownProjection {
	t.Helper()
	snapshot, err := h.reg.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := snapshot.Values[KeyContextBreakdown]
	if !ok {
		t.Fatal("contextBreakdown projection is not registered")
	}
	return value.(ContextBreakdownProjection)
}

// usage builds provider usage with the DSH test defaults.
func usage(overrides func(*llm.TokenUsage)) llm.TokenUsage {
	value := llm.TokenUsage{InputTokens: 100, OutputTokens: 20}
	total := 120
	value.TotalTokens = &total
	if overrides != nil {
		overrides(&value)
	}
	return value
}

func intp(value int) *int { return &value }

// jsonOf renders a value as JSON for shape assertions.
func jsonOf(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// surfaceTotal is the sum of the node prices (the parity invariant every
// measurement asserts).
func surfaceTotal(measurement TokenMeasurement) int {
	total := 0
	for _, node := range measurement.Nodes {
		total += node.Tokens
	}
	return total
}

// noFail aborts on a measure error.
func mustMeasure(t *testing.T, meter *TokenMeter, s *session.Session, requestHeader *session.EpochHeader) TokenMeasurement {
	t.Helper()
	measurement, err := meter.Measure(s, requestHeader)
	if err != nil {
		t.Fatal(err)
	}
	return measurement
}

// newTestContext creates a bare Cordis root (DSH `new Context()`).
func newTestContext(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	return ctx
}

// mustPlugin mounts one plugin and returns its fiber.
func mustPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, nil)
	if err != nil {
		t.Fatalf("mount plugin: %v", err)
	}
	return fiber
}

// mustPluginStore mounts the session store and returns it.
func mustPluginStore(t *testing.T, ctx cordis.Context) *session.SessionStore {
	t.Helper()
	mustPlugin(t, ctx, session.Plugin{})
	store, ok := ctx.Get(session.Key)
	if !ok {
		t.Fatal("sessions service missing")
	}
	return store
}

// expectRepeatedFailure asserts that Measure fails with the same message twice
// (DSH's expectRepeatedFailure).
func expectRepeatedFailure(t *testing.T, meter *TokenMeter, s *session.Session, fragment string) {
	t.Helper()
	for attempt := 0; attempt < 2; attempt++ {
		_, err := meter.Measure(s, nil)
		if err == nil {
			t.Fatalf("attempt %d: measure succeeded, want %q", attempt, fragment)
		}
		if !strings.Contains(err.Error(), fragment) {
			t.Fatalf("attempt %d: error %q does not contain %q", attempt, err, fragment)
		}
	}
}

// eventValue builds one raw session event from its JSON envelope.
func eventValue(t *testing.T, envelope string) session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(envelope))
	if err != nil {
		t.Fatal(err)
	}
	event, err := session.EventFromValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

// imageRef builds one durable image reference for the route-pricing cases.
func imageRef(name string) llm.ImageAttachmentRef {
	padded := name
	for len(padded) < 8 {
		padded += "0"
	}
	display := name
	return llm.ImageAttachmentRef{
		AttachmentID: llm.AttachmentID("sha256:" + padded),
		MediaType:    llm.ImagePNG,
		Bytes:        2048,
		Width:        800,
		Height:       800,
		Name:         &display,
	}
}

// fileRef builds one durable file reference (the DSH 2.4 GB archive sample).
func fileRef(name string) llm.FileAttachmentRef {
	return llm.FileAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + strings.Repeat("ab", 32)), Name: name, Bytes: 2447000000}
}

// imageMessage builds a user message with one text block and one image block.
func imageMessage(name, text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text), llm.ImageBlock(imageRef(name))}, llm.MessageSource{Kind: "user"})
}

// detachedWith creates a store-less session with explicit message projections.
func detachedWith(t *testing.T, id string, seed []session.SessionEvent, projections []*session.SessionMessageProjection) *session.Session {
	t.Helper()
	s, err := session.NewSession(session.SessionID(id), seed, nil, nil, projections)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// seeded creates a store-less session from raw event envelopes.
func seeded(t *testing.T, id string, envelopes ...string) *session.Session {
	t.Helper()
	events := make([]session.SessionEvent, len(envelopes))
	for index, envelope := range envelopes {
		events[index] = eventValue(t, envelope)
	}
	s, err := session.NewSession(session.SessionID(id), events, nil, nil, nil)
	if err != nil {
		t.Fatalf("seed session %s: %v", id, err)
	}
	return s
}

// seededHarness mounts the store, registry and meter and creates one session
// from raw event envelopes.
func seededHarness(t *testing.T, id string, envelopes ...string) (*harness, *session.Session) {
	t.Helper()
	ctx := newTestContext(t)
	store := mustPluginStore(t, ctx)
	mustPlugin(t, ctx, sp.Plugin{})
	mustPlugin(t, ctx, Plugin{})
	meter, _ := ctx.Get(Key)
	registry, _ := ctx.Get(sp.Key)
	seed := make([]session.SessionEvent, len(envelopes))
	for index, envelope := range envelopes {
		seed[index] = eventValue(t, envelope)
	}
	s, err := store.Create(ctx, session.SessionID(id), &session.CreateSessionOptions{Seed: seed})
	if err != nil {
		t.Fatalf("seed session %s: %v", id, err)
	}
	return &harness{ctx: ctx, meter: meter, store: store, reg: registry, session: s}, s
}

// appendRaw appends one raw event envelope to a session.
func appendRaw(t *testing.T, s *session.Session, envelope string) {
	t.Helper()
	event := eventValue(t, envelope)
	_, err := s.Append(event.Type, event.Data, &session.SurfaceIntent{SurfaceOp: session.AppendOp, SourceEventSeqs: event.SourceEventSeqs})
	if err != nil {
		t.Fatalf("raw append: %v", err)
	}
}
