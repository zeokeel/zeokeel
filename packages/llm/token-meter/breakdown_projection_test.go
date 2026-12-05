// Port of DSH packages/llm/token-meter/tests/context-breakdown-projection.spec.ts
// (the projection suite; the shared-estimator suite lives in estimate_test.go).

package tokenmeter

import (
	"strconv"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// configHeader is the sample envelope config used by the breakdown spec.
func configHeader() session.EpochHeader {
	return session.CanonicalHeader(session.EpochHeader{
		Config: llm.LlmCallConfig{Provider: "test", Model: "test-model"}, Tools: []llm.ToolSchema{bashTool()},
	})
}

func TestBreakdownServesZerosForAnEmptyLog(t *testing.T) {
	h := newHarness(t)
	eq(t, projectedBreakdown(t, h, h.session), ContextBreakdownProjection{})
}

func TestBreakdownPricesTheSystemNodeAndNewestEnvelopeLastWins(t *testing.T) {
	h := newHarness(t)
	s := h.session
	systemNode := appendSystem(t, s, "You are terse.")
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{Header: configHeader(), Reason: session.HeaderInitial}, nil)
	// 'You are terse.' prices to 8 (4 text + 4 role).
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{
		SystemTokens: 8, ToolsTokens: EstimateToolsTokens(ptr(configHeader())),
	})

	changed := []string{}
	if _, err := h.reg.OnChanged(h.ctx, func(_ *session.Session, key sp.ProjectionKey, _ any, _ session.SessionSeq) {
		changed = append(changed, key)
	}); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{Header: configHeader(), Reason: session.HeaderChange}, nil)
	mustAppend(t, s, "session/end-seed", map[string]any{}, nil)
	eq(t, containsText(changed, KeyContextBreakdown), false)

	// A tool-less envelope prices the tools figure back to zero.
	bare := session.CanonicalHeader(session.EpochHeader{Config: llm.LlmCallConfig{Provider: "test", Model: "test-model"}})
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{Header: bare, Reason: session.HeaderChange}, nil)
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{SystemTokens: 8})

	longer := "You are terse and answer in one line."
	followed := replaceSystem(t, s, systemNode, longer)
	eq(t, projectedBreakdown(t, h, s).SystemTokens, ceilDiv4(utf16Len(longer))+4)
	replaceSystem(t, s, followed, "")
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{})
}

func TestBreakdownKeepsSystemOutOfTheMessageFigure(t *testing.T) {
	h := newHarness(t)
	s := h.session
	systemNode := appendSystem(t, s, "You are terse.")
	appendUser(t, s, "abcd")
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{SystemTokens: 8, MessageTokens: 9})
	verbose := "You are verbose and thorough."
	replaceSystem(t, s, systemNode, verbose)
	projection := projectedBreakdown(t, h, s)
	eq(t, projection.SystemTokens, ceilDiv4(utf16Len(verbose))+4)
	eq(t, projection.MessageTokens, 9)
	// The service prices the same system node identically, so the two figures
	// partition its surface total.
	eq(t, projection.SystemTokens+projection.MessageTokens, mustMeasure(t, h.meter, s, nil).SurfaceTokens)
}

func TestBreakdownCountsSystemAdditionsSeparatelyAcrossCompaction(t *testing.T) {
	h := newHarness(t)
	s := h.session
	agree := func() ContextBreakdownProjection {
		projection := projectedBreakdown(t, h, s)
		eq(t, projection.SystemTokens+projection.MessageTokens, mustMeasure(t, h.meter, s, nil).SurfaceTokens)
		return projection
	}
	appendSystem(t, s, "You are terse.")
	question := appendUser(t, s, "abcd")
	first := agree()
	eq(t, first, ContextBreakdownProjection{SystemTokens: 8, MessageTokens: 9})

	verbose := "You are verbose and thorough."
	superseded := appendSystem(t, s, verbose)
	second := agree()
	eq(t, second, ContextBreakdownProjection{SystemTokens: 8 + ceilDiv4(utf16Len(verbose)) + 4, MessageTokens: 9})
	followUp := appendUser(t, s, "efgh")
	mustSystem := "You are terse once more."
	appendSystem(t, s, mustSystem)
	third := agree()
	eq(t, third, ContextBreakdownProjection{
		SystemTokens:  8 + ceilDiv4(utf16Len(verbose)) + 4 + ceilDiv4(utf16Len(mustSystem)) + 4,
		MessageTokens: 18,
	})

	appendSummaryMeter(t, h, question, followUp)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "test"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(question, followUp), SourceEventSeqs: []session.SessionSeq{question, superseded, followUp},
	})
	eq(t, agree().MessageTokens, EstimateMessage(summary))
}

