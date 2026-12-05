// Port of tests/agent.host.spec.ts, the four remaining cases of the file (the
// identity, cwd, not-found and creation boundaries are in agent_spec_test.go):
//
//	"resumes directly from a retained observation and rejects an invalid
//	 observed header"
//	"projects live Agent contexts and maps missing cold identities through
//	 Typert lookup failures"
//	"returns raced ordinary Agents and ownership failures after resume throws"
//	"identifies a held Session writer without classifying other resume
//	 failures as contention"
//
// Seams: DSH replaces `ctx.agents.resume` with `vi.spyOn(...)`; the Go Agent
// registry reaches it only through the registered factory, so every case below
// installs `specFactory` (nil resume hook = the fixture's ordinary resume) and
// scripts `resumeHook`/`resumeFail`. The `agent` typert Context is resolved
// through the real registry provider (PARITY 偏差 2: the port does not layer
// `ctx.typert.contexts.configureHost('agent')`, so an unknown identity answers
// "not found" instead of the Session-domain error DSH raises).

package sessioncontroller

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

// observedHeader is the spec's `header(id, cwd)` fixture: one Session identity
// with the canonical format version.
func observedHeader(id string) session.SessionHeader {
	return session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 1,
		Cwd: "/workspace", IsSeeded: false,
	}
}

// retainedObservation is the spec's retained observation literal: a prepared
// cut at cursor -1 with an empty (but present) projection baseline.
func retainedObservation(header session.SessionHeader) *sessionquery.SessionObservation {
	return &sessionquery.SessionObservation{
		Source: "prepared", Header: header, Cursor: -1,
		Projections: &sp.ProjectionSnapshot{AsOfSeq: -1, Values: sp.SessionProjectionValues{}},
	}
}

// TestResolveObservedAgentResumesFromARetainedObservation ports "resumes
// directly from a retained observation and rejects an invalid observed header":
// a valid header resumes through the registry with that identity, and a header
// that records no cwd is `session/not-found` (the invalid half is also asserted
// on its own in agent_spec_test.go).
func TestResolveObservedAgentResumesFromARetainedObservation(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	meta := observedHeader("observed-resume")
	h.createSession(t, "observed-resume", &session.SessionHeaderMeta{Cwd: "/workspace"})

	result := h.controller.agents.ResolveObservedAgent(retainedObservation(meta))
	if result.Error != nil {
		t.Fatalf("result = %+v", result.Error)
	}
	if result.Agent == nil || result.Agent.ID() != "observed-resume" {
		t.Fatalf("resolved agent = %#v", result.Agent)
	}
	if factory.resumeCount() != 1 {
		t.Fatalf("resumes = %d, want 1", factory.resumeCount())
	}
	if got := factory.resumes[0].ResumeSessionID; got != "observed-resume" {
		t.Fatalf("resumeSessionId = %q", got)
	}

	invalid := observedHeader("observed-without-cwd")
	invalid.Cwd = ""
	refused := h.controller.agents.ResolveObservedAgent(retainedObservation(invalid))
	if refused.Error == nil || refused.Error.Code != "session/not-found" {
		t.Fatalf("invalid header result = %+v", refused)
	}
}

