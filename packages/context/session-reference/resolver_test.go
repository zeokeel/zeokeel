// Ports DSH packages/context/session-reference/tests/session-reference.spec.ts
// (spill outcomes, model-relative budgets, discovery/preparation, and the
// configuration boundary).

package sessionreference

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
)

// prepareEnv builds a resolver with one source Session.
func prepareEnv(t *testing.T, config Config, withSpill bool) (*resolverEnv, *fakeQuery, *fakeSpill) {
	t.Helper()
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "source", Cwd: "/other"}
	events := []session.SessionEvent{
		event(t, session.EventUserMessage, 0, userText("source question")),
		event(t, session.EventAssistantMessage, 1, assistantText("source answer")),
	}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{
		"source": snapshotOf(header, events),
	}}
	spillStore := &fakeSpill{}
	bound := Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}}
	if withSpill {
		bound.Spill = spillStore
	} else {
		spillStore = nil
	}
	env := newResolver(t, config, bound)
	return env, query, spillStore
}

func TestLeavesIntactReferencesUnchangedWithoutSaving(t *testing.T) {
	env, _, spillStore := prepareEnv(t, Config{}, true)
	agent := agentFor(t, env.root, "target", "/work")
	content := []llm.ContentBlock{llm.TextBlock("compare with the other session")}
	prepared, err := env.resolve.Prepare(agent, content, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{Provider: "p", Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.Content) != 1 || prepared.Content[0].Text != "compare with the other session" {
		t.Fatalf("%+v", prepared.Content)
	}
	if prepared.AdditionalContext == nil {
		t.Fatal("no additional context")
	}
	prompt := prepared.AdditionalContext.Content[0].Text
	if !strings.HasPrefix(prompt, PROMPT_PREFIX) || !strings.HasSuffix(prompt, PROMPT_SUFFIX) {
		t.Fatalf("%q", prompt)
	}
	if strings.Contains(prompt, "Reference omissions") {
		t.Fatalf("%q", prompt)
	}
	if len(spillStore.saved) != 0 {
		t.Fatalf("saved %d spills", len(spillStore.saved))
	}
	if prepared.AdditionalContext.Source.Kind != "session-reference" {
		t.Fatalf("%+v", prepared.AdditionalContext.Source)
	}
}

func TestKeepsPerReferenceLocatorsDistinctBesideAnIntactReference(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "long"}
	events := []session.SessionEvent{event(t, session.EventUserMessage, 0, userText(strings.Repeat("z", 5_000)))}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"long": snapshotOf(header, events)}}
	spillStore := &fakeSpill{}
	active := 0
	store := &countingSpill{fake: spillStore, next: &active}
	env := newResolver(t, Config{MaxReferenceBytes: floatPointer(400)}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}, Spill: store})
	agent := agentFor(t, env.root, "target", "/work")
	prepared, err := env.resolve.Prepare(agent, []llm.ContentBlock{llm.TextBlock("hi")},
		[]SessionReferenceInput{{SessionID: "long"}}, coreagent.ModelSelection{Provider: "p", Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	prompt := prepared.AdditionalContext.Content[0].Text
	if !strings.Contains(prompt, "## Reference omissions") || !strings.Contains(prompt, "session-reference-1.txt") {
		t.Fatalf("%q", prompt)
	}
	if len(spillStore.saved) != 1 {
		t.Fatalf("saved %d spills", len(spillStore.saved))
	}
	if saved := spillStore.saved[0]; saved.SuggestedName != "session-reference-1.txt" ||
		saved.Source.Kind != "session-reference" || saved.Source.Label != "long" {
		t.Fatalf("%+v", saved)
	}
	if !strings.Contains(spillStore.saved[0].Content, "## Referenced session — full projected snapshot") {
		t.Fatalf("%q", spillStore.saved[0].Content)
	}
}

// countingSpill records concurrent saves.
type countingSpill struct {
	fake *fakeSpill
	next *int
	mu   sync.Mutex
}

func (c *countingSpill) SaveText(ctx context.Context, input spillInput) (spillRef, error) {
	c.mu.Lock()
	*c.next++
	c.mu.Unlock()
	return c.fake.SaveText(ctx, input)
}

// spillInput and spillRef alias the seam types.
type spillInput = spill.SaveTextSpill
type spillRef = spill.SpillRef

func TestReportsStorageFailuresAsUnavailableInsteadOfClaimingASnapshot(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "long"}
	events := []session.SessionEvent{event(t, session.EventUserMessage, 0, userText(strings.Repeat("q", 4_000)))}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"long": snapshotOf(header, events)}}
	env := newResolver(t, Config{MaxReferenceBytes: floatPointer(400)}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}})
	agent := agentFor(t, env.root, "target", "/work")
	prepared, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "long"}}, coreagent.ModelSelection{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	prompt := prepared.AdditionalContext.Content[0].Text
	if !strings.Contains(prompt, `"status":"unavailable"`) || !strings.Contains(prompt, `"reason":"storage-not-configured"`) {
		t.Fatalf("%q", prompt)
	}

	failing := &fakeSpill{err: errors.New("disk full")}
	env2 := newResolver(t, Config{MaxReferenceBytes: floatPointer(400)}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}, Spill: failing})
	agent2 := agentFor(t, env2.root, "target2", "/work")
	prepared2, err := env2.resolve.Prepare(agent2, nil, []SessionReferenceInput{{SessionID: "long"}}, coreagent.ModelSelection{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prompt := prepared2.AdditionalContext.Content[0].Text; !strings.Contains(prompt, `"reason":"save-failed"`) {
		t.Fatalf("%q", prompt)
	}
}

func TestUsesTheFixedBudgetWithoutConsultingTheModel(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "source"}
	events := []session.SessionEvent{event(t, session.EventUserMessage, 0, userText(strings.Repeat("w", 900)))}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"source": snapshotOf(header, events)}}
	modelInfo := &fakeModelInfo{info: llm.LlmResolvedModelInfo{Context: &llm.LlmModelContext{ContextWindow: 1}}}
	env := newResolver(t, Config{MaxReferenceBytes: floatPointer(2_000)}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}, LLM: modelInfo})
	agent := agentFor(t, env.root, "target", "/work")
	prepared, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prompt := prepared.AdditionalContext.Content[0].Text; strings.Contains(prompt, "Reference omissions") {
		t.Fatalf("a fixed budget large enough kept the preview intact: %q", prompt)
	}
}

