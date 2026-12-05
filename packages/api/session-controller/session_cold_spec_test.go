// Port of tests/session-cold.host.spec.ts (20 cases): metadata-only listing,
// Agent-free history reads, the Remote lookup policy, the subagent ownership
// fence, degenerate compositions and the synchronous prompt rejections.
//
// Seams: `ApiSessionList.projectionCache` (scripted cold-row hints) and the
// `specFactory` resume hook (the shape of DSH's
// `vi.spyOn(ctx.agents, 'resume')`). Both default to production behaviour.

package sessioncontroller

import (
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	timeutil "github.com/zeokeel/zeokeel/packages/util/time"
)

// coolSummaries indexes one list value by Session id.
func coolSummaries(value SessionListValue) map[session.SessionID]SessionSummary {
	out := map[session.SessionID]SessionSummary{}
	for _, item := range value.Items {
		out[item.SessionID] = item
	}
	return out
}

// TestColdListPreservesFormatStatusAndLiveReadiness ports "preserves listed
// format status and prefers live readiness without extra persistence reads".
func TestColdListPreservesFormatStatusAndLiveReadiness(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("format-historical", 100), nil).setStatus("format-historical", "migration-required")
	store.put(specHeader("format-current", 200), nil).setStatus("format-current", "current")
	store.put(specHeader("format-unknown", 300), nil).setStatus("format-unknown", "")
	store.put(specHeader("format-shared", 400), nil).setStatus("format-shared", "migration-required")
	shared := h.createSession(t, "format-shared", &session.SessionHeaderMeta{Cwd: "/proj", CreatedAt: int64Ptr(400)})
	liveOnly := h.createSession(t, "format-live", &session.SessionHeaderMeta{Cwd: "/proj"})
	_ = shared
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows := coolSummaries(value)
	if rows["format-historical"].FormatStatus != "migration-required" {
		t.Fatalf("historical = %#v", rows["format-historical"])
	}
	if rows["format-current"].FormatStatus != "current" {
		t.Fatalf("current = %#v", rows["format-current"])
	}
	if rows["format-unknown"].FormatStatus != "" {
		t.Fatalf("unknown = %#v", rows["format-unknown"])
	}
	if rows["format-shared"].FormatStatus != "current" {
		t.Fatalf("shared = %#v", rows["format-shared"])
	}
	if rows[liveOnly.ID()].FormatStatus != "current" {
		t.Fatalf("live only = %#v", rows[liveOnly.ID()])
	}
	if _, statNs, opens, _, _ := store.calls(); statNs != 0 || opens != 0 {
		t.Fatalf("extra storage reads = stat %d open %d", statNs, opens)
	}
	if listed, _, _, _, _ := store.calls(); listed != 1 {
		t.Fatalf("list calls = %d, want 1", listed)
	}
}

// int64Ptr boxes one int64.
func int64Ptr(value int64) *int64 { return &value }

// specProjectionCache scripts the cold-row projection hints.
type specProjectionCache struct {
	snapshot    func(session.SessionHeader) (sp.ProjectionSnapshot, bool)
	predecessor func(session.SessionHeader) (sp.ProjectionSnapshot, bool)
	calls       []session.SessionID
}

func (c *specProjectionCache) CachedSnapshot(
	header session.SessionHeader, _ sp.ProjectionKeySelection,
) (sp.ProjectionSnapshot, bool, error) {
	c.calls = append(c.calls, header.ID)
	if c.snapshot == nil {
		return sp.ProjectionSnapshot{}, false, nil
	}
	snapshot, found := c.snapshot(header)
	return snapshot, found, nil
}

func (c *specProjectionCache) CachedPredecessorTitle(
	header session.SessionHeader,
) (sp.ProjectionSnapshot, bool, error) {
	c.calls = append(c.calls, header.ID)
	if c.predecessor == nil {
		return sp.ProjectionSnapshot{}, false, nil
	}
	snapshot, found := c.predecessor(header)
	return snapshot, found, nil
}

