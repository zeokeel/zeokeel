// Resume coverage (DSH agent-loop resume/startup specs) over the jsonl
// persistence backend.

package agentloop

import (
	"context"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

func jsonlEntry(t *testing.T) pluginEntry {
	return pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": t.TempDir(), "compression": "none"}}
}

func recordSources(t *testing.T, ctx cordis.Context) func() []string {
	var mu sync.Mutex
	var sources []string
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, p coreagent.CreatedPayload) error {
		mu.Lock()
		defer mu.Unlock()
		sources = append(sources, string(p.Agent.ID())+":"+string(p.Source))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sources...)
	}
}

func turnStarts(t *testing.T, s *session.Session) []int {
	var turns []int
	for _, event := range eventsOf(s, session.EventTurnStart) {
		turns = append(turns, decode[session.TurnStartData](t, event).Turn)
	}
	return turns
}

func TestResumeContinuesAPersistedSessionAfterDispose(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two"))), nil, jsonlEntry(t))
	sources := recordSources(t, h.root)
	created, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "resumable", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	send(t, created.Agent, "first")
	waitIdle(t, created.Agent)
	if err := created.Dispose(); err != nil {
		t.Fatal(err)
	}

	resumed, err := h.agents.Resume(h.root, coreagent.ResumeAgentOptions{
		ResumeSessionID: "resumable", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resumed.Dispose() }()
	send(t, resumed.Agent, "second")
	waitIdle(t, resumed.Agent)
	s := resumed.Agent.Session()
	if got := userTexts(t, s); len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("user texts %v", got)
	}
	if got := turnStarts(t, s); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("turns %v", got)
	}
	if lastTurnEnd(t, s).Kind != session.TurnEndCompleted {
		t.Fatalf("end %v", lastTurnEnd(t, s))
	}
	if got := sources(); len(got) != 2 || got[0] != "resumable:startup" || got[1] != "resumable:resume" {
		t.Fatalf("sources %v", got)
	}
}

func TestResumeClosesAnInterruptedPersistedTurn(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("after"))), nil, jsonlEntry(t))
	persistence, _ := cordis.Get(h.root, sessionpersistence.Key)
	seedSession, err := session.NewSession("crashed", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := persistence.Create(context.Background(), seedSession.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var events []session.SessionEvent
	for _, literal := range []string{
		`{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`,
	} {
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

	resumed, err := h.agents.Resume(h.root, coreagent.ResumeAgentOptions{
		ResumeSessionID: "crashed", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resumed.Dispose() }()
	s := resumed.Agent.Session()
	if lastTurnEnd(t, s).Kind != session.TurnEndInterrupted {
		t.Fatalf("closers %v", eventTypes(s))
	}
	send(t, resumed.Agent, "again")
	waitIdle(t, resumed.Agent)
	if got := turnStarts(t, s); len(got) != 2 || got[1] != 2 {
		t.Fatalf("turns %v", got)
	}
	if lastTurnEnd(t, s).Kind != session.TurnEndCompleted {
		t.Fatalf("end %v", eventTypes(s))
	}
}

func TestResumeWithoutPersistenceFails(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	_, err := h.agents.Resume(h.root, coreagent.ResumeAgentOptions{ResumeSessionID: "absent"})
	if err == nil || err.Error() != "cannot resume: session persistence is not configured (load a dsh-session-persistence backend)" {
		t.Fatalf("err %v", err)
	}
}

func TestResumeOfAMissingSessionFailsWithoutLeavingAnAgent(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil, jsonlEntry(t))
	if _, err := h.agents.Resume(h.root, coreagent.ResumeAgentOptions{ResumeSessionID: "absent"}); err == nil {
		t.Fatal("resume of a missing session succeeded")
	}
	if a, _ := h.agents.Get("absent"); a != nil {
		t.Fatal("agent left registered")
	}
}