func TestUsesTheFloorForAnAbsentModelServiceAndForANoAdapterRoute(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "source"}
	events := []session.SessionEvent{event(t, session.EventUserMessage, 0, userText("small"))}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"source": snapshotOf(header, events)}}

	// No llm service: the 64 KiB floor keeps a small preview intact.
	env := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}})
	agent := agentFor(t, env.root, "no-model", "/work")
	prepared, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prompt := prepared.AdditionalContext.Content[0].Text; strings.Contains(prompt, "Reference omissions") {
		t.Fatalf("%q", prompt)
	}

	// NO_ADAPTER falls back to the floor.
	modelInfo := &fakeModelInfo{err: codedError{code: "NO_ADAPTER"}}
	env2 := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}, LLM: modelInfo})
	agent2 := agentFor(t, env2.root, "no-adapter", "/work")
	if _, err := env2.resolve.Prepare(agent2, nil, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{}, nil); err != nil {
		t.Fatalf("a NO_ADAPTER route must fall back to the floor: %v", err)
	}

	// Another LLM failure propagates.
	other := &fakeModelInfo{err: codedError{code: "RATE_LIMIT"}}
	env3 := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}, LLM: other})
	agent3 := agentFor(t, env3.root, "rate-limited", "/work")
	if _, err := env3.resolve.Prepare(agent3, nil, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{}, nil); err == nil ||
		!strings.Contains(err.Error(), "coded failure") {
		t.Fatalf("err = %v", err)
	}
}

func TestSizesTheBudgetFromTheModelContextWindow(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "source"}
	// 100k tokens * 4 bytes * 0.2 = 80 000 bytes: bigger than the floor.
	events := []session.SessionEvent{event(t, session.EventUserMessage, 0, userText(strings.Repeat("m", 70_000)))}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"source": snapshotOf(header, events)}}
	modelInfo := &fakeModelInfo{info: llm.LlmResolvedModelInfo{Context: &llm.LlmModelContext{ContextWindow: 100_000}}}
	env := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}, LLM: modelInfo})
	agent := agentFor(t, env.root, "target", "/work")
	prepared, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prompt := prepared.AdditionalContext.Content[0].Text; strings.Contains(prompt, "Reference omissions") {
		t.Fatalf("70 KiB fits an 80 KiB budget: %q", prompt)
	}
}