func TestBreakdownRestoresTheSurvivingHeadWhenCompactionRemovesTheNewestPrompt(t *testing.T) {
	h := newHarness(t)
	s := h.session
	appendSystem(t, s, "head")
	question := appendUser(t, s, "abcd")
	newest := appendSystem(t, s, strings4000())
	appendSummaryMeter(t, h, question, newest)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "user"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(question, newest), SourceEventSeqs: []session.SessionSeq{question, newest},
	})
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{SystemTokens: 5, MessageTokens: EstimateMessage(summary)})
	total := 0
	for _, node := range mustMeasure(t, h.meter, s, nil).Nodes {
		total += node.HeuristicTokens
	}
	projection := projectedBreakdown(t, h, s)
	eq(t, projection.SystemTokens+projection.MessageTokens, total)
}

func TestBreakdownSumsAppendsAndSkipsAnEmptyAssistantMessage(t *testing.T) {
	h := newHarness(t)
	s := h.session
	appendUser(t, s, "abcd")
	startStep(t, s, 1, 1)
	message := llm.CreateAssistantMessage(nil, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	empty := llm.TokenUsage{InputTokens: 9}
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Stream: chunkStream(), Message: message, Usage: &empty,
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	// 'abcd' prices to 9; the usage-only assistant message derives no
	// transcript entry and adds nothing.
	eq(t, projectedBreakdown(t, h, s).MessageTokens, 9)
}

func TestBreakdownShrinksWhenAMeteredReplacementCompacts(t *testing.T) {
	h := newHarness(t)
	s := h.session
	first := appendUser(t, s, "before compaction, a longer message")
	second := appendUser(t, s, "and a second entry")
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "test"})
	appendSummaryMeter(t, h, first, second)
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, second), SourceEventSeqs: []session.SessionSeq{first, second},
	})
	eq(t, projectedBreakdown(t, h, s).MessageTokens, EstimateMessage(summary))
}

func TestBreakdownKeepsTheMessageFigureEqualToTheServiceResult(t *testing.T) {
	h := newHarness(t)
	s := h.session
	agree := func() int {
		projection := projectedBreakdown(t, h, s)
		eq(t, projection.SystemTokens+projection.MessageTokens, mustMeasure(t, h.meter, s, nil).SurfaceTokens)
		return projection.MessageTokens
	}
	appendSystem(t, s, "You are terse.")
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{Header: configHeader(), Reason: session.HeaderInitial}, nil)
	eq(t, agree(), 0)

	question := appendUser(t, s, "a first question, long enough to price above zero")
	startStep(t, s, 1, 1)
	answer := appendAssistant(t, s, "a considered answer", llm.TokenUsage{InputTokens: 40, OutputTokens: 7}, 1, 1)
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	grown := agree()
	if grown <= 0 {
		t.Fatal("surface did not grow")
	}

	appendSummaryMeter(t, h, question, answer)
	// The armed shadow price must not move the published figure by itself.
	eq(t, agree(), grown)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "test"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(question, answer), SourceEventSeqs: []session.SessionSeq{question, answer},
	})
	if agree() >= grown {
		t.Fatal("compaction did not shrink the message figure")
	}
}

func TestBreakdownFoldsAnUnmeteredReplacementAtZero(t *testing.T) {
	h := newHarness(t)
	s := h.session
	first := appendUser(t, s, "first message")
	last := appendUser(t, s, "last message")
	state := ContextBreakdownProjectionDefinition.Init(s.Header(), 0)
	for _, event := range s.Events() {
		state = ContextBreakdownProjectionDefinition.Apply(state, event)
	}
	before := jsonOf(t, ContextBreakdownProjectionDefinition.Wire.View(state))
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "user"})
	replacement := mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, last), SourceEventSeqs: []session.SessionSeq{first, last},
	})
	// Bounded state cannot price a range without an adjacent shadow price.
	eq(t, jsonOf(t, ContextBreakdownProjectionDefinition.Wire.View(
		ContextBreakdownProjectionDefinition.Apply(state, replacement))), before)
	eq(t, jsonOf(t, ContextBreakdownProjectionDefinition.Wire.View(state)), before)
}

