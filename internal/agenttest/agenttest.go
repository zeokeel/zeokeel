// Package agenttest is Go-only test glue (DSH: the stub agents written in
// each spec and `@deepseek-ai/dsh-agent-loop-testkit`'s unsupportedModel):
// a minimal agent.Agent double backed by a real Session, for packages that
// consume the `agents` registry and the `agent` lookup before the loop
// exists.
package agenttest

import (
	"context"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// CancelCall is one recorded Agent.Cancel call.
type CancelCall struct {
	Cause   session.AgentCancelCause
	Options *agent.CancelOptions
}

// Stub is an agent.Agent double: identity, Session, scoped Context, a
// settable status, and recorded cancels. Driving methods are no-ops.
type Stub struct {
	id      session.SessionID
	session *session.Session
	ctx     cordis.Context
	options agent.AgentOptions
	model   agent.Model

	mu      sync.Mutex
	status  agent.AgentStatus
	cancels []CancelCall
}

// New builds a stub whose Session is a fresh session with the given origin
// ("" for an ordinary Session). ctx is the agent-scoped Context.
func New(ctx cordis.Context, id string, origin session.SessionOrigin) *Stub {
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), Origin: origin}
	s, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
	if err != nil {
		panic(err)
	}
	return WithSession(ctx, s)
}

// WithSession builds a stub over an existing Session (its id is the agent id).
func WithSession(ctx cordis.Context, s *session.Session) *Stub {
	return &Stub{id: s.ID(), session: s, ctx: ctx, model: UnsupportedModel(), status: agent.StatusIdle}
}

// SetID overrides the agent id (to exercise identity mismatches).
func (s *Stub) SetID(id session.SessionID) { s.id = id }

// SetModel replaces the model access.
func (s *Stub) SetModel(model agent.Model) { s.model = model }

// SetStatus flips the reported status.
func (s *Stub) SetStatus(status agent.AgentStatus) {
	s.mu.Lock()
	s.status = status
	s.mu.Unlock()
}

// Cancels returns the recorded Cancel calls.
func (s *Stub) Cancels() []CancelCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]CancelCall(nil), s.cancels...)
}

// ID implements agent.Agent.
func (s *Stub) ID() session.SessionID { return s.id }

// Options implements agent.Agent.
func (s *Stub) Options() *agent.AgentOptions { return &s.options }

// Session implements agent.Agent.
func (s *Stub) Session() *session.Session { return s.session }

// Model implements agent.Agent.
func (s *Stub) Model() agent.Model { return s.model }

// Inbox implements agent.Agent (an always-empty inbox).
func (s *Stub) Inbox() agent.Inbox { return emptyInbox{} }

// Status implements agent.Agent.
func (s *Stub) Status() agent.AgentStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Ctx implements agent.Agent.
func (s *Stub) Ctx() cordis.Context { return s.ctx }

// Cancel implements agent.Agent by recording the call.
func (s *Stub) Cancel(cause session.AgentCancelCause, options *agent.CancelOptions) error {
	s.mu.Lock()
	s.cancels = append(s.cancels, CancelCall{cause, options})
	s.mu.Unlock()
	return nil
}

// WhenIdle implements agent.Agent.
func (s *Stub) WhenIdle(context.Context) error { return nil }

// RunMaintenance implements agent.Agent by running the task immediately.
func (s *Stub) RunMaintenance(task func(signal context.Context) (any, error)) (any, error) {
	return task(context.Background())
}

// Send implements agent.Agent (no-op).
func (s *Stub) Send(llm.Message, agent.InboxTarget, bool) error { return nil }

// Followup implements agent.Agent (no-op).
func (s *Stub) Followup(llm.Message) error { return nil }

// Steer implements agent.Agent (no-op).
func (s *Stub) Steer(llm.Message) error { return nil }

// Inject implements agent.Agent (no-op).
func (s *Stub) Inject(llm.Message) error { return nil }

type unsupportedModel struct{}

// UnsupportedModel is a Model whose reads find nothing and whose selections
// fail.
func UnsupportedModel() agent.Model { return unsupportedModel{} }

func (unsupportedModel) Current() *agent.ModelSelection { return nil }

func (unsupportedModel) Select(agent.ModelSelection) error {
	return errors.New("model selection is not supported by this agent")
}

type emptyInbox struct{}

func (emptyInbox) NextTurn() []llm.Message { return nil }
func (emptyInbox) NextStep() []llm.Message { return nil }
func (emptyInbox) Clear() error            { return nil }
func (emptyInbox) Append(agent.InboxTarget, llm.Message) error {
	return errors.New("inbox is not supported by this agent")
}
func (emptyInbox) Prepend(agent.InboxTarget, llm.Message) error {
	return errors.New("inbox is not supported by this agent")
}
func (emptyInbox) Replace(llm.MessageID, llm.Message) (bool, error) { return false, nil }
func (emptyInbox) Remove(llm.MessageID) (bool, error)               { return false, nil }
func (emptyInbox) Splice(agent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, errors.New("inbox is not supported by this agent")
}

// Mount mounts session-projection (when missing) and the agent registry on
// root and returns the registry.
func Mount(root cordis.Context) (*agent.AgentRegistry, error) {
	plugins := []cordis.Plugin{&agent.Plugin{}}
	if _, ok := cordis.Get(root, sessionprojection.Key); !ok {
		plugins = append([]cordis.Plugin{sessionprojection.Plugin{}}, plugins...)
	}
	for _, plugin := range plugins {
		fiber, err := root.Plugin(plugin, nil)
		if err != nil {
			return nil, err
		}
		if fiber.State() != cordis.Active {
			if err := fiber.Error(); err != nil {
				return nil, err
			}
		}
	}
	registry, ok := cordis.Get(root, agent.Key)
	if !ok {
		return nil, errors.New("agents service is unavailable")
	}
	return registry, nil
}
