// Test harness shared by this package's specs: a real kernel root with the
// real Session store, projection registry, Agent registry, LLM runtime,
// default-model service and session-query engine, plus the two services the
// tests do not need real (the attachment store, whose image limits the list
// projection reads, and the session-query full-text backend, which the list
// path never calls).

package sessioncontroller

import (
	"context"
	"errors"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// testImageLimits is DSH `TEST_IMAGE_LIMITS`'s shape: positive boot constants
// with one accepted media type.
var testImageLimits = attachment.ImageAttachmentLimits{
	MaxImageBytes:        4 * 1024 * 1024,
	MaxImagesPerMessage:  10,
	MaxMessageImageBytes: 16 * 1024 * 1024,
	MaxImagePixels:       4096 * 4096,
	MaxImageDimension:    4096,
	MediaTypes:           []attachment.ImageMediaType{"image/png"},
}

// testAttachmentStore is the attachment service seam: it serves image limits
// and refuses every store operation.
type testAttachmentStore struct {
	attachment.Unsupported
	limits attachment.ImageAttachmentLimits
}

func (s *testAttachmentStore) ImageLimits() attachment.ImageAttachmentLimits { return s.limits }

func (s *testAttachmentStore) ValidateImage(attachment.SaveImageAttachment) error {
	return errors.New("test attachment store cannot validate images")
}

func (s *testAttachmentStore) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, errors.New("test attachment store cannot save images")
}

func (s *testAttachmentStore) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, errors.New("test attachment store cannot save images")
}

func (s *testAttachmentStore) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, attachment.NewAttachmentError(
		"Image attachment not found.", "NOT_FOUND", nil)
}

// stubSearchBackend is the session-query full-text half; the list path never
// calls it.
type stubSearchBackend struct{}

func (stubSearchBackend) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("stub backend")
}

func (stubSearchBackend) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("stub backend")
}

// testHost is one composed Host.
type testHost struct {
	root        cordis.Context
	sessions    *session.SessionStore
	projections *sp.SessionProjectionRegistry
	agents      *agent.AgentRegistry
	llm         *llm.LlmRuntime
	query       *sessionquery.SessionQueryEngine
	attachments *testAttachmentStore
	controller  *SessionController
}

// defaultSelection is the deployment default the fixtures compose.
var defaultSelection = ModelSelection{Provider: "deepseek-official", Model: "deepseek-flash"}

// newTestHost composes the standard fixture and the controller.
func newTestHost(t *testing.T, options Options) *testHost {
	t.Helper()
	return newTestHostWith(t, options, defaultSelection)
}

func newTestHostWith(t *testing.T, options Options, defaults ModelSelection) *testHost {
	t.Helper()
	return newTestHostWithLimits(t, options, defaults, testImageLimits)
}

// newTestHostWithLimits composes the fixture with an explicit attachment
// image policy, so the file-display route's byte cap is observable.
func newTestHostWithLimits(
	t *testing.T, options Options, defaults ModelSelection, limits attachment.ImageAttachmentLimits,
) *testHost {
	t.Helper()
	return newTestHostConfigured(t, options, defaults, limits, stubSearchBackend{}, nil)
}

// newTestHostConfigured composes the fixture with explicit seams: the
// session-query full-text backend and an optional session-persistence service
// (nil = not mounted, so only live Sessions are listed).
func newTestHostConfigured(
	t *testing.T,
	options Options,
	defaults ModelSelection,
	limits attachment.ImageAttachmentLimits,
	backend sessionquery.SearchBackend,
	persistence sessionpersistence.SessionPersistence,
) *testHost {
	t.Helper()
	return newTestHostPrepared(t, options, defaults, limits, backend, persistence, nil)
}

// newTestHostWithUnits composes the standard fixture and runs prepare on the
// root before the controller is built, which is DSH's `harness()` order: a
// spec that registers its own projection units first observes them in
// registration order on every composed surface.
func newTestHostWithUnits(t *testing.T, prepare func(*testing.T, cordis.Context)) *testHost {
	t.Helper()
	return newTestHostPrepared(t, Options{}, defaultSelection, testImageLimits, stubSearchBackend{}, nil, prepare)
}

// newTestHostPrepared is the fixture with a pre-controller composition hook.
func newTestHostPrepared(
	t *testing.T,
	options Options,
	defaults ModelSelection,
	limits attachment.ImageAttachmentLimits,
	backend sessionquery.SearchBackend,
	persistence sessionpersistence.SessionPersistence,
	prepare func(*testing.T, cordis.Context),
) *testHost {
	t.Helper()
	if backend == nil {
		backend = stubSearchBackend{}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &testHost{root: root, attachments: &testAttachmentStore{limits: limits}}
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &agent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": defaults.Provider, "model": defaults.Model,
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(h.attachments)); err != nil {
		t.Fatal(err)
	}
	mount(t, root, fileupload.Plugin{}, nil)
	if persistence != nil {
		if _, err := root.Provide(sessionpersistence.Key, persistence); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	h.query = engine
	if options.ListWorkSliceMs == 0 {
		options.ListWorkSliceMs = DefaultListWorkSliceMs
	}
	if prepare != nil {
		prepare(t, root)
	}
	controller, err := NewSessionController(root, options)
	if err != nil {
		t.Fatal(err)
	}
	h.controller = controller
	h.sessions, _ = cordis.Get(root, session.Key)
	h.projections, _ = cordis.Get(root, sp.Key)
	h.agents, _ = cordis.Get(root, agent.Key)
	h.llm, _ = cordis.Get(root, llm.Key)
	if h.sessions == nil || h.projections == nil || h.agents == nil || h.llm == nil {
		t.Fatal("fixture services were not provided")
	}
	return h
}

// mount activates one plugin with its config.
func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("fiber is not active")
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}

// createSession creates one Session with the given metadata.
func (h *testHost) createSession(t *testing.T, id string, meta *session.SessionHeaderMeta) *session.Session {
	t.Helper()
	created, err := h.sessions.Create(h.root, session.SessionID(id), &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// registerAgent attaches one idle Agent to the Session.
func (h *testHost) registerAgent(t *testing.T, s *session.Session, status agent.AgentStatus) *stubAgent {
	t.Helper()
	stub := &stubAgent{id: s.ID(), session: s, status: status, ctx: h.root}
	if _, err := h.agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	return stub
}

// stubAgent is the plain Agent shape the list projection needs: identity,
// Session and status.
type stubAgent struct {
	id      session.SessionID
	session *session.Session
	status  agent.AgentStatus
	ctx     cordis.Context
}

func (a *stubAgent) ID() session.SessionID                                       { return a.id }
func (a *stubAgent) Session() *session.Session                                   { return a.session }
func (a *stubAgent) Status() agent.AgentStatus                                   { return a.status }
func (a *stubAgent) Options() *agent.AgentOptions                                { return &agent.AgentOptions{} }
func (a *stubAgent) Model() agent.Model                                          { return nil }
func (a *stubAgent) Inbox() agent.Inbox                                          { return nil }
func (a *stubAgent) Ctx() cordis.Context                                         { return a.ctx }
func (a *stubAgent) Cancel(session.AgentCancelCause, *agent.CancelOptions) error { return nil }
func (a *stubAgent) WhenIdle(context.Context) error                              { return nil }
func (a *stubAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errors.New("unexpected maintenance")
}
func (a *stubAgent) Send(llm.Message, agent.InboxTarget, bool) error { return nil }
func (a *stubAgent) Followup(llm.Message) error                      { return nil }
func (a *stubAgent) Steer(llm.Message) error                         { return nil }
func (a *stubAgent) Inject(llm.Message) error                        { return nil }