// TestBreakdownRejectsShadowPriceContradictions rewrites DSH's throw: a
// metered replacement whose armed claim names another range (or that puts a
// system message in place of a metered range) fails loud. The unit panics —
// the throw's Go form — so the live drive aborts (contained and logged by the
// session, exactly like DSH's contained `session/event` observers) and every
// snapshot()/checkpoint() read reports the same error.
func TestBreakdownRejectsShadowPriceContradictions(t *testing.T) {
	h := newHarness(t)
	s := h.session
	first := appendUser(t, s, "first message")
	last := appendUser(t, s, "last message")
	appendSummaryMeter(t, h, first, last)
	claimed := ContextBreakdownProjectionDefinition.Init(s.Header(), 0)
	for _, event := range s.Events() {
		claimed = ContextBreakdownProjectionDefinition.Apply(claimed, event)
	}
	armed := jsonOf(t, claimed)
	elsewhere := eventValue(t, `{"type":"user/message","seq":99,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},
		"data":{"id":"x","role":"user","content":[{"type":"text","text":"elsewhere"}],"source":{"kind":"user"}}}`)
	wantWrongRange := "context breakdown: replace at seq 99 over range 0-0 has no adjacent shadow price (armed claim covers " +
		strconv.FormatInt(int64(claimed.Claim.Start), 10) + "-" + strconv.FormatInt(int64(claimed.Claim.End), 10) + ")"
	func() {
		defer func() {
			recovered := recover()
			contradiction, ok := recovered.(*ShadowPriceContradiction)
			if !ok || contradiction.Message != wantWrongRange {
				t.Fatalf("recovered %v", recovered)
			}
		}()
		ContextBreakdownProjectionDefinition.Apply(claimed, elsewhere)
	}()
	asSystem := eventValue(t, `{"type":"system/message","seq":99,"time":0,"surfaceOp":{"op":"replace","startSeq":`+
		strconv.FormatInt(int64(claimed.Claim.Start), 10)+`,"endSeq":`+strconv.FormatInt(int64(claimed.Claim.End), 10)+`},
		"data":{"turn":1,"step":1,"message":{"id":"x","role":"system","content":[{"type":"text","text":"prompt"}],"source":{"kind":"system-prompt"}}}}`)
	func() {
		defer func() {
			recovered := recover()
			contradiction, ok := recovered.(*ShadowPriceContradiction)
			if !ok || contradiction.Message != "context breakdown: replace at seq 99 puts a system message in place of a metered range; its order among the surviving system prompts is unknown" {
				t.Fatalf("recovered %v", recovered)
			}
		}()
		ContextBreakdownProjectionDefinition.Apply(claimed, asSystem)
	}()
	// The armed state is untouched by a refused fold.
	eq(t, jsonOf(t, claimed), armed)
}

// TestContradictionIsContainedOnAppendAndReportedOnRead covers the two DSH
// surfaces of the throw: the committing append succeeds (the session contains
// observer failures) and the next snapshot()/checkpoint() read reports the
// error instead of publishing a drifted figure.
func TestContradictionIsContainedOnAppendAndReportedOnRead(t *testing.T) {
	h := newHarness(t)
	s := h.session
	first := appendUser(t, s, "first message")
	last := appendUser(t, s, "last message")
	appendSummaryMeter(t, h, first, last)
	// A replacement over an unrelated range contradicts the armed claim.
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "user"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, first), SourceEventSeqs: []session.SessionSeq{first},
	})
	if _, err := h.reg.Snapshot(s, nil); err == nil ||
		!strings.Contains(err.Error(), "has no adjacent shadow price") {
		t.Fatalf("snapshot error %v", err)
	}
	if _, err := h.reg.Checkpoint(s); err == nil ||
		!strings.Contains(err.Error(), "has no adjacent shadow price") {
		t.Fatalf("checkpoint error %v", err)
	}
}