// TestAgentContextResolvesLiveAgents ports "projects live Agent contexts and
// maps missing cold identities through Typert lookup failures": the `agent`
// Context resolves a live Agent's own context. The unknown-identity half is
// asserted as the port's "not found" answer (PARITY 偏差 2: no
// `contexts.configureHost('agent')` layer, so nothing resumes through it).
func TestAgentContextResolvesLiveAgents(t *testing.T) {
	h := newTestHost(t, Options{})
	if _, err := h.root.Plugin(typertregistry.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	s := h.createSession(t, "live", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := h.registerAgent(t, s, agent.StatusIdle)
	host, ok := typertregistry.Of(h.root).Contexts().GetHost(agent.AgentContext.Key)
	if !ok {
		t.Fatal("Agent Context resolver was not registered")
	}
	resolved, found, err := host.Resolve(context.Background(), "live")
	if err != nil || !found {
		t.Fatalf("context = %v %v", found, err)
	}
	if resolved.FiberID() != live.Ctx().FiberID() {
		t.Fatalf("resolved context = %v, want the live Agent's own context", resolved.FiberID())
	}
	if _, found, err := host.Resolve(context.Background(), "missing"); err != nil || found {
		t.Fatalf("unknown identity = %v %v, want absent", found, err)
	}
}

// TestResolveAgentReturnsARacedPublication ports "returns raced ordinary Agents
// and ownership failures after resume throws": a resume that publishes an
// ordinary Agent and then throws reports that Agent, while one that publishes a
// subagent Session reports the ownership fence.
func TestResolveAgentReturnsARacedPublication(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) {
		h := newTestHost(t, Options{})
		factory := composeSpecFactory(t, h)
		s := h.createSession(t, "ordinary-race", &session.SessionHeaderMeta{Cwd: "/workspace"})
		winner := h.registerAgent(t, s, agent.StatusIdle)
		factory.resumeHook = func(cordis.Context, agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
			return nil, errString("raced publication")
		}
		result := h.controller.agents.ResolveAgent("ordinary-race")
		if result.Error != nil {
			t.Fatalf("result = %+v", result.Error)
		}
		if result.Agent != winner {
			t.Fatalf("agent = %#v, want the raced winner", result.Agent)
		}
	})

	t.Run("subagent", func(t *testing.T) {
		h := newTestHost(t, Options{})
		factory := composeSpecFactory(t, h)
		// The identity is stored but nobody holds an Agent for it, exactly the
		// cold Session the spec's persistence list serves.
		store := newSpecPersistence()
		provideScriptedPersistence(t, h.root, store)
		store.put(observedHeader("child-race"), nil)
		factory.resumeHook = func(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
			if _, err := h.sessions.Create(owner, "child-race", &session.CreateSessionOptions{
				Meta: &session.SessionHeaderMeta{
					Cwd: "/workspace", ParentSession: "parent", Origin: session.OriginSubagent,
				},
			}); err != nil {
				t.Error(err)
			}
			return nil, errString("raced child publication")
		}
		result := h.controller.agents.ResolveAgent("child-race")
		if result.Error == nil || result.Error.Code != "session/agent-busy" {
			t.Fatalf("result = %+v", result)
		}
	})
}

// TestResolveAgentIdentifiesAHeldSessionWriter ports "identifies a held Session
// writer without classifying other resume failures as contention": the
// persistence ownership failure becomes `session/writer-held` with the Session
// detail, and an unrelated failure stays `gateway/internal`.
//
// DSH's second half renames a foreign Error to `SessionAlreadyOwnedError`
// (`resume.mockRejectedValue(Object.assign(new Error(...), { name: ... }))`) to
// prove the check is name-based; Go has one error type per module and no
// duplicated class identities, so the concrete type is the whole rule (PARITY).
func TestResolveAgentIdentifiesAHeldSessionWriter(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	h.createSession(t, "owned-session", &session.SessionHeaderMeta{Cwd: "/workspace"})
	factory.resumeFail = &sessionpersistence.SessionAlreadyOwnedError{SessionID: "owned-session"}
	result := h.controller.agents.ResolveAgent("owned-session")
	if result.Error == nil || result.Error.Code != "session/writer-held" {
		t.Fatalf("result = %+v", result)
	}
	if detail, ok := result.Error.Details["sessionId"]; !ok || detail != "owned-session" {
		t.Fatalf("details = %#v", result.Error.Details)
	}

	factory.resumeFail = errString("unrelated failure")
	unrelated := h.controller.agents.ResolveAgent("owned-session")
	if unrelated.Error == nil || unrelated.Error.Code != "gateway/internal" {
		t.Fatalf("unrelated result = %+v", unrelated)
	}
	if !strings.Contains(unrelated.Error.Message, "unrelated failure") {
		t.Fatalf("message = %q", unrelated.Error.Message)
	}
}
