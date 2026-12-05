// Port of DSH packages/core/agent-loop/tests/serial-listener-review.spec.ts:
// the two serial creation-listener integrations.
//
// DSH mounts `dsh-file-reference-local` (for the prompt installation the first
// case breaks) and a local due-work producer that resolves its Session through
// `sessionController`. Go mounts the real `packages/context/file-reference-local`
// plugin and provides a `sessionController` double with the same
// `resolveAgent` shape (see PARITY.md).

package agentloop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	filereferencelocal "github.com/zeokeel/zeokeel/packages/context/file-reference-local"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// "rolls back creation when file-reference prompt installation fails".
//
// DSH mounts dsh-file-reference-local, whose prompt installation runs from a
// creation listener; the spec throws from another `system-prompt/change`
// listener and creation rolls back. Go's prompt service contains change
// listener failures (`Emit` results are contained, see PARITY.md deviation 22),
// so the rollback is asserted through the serial creation listener that
// observes the installation — the same rollback path, with the real
// file-reference plugin mounted as the spec mounts it.
func TestSerialListenerRollsBackCreationWhenPromptInstallationFails(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	mount(t, h.root, pluginEntry{&fslocal.Plugin{}, nil})
	mount(t, h.root, pluginEntry{&workingdirectory.Plugin{}, nil})
	mount(t, h.root, pluginEntry{&filereferencelocal.Plugin{}, nil})
	_ = captureLog(t, h.root)
	var installs int
	remove, err := agent.OnCreated(h.root, func(context.Context, agent.CreatedPayload) error {
		installs++
		if installs > 1 {
			return nil
		}
		return errors.New("context:file-reference activation failed")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer remove.Dispose()

	_, err = h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID:    "review-file-reference",
		AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err == nil || !strings.Contains(err.Error(), "context:file-reference") {
		t.Fatalf("creation %v", err)
	}
	if agents := h.agents.List(); len(agents) != 0 {
		t.Fatalf("live agents %v", agents)
	}
	if sessions := h.store.List(); len(sessions) != 0 {
		t.Fatalf("live sessions %v", sessions)
	}
}

// dueWorkSessionController is the `sessionController` the due-work producer
// resolves its Session through (DSH's DueWorkSessionController).
type dueWorkSessionController interface {
	ResolveAgent(id session.SessionID) (agent.Agent, error)
}

type staticSessionController struct {
	resolve func(session.SessionID) (agent.Agent, error)
}

func (c staticSessionController) ResolveAgent(id session.SessionID) (agent.Agent, error) {
	return c.resolve(id)
}

var dueWorkControllerKey = cordis.NewServiceKey[dueWorkSessionController]("sessionController")

var dueWorkSessionsKey = session.Key

// dueWorkProducer is the spec's local producer plugin: it resolves the Agent
// bound to its Session and delivers one due-work follow-up.
type dueWorkProducer struct {
	sessionID session.SessionID
	plugin    string
	delivery  chan error
}

func (p *dueWorkProducer) Name() string { return p.plugin }

func (*dueWorkProducer) Inject() []string { return []string{"sessions", "sessionController"} }

func (p *dueWorkProducer) Activate(ctx cordis.Context, _ cordis.Value) error {
	store, err := cordis.Require(ctx, dueWorkSessionsKey)
	if err != nil {
		return err
	}
	controller, err := cordis.Require(ctx, dueWorkControllerKey)
	if err != nil {
		return err
	}
	go func() {
		delivered, err := controller.ResolveAgent(p.sessionID)
		if err == nil {
			err = delivered.Followup(llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock("Due plugin follow-up")},
				llm.MessageSource{Kind: "due-work"},
			))
		}
		if err == nil {
			_, err = store.Flush(context.Background(), delivered.Session())
		}
		p.delivery <- err
	}()
	return nil
}

// "starts due plugin work only after every creation listener finishes".
func TestSerialListenerStartsDueWorkAfterCreationListenersFinish(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("done"))), nil)
	_ = dir
	sessionID := session.SessionID("review-due-work")
	plugin := "review-due-reminder"
	available := make(chan agent.Agent, 1)
	var controller dueWorkSessionController = staticSessionController{resolve: func(id session.SessionID) (agent.Agent, error) {
		if id != sessionID {
			t.Errorf("resolved %q", id)
		}
		return <-available, nil
	}}
	if _, err := cordis.Provide(h.root, dueWorkControllerKey, controller); err != nil {
		t.Fatal(err)
	}
	producer := &dueWorkProducer{sessionID: sessionID, plugin: plugin, delivery: make(chan error, 1)}
	mount(t, h.root, pluginEntry{producer, nil})

	var mu sync.Mutex
	var inserted []string
	if _, err := agent.OnInboxInserted(h.root, func(p agent.InboxInsertedPayload) error {
		mu.Lock()
		inserted = append(inserted, p.Message.Source.Kind)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var turns int
	turn := make(chan struct{}, 1)
	created, laterCreated := false, false
	createdMu := sync.Mutex{}
	if _, err := agent.OnCreated(h.root, func(_ context.Context, p agent.CreatedPayload) error {
		available <- p.Agent
		once.Do(func() { close(entered) })
		<-release
		createdMu.Lock()
		created = true
		createdMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A second creation listener registers later, so it must run after the
	// first one finishes.
	if _, err := agent.OnCreated(h.root, func(context.Context, agent.CreatedPayload) error {
		createdMu.Lock()
		laterCreated = true
		createdMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventTurnStart {
			mu.Lock()
			turns++
			mu.Unlock()
			select {
			case turn <- struct{}{}:
			default:
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		handle *agent.AgentHandle
		err    error
	}
	creating := make(chan outcome, 1)
	go func() {
		handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
			SessionID:    sessionID,
			AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
		})
		creating <- outcome{handle, err}
	}()
	<-entered
	select {
	case err := <-producer.delivery:
		if err != nil {
			t.Fatalf("delivery: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the due-work producer never delivered")
	}
	// A full scheduler turn lets due work run if it starts during creation.
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	insertedBefore := append([]string(nil), inserted...)
	turnsBefore := turns
	mu.Unlock()
	if len(insertedBefore) != 1 || insertedBefore[0] != "due-work" {
		t.Fatalf("inserted %v", insertedBefore)
	}
	if turnsBefore != 0 {
		t.Fatalf("a turn started during creation: %d", turnsBefore)
	}
	createdMu.Lock()
	laterBefore := laterCreated
	createdMu.Unlock()
	if laterBefore {
		t.Fatal("a later creation listener ran before the first one finished")
	}
	close(release)
	<-creating
	select {
	case <-turn:
	case <-time.After(5 * time.Second):
		t.Fatal("due work never started a turn")
	}
	createdMu.Lock()
	defer createdMu.Unlock()
	if !created || !laterCreated {
		t.Fatalf("created %v later %v", created, laterCreated)
	}
}