func TestBreakdownCountsSurvivingSystemAdditionsDespiteRewrites(t *testing.T) {
	h := newHarness(t)
	s := h.session
	head := appendSystem(t, s, "head")
	question := appendUser(t, s, "question")
	middle := appendSystem(t, s, "middle prompt")
	tail := appendSystem(t, s, "last prompt in surface order")
	head = replaceSystem(t, s, head, "head rewritten at a newer event seq")
	agree := func(texts ...string) {
		view := projectedBreakdown(t, h, s)
		want := 0
		for _, text := range texts {
			want += EstimateSystemMessage(llm.CreateSystemMessage(text))
		}
		eq(t, view.SystemTokens, want)
		if view.MessageTokens < 0 {
			t.Fatalf("negative message tokens %d", view.MessageTokens)
		}
		total := 0
		for _, node := range mustMeasure(t, h.meter, s, nil).Nodes {
			total += node.HeuristicTokens
		}
		eq(t, view.SystemTokens+view.MessageTokens, total)
	}
	agree("head rewritten at a newer event seq", "middle prompt", "last prompt in surface order")

	appendSummaryMeter(t, h, question, question)
	rewritten := replaceUser(t, s, question, "rewritten question")
	if rewritten <= middle {
		t.Fatal("replacement seq did not advance")
	}
	appendSummaryMeter(t, h, rewritten, middle)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("middle summary")}, llm.MessageSource{Kind: "user"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(rewritten, middle), SourceEventSeqs: []session.SessionSeq{rewritten, middle, tail},
	})
	agree("head rewritten at a newer event seq", "last prompt in surface order")

	// An unmetered replacement of a retained system prompt is priced from that
	// prompt's own entry.
	tailSummary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("tail summary")}, llm.MessageSource{Kind: "user"})
	mustAppend(t, s, session.EventUserMessage, tailSummary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(tail, tail), SourceEventSeqs: []session.SessionSeq{tail, head},
	})
	agree("head rewritten at a newer event seq")

	repeated := appendSystem(t, s, "head rewritten at a newer event seq")
	agree("head rewritten at a newer event seq", "head rewritten at a newer event seq")
	replaceSystem(t, s, repeated, "")
	agree("head rewritten at a newer event seq")
	replaceSystem(t, s, head, "")
	agree()
}

func TestBreakdownIgnoresDormantEmptySystemTails(t *testing.T) {
	h := newHarness(t)
	s := h.session
	head := appendSystem(t, s, "head")
	appendUser(t, s, "question")
	middle := appendSystem(t, s, "middle")
	tail := appendSystem(t, s, "tail")
	appendSystem(t, s, "")
	eq(t, projectedBreakdown(t, h, s).SystemTokens, 16)
	replaceSystem(t, s, tail, "")
	eq(t, projectedBreakdown(t, h, s).SystemTokens, 11)
	replaceSystem(t, s, middle, "")
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{SystemTokens: 5, MessageTokens: 10})
	head = replaceSystem(t, s, head, "fallback head")
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{SystemTokens: 8, MessageTokens: 10})
	replaceSystem(t, s, head, "")
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{MessageTokens: 10})
}

func TestBreakdownRetainsOnlySystemsAndOneSurfaceTotal(t *testing.T) {
	h := newHarness(t)
	s := h.session
	appendSystem(t, s, "head")
	first := appendUser(t, s, "the first of many messages")
	for index := 0; index < 24; index++ {
		appendUser(t, s, "message number")
	}
	last := appendUser(t, s, "the last message before compaction")
	handle, err := sp.RegisterOn(h.reg, h.ctx, ContextBreakdownProjectionDefinition)
	if err != nil {
		t.Fatal(err)
	}
	state := func() *ContextBreakdownState { return handle.StateOf(s) }
	eq(t, sortedStateKeys(state()), []string{"breakdown", "surfaceTokens", "systems"})
	eq(t, len(state().Systems), 1)

	appendSummaryMeter(t, h, first, last)
	claim := state().Claim
	if claim == nil {
		t.Fatal("no armed claim")
	}
	eq(t, claim.Start, first)
	eq(t, claim.End, last)
	eq(t, len(claim.SystemSeqs), 0)

	var shadowed []session.SessionSeq
	for _, seq := range s.Surface().Nodes() {
		if seq >= first {
			shadowed = append(shadowed, seq)
		}
	}
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "test"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, last), SourceEventSeqs: shadowed,
	})
	if state().Claim != nil {
		t.Fatal("claim survived the replacement")
	}
	eq(t, len(state().Systems), 1)
	eq(t, projectedBreakdown(t, h, s), ContextBreakdownProjection{SystemTokens: 5, MessageTokens: 10})
}