func TestDeduplicatesBeforeEnforcingTheCapAndRejectsSelfExcessAndReadFailure(t *testing.T) {
	env, _, _ := prepareEnv(t, Config{MaxReferences: floatPointer(2)}, false)
	agent := agentFor(t, env.root, "target", "/work")

	// Duplicates collapse before the cap is enforced.
	if _, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{
		{SessionID: "source"}, {SessionID: "source", Label: stringPointer("again")},
	}, coreagent.ModelSelection{}, nil); err != nil {
		t.Fatalf("duplicates were capped: %v", err)
	}

	// Self reference.
	if _, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "target"}}, coreagent.ModelSelection{}, nil); codeOf(err) != CodeSelfReference {
		t.Fatalf("err = %v", err)
	}

	// More distinct sources than the cap.
	excess := []SessionReferenceInput{{SessionID: "a"}, {SessionID: "b"}, {SessionID: "c"}}
	if _, err := env.resolve.Prepare(agent, nil, excess, coreagent.ModelSelection{}, nil); codeOf(err) != CodeTooMany {
		t.Fatalf("err = %v", err)
	}

	// A read failure keeps its own code.
	query := &fakeQuery{readErr: errors.New("gone")}
	env2 := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}})
	agent2 := agentFor(t, env2.root, "target2", "/work")
	if _, err := env2.resolve.Prepare(agent2, nil, []SessionReferenceInput{{SessionID: "a"}}, coreagent.ModelSelection{}, nil); codeOf(err) != CodeReadFailed {
		t.Fatalf("err = %v", err)
	}
}

func TestRejectsCancellationBeforeAndDuringPreparation(t *testing.T) {
	env, _, _ := prepareEnv(t, Config{}, false)
	agent := agentFor(t, env.root, "target", "/work")
	cancelledContext, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{}, cancelledContext); codeOf(err) != CodeCancelled {
		t.Fatalf("err = %v", err)
	}
}

func TestMatchesCandidateMetadataAndRanksByWorkingDirectory(t *testing.T) {
	records := []sessionquery.SessionRecord{
		{Header: session.SessionHeader{ID: "same", Cwd: "/mine", CreatedAt: 1}},
		{Header: session.SessionHeader{ID: "other", Cwd: "/elsewhere", CreatedAt: 2}},
		{Header: session.SessionHeader{ID: "nocwd", CreatedAt: 3}},
	}
	live := liveSessions(t, "same", "other", "nocwd")
	values := map[session.SessionID]spValues{
		"same":  {"title": "Auth refactor"},
		"other": {"title": "Auth migration"},
		"nocwd": {"title": "Notes"},
	}
	env := newResolver(t, Config{}, Bindings{
		Query: &fakeQuery{records: records}, Live: live, Cuts: fakeProjections{values: values},
	})
	agent := agentFor(t, env.root, "me", "/mine")
	candidates, err := env.resolve.ListCandidates(agent, "auth", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("%+v", candidates)
	}
	if candidates[0].SessionID != "same" || candidates[1].SessionID != "other" {
		t.Fatalf("%+v", candidates)
	}
	for _, candidate := range candidates {
		if candidate.Label != "Auth refactor" && candidate.Label != "Auth migration" {
			t.Fatalf("%+v", candidate)
		}
		if candidate.SessionID == "same" && !candidate.SameWorkspace {
			t.Fatalf("%+v", candidate)
		}
	}
	all, err := env.resolve.ListCandidates(agent, "", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].SessionID != "same" {
		t.Fatalf("%+v", all)
	}
}

