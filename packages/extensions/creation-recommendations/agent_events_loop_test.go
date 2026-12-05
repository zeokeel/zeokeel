// Real-loop evidence for the two Agent lifecycle listeners: a resumed Agent
// re-confirms the cards of its own Session when it is created, and its
// disposal reaches the service. The loop, the Session store, the jsonl
// persistence, the resume transaction and the card view are production ones.

package creationrecommendations

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// TestResumingAnAgentConfirmsItsOwnCards is the real-loop form of the
// `agent/created` listener: the row exists first, so only that listener can
// reconcile the resumed Session's cards.
func TestResumingAnAgentConfirmsItsOwnCards(t *testing.T) {
	h := fixture(t, &fakeManager{})
	mustPlugin(t, h.root, session.Plugin{}, nil)
	mustPlugin(t, h.root, llm.Plugin{}, nil)
	if _, err := agentlooptestkit.MountHarness(h.root); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, h.root, sessionpersistencejsonl.Plugin{}, map[string]any{"root": filepath.Join(t.TempDir()), "compression": "none"})
	adapter := agentlooptestkit.NewMockAdapter()
	runtime, _ := cordis.Get(h.root, llm.Key)
	if _, err := runtime.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(h.root, agent.Key)
	created, err := agents.Create(h.root, agent.CreateAgentOptions{
		SessionID: session.SessionID("pages-resumed"), AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	bundleName := ReservedPrefix + "resume"
	cardID := actioncards.ActionCardId("card-resume-1")
	if err := h.cards.Record(created.Agent, actioncards.ActionCardDecision{
		CardID: cardID, Action: Action, Phase: PhaseInstalling,
		Data: mustData(t, PageData{Slot: SlotPage, BundleName: &bundleName}),
	}); err != nil {
		t.Fatal(err)
	}
	if err := created.Dispose(); err != nil {
		t.Fatal(err)
	}
	resumed, err := agents.Resume(h.root, agent.ResumeAgentOptions{
		ResumeSessionID: session.SessionID("pages-resumed"), AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		decision, ok := h.cards.View(resumed.Agent.Session()).Decisions[string(cardID)]
		if ok && decision.Phase == PhaseInterrupted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the resumed Agent did not reconcile its card: %+v (%v)", decision, ok)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := resumed.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// TestADisposedAgentStopsItsOwnCreationJob is the real-loop form of the
// `agent/disposed` listener: the running service owns the job, the Agent is a
// production one, and the card is recorded as interrupted exactly as a closed
// window would leave it.
func TestADisposedAgentStopsItsOwnCreationJob(t *testing.T) {
	h := hostOnly(t, &fakeManager{})
	mustPlugin(t, h.root, session.Plugin{}, nil)
	mustPlugin(t, h.root, llm.Plugin{}, nil)
	if _, err := agentlooptestkit.MountHarness(h.root); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter()
	runtime, _ := cordis.Get(h.root, llm.Key)
	if _, err := runtime.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	pages := &personalizedPages{ctx: h.root, jobs: map[string]*creationJob{}, stopped: make(chan struct{})}
	if err := pages.start(); err != nil {
		t.Fatal(err)
	}
	cards, _ := h.root.Get(actioncards.Key)
	agents, _ := cordis.Get(h.root, agent.Key)
	created, err := agents.Create(h.root, agent.CreateAgentOptions{
		SessionID: session.SessionID("pages-disposed"), AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cardID := actioncards.ActionCardId("card-disposed-1")
	bundleName := ReservedPrefix + "disposed"
	if err := cards.Record(created.Agent, actioncards.ActionCardDecision{
		CardID: cardID, Action: Action, Phase: PhaseCreating,
		Data: mustData(t, PageData{Slot: SlotPage, BundleName: &bundleName}),
	}); err != nil {
		t.Fatal(err)
	}
	cancelled := false
	done := make(chan struct{})
	var once sync.Once
	pages.mu.Lock()
	pages.jobs["job-1"] = &creationJob{
		parent: created.Agent, childID: session.SessionID("creator"), done: done,
		card: pageCard{CardID: cardID, Phase: PhaseCreating, PageData: PageData{Slot: SlotPage, BundleName: &bundleName}},
		// The job settles when it is cancelled, as a real Creator does.
		cancel: func() { cancelled = true; once.Do(func() { close(done) }) },
	}
	pages.mu.Unlock()
	if err := created.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !cancelled {
		t.Fatal("the disposed Agent's creation job was not cancelled")
	}
	if decision := cards.View(created.Agent.Session()).Decisions[string(cardID)]; decision.Phase != PhaseInterrupted {
		t.Fatalf("card after disposal: %+v", decision)
	}
}