func TestBreakdownRetainsWireIdentityAcrossASamePriceRewrite(t *testing.T) {
	h := newHarness(t)
	s := h.session
	head := appendSystem(t, s, "head")
	state := ContextBreakdownProjectionDefinition.Init(s.Header(), 0)
	for _, event := range s.Events() {
		state = ContextBreakdownProjectionDefinition.Apply(state, event)
	}
	replaceSystem(t, s, head, "same")
	events := s.Events()
	next := ContextBreakdownProjectionDefinition.Apply(state, events[len(events)-1])
	if next == state {
		t.Fatal("state was not advanced")
	}
	eq(t, ContextBreakdownProjectionDefinition.Wire.View(next), ContextBreakdownProjectionDefinition.Wire.View(state))
	eq(t, state.Systems[0].Seq, head)
}

func TestBreakdownReplaysLateRegistrationAndResumesCheckpoints(t *testing.T) {
	ctx := newTestContext(t)
	store := mustPluginStore(t, ctx)
	mustPlugin(t, ctx, sp.Plugin{})
	registry, _ := ctx.Get(sp.Key)
	s, err := store.Create(ctx, "late-registration", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendSystem(t, s, "head")
	first := appendUser(t, s, "question")
	last := appendSystem(t, s, strings4000())
	mustPlugin(t, ctx, Plugin{})
	meter, _ := ctx.Get(Key)
	h := &harness{ctx: ctx, meter: meter, store: store, reg: registry, session: s}

	late := projectedBreakdown(t, h, s)
	eq(t, late, ContextBreakdownProjection{SystemTokens: 1009, MessageTokens: 10})
	checkpoint, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	row := checkpoint[KeyContextBreakdown]
	eq(t, row.Ver, 7)
	values, err := registry.ViewCheckpoint(roundTripCheckpoint(t, checkpoint), nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, values[KeyContextBreakdown], late)

	meterEvent := appendSummaryMeter(t, h, first, last)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "user"})
	replacement := mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, last), SourceEventSeqs: []session.SessionSeq{first, last},
	})
	restored, err := registry.Restore(checkpoint, []session.SessionEvent{meterEvent, replacement},
		session.SessionLogOffset(meterEvent.Seq), s.Header(), s.InheritedEventCount())
	if err != nil {
		t.Fatal(err)
	}
	eq(t, restored.Snapshot.Values[KeyContextBreakdown], ContextBreakdownProjection{SystemTokens: 5, MessageTokens: 10})

	// A stale scalar version-2 row is discarded and the floor re-reads from 0.
	stale := sp.ProjectionCheckpoint{}
	for key, value := range checkpoint {
		stale[key] = value
	}
	stale[KeyContextBreakdown] = sp.ProjectionCheckpointRow{Ver: 2, Seq: row.Seq,
		Val: []byte(`{"systemTokens":1004,"toolsTokens":0,"messageTokens":-989}`)}
	values, err = registry.ViewCheckpoint(stale, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := values[KeyContextBreakdown]; ok {
		t.Fatal("stale row was viewed")
	}
	floor, ok := registry.RestoreFloor(stale)
	eq(t, ok, true)
	eq(t, floor, session.SessionLogOffset(0))
	if _, err := registry.Restore(stale, []session.SessionEvent{meterEvent, replacement},
		session.SessionLogOffset(meterEvent.Seq), s.Header(), s.InheritedEventCount()); err == nil {
		t.Fatal("stale checkpoint restored from a mid-log base")
	}
	replayed, err := registry.Restore(stale, s.Events(), 0, s.Header(), s.InheritedEventCount())
	if err != nil {
		t.Fatal(err)
	}
	eq(t, replayed.Snapshot.Values[KeyContextBreakdown], projectedBreakdown(t, h, s))
	eq(t, replayed.Checkpoint[KeyContextBreakdown].Ver, 7)

	invalid := sp.ProjectionCheckpoint{}
	for key, value := range checkpoint {
		invalid[key] = value
	}
	invalid[KeyContextBreakdown] = sp.ProjectionCheckpointRow{Ver: row.Ver, Seq: row.Seq,
		Val: []byte(`{"systems":[{"seq":0,"tokens":-1}],"surfaceTokens":0,"breakdown":{"systemTokens":0,"toolsTokens":0,"messageTokens":0}}`)}
	if _, err := registry.Restore(invalid, s.Events(), 0, s.Header(), s.InheritedEventCount()); err == nil {
		t.Fatal("invalid checkpoint state was accepted")
	}
}