// TestColdListUsesAPredecessorTitleHint ports "uses a predecessor title hint
// with zero cold stat or body reads".
func TestColdListUsesAPredecessorTitleHint(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("legacy-title", 100), nil)
	store.put(specHeader("uncached", 200), nil)
	cache := &specProjectionCache{predecessor: func(header session.SessionHeader) (sp.ProjectionSnapshot, bool) {
		if header.ID != "legacy-title" {
			return sp.ProjectionSnapshot{}, false
		}
		return sp.ProjectionSnapshot{
			AsOfSeq: 2,
			Values:  sp.SessionProjectionValues{"title": "Cached predecessor title"},
		}, true
	}}
	h.controller.listState.projectionCache = cache
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows := coolSummaries(value)
	if rows["legacy-title"].Projections == nil || rows["legacy-title"].Projections.Kind != HintsCached {
		t.Fatalf("legacy row = %#v", rows["legacy-title"])
	}
	if encoded := jsonOf(t, rows["legacy-title"].Projections); !strings.Contains(encoded, "Cached predecessor title") {
		t.Fatalf("hints = %s", encoded)
	}
	if rows["uncached"].Blank || rows["uncached"].UpdatedAt != 200 {
		t.Fatalf("uncached row = %#v", rows["uncached"])
	}
	if _, statNs, opens, _, _ := store.calls(); statNs != 0 || opens != 0 {
		t.Fatalf("extra storage reads = stat %d open %d", statNs, opens)
	}
}

// TestColdListServesCachedProjections ports "serves cold rows from current
// cached projections without body access".
func TestColdListServesCachedProjections(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("cached-blank", 100), nil)
	store.put(specHeader("cached-conversation", 200), nil)
	store.put(specHeader("uncached", 300, func(header *session.SessionHeader) {
		header.ParentSession = "session-parent"
		header.Origin = session.OriginSubagent
	}), nil)
	store.put(specHeader("seeded-cold", 450, func(header *session.SessionHeader) { header.IsSeeded = true }), nil)
	missingCwd := session.SessionHeader{Version: session.SessionFormatVersion, ID: "missing-cwd", CreatedAt: 800}
	store.put(missingCwd, nil)
	cache := &specProjectionCache{snapshot: func(header session.SessionHeader) (sp.ProjectionSnapshot, bool) {
		switch header.ID {
		case "cached-blank":
			return sp.ProjectionSnapshot{AsOfSeq: 0, Values: sp.SessionProjectionValues{
				"sessionListMetadata": sessionquery.SessionListMetadata{Blank: true},
			}}, true
		case "cached-conversation":
			return sp.ProjectionSnapshot{AsOfSeq: 1, Values: sp.SessionProjectionValues{
				"sessionListMetadata": sessionquery.SessionListMetadata{Blank: false, LastPromptAt: int64Ptr(1000)},
			}}, true
		case "seeded-cold":
			return sp.ProjectionSnapshot{AsOfSeq: 5, Values: sp.SessionProjectionValues{
				"title":               "Forked title",
				"sessionListMetadata": sessionquery.SessionListMetadata{Blank: false, LastPromptAt: int64Ptr(1200)},
			}}, true
		}
		return sp.ProjectionSnapshot{}, false
	}}
	h.controller.listState.projectionCache = cache
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows := coolSummaries(value)
	if row := rows["cached-blank"]; !row.Blank || row.UpdatedAt != 100 || row.Running {
		t.Fatalf("cached-blank = %#v", row)
	}
	if row := rows["cached-conversation"]; row.Blank || row.UpdatedAt != 1000 {
		t.Fatalf("cached-conversation = %#v", row)
	}
	if row := rows["uncached"]; row.Blank || row.UpdatedAt != 300 ||
		row.ParentSessionID != "session-parent" || row.Origin != session.OriginSubagent {
		t.Fatalf("uncached = %#v", row)
	}
	if _, present := rows["missing-cwd"]; present {
		t.Fatal("a header without cwd was listed")
	}
	if row := rows["seeded-cold"]; row.Blank || row.UpdatedAt != 1200 ||
		row.Projections == nil || row.Projections.Kind != HintsCached {
		t.Fatalf("seeded-cold = %#v", row)
	}
	if _, statNs, opens, _, _ := store.calls(); statNs != 0 || opens != 0 {
		t.Fatalf("extra storage reads = stat %d open %d", statNs, opens)
	}
}