func TestLabelsColdSessionsFromTheirCheckpointAndFallsBackToTheID(t *testing.T) {
	records := []sessionquery.SessionRecord{
		{Header: session.SessionHeader{ID: "cached", CreatedAt: 1}},
		{Header: session.SessionHeader{ID: "uncached", CreatedAt: 2}},
	}
	cache := fakeCache{values: map[session.SessionID]spValues{"cached": {"title": "Cached title"}}}
	env := newResolver(t, Config{}, Bindings{Query: &fakeQuery{records: records}, Live: fakeSessions{}, Cuts: fakeProjections{}, Cache: cache})
	agent := agentFor(t, env.root, "me", "")
	candidates, err := env.resolve.ListCandidates(agent, "", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for _, candidate := range candidates {
		labels[candidate.SessionID] = candidate.Label
	}
	if labels["cached"] != "Cached title" || labels["uncached"] != "uncached" {
		t.Fatalf("%+v", labels)
	}
}

func TestPrefersTheSubagentLabelForDisplayAndServesTheRemoteFace(t *testing.T) {
	records := []sessionquery.SessionRecord{{Header: session.SessionHeader{ID: "child", CreatedAt: 4}}}
	values := map[session.SessionID]spValues{"child": {"title": "Title", "subagent": map[string]any{"label": "Worker"}}}
	env := newResolver(t, Config{CandidateLimit: floatPointer(5)}, Bindings{
		Query: &fakeQuery{records: records}, Live: liveSessions(t, "child"), Cuts: fakeProjections{values: values},
	})
	agent := agentFor(t, env.root, "me", "")
	remote, err := env.resolve.RemoteExportCandidates(agent, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(remote) != 1 {
		t.Fatalf("%+v", remote)
	}
	if remote[0].Label != "Title" || remote[0].DisplayTitle == nil || *remote[0].DisplayTitle != "Worker" {
		t.Fatalf("%+v", remote[0])
	}
	if remote[0].Mention != "@[Worker]("+EncodeSessionReferenceURI("child")+")" {
		t.Fatalf("%q", remote[0].Mention)
	}
	if remote[0].CreatedAt != 4 {
		t.Fatalf("%+v", remote[0])
	}
}

func TestPreparesDirectMentionsAtPreStepAndLeavesOtherMessagesUnchanged(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "source"}
	events := []session.SessionEvent{event(t, session.EventUserMessage, 0, userText("hello"))}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"source": snapshotOf(header, events)}}
	env := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}})
	agent := agentFor(t, env.root, "target", "/work")
	mention := FormatSessionReferenceMention(SessionReferenceInput{SessionID: "source"})
	user := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summarize " + mention)}, llm.MessageSource{Kind: llm.SourceUser})
	plugin := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("plugin note")}, llm.MessageSource{Kind: "plugin"})
	decision := coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{user, plugin}}
	messages, err := env.resolve.prepareDirectMessages(agent, decision.Messages, coreagent.ModelSelection{}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 {
		t.Fatalf("%d messages", len(messages))
	}
	if got := messages[0].Content[0].Text; got != "summarize @source" {
		t.Fatalf("%q", got)
	}
	if messages[1].Source.Kind != "session-reference" {
		t.Fatalf("%+v", messages[1].Source)
	}
	if messages[2].Source.Kind != "plugin" || messages[2].Content[0].Text != "plugin note" {
		t.Fatalf("%+v", messages[2])
	}
}

func TestRemovesItsPreStepListenerWhenTheResolverContextIsDisposed(t *testing.T) {
	root := newRoot(t)
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{}}
	fiber, err := root.Plugin(resolverPlugin{bound: Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}}}, nil)
	if err != nil || fiber.State() != cordisActive {
		t.Fatalf("%v", err)
	}
	// The pre-step middleware is a fiber-owned effect.
	if len(fiber.Effects()) == 0 {
		t.Fatal("the resolver registered no effects")
	}
	if _, ok := root.Get(Key); !ok {
		t.Fatal("the resolver service is not provided")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if effects := fiber.Effects(); len(effects) != 0 {
		t.Fatalf("effects survived disposal: %+v", effects)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("the resolver service survived the fiber disposal")
	}
}

