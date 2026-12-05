// Specs (Go-only) for the lookup overlay `ApiSessionAgentController.Initialize`
// installs: DSH `session-cold.host.spec.ts` (a cold Session named by an `agent`
// lookup resumes into its Agent; an unknown one keeps `session/not-found`; a
// subagent Session keeps `session/agent-busy`) and
// `packages/api/session-controller/src/agent.ts:126-146`.

package sessioncontroller

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/context/file-reference"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

// lookupFactory is the agent-loop seam for these specs: it resumes a Session
// from the store, publishes the Agent the way the loop does (so a later
// resolution finds it live, as in DSH), and records every resume.
type lookupFactory struct {
	sessions *session.SessionStore
	agents   *agent.AgentRegistry

	mu      sync.Mutex
	resumes []session.SessionID
}

func (f *lookupFactory) CreateAgent(cordis.Context, agent.CreateAgentOptions) (*agent.AgentHandle, error) {
	return nil, errors.New("unexpected agent creation")
}

func (f *lookupFactory) Resume(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
	f.mu.Lock()
	f.resumes = append(f.resumes, options.ResumeSessionID)
	f.mu.Unlock()
	stored, ok := f.sessions.Get(options.ResumeSessionID)
	if !ok {
		return nil, &ApiSessionNotFound{SessionID: options.ResumeSessionID}
	}
	detach, err := f.agents.Register(owner, agenttest.WithSession(owner, stored))
	if err != nil {
		return nil, err
	}
	resumed, ok := f.agents.Get(options.ResumeSessionID)
	if !ok {
		detach()
		return nil, errors.New("the resumed agent was not published")
	}
	return &agent.AgentHandle{Agent: resumed, Dispose: func() error { detach(); return nil }}, nil
}

// resumeCount reports how many resumes this factory performed.
func (f *lookupFactory) resumeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.resumes)
}

// stubFileReferences is the `ctx.fileReferences` provider seam: it records the
// Agent and query it receives and answers one fixed candidate.
type stubFileReferences struct {
	mu     sync.Mutex
	calls  int
	agent  agent.Agent
	query  string
	answer []filereference.FileReferenceCandidate
}

func (s *stubFileReferences) List(_ context.Context, target agent.Agent, query string) ([]filereference.FileReferenceCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls, s.agent, s.query = s.calls+1, target, query
	return append([]filereference.FileReferenceCandidate(nil), s.answer...), nil
}

// lastCall reports the recorded provider call.
func (s *stubFileReferences) lastCall() (calls int, target agent.Agent, query string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.agent, s.query
}

// lookupHost is one composed Host with the resume factory and the file-reference
// seam these specs drive.
type lookupHost struct {
	host     *gatewaytest.Host
	sessions *session.SessionStore
	factory  *lookupFactory
	fileRefs *stubFileReferences
}

// composeLookupHost composes the controller over the real Host transport with
// the two seams the fixtures do not need real (the file-reference provider and
// the agent factory).
func composeLookupHost(t *testing.T) *lookupHost {
	t.Helper()
	composed := &lookupHost{fileRefs: &stubFileReferences{
		answer: []filereference.FileReferenceCandidate{
			{Path: "src/main.go", Kind: filereference.KindFile},
			{Path: "src/util/", Kind: filereference.KindDirectory},
		},
	}}
	composed.host = gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sp.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agent.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: llm.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &commands.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: fslocal.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": defaultSelection.Provider, "model": defaultSelection.Model,
		}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(&testAttachmentStore{limits: testImageLimits}))
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}, Config: nil},
		gatewaytest.Step{Plugin: fileupload.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-file-references", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(filereference.Key, filereference.FileReferenceService(composed.fileRefs))
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-agent-factory", provide: func(ctx cordis.Context) error {
			sessions, err := cordis.Require(ctx, session.Key)
			if err != nil {
				return err
			}
			agents, err := cordis.Require(ctx, agent.Key)
			if err != nil {
				return err
			}
			composed.sessions = sessions
			composed.factory = &lookupFactory{sessions: sessions, agents: agents}
			_, err = agents.SetFactory(ctx, composed.factory)
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &Plugin{}, Config: nil},
	)
	return composed
}

// createColdSession stores one Session nobody holds an Agent for.
func (h *lookupHost) createColdSession(t *testing.T, id string, meta *session.SessionHeaderMeta) {
	t.Helper()
	if _, err := h.sessions.Create(h.host.Root, session.SessionID(id), &session.CreateSessionOptions{Meta: meta}); err != nil {
		t.Fatal(err)
	}
}

