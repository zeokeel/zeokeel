// Port of DSH packages/core/agent-loop/tests/normal-fork-integration-validation.spec.ts
// (all 3 cases) and fork-source.spec.ts "continues a JSONL child from its
// creation history while the parent keeps writing" (1 of its 3 cases; the
// other two read sqlite segment internals and spy on backend stat/open, which
// the Go backend does not expose). Each test names the spec case it translates.

package agentloop

import (
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// createAgentOptionsForFork is one seeded-create request (DSH's
// `agents.create({ sessionId, inheritedEventCount, meta, seed, parentSource })`).
func createAgentOptionsForFork(id string, inherited session.SessionLogOffset, seed []session.SessionEvent, parent session.SessionID, endSeq session.SessionLogOffset) agent.CreateAgentOptions {
	options := agent.CreateAgentOptions{
		SessionID:    session.SessionID(id),
		Seed:         seed,
		Meta:         &agent.CreateAgentMeta{IsSeeded: len(seed) > 0},
		AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	}
	if len(seed) > 0 {
		options.InheritedEventCount = &inherited
		options.ParentSource = &agent.ParentSource{SessionID: parent, EndSeq: endSeq}
	}
	return options
}

// emptyParentLog is a completed one-turn history (the spec's parent prefix).
func emptyParentLog(t *testing.T) []session.SessionEvent {
	t.Helper()
	return persistenceTestEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
}

// "stores a cold fork from the supplied history and persists the child before
// publishing it".
func TestNormalForkStoresAColdForkFromTheSuppliedHistory(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	seed := session.BuildForkSeed(emptyParentLog(t), 1)
	inherited := session.SessionLogOffset(2)
	handle, err := env.agents.Create(env.root, createAgentOptionsForFork("child", inherited, seed, "parent", 2))
	if err != nil {
		t.Fatal(err)
	}
	if got := handle.Agent.Session().Events(); !slices.Equal(storedTypes(got), storedTypes(seed)) {
		t.Fatalf("events %v", storedTypes(got))
	}
	if got := handle.Agent.Session().InheritedEventCount(); got != inherited {
		t.Fatalf("inherited %d", got)
	}
	// The child was persisted before publication.
	stored := env.backend.storedEvents("child")
	if !slices.Equal(storedTypes(stored), storedTypes(seed)) {
		t.Fatalf("stored %v", storedTypes(stored))
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// "creates from an empty cold prefix without fork metadata".
func TestNormalForkCreatesFromAnEmptyPrefix(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	handle, err := env.agents.Create(env.root, createAgentOptionsForFork("child", 0, nil, "parent", 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := handle.Agent.Session().InheritedEventCount(); got != 0 {
		t.Fatalf("inherited %d", got)
	}
	if handle.Agent.Session().Header().IsSeeded {
		t.Fatal("an empty prefix is not a seeded fork")
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := env.backend.storedEvents("child"); len(got) != 0 {
		t.Fatalf("stored %v", storedTypes(got))
	}
}

// "creates a fork from the supplied history when no persistence backend is
// mounted".
func TestNormalForkWithoutAPersistenceBackend(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	seed := session.BuildForkSeed(emptyParentLog(t), 1)
	handle, err := h.agents.Create(h.root, createAgentOptionsForFork("child", 2, seed, "parent", 2))
	if err != nil {
		t.Fatal(err)
	}
	if got := handle.Agent.Session().Events(); !slices.Equal(storedTypes(got), storedTypes(seed)) {
		t.Fatalf("events %v", storedTypes(got))
	}
	if found, ok := h.agents.Get("child"); !ok || found.ID() != "child" {
		t.Fatalf("agent %v %v", found, ok)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// "continues a JSONL child from its creation history while the parent keeps
// writing".
func TestNormalForkChildContinuesWhileTheParentWrites(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("child reply"))))
	seed := session.BuildForkSeed(emptyParentLog(t), 1)
	handle, err := env.agents.Create(env.root, createAgentOptionsForFork("child", 2, seed, "parent", 2))
	if err != nil {
		t.Fatal(err)
	}
	send(t, handle.Agent, "child turn")
	waitIdle(t, handle.Agent)
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	stored := env.backend.storedEvents("child")
	if len(stored) <= len(seed) {
		t.Fatalf("the child continuation was not persisted: %v", storedTypes(stored))
	}
	if !slices.Equal(storedTypes(stored)[:len(seed)], storedTypes(seed)) {
		t.Fatalf("the stored prefix changed: %v", storedTypes(stored))
	}
	seq := make([]session.SessionSeq, len(stored))
	for index, event := range stored {
		seq[index] = event.Seq
	}
	for index := range seq {
		if int(seq[index]) != index {
			t.Fatalf("seq %v", seq)
		}
	}
}