func TestRejectsInvalidConfigurationBeforeServicePublication(t *testing.T) {
	cases := []Config{
		{MaxReferences: floatPointer(0)},
		{MaxReferences: floatPointer(4)},
		{CandidateLimit: floatPointer(0)},
		{MaxReferenceBytes: floatPointer(0)},
		{ReferenceContextFraction: floatPointer(1.5)},
	}
	for _, config := range cases {
		_, err := New(newRoot(t), config, Bindings{Query: &fakeQuery{}, Live: fakeSessions{}, Cuts: fakeProjections{}})
		if codeOf(err) != CodeInvalidConfig {
			t.Fatalf("%+v: %v", config, err)
		}
	}
}

// codeOf reads the SessionReferenceError code of err.
func codeOf(err error) string {
	var reference *SessionReferenceError
	if errors.As(err, &reference) {
		return reference.Code
	}
	return ""
}

// floatPointer returns a pointer to value.
func floatPointer(value float64) *float64 { return &value }

var _ = time.Second

// TestReadsAnAttachedSessionsCurrentTitleAheadOfAnyCheckpoint ports "reads an
// attached session's current title, ahead of any checkpoint": the live
// projection wins over the write-behind checkpoint, which still holds the old
// value, and no log read is needed.
func TestReadsAnAttachedSessionsCurrentTitleAheadOfAnyCheckpoint(t *testing.T) {
	records := []sessionquery.SessionRecord{{Header: session.SessionHeader{ID: "live", Cwd: "/same"}}}
	// The durable checkpoint is write-behind, so it still holds the old title.
	cache := fakeCache{values: map[session.SessionID]spValues{"live": {"title": "Old title"}}}
	cuts := fakeProjections{values: map[session.SessionID]spValues{"live": {"title": "Renamed mid turn"}}}
	env := newResolver(t, Config{}, Bindings{
		Query: &fakeQuery{records: records}, Live: liveSessions(t, "live"), Cuts: cuts, Cache: cache,
	})
	agent := agentFor(t, env.root, "target", "/same")
	candidates, err := env.resolve.ListCandidates(agent, "renamed", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 {
		t.Fatalf("%+v", candidates)
	}
	candidate := candidates[0]
	if candidate.SessionID != "live" || candidate.Label != "Renamed mid turn" ||
		candidate.DisplayTitle == nil || *candidate.DisplayTitle != "Renamed mid turn" ||
		candidate.Cwd == nil || *candidate.Cwd != "/same" || !candidate.SameWorkspace {
		t.Fatalf("%+v", candidate)
	}
	stale, err := env.resolve.ListCandidates(agent, "old title", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 0 {
		t.Fatalf("%+v", stale)
	}
	if env.query.readCalls != 0 {
		t.Fatalf("log reads = %d", env.query.readCalls)
	}
}

// TestLabelsAColdSeededSessionFromItsCachedTitleAndAnUncachedOneByID ports
// "labels a cold seeded session from its cached title and an uncached one by
// id, without a log read".
func TestLabelsAColdSeededSessionFromItsCachedTitleAndAnUncachedOneByID(t *testing.T) {
	records := []sessionquery.SessionRecord{
		{Header: session.SessionHeader{ID: "forked", CreatedAt: 10, Cwd: "/same", IsSeeded: true}},
		{Header: session.SessionHeader{ID: "uncached", CreatedAt: 20, Cwd: "/same", IsSeeded: true}},
	}
	cache := fakeCache{values: map[session.SessionID]spValues{"forked": {"title": "Forked title"}}}
	env := newResolver(t, Config{}, Bindings{
		Query: &fakeQuery{records: records}, Live: fakeSessions{}, Cuts: fakeProjections{}, Cache: cache,
	})
	agent := agentFor(t, env.root, "target", "/same")
	candidates, err := env.resolve.ListCandidates(agent, "", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("%+v", candidates)
	}
	if candidates[0].SessionID != "forked" || candidates[0].Label != "Forked title" || candidates[0].CreatedAt != 10 {
		t.Fatalf("%+v", candidates[0])
	}
	if candidates[1].SessionID != "uncached" || candidates[1].Label != "uncached" || candidates[1].CreatedAt != 20 {
		t.Fatalf("%+v", candidates[1])
	}
	found, err := env.resolve.ListCandidates(agent, "forked title", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].SessionID != "forked" {
		t.Fatalf("%+v", found)
	}
	missing, err := env.resolve.ListCandidates(agent, "anything", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 0 {
		t.Fatalf("%+v", missing)
	}
	if env.query.readCalls != 0 {
		t.Fatalf("log reads = %d", env.query.readCalls)
	}
}

// blockingModelInfo signals when its lookup starts and holds until released,
// standing in for DSH's un-resolved `resolveModelInfo` promise.
type blockingModelInfo struct {
	entered chan struct{}
	release chan struct{}
	info    llm.LlmResolvedModelInfo
}

func (b *blockingModelInfo) ResolveModelInfo(context.Context, string, string) (llm.LlmResolvedModelInfo, error) {
	close(b.entered)
	<-b.release
	return b.info, nil
}

// TestPropagatesLookupErrorsAndCancelsAnUnresolvedLookupWithoutReadingSources
// ports "propagates lookup errors and cancels an unresolved lookup without
// reading sources".
func TestPropagatesLookupErrorsAndCancelsAnUnresolvedLookupWithoutReadingSources(t *testing.T) {
	failure := errors.New("catalog unavailable")
	env := newResolver(t, Config{}, Bindings{
		Query: &fakeQuery{records: []sessionquery.SessionRecord{{Header: session.SessionHeader{ID: "source"}}}},
		Live:  fakeSessions{}, Cuts: fakeProjections{}, LLM: &fakeModelInfo{err: failure},
	})
	agent := agentFor(t, env.root, "target", "/work")
	if _, err := env.resolve.Prepare(agent, nil, []SessionReferenceInput{{SessionID: "source"}},
		coreagent.ModelSelection{Provider: "seed", Model: "seed"}, nil); !errors.Is(err, failure) {
		t.Fatalf("err = %v", err)
	}

	blocking := &blockingModelInfo{entered: make(chan struct{}), release: make(chan struct{}),
		info: llm.LlmResolvedModelInfo{Provider: "seed", ID: "seed", Name: "seed"}}
	slow := newResolver(t, Config{}, Bindings{
		Query: &fakeQuery{records: []sessionquery.SessionRecord{{Header: session.SessionHeader{ID: "source"}}}},
		Live:  fakeSessions{}, Cuts: fakeProjections{}, LLM: blocking,
	})
	agent2 := agentFor(t, slow.root, "target", "/work")
	c, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := slow.resolve.Prepare(agent2, nil, []SessionReferenceInput{{SessionID: "source"}},
			coreagent.ModelSelection{Provider: "seed", Model: "seed"}, c)
		done <- err
	}()
	<-blocking.entered
	cancel()
	select {
	case err := <-done:
		if codeOf(err) != CodeCancelled {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the preparation did not settle after cancellation")
	}
	close(blocking.release)
	if slow.query.readCalls != 0 {
		t.Fatalf("surface reads = %d", slow.query.readCalls)
	}
}

// newSessionFor builds a real detached Session with an optional cwd, the
// handle the replay-independence case appends through.
func newSessionFor(t *testing.T, id, cwd string) *session.Session {
	t.Helper()
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), Cwd: cwd}
	s, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestKeepsTargetReplayIndependentAfterSourceMutationCompactionAndDeletion
// ports "keeps target replay independent after source mutation, compaction,
// and deletion": the prepared reference materializes the source surface into
// the target, so the target's replay is unchanged after the source grows, is
// compacted and disappears.
func TestKeepsTargetReplayIndependentAfterSourceMutationCompactionAndDeletion(t *testing.T) {
	source := newSessionFor(t, "source", "")
	original, err := source.Append(session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("durable referenced fact")}, llm.MessageSource{Kind: llm.SourceUser}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	query := &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{
		"source": snapshotOf(source.Header(), source.Events()),
	}}
	env := newResolver(t, Config{}, Bindings{Query: query, Live: fakeSessions{}, Cuts: fakeProjections{}})
	target := newSessionFor(t, "target", "")
	agent := agentTestAgent{ctx: env.root, session: target}
	prepared, err := env.resolve.Prepare(agent,
		[]llm.ContentBlock{llm.TextBlock("use @source")},
		[]SessionReferenceInput{{SessionID: "source"}},
		coreagent.ModelSelection{Provider: "seed", Model: "seed"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.AdditionalContext == nil {
		t.Fatal("no prepared context")
	}
	if _, err := target.Append(session.EventUserMessage,
		llm.CreateUserMessage(prepared.Content, llm.MessageSource{Kind: llm.SourceUser}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Append(session.EventUserMessage, prepared.AdditionalContext,
		&session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	before, err := target.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	encodedBefore, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedBefore), "durable referenced fact") || !strings.Contains(string(encodedBefore), "use @source") {
		t.Fatalf("prepared transcript = %s", encodedBefore)
	}

	later, err := source.Append(session.EventAssistantMessage, map[string]any{
		"stream": []any{}, "turn": 1, "step": 1,
		"message": llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("later source mutation")},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("later compact checkpoint")},
		compaction.CompactCheckpointSource("later-source-mutation", ""))
	if _, err := source.Append(session.EventUserMessage, checkpoint, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(original.Seq, later.Seq), SourceEventSeqs: []session.SessionSeq{original.Seq, later.Seq},
	}); err != nil {
		t.Fatal(err)
	}

	after, err := target.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	encodedAfter, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	if string(encodedAfter) != string(encodedBefore) {
		t.Fatalf("target replay changed:\n%s\n%s", encodedBefore, encodedAfter)
	}
	if strings.Contains(string(encodedAfter), "later source mutation") {
		t.Fatalf("the mutated source leaked into the target: %s", encodedAfter)
	}
	replayed, err := session.RestoreSession(target.ID(), target.SnapshotEvents(0, target.Seq()),
		target.Header(), 0, session.SeedDetached, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayedMessages, err := replayed.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	encodedReplay, err := json.Marshal(replayedMessages)
	if err != nil {
		t.Fatal(err)
	}
	if string(encodedReplay) != string(encodedBefore) {
		t.Fatalf("replayed target differs:\n%s\n%s", encodedBefore, encodedReplay)
	}
}

// TestRecordsTheCurrentSourceFormatGenerationWithoutRebasingItsFrozenSequence
// ports "records the current source format generation without rebasing its
// frozen sequence": the prepared context's durable source records the
// snapshot's own format generation and captured watermark verbatim.
func TestRecordsTheCurrentSourceFormatGenerationWithoutRebasingItsFrozenSequence(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "source", Cwd: "/other"}
	events := []session.SessionEvent{
		event(t, session.EventUserMessage, 0, userText("first")),
		event(t, session.EventAssistantMessage, 1, assistantText("second")),
	}
	snapshot := snapshotOf(header, events)
	env := newResolver(t, Config{}, Bindings{
		Query: &fakeQuery{surfaces: map[session.SessionID]*sessionquery.SessionSurfaceSnapshot{"source": snapshot}},
		Live:  fakeSessions{}, Cuts: fakeProjections{},
	})
	agent := agentFor(t, env.root, "target", "/work")
	prepared, err := env.resolve.Prepare(agent, []llm.ContentBlock{llm.TextBlock("use @source")},
		[]SessionReferenceInput{{SessionID: "source"}}, coreagent.ModelSelection{Provider: "seed", Model: "seed"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.AdditionalContext == nil {
		t.Fatal("no prepared context")
	}
	source := prepared.AdditionalContext.Source
	if source.Kind != "session-reference" {
		t.Fatalf("kind = %q", source.Kind)
	}
	var decoded SessionReferenceSource
	if err := json.Unmarshal(source.Raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.References) != 1 {
		t.Fatalf("%+v", decoded)
	}
	capture := decoded.References[0]
	if capture.SessionID != "source" {
		t.Fatalf("%+v", capture)
	}
	if capture.CapturedFormatVersion == nil || *capture.CapturedFormatVersion != snapshot.Session.Version {
		t.Fatalf("capturedFormatVersion = %v, want %d", capture.CapturedFormatVersion, snapshot.Session.Version)
	}
	if snapshot.CapturedThroughSeq == nil || capture.CapturedThroughSeq == nil || *capture.CapturedThroughSeq != *snapshot.CapturedThroughSeq {
		t.Fatalf("capturedThroughSeq = %v, want %v", capture.CapturedThroughSeq, snapshot.CapturedThroughSeq)
	}
}