// TestColdListIgnoresPickupAfterTheLatestPrompt ports "ignores pickup and
// non-prompt work after the latest human message".
func TestColdListIgnoresPickupAfterTheLatestPrompt(t *testing.T) {
	h := newTestHost(t, Options{})
	worked := int64(1_000_000)
	// Old work, resumed just now: the log tail would report the pickup.
	seed := coldEvents(t,
		`{"type":"turn/start","seq":0,"time":1000000,"data":{"turn":1}}`,
		`{"type":"user/message","surfaceOp":"append","seq":1,"time":1000000,"data":{"id":"user-1","role":"user",`+
			`"content":[{"type":"text","text":"worked"}],"source":{"kind":"user"}}}`,
		`{"type":"turn/end","seq":2,"time":1000001,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
	target, err := h.sessions.Create(h.root, "resumed-untouched", &session.CreateSessionOptions{
		Seed: seed, Meta: &session.SessionHeaderMeta{Cwd: "/proj", CreatedAt: int64Ptr(500)},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.registerAgent(t, target, agent.StatusIdle)
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	summary, ok := coolSummaries(value)[target.ID()]
	if !ok || summary.UpdatedAt != worked {
		t.Fatalf("summary = %#v", summary)
	}
	if _, err := target.Append("turn/start", map[string]any{"turn": 2}, nil); err != nil {
		t.Fatal(err)
	}
	value, err = h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := coolSummaries(value)[target.ID()].UpdatedAt; got != worked {
		t.Fatalf("after boundary updatedAt = %d, want %d", got, worked)
	}
	prompt, err := target.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("new prompt")}, llm.MessageSource{Kind: llm.SourceUser},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	value, err = h.controller.List(nil, SessionListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := coolSummaries(value)[target.ID()].UpdatedAt; got != prompt.Time {
		t.Fatalf("after prompt updatedAt = %d, want %d", got, prompt.Time)
	}
}

// TestColdHistoryServesTheStoredInterruptedPrefix ports "serves the stored
// interrupted prefix verbatim without activating the session".
func TestColdHistoryServesTheStoredInterruptedPrefix(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-interrupted", 1000), coldEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
	))
	through, before, maxMessages := 0, 1, 10
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: "session-interrupted"},
		ThroughSeq: &through, BeforeSeq: &before, MaxMessages: &maxMessages,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || page.Records[0].Event.Type != "turn/start" ||
		page.Records[0].Event.Seq != 0 || page.Records[0].Event.Time != 1 {
		t.Fatalf("records = %#v", page.Records)
	}
	if _, live := h.sessions.Get("session-interrupted"); live {
		t.Fatal("the cold read activated the Session")
	}
}

// TestColdQueueMutationResumesTheSession ports "resumes a cold session before
// mutating a restored queue row".
func TestColdQueueMutationResumesTheSession(t *testing.T) {
	store := newSpecPersistence()
	h := newLoopHost(t, testImageLimits, store)
	header := specHeader("session-cold-queue-mutation", 1000)
	message := llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("survives restart")}, llm.MessageSource{Kind: llm.SourceUser},
	)
	encoded := jsonOf(t, message)
	store.put(header, coldEvents(t,
		`{"type":"agent/inbox/spliced","seq":0,"time":1001,"data":{"target":"next-turn","start":0,"inserted":[`+encoded+`]}}`,
	))
	value, err := h.controller.UpdateQueue(nil, SessionUpdateQueueRequest{
		SessionID: header.ID, ItemID: messageIDOf(t, message), Action: QueueAction{Kind: "remove"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !value.Accepted {
		t.Fatalf("value = %#v", value)
	}
	resumed, ok := h.agents.Get(header.ID)
	if !ok {
		t.Fatal("the cold queue mutation did not resume the Session")
	}
	if inbox := resumed.Inbox(); inbox != nil {
		if next := inbox.NextTurn(); len(next) != 0 {
			t.Fatalf("restored inbox = %#v", next)
		}
	}
	events := resumed.Session().SnapshotEvents(0, session.SessionLogOffset(resumed.Session().Seq()))
	last := events[len(events)-1]
	if last.Type != "agent/inbox/spliced" {
		t.Fatalf("last event = %s", last.Type)
	}
	var data map[string]any
	if err := last.DecodeData(&data); err != nil {
		t.Fatal(err)
	}
	if data["outcome"] != "canceled" || data["removedCount"] != float64(1) {
		t.Fatalf("splice = %s", jsonOf(t, data))
	}
}

// messageIDOf reports the identity of one message.
func messageIDOf(t *testing.T, message llm.Message) llm.MessageID {
	t.Helper()
	return message.ID
}

// TestColdQueueItemNotFoundWithoutPersistence ports "keeps
// queue-item-not-found for a cold session when no persistence backend is
// composed".
func TestColdQueueItemNotFoundWithoutPersistence(t *testing.T) {
	h := newTestHost(t, Options{})
	_, err := h.controller.UpdateQueue(nil, SessionUpdateQueueRequest{
		SessionID: "session-no-persistence", ItemID: "queued-item", Action: QueueAction{Kind: "remove"},
	})
	if remote := remoteErrorOf(t, err); remote.Code != "session/queue-item-not-found" {
		t.Fatalf("error = %#v", remote)
	}
}

// TestColdResumeDeduplicatesAgentAndSessionLookups ports "deduplicates a cold
// resume across Agent and Session parameters": two resolutions of one cold
// Session share the in-flight resume, which inspects storage once. DSH drives
// the two typert lookups; the same shared-resume contract is observable through
// the controller's public resolution entry.
func TestColdResumeDeduplicatesAgentAndSessionLookups(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-remote-cold", 1000), nil)
	release := make(chan struct{})
	entered := make(chan struct{})
	factory.resumeHook = func(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
		record := store.stored(options.ResumeSessionID)
		restored, err := h.sessions.Create(owner, options.ResumeSessionID, &session.CreateSessionOptions{
			Seed: record.events, Meta: &session.SessionHeaderMeta{Cwd: record.header.Cwd},
		})
		if err != nil {
			return nil, err
		}
		live := &specAgent{id: restored.ID(), session: restored, ctx: owner, status: agent.StatusIdle, inbox: newSpecInbox()}
		if _, err := h.agents.Register(owner, live); err != nil {
			return nil, err
		}
		return &agent.AgentHandle{Agent: live, Dispose: func() error { return nil }}, nil
	}
	type resolution struct {
		result ApiSessionAgentResult
	}
	resolved := make(chan resolution, 2)
	go func() { resolved <- resolution{h.controller.ResolveAgent("session-remote-cold")} }()
	<-entered
	go func() { resolved <- resolution{h.controller.ResolveAgent("session-remote-cold")} }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	first, second := <-resolved, <-resolved
	for _, outcome := range []resolution{first, second} {
		if outcome.result.Error != nil || outcome.result.Agent == nil ||
			outcome.result.Agent.ID() != "session-remote-cold" {
			t.Fatalf("resolution = %#v", outcome.result)
		}
	}
	if factory.resumeCount() != 1 {
		t.Fatalf("resumes = %d, want 1", factory.resumeCount())
	}
	if _, statNs, _, _, _ := store.calls(); statNs != 1 {
		t.Fatalf("stats = %d, want 1", statNs)
	}
}

// TestColdLookupKeepsTheSubagentOwnershipFence ports "preserves the subagent
// ownership fence for cold and live Remote lookups".
func TestColdLookupKeepsTheSubagentOwnershipFence(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-remote-cold-child", 1000, func(header *session.SessionHeader) {
		header.ParentSession = "session-parent"
		header.Origin = session.OriginSubagent
	}), nil)
	liveSession := h.createSession(t, "session-remote-live-child", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: "session-parent", Origin: session.OriginSubagent,
	})
	h.registerAgent(t, liveSession, agent.StatusIdle)
	ownershipFailure := func(result ApiSessionAgentResult) bool {
		remote := gateway.RemoteErrorOf(result.Error)
		return remote != nil && remote.Code == "session/agent-busy"
	}
	if result := h.controller.ResolveAgent("session-remote-cold-child"); !ownershipFailure(result) {
		t.Fatalf("cold resolution = %#v", result)
	}
	if result := h.controller.ResolveAgent(liveSession.ID()); !ownershipFailure(result) {
		t.Fatalf("live resolution = %#v", result)
	}
	if factory.resumeCount() != 0 {
		t.Fatalf("resumes = %d, want 0", factory.resumeCount())
	}
}

// TestColdLookupReappliesTheOwnershipFenceAfterResume ports "reapplies the
// subagent ownership fence after a successful resume publishes the Agent": the
// resume publishes an origin-marked child, and the resolution still refuses it.
func TestColdLookupReappliesTheOwnershipFenceAfterResume(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	store := newSpecPersistence()
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-remote-resumed-child", 1000), nil)
	factory.resumeHook = func(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
		created, err := h.sessions.Create(owner, options.ResumeSessionID, &session.CreateSessionOptions{
			Meta: &session.SessionHeaderMeta{Cwd: "/proj", Origin: session.OriginSubagent},
		})
		if err != nil {
			return nil, err
		}
		live := &specAgent{id: created.ID(), session: created, ctx: owner, status: agent.StatusIdle, inbox: newSpecInbox()}
		if _, err := h.agents.Register(owner, live); err != nil {
			return nil, err
		}
		return &agent.AgentHandle{Agent: live, Dispose: func() error { return nil }}, nil
	}
	result := h.controller.ResolveAgent("session-remote-resumed-child")
	remote := gateway.RemoteErrorOf(result.Error)
	if remote == nil || remote.Code != "session/agent-busy" {
		t.Fatalf("resolution = %#v", result)
	}
	if factory.resumeCount() != 1 {
		t.Fatalf("resumes = %d, want 1", factory.resumeCount())
	}
}

// TestColdChildReadsWithoutAnAgentRejectGenericAdoption ports "reads a cold
// child without an Agent and rejects generic resume or adoption".
func TestColdChildReadsWithoutAnAgentRejectGenericAdoption(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	provideScriptedPersistence(t, h.root, store)
	if _, err := sp.Register(h.root, subagent.SubagentIdentityProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	store.put(specHeader("session-child", 1000, func(header *session.SessionHeader) {
		header.ParentSession = "session-parent"
		header.Origin = session.OriginSubagent
	}), coldEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1,"trigger":{"kind":"message","source":{"kind":"user"}}}}`,
		`{"type":"user/message","surfaceOp":"append","seq":1,"time":2,"data":{"id":"user-1","role":"user",`+
			`"content":[{"type":"text","text":"work"}],"source":{"kind":"user"}}}`,
		`{"type":"subagent/descriptor","seq":2,"time":3,"data":{"version":3,"mode":"continuable",`+
			`"provider":"spawn","label":"child"}}`,
		`{"type":"turn/end","seq":3,"time":4,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	))
	through := 3
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address: SessionAddress{
			Kind: AddressSubagent, ParentSessionID: "session-parent",
			ChildSessionID: "session-child", Mode: "continuable",
		},
		ThroughSeq: &through,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 4 {
		t.Fatalf("records = %d, want 4", len(page.Records))
	}
	if _, live := h.agents.Get("session-child"); live {
		t.Fatal("the cold child read published an Agent")
	}
	_, err = h.controller.Prompt(nil, SessionPromptRequest{
		RequestID: "cold-child-1", SessionID: "session-child", Mode: "queue",
		Content: []PromptContentPart{{Type: "text", Text: "follow up"}},
	})
	remote := remoteErrorOf(t, err)
	if remote.Code != "session/agent-busy" || remote.Details["reason"] != "use subagent delivery for this child session" {
		t.Fatalf("prompt error = %#v", remote)
	}
	_, err = h.controller.Create(nil, SessionCreateRequest{SessionID: "session-child", Cwd: stringPtr("/proj")})
	if remote := remoteErrorOf(t, err); remote.Code != "session/agent-busy" {
		t.Fatalf("create error = %#v", remote)
	}
	if factory.resumeCount() != 0 {
		t.Fatalf("resumes = %d, want 0", factory.resumeCount())
	}
	// One body read serves the page, the prompt and the adopted create.
	if _, _, opens, _, _ := store.calls(); opens != 1 {
		t.Fatalf("body reads = %d, want 1", opens)
	}
}

// stringPtr boxes one string.
func stringPtr(value string) *string { return &value }

// TestColdDescriptorOnlyChildWithoutOriginIsNotOwned ports "no longer treats a
// descriptor-only cold child without origin as subagent-owned".
func TestColdDescriptorOnlyChildWithoutOriginIsNotOwned(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("session-legacy-child", 1000, func(header *session.SessionHeader) {
		header.ParentSession = "session-parent"
	}), coldEvents(t,
		`{"type":"subagent/descriptor","seq":0,"time":1,"data":{"version":3,"mode":"continuable",`+
			`"provider":"spawn","label":"child"}}`,
	))
	factory.resumeFail = errString("registry unavailable in this bench")
	_, err := h.controller.Prompt(nil, SessionPromptRequest{
		RequestID: "legacy-1", SessionID: "session-legacy-child", Mode: "queue",
		Content: []PromptContentPart{{Type: "text", Text: "follow up"}},
	})
	if factory.resumeCount() != 1 {
		t.Fatalf("resumes = %d, want 1", factory.resumeCount())
	}
	if remote := remoteErrorOf(t, err); remote.Code != "gateway/internal" {
		t.Fatalf("error = %#v", remote)
	}
}

// TestColdLiveChildrenAreRejectedFromGenericControls ports "rejects
// origin-marked and runtime-owned live children from generic controls".
func TestColdLiveChildrenAreRejectedFromGenericControls(t *testing.T) {
	h := newTestHost(t, Options{})
	parent := h.createSession(t, "session-parent", &session.SessionHeaderMeta{Cwd: "/proj"})
	h.registerAgent(t, parent, agent.StatusIdle)
	origin := h.createSession(t, "session-origin-child", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: parent.ID(), Origin: session.OriginSubagent,
	})
	child := &specAgent{id: origin.ID(), session: origin, ctx: h.root, status: agent.StatusIdle, inbox: newSpecInbox()}
	if _, err := h.agents.Register(h.root, child); err != nil {
		t.Fatal(err)
	}
	starting := h.createSession(t, "session-starting-child", &session.SessionHeaderMeta{
		Cwd: "/proj", ParentSession: parent.ID(), Origin: session.OriginSubagent,
	})
	_ = starting
	busy := func(err error) bool {
		remote := gateway.RemoteErrorOf(err)
		return remote != nil && remote.Code == "session/agent-busy"
	}
	if _, err := h.controller.Cancel(nil, SessionCancelRequest{SessionID: origin.ID()}); !busy(err) {
		t.Fatalf("cancel error = %#v", err)
	}
	if child.cancelCount() != 0 {
		t.Fatal("a fenced child was cancelled")
	}
	if _, err := h.controller.UpdateQueue(nil, SessionUpdateQueueRequest{
		SessionID: origin.ID(), ItemID: "queued-item", Action: QueueAction{Kind: "remove"},
	}); !busy(err) {
		t.Fatalf("queue error = %#v", err)
	}
	if _, err := h.controller.SelectModel(nil, SessionSelectModelRequest{
		SessionID: starting.ID(), Provider: "p", Model: "m",
	}); !busy(err) {
		t.Fatalf("selectModel error = %#v", err)
	}
	if _, err := h.controller.Create(nil, SessionCreateRequest{SessionID: origin.ID(), Cwd: stringPtr("/proj")}); !busy(err) {
		t.Fatalf("create error = %#v", err)
	}
	if found, ok := h.agents.Get(origin.ID()); !ok || found != child {
		t.Fatalf("the child Agent was replaced: %#v", found)
	}
}

// TestColdOrdinaryForkWithAnAncestorDescriptor ports "does not classify an
// ordinary fork from an inherited ancestor descriptor".
func TestColdOrdinaryForkWithAnAncestorDescriptor(t *testing.T) {
	h := newTestHost(t, Options{})
	h.createSession(t, "session-ordinary-fork", &session.SessionHeaderMeta{Cwd: "/proj"})
	descriptor := coldEvents(t,
		`{"type":"subagent/descriptor","seq":0,"time":1,"data":{"version":3,"mode":"continuable",`+
			`"provider":"spawn","label":"ancestor"}}`,
	)
	created, err := h.sessions.Create(h.root, "session-ordinary-fork-2", &session.CreateSessionOptions{
		Seed: descriptor,
		Meta: &session.SessionHeaderMeta{
			Cwd: "/proj", ParentSession: "session-source", IsSeeded: true,
		},
		InheritedEventCount: logOffsetPtr(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	delivered := make(chan llm.Message, 1)
	stub := &specAgent{
		id: created.ID(), session: created, ctx: h.root, status: agent.StatusIdle,
		inbox: newSpecInbox(), model: specModelFor(t, h, created),
	}
	stub.followup = func(message llm.Message) error {
		delivered <- message
		return nil
	}
	if _, err := h.agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	if _, err := h.controller.Prompt(nil, SessionPromptRequest{
		RequestID: "ordinary-1", SessionID: created.ID(), Mode: "queue",
		Content: []PromptContentPart{{Type: "text", Text: "ordinary work"}},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt was never delivered")
	}
}

// logOffsetPtr boxes one log offset.
func logOffsetPtr(value int) *session.SessionLogOffset {
	offset := session.SessionLogOffset(value)
	return &offset
}

// TestColdPromptCanonicalizesTheBrowserZone ports "canonicalizes a supplied
// browser zone on the exact prompt and rejects invalid names".
func TestColdPromptCanonicalizesTheBrowserZone(t *testing.T) {
	h := newTestHost(t, Options{})
	created := h.createSession(t, "session-browser-zone", &session.SessionHeaderMeta{Cwd: "/proj"})
	stub := &specAgent{id: created.ID(), session: created, ctx: h.root, status: agent.StatusIdle, inbox: newSpecInbox()}
	delivered := make(chan llm.Message, 4)
	stub.followup = func(message llm.Message) error { delivered <- message; return nil }
	if _, err := h.agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	alias := "US/Pacific"
	canonical, ok := timeutil.CanonicalClientTimeZone(alias)
	if !ok {
		t.Fatal("the alias is not usable")
	}
	for index, request := range []SessionPromptRequest{
		{RequestID: "zoned", SessionID: created.ID(), Mode: "queue", ClientTimeZone: alias,
			Content: []PromptContentPart{{Type: "text", Text: "zoned work"}}},
		{RequestID: "utc", SessionID: created.ID(), Mode: "queue", ClientTimeZone: "UTC",
			Content: []PromptContentPart{{Type: "text", Text: "UTC work"}}},
		{RequestID: "headless", SessionID: created.ID(), Mode: "queue",
			Content: []PromptContentPart{{Type: "text", Text: "headless work"}}},
	} {
		if _, err := h.controller.Prompt(nil, request); err != nil {
			t.Fatalf("prompt %d: %v", index, err)
		}
	}
	collected := make([]llm.Message, 0, 3)
	for index := 0; index < 3; index++ {
		select {
		case message := <-delivered:
			collected = append(collected, message)
		case <-time.After(5 * time.Second):
			t.Fatal("no delivered prompt")
		}
	}
	sources := make([]string, len(collected))
	for index, message := range collected {
		sources[index] = jsonOf(t, message.Source)
	}
	joined := strings.Join(sources, "\n")
	if !strings.Contains(joined, `"rpcId":"zoned"`) ||
		!strings.Contains(joined, `"clientTimeZone":"`+canonical+`"`) {
		t.Fatalf("zoned source missing from %s", joined)
	}
	if !strings.Contains(joined, `"rpcId":"utc"`) || !strings.Contains(joined, `"clientTimeZone":"UTC"`) {
		t.Fatalf("UTC source missing from %s", joined)
	}
	if !strings.Contains(joined, `"rpcId":"headless"`) {
		t.Fatalf("headless source missing from %s", joined)
	}
	// An empty string is indistinguishable from an omitted field on the typed
	// Go request (PARITY 偏差), so only the unusable names are asserted.
	for _, invalid := range []string{" UTC", "CST", "Not/A_Real_Zone"} {
		_, err := h.controller.Prompt(nil, SessionPromptRequest{
			RequestID: "invalid-" + invalid, SessionID: created.ID(), Mode: "queue",
			ClientTimeZone: invalid,
			Content:        []PromptContentPart{{Type: "text", Text: "invalid zone"}},
		})
		remote := remoteErrorOf(t, err)
		if remote.Code != "session/invalid-time-zone" ||
			remote.Message != "clientTimeZone must be UTC or a valid IANA Area/Location name" ||
			remote.Details["value"] != invalid {
			t.Fatalf("invalid zone %q error = %#v", invalid, remote)
		}
	}
	for len(delivered) > 0 {
		<-delivered
	}
	if len(delivered) != 0 {
		t.Fatal("an invalid zone delivered a prompt")
	}
}

// TestColdDegenerateComposition ports "lists no cold rows and reports an absent
// point source as not found".
func TestColdDegenerateComposition(t *testing.T) {
	h := newTestHost(t, Options{})
	value, err := h.controller.List(nil, SessionListRequest{})
	if err != nil || len(value.Items) != 0 {
		t.Fatalf("list = %#v, %v", value, err)
	}
	through := -1
	_, err = h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: "session-ghost"},
		ThroughSeq: &through,
	})
	if remote := remoteErrorOf(t, err); remote.Code != "session/not-found" {
		t.Fatalf("page error = %#v", remote)
	}
}

// TestColdMissingDirectReadIsSessionNotFound ports "maps a missing direct
// persistence read to session-not-found".
func TestColdMissingDirectReadIsSessionNotFound(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	provideScriptedPersistence(t, h.root, store)
	through := -1
	_, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: "session-missing"},
		ThroughSeq: &through,
	})
	if remote := remoteErrorOf(t, err); remote.Code != "session/not-found" {
		t.Fatalf("page error = %#v", remote)
	}
	if _, statNs, opens, _, _ := store.calls(); statNs != 1 || opens != 0 {
		t.Fatalf("storage reads = stat %d open %d", statNs, opens)
	}
}

// TestColdPromptRejectsWhitespaceOnlyText ports "rejects whitespace-only text
// parts before delivery or Session events". DSH's image half needs an adapter
// declaring image input modalities; the Go mock adapter declares none, so the
// image branch is recorded as a PARITY deviation.
func TestColdPromptRejectsWhitespaceOnlyText(t *testing.T) {
	h := newTestHost(t, Options{})
	created := h.createSession(t, "session-empty-prompt", nil)
	stub := &specAgent{id: created.ID(), session: created, ctx: h.root, status: agent.StatusIdle, inbox: newSpecInbox()}
	sent := make(chan llm.Message, 4)
	stub.followup = func(message llm.Message) error { sent <- message; return nil }
	stub.steer = func(message llm.Message) error { sent <- message; return nil }
	if _, err := h.agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	initial := created.SnapshotEvents(0, session.SessionLogOffset(created.Seq()))
	for index, content := range [][]PromptContentPart{
		{{Type: "text", Text: ""}},
		{{Type: "text", Text: " \t\n"}, {Type: "text", Text: ""}},
	} {
		mode := "queue"
		if index == 1 {
			mode = "steer"
		}
		_, err := h.controller.Prompt(nil, SessionPromptRequest{
			RequestID: "empty-" + itoa(index), SessionID: created.ID(), Mode: mode, Content: content,
		})
		remote := remoteErrorOf(t, err)
		if remote.Code != "gateway/bad-request" ||
			remote.Message != "prompt content must include non-whitespace text or an attachment" {
			t.Fatalf("error = %#v", remote)
		}
	}
	select {
	case message := <-sent:
		t.Fatalf("a rejected prompt was delivered: %#v", message)
	default:
	}
	after := created.SnapshotEvents(0, session.SessionLogOffset(created.Seq()))
	if len(after) != len(initial) {
		t.Fatalf("session events = %d, want %d", len(after), len(initial))
	}
	for mode, text := range map[string]string{"queue": " queued ", "steer": "steered"} {
		if _, err := h.controller.Prompt(nil, SessionPromptRequest{
			RequestID: "accepted-" + mode, SessionID: created.ID(), Mode: mode,
			Content: []PromptContentPart{{Type: "text", Text: text}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 2 {
		t.Fatalf("delivered = %d, want 2", len(sent))
	}
}

// TestColdPromptMapsASynchronousSendThrow ports "maps a synchronous send throw
// (disposed/invalid input) to agent-busy with the reason attached".
func TestColdPromptMapsASynchronousSendThrow(t *testing.T) {
	h := newTestHost(t, Options{})
	created := h.createSession(t, "session-throwing", nil)
	reason := `agent "session-throwing" lifecycle disposed`
	stub := &specAgent{id: created.ID(), session: created, ctx: h.root, status: agent.StatusIdle, inbox: newSpecInbox()}
	throwing := func(llm.Message) error { return errString(reason) }
	stub.followup, stub.steer = throwing, throwing
	if _, err := h.agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"queue", "steer"} {
		_, err := h.controller.Prompt(nil, SessionPromptRequest{
			RequestID: "throw-" + mode, SessionID: created.ID(), Mode: mode,
			Content: []PromptContentPart{{Type: "text", Text: "x"}},
		})
		remote := remoteErrorOf(t, err)
		// DSH renders the thrown Error as `Error: <message>`; a Go error
		// renders its own text (PARITY 偏差 7), so the reason is the message.
		if remote.Code != "session/agent-busy" ||
			remote.Message != "prompt rejected: "+reason ||
			remote.Details["reason"] != reason {
			t.Fatalf("mode %s error = %#v", mode, remote)
		}
	}
}

// TestColdRacedResumeCollisionIsAgentBusy ports "classifies a raced cold-resume
// ID collision as agent-busy".
func TestColdRacedResumeCollisionIsAgentBusy(t *testing.T) {
	store := newSpecPersistence()
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	provideScriptedPersistence(t, h.root, store)
	store.put(specHeader("race-resume", 1000), nil)
	parent := h.createSession(t, "race-parent", &session.SessionHeaderMeta{Cwd: "/proj"})
	h.registerAgent(t, parent, agent.StatusIdle)
	factory.resumeHook = func(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
		// The parent's `enter()` wins the identity between the pre-resume
		// re-check and publication; the generic resume then collides.
		child, err := h.sessions.Create(owner, options.ResumeSessionID, &session.CreateSessionOptions{
			Meta: &session.SessionHeaderMeta{Cwd: "/proj", ParentSession: parent.ID(), Origin: session.OriginSubagent},
		})
		if err != nil {
			return nil, err
		}
		live := &specAgent{id: child.ID(), session: child, ctx: owner, status: agent.StatusIdle, inbox: newSpecInbox()}
		if _, err := h.agents.Register(owner, live); err != nil {
			return nil, err
		}
		return nil, errString("session id already published")
	}
	_, err := h.controller.SelectModel(nil, SessionSelectModelRequest{
		SessionID: "race-resume", Provider: "p", Model: "m",
	})
	remote := remoteErrorOf(t, err)
	if remote.Code != "session/agent-busy" ||
		remote.Details["reason"] != "use subagent delivery for this child session" {
		t.Fatalf("error = %#v", remote)
	}
}