// TestColdFileReferencesListResumesTheSession is the K-2 acceptance: a cold
// Session named by `agentId` resumes into its Agent and the provider answers
// with candidates, instead of the gateway reporting a missing lookup.
func TestColdFileReferencesListResumesTheSession(t *testing.T) {
	h := composeLookupHost(t)
	h.createColdSession(t, "cold-refs", &session.SessionHeaderMeta{Cwd: "/workspace"})
	status, body := h.host.Call(t, "fileReferences/list", `{"agentId":"cold-refs","query":"src/"}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	want := gatewaytest.Value(`[{"path":"src/main.go","kind":"file"},{"path":"src/util/","kind":"directory"}]`)
	if body != want {
		t.Fatalf("body = %s, want %s", body, want)
	}
	calls, target, query := h.fileRefs.lastCall()
	if calls != 1 || target == nil || target.ID() != "cold-refs" || query != "src/" {
		t.Fatalf("provider call = %d %v %q", calls, target, query)
	}
	if got := h.factory.resumeCount(); got != 1 {
		t.Fatalf("resumes = %d, want 1", got)
	}
}

// TestColdFileReferencesListKeepsSessionNotFound asserts the failure shape for
// an identity persistence does not hold: DSH's `session/not-found`, not a
// gateway lookup failure.
func TestColdFileReferencesListKeepsSessionNotFound(t *testing.T) {
	h := composeLookupHost(t)
	status, body := h.host.Call(t, "fileReferences/list", `{"agentId":"absent","query":"src/"}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	// DSH `new RemoteError('session/not-found', `session "${sessionId}" not found`,
	// { sessionId })`: the code, the message and the detail key are the
	// Session domain's, not the gateway's lookup codes.
	want := `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"session/not-found","message":"session \"absent\" not found","details":{"sessionId":"absent"}}}}`
	if body != want {
		t.Fatalf("body = %s, want %s", body, want)
	}
	if strings.Contains(body, "gateway/lookup-failed") || strings.Contains(body, "gateway/lookup-not-found") {
		t.Fatalf("the Session error was rewritten: %s", body)
	}
	if got := h.factory.resumeCount(); got != 0 {
		t.Fatalf("resumes = %d, want 0", got)
	}
	if calls, _, _ := h.fileRefs.lastCall(); calls != 0 {
		t.Fatalf("provider calls = %d, want 0", calls)
	}
}

// TestLookupKeepsTheSubagentOwnershipFence asserts a subagent Session is
// rejected with `session/agent-busy` and never resumed (DSH
// `session-cold.host.spec.ts:456`).
func TestLookupKeepsTheSubagentOwnershipFence(t *testing.T) {
	h := composeLookupHost(t)
	h.createColdSession(t, "child", &session.SessionHeaderMeta{
		Cwd: "/workspace", Origin: session.OriginSubagent, ParentSession: "parent",
	})
	status, body := h.host.Call(t, "fileReferences/list", `{"agentId":"child","query":"src/"}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if !strings.Contains(body, `"code":"session/agent-busy"`) {
		t.Fatalf("body = %s", body)
	}
	if got := h.factory.resumeCount(); got != 0 {
		t.Fatalf("resumes = %d, want 0", got)
	}
}

// TestLookupResumeServesBothTheAgentAndSessionLookups asserts one cold resume
// serves the `agent` and `session` lookups: the second resolution finds the
// published Agent (DSH `session-cold.host.spec.ts:414`,
// `deduplicates a cold resume across Agent and Session parameters`).
func TestLookupResumeServesBothTheAgentAndSessionLookups(t *testing.T) {
	h := composeLookupHost(t)
	h.createColdSession(t, "cold-both", &session.SessionHeaderMeta{Cwd: "/workspace"})
	lookups := typertregistry.Of(h.host.Root).Lookups()
	agentLookup, ok := lookups.Get(agent.AgentLookup.Key)
	if !ok || agentLookup.Resolve == nil {
		t.Fatal("the agent lookup has no resolver")
	}
	sessionLookup, ok := lookups.Get(session.SessionLookup.Key)
	if !ok || sessionLookup.Resolve == nil {
		t.Fatal("the session lookup has no resolver")
	}
	// The gateway hands lookup resolvers the raw wire value.
	resolved, err := agentLookup.Resolve(context.Background(), json.RawMessage(`"cold-both"`))
	if err != nil {
		t.Fatal(err)
	}
	resumed, ok := resolved.(agent.Agent)
	if !ok || resumed.ID() != "cold-both" {
		t.Fatalf("agent lookup resolved %#v", resolved)
	}
	resolved, err = sessionLookup.Resolve(context.Background(), "cold-both")
	if err != nil {
		t.Fatal(err)
	}
	attached, ok := resolved.(*session.Session)
	if !ok || attached.ID() != "cold-both" {
		t.Fatalf("session lookup resolved %#v", resolved)
	}
	if got := h.factory.resumeCount(); got != 1 {
		t.Fatalf("resumes = %d, want 1", got)
	}
}

// TestLookupResolverIgnoresAnUnknownIdentityShape asserts a resolver answers
// "absent" (nil) instead of failing for a value that is not a Session id, so
// the gateway reports its own lookup-not-found.
func TestLookupResolverIgnoresAnUnknownIdentityShape(t *testing.T) {
	h := composeLookupHost(t)
	lookups := typertregistry.Of(h.host.Root).Lookups()
	agentLookup, ok := lookups.Get(agent.AgentLookup.Key)
	if !ok || agentLookup.Resolve == nil {
		t.Fatal("the agent lookup has no resolver")
	}
	resolved, err := agentLookup.Resolve(context.Background(), json.RawMessage(`42`))
	if err != nil || resolved != nil {
		t.Fatalf("resolved %#v, %v", resolved, err)
	}
	if got := h.factory.resumeCount(); got != 0 {
		t.Fatalf("resumes = %d, want 0", got)
	}
}