func TestBreakdownDiscardsLowerLayerScalarCaches(t *testing.T) {
	h := newHarness(t)
	s := h.session
	appendSystem(t, s, "You are terse.")
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{Header: configHeader(), Reason: session.HeaderInitial}, nil)
	appendUser(t, s, "abcd")
	current, err := h.reg.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	staleValue := []byte(`{"systemTokens":0,"toolsTokens":` +
		itoa(EstimateToolsTokens(ptr(configHeader()))) + `,"messageTokens":17}`)
	stale := sp.ProjectionCheckpoint{}
	for key, value := range current {
		stale[key] = value
	}
	stale[KeyContextBreakdown] = sp.ProjectionCheckpointRow{Ver: 3, Seq: current[KeyContextBreakdown].Seq, Val: staleValue}
	values, err := h.reg.ViewCheckpoint(stale, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := values[KeyContextBreakdown]; ok {
		t.Fatal("version-3 row was viewed")
	}
	floor, _ := h.reg.RestoreFloor(stale)
	eq(t, floor, session.SessionLogOffset(0))
	restored, err := h.reg.Restore(stale, s.Events(), 0, s.Header(), s.InheritedEventCount())
	if err != nil {
		t.Fatal(err)
	}
	eq(t, restored.Snapshot.Values[KeyContextBreakdown], ContextBreakdownProjection{
		SystemTokens: 8, ToolsTokens: EstimateToolsTokens(ptr(configHeader())), MessageTokens: 9,
	})
	eq(t, jsonOf(t, restored.Checkpoint), jsonOf(t, current))
	eq(t, restored.Checkpoint[KeyContextBreakdown].Ver, 7)
}

func TestBreakdownExpiresAnArmedShadowPriceAtTheNextEvent(t *testing.T) {
	h := newHarness(t)
	s := h.session
	handle, err := sp.RegisterOn(h.reg, h.ctx, ContextBreakdownProjectionDefinition)
	if err != nil {
		t.Fatal(err)
	}
	first := appendUser(t, s, "first message")
	last := appendUser(t, s, "last message")
	appendSummaryMeter(t, h, first, last)
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	if handle.StateOf(s).Claim != nil {
		t.Fatal("claim survived the next event")
	}
	before := projectedBreakdown(t, h, s)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "user"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, last), SourceEventSeqs: []session.SessionSeq{first, last},
	})
	eq(t, projectedBreakdown(t, h, s), before)
}

// ptr returns a pointer to a copy of value.
func ptr[T any](value T) *T { return &value }

// strings4000 is the DSH 'x'.repeat(4000) prompt.
func strings4000() string {
	value := make([]byte, 4000)
	for index := range value {
		value[index] = 'x'
	}
	return string(value)
}

// itoa renders an int (keeps the JSON fixtures readable).
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	if value < 0 {
		return "-" + itoa(-value)
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// sortedStateKeys lists the breakdown state's JSON members sorted (the DSH
// assertion sorts Object.keys).
func sortedStateKeys(state *ContextBreakdownState) []string {
	keys := []string{"breakdown", "surfaceTokens", "systems"}
	if state.Claim != nil {
		keys = append(keys, "claim")
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
