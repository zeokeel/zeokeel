// Port of DSH packages/schedule/schedule/tests/serial-delivery.spec.ts.
//
// A due reminder enqueued while the Agent is still being created must not
// start a turn before every creation listener finishes.

package schedule

import (
	"context"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// blockingController resolves a Session only once its Agent is available.
type blockingController struct {
	available chan coreagent.Agent
}

// ResolveAgent implements the Session activation provider.
func (c *blockingController) ResolveAgent(id session.SessionID) sessioncontroller.ApiSessionAgentResult {
	agent := <-c.available
	c.available <- agent
	return sessioncontroller.ApiSessionAgentResult{Agent: agent}
}

// Create implements the Session activation provider.
func (c *blockingController) Create(_ *gateway.Invocation, request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
	return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
}

func TestSerialDeliveryEnqueuesBeforeCreationListenersFinish(t *testing.T) {
	root := t.TempDir()
	ctx := loopDependencies(t)
	if _, err := ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": root + "/sessions", "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	hub, _ := ctx.Get(storage.Key)
	if _, err := hub.Backend.Register("json", storagejson.NewJSONStorageBackend(root+"/schedule-storage")); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}

	sessionID := "serial-delivery"
	now := stdtime.Now().UnixMilli()
	record, err := CreateAfterScheduleRecord("due", "Due reminder", 1, now-2000, "Due reminder")
	if err != nil {
		t.Fatal(err)
	}
	seedTasks(t, ctx, []ScheduleTask{taskValue(t, record,
		ScheduleTarget{Kind: TargetSession, SessionID: sessionID}, nil)})

	controller := &blockingController{available: make(chan coreagent.Agent, 1)}
	if err := ActivateWith(ctx, ActivateOptions{Clock: SystemClock{}, Controller: controller}); err != nil {
		t.Fatal(err)
	}
	logger, _ := ctx.Get(cordis.LoggerKey)
	warnings := &serialWarnings{}
	if logger != nil {
		logger.Exporter(warnings)
	}
	service, ok := ctx.Get(Key)
	if !ok || service == nil {
		t.Fatal("the Schedule service did not activate")
	}

	type insertedRecord struct {
		id     string
		source string
	}
	var mu sync.Mutex
	delivered := []insertedRecord{}
	enqueued := make(chan struct{})
	var enqueuedOnce sync.Once
	insertedDisposer, err := coreagent.OnInboxInserted(ctx, func(payload coreagent.InboxInsertedPayload) error {
		mu.Lock()
		delivered = append(delivered, insertedRecord{id: string(payload.Message.ID), source: payload.Message.Source.Kind})
		mu.Unlock()
		if payload.Message.Source.Kind == "schedule" {
			enqueuedOnce.Do(func() { close(enqueued) })
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer insertedDisposer.Dispose()

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	var created, laterCreated bool
	var createdMu sync.Mutex
	firstListener, err := coreagent.OnCreated(ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		controller.available <- payload.Agent
		close(entered)
		<-release
		createdMu.Lock()
		created = true
		createdMu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer firstListener.Dispose()
	secondListener, err := coreagent.OnCreated(ctx, func(context.Context, coreagent.CreatedPayload) error {
		createdMu.Lock()
		laterCreated = true
		createdMu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer secondListener.Dispose()

	turns := 0
	var turnsMu sync.Mutex
	turnStarted := make(chan struct{})
	var turnOnce sync.Once
	eventDisposer, err := session.OnEvent(ctx, func(_ *session.Session, event session.SessionEvent) {
		if event.Type != session.EventTurnStart {
			return
		}
		turnsMu.Lock()
		turns++
		turnsMu.Unlock()
		turnOnce.Do(func() { close(turnStarted) })
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eventDisposer.Dispose()

	creating := make(chan error, 1)
	go func() {
		_, err := loop.Create(session.SessionID(sessionID), nil, nil)
		creating <- err
	}()
	consumed := false
	defer func() {
		releaseOnce.Do(func() { close(release) })
		if !consumed {
			select {
			case <-creating:
			case <-stdtime.After(stdtime.Second):
			}
		}
	}()

	<-entered
	select {
	case <-enqueued:
	case <-stdtime.After(5 * stdtime.Second):
		t.Fatal("the due reminder was not enqueued")
	}
	// A full quiet period lets the due runtime run if it starts during
	// creation.
	stdtime.Sleep(50 * stdtime.Millisecond)
	mu.Lock()
	count := len(delivered)
	source := ""
	if count > 0 {
		source = delivered[0].source
	}
	mu.Unlock()
	if count != 1 || source != "schedule" {
		t.Fatalf("unexpected insertions %+v", delivered)
	}
	turnsMu.Lock()
	startedTurns := turns
	turnsMu.Unlock()
	if startedTurns != 0 {
		t.Fatalf("turns %d before creation finished", startedTurns)
	}
	createdMu.Lock()
	later := laterCreated
	createdMu.Unlock()
	if later {
		t.Fatal("a later creation listener ran before the first finished")
	}

	releaseOnce.Do(func() { close(release) })
	consumed = true
	if err := <-creating; err != nil {
		t.Fatal(err)
	}
	select {
	case <-turnStarted:
	case <-stdtime.After(5 * stdtime.Second):
		t.Fatal("the reminder did not open its turn")
	}
	createdMu.Lock()
	finished := created
	later = laterCreated
	createdMu.Unlock()
	if !finished || !later {
		t.Fatalf("creation listeners: first=%v later=%v", finished, later)
	}
	// The receipt commits after the flush resolves, so the settled record is
	// observed asynchronously.
	waitFor(t, func() bool {
		entries := service.Catalog()
		return len(entries) == 1 && entries[0].Status == StatusEnded && len(warnings.snapshot()) == 0
	})
	entries := service.Catalog()
	if len(entries) != 1 {
		t.Fatalf("catalog %d", len(entries))
	}
	mu.Lock()
	messageID := delivered[0].id
	mu.Unlock()
	if entries[0].LastDelivery == nil || entries[0].LastDelivery.MessageID != messageID {
		t.Fatalf("unexpected receipt %+v", entries[0].LastDelivery)
	}
}

// serialWarnings records the warnings one context exports.
type serialWarnings struct {
	mu    sync.Mutex
	lines []string
}

// Export implements the kernel LogExporter.
func (w *serialWarnings) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lines = append(w.lines, record.Message)
}

// snapshot lists the recorded warnings.
func (w *serialWarnings) snapshot() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.lines...)
}
