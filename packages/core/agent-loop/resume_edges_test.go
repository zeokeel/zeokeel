// Port of selected DSH packages/core/agent-loop/tests/resume.spec.ts cases
// (factory identity, interrupted-tool repair, torn tails, fork lineage, and
// the no-persistence rejection) over the jsonl backend.

package agentloop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

func TestResumeCreateAgentUsesTheCallerSuppliedIdentity(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("hi"))), nil, jsonlEntry(t))
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "custom-session", Meta: &coreagent.CreateAgentMeta{Cwd: "/w"},
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Dispose() }()
	if handle.Agent.ID() != "custom-session" {
		t.Fatalf("id = %s", handle.Agent.ID())
	}
	header := handle.Agent.Session().Header()
	if header.Cwd != "/w" {
		t.Fatalf("cwd = %q", header.Cwd)
	}
}

func TestResumeRejectsADuplicateIdentityWithoutOrphaning(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil, jsonlEntry(t))
	first, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{SessionID: "sess-a"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Dispose() }()
	if _, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{SessionID: "sess-a"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate error = %v", err)
	}
	if got := len(h.store.List()); got != 1 {
		t.Fatalf("live sessions = %d", got)
	}
}

func TestResumeCreateAgentWorksWithoutMeta(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("hi"))), nil, jsonlEntry(t))
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{SessionID: "nometa-session"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Dispose() }()
	if handle.Agent.ID() != "nometa-session" || handle.Agent.Session().Header().Cwd != "" {
		t.Fatalf("header = %+v", handle.Agent.Session().Header())
	}
}

// seedStoredSession writes the exact events through a persistence write
// handle, simulating a crash after they committed (DSH `seedStoredSession`).
func seedStoredSession(t *testing.T, ctx cordis.Context, id session.SessionID, literals []string) {
	t.Helper()
	persistence, ok := cordis.Get(ctx, sessionpersistence.Key)
	if !ok || persistence == nil {
		t.Fatal("session persistence missing")
	}
	seedSession, err := session.NewSession(id, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := persistence.Create(context.Background(), seedSession.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var events []session.SessionEvent
	for _, literal := range literals {
		value, err := sf.ParseJSON([]byte(literal))
		if err != nil {
			t.Fatal(err)
		}
		event, err := session.EventFromValue(value)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if err := handle.Append(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeClosesAnInterruptedToolCallDurably(t *testing.T) {
	root := t.TempDir()
	h := newHarness(t, newMockAdapter(), nil, pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}})
	seedStoredSession(t, h.root, "interrupted-tool-resume", []string{
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`,
		`{"type":"assistant/message","seq":2,"time":2,"surfaceOp":"append","data":{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"m1","content":[{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`,
		`{"type":"tool/call","seq":3,"time":2,"data":{"turn":1,"step":1,"callId":"call-1","name":"bash","arguments":"{}"}}`,
	})
	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}

	// Second lifecycle over the same root.
	h2 := newHarness(t, newMockAdapter(), nil, pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}})
	handle, err := h2.agents.Resume(h2.root, coreagent.ResumeAgentOptions{ResumeSessionID: "interrupted-tool-resume"})
	if err != nil {
		t.Fatal(err)
	}
	stored := handle.Agent.Session().Events()
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}

	types := typesOf(stored)
	want := []string{"turn/start", "step/start", "assistant/message", "tool/call", "tool/result", "step/end", "turn/end", "session/end-seed"}
	if !slices.Equal(types, want) {
		t.Fatalf("types = %v", types)
	}
	for index, event := range stored {
		if int(event.Seq) != index {
			t.Fatalf("event %d has seq %d", index, event.Seq)
		}
	}
	result := stored[4]
	if !slices.Equal(result.SourceEventSeqs, []session.SessionSeq{3}) {
		t.Fatalf("sourceEventSeqs = %v", result.SourceEventSeqs)
	}
	errorCode := getNestedString(t, result.Data, "error", "code")
	if errorCode != session.ToolOutcomeUnknown {
		t.Fatalf("error code = %q", errorCode)
	}
	reason := decode[session.TurnEndData](t, stored[6]).Reason
	if reason.Kind != session.TurnEndInterrupted {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestResumeOverATornPhysicalTailContinuesFromTheCommittedPrefix(t *testing.T) {
	root := t.TempDir()
	h := newHarness(t, newMockAdapter(), nil, pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}})
	seedStoredSession(t, h.root, "torn-tail-resume", []string{
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
	})
	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	var logPath string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(path, ".jsonl") {
			logPath = path
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if logPath == "" {
		t.Fatal("no jsonl log found")
	}
	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"type":"assistant/chunk","seq":1,"ti`); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	h2 := newHarness(t, newMockAdapter(), nil, pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}})
	handle, err := h2.agents.Resume(h2.root, coreagent.ResumeAgentOptions{ResumeSessionID: "torn-tail-resume"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, event := range handle.Agent.Session().Events() {
		got = append(got, event.Type+"@"+itoaInt(int(event.Seq)))
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	want := []string{"turn/start@0", "turn/end@1", "session/end-seed@2"}
	if !slices.Equal(got, want) {
		t.Fatalf("events = %v", got)
	}
}

func TestResumePreservesForkLineageAndDepth(t *testing.T) {
	seed := []session.SessionEvent{
		mustEvent(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		mustEvent(t, `{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
	}
	cut := session.SessionLogOffset(len(seed))
	depth := 1
	root := t.TempDir()
	h := newHarness(t, newMockAdapter(), nil, pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}})
	created, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "forked-sess", Seed: seed, InheritedEventCount: &cut,
		Meta: &coreagent.CreateAgentMeta{
			Cwd: "/w", ParentSession: "parent-sess", IsSeeded: true, DelegationDepth: &depth,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}

	h2 := newHarness(t, newMockAdapter(), nil, pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}})
	handle, err := h2.agents.Resume(h2.root, coreagent.ResumeAgentOptions{ResumeSessionID: "forked-sess"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Dispose() }()
	header := handle.Agent.Session().Header()
	if header.ParentSession != "parent-sess" || header.Cwd != "/w" || !header.IsSeeded {
		t.Fatalf("header = %+v", header)
	}
	if handle.Agent.Session().InheritedEventCount() != session.SessionLogOffset(len(seed)) {
		t.Fatalf("inheritedEventCount = %d", handle.Agent.Session().InheritedEventCount())
	}
	if header.DelegationDepth == nil || *header.DelegationDepth != 1 {
		t.Fatalf("delegationDepth = %v", header.DelegationDepth)
	}
}

func TestResumeRejectsWithoutSessionPersistence(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	if _, err := h.agents.Resume(h.root, coreagent.ResumeAgentOptions{ResumeSessionID: "nope"}); err == nil || !strings.Contains(err.Error(), "session persistence is not configured") {
		t.Fatalf("resume error = %v", err)
	}
}

func mustEvent(t *testing.T, literal string) session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(literal))
	if err != nil {
		t.Fatal(err)
	}
	event, err := session.EventFromValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func typesOf(events []session.SessionEvent) []string {
	out := make([]string, len(events))
	for i, event := range events {
		out[i] = event.Type
	}
	return out
}

func getNestedString(t *testing.T, data any, path ...string) string {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var current any
	if err := json.Unmarshal(raw, &current); err != nil {
		t.Fatal(err)
	}
	for _, key := range path {
		record, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = record[key]
	}
	value, _ := current.(string)
	return value
}
