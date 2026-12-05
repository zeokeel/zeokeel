// Port of DSH packages/schedule/schedule/tests/expected/*.e2e.ts.
//
// The DSH scripts boot a real Loader row graph in a Node process and drive the
// shipped composition. The Go port mounts the same rows through the real
// `third_party/loader` (production packages resolved from the registry, the
// two fixture rows from this file's lookup), so row order, inject gates and
// service wiring are the production ones; the fixture rows are the Go
// spelling of `tests/fixtures/source/{world,source-owner}.ts`.

package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

// Fixture row names of the Loader graph (DSH's `cordis.yml` entries).
const (
	worldRow = "test/source-composition"
	ownerRow = "test/source-owner"
)

// compositionAdapter records every model request and answers a fixed text
// (DSH `RecordingAdapter`).
type compositionAdapter struct {
	mu       sync.Mutex
	requests []*llm.GenerateOptions
}

// Stream implements llm.LlmAdapter.
func (a *compositionAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	a.mu.Unlock()
	return func(yield func(llm.StreamChunk, error) bool) {
		if !yield(llm.BlockStartChunk(0, llm.BlockText), nil) {
			return
		}
		if !yield(llm.TextDeltaChunk(0, "Observed the input."), nil) {
			return
		}
		if !yield(llm.BlockEndChunk(0, llm.TextBlock("Observed the input.")), nil) {
			return
		}
		yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil), nil)
	}
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *compositionAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{Provider: provider, ID: model, Name: model}, nil
}

// callCount reports how many model calls ran.
func (a *compositionAdapter) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// requestAt reads one recorded request.
func (a *compositionAdapter) requestAt(index int) *llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	if index >= len(a.requests) {
		return nil
	}
	return a.requests[index]
}

// observationSource submits observations through its owner's Context (DSH
// `ObservationSource`).
type observationSource struct {
	owner  cordis.Context
	submit func(candidate AutomationCandidate) error
}

// sample submits one observation, refusing once its owner is disposed.
func (s *observationSource) sample(value string) error {
	if fiber := s.owner.Fiber(); fiber != nil && fiber.State() == cordis.Disposed {
		return cordis.ErrInactiveEffect
	}
	return s.submit(AutomationCandidate{Text: value})
}

// compositionWorld is the fixture service owning one Agent and its two tasks
// (DSH `SourceComposition`).
type compositionWorld struct {
	adapter  *compositionAdapter
	agent    coreagent.Agent
	first    *observationSource
	second   *observationSource
	firstID  string
	secondID string
}

// compositionWorldKey is the fixture service handle.
var compositionWorldKey = cordis.NewServiceKey[*compositionWorld]("sourceComposition")

// compositionWorldRow mounts the fixture world (DSH `world.ts`).
type compositionWorldRow struct{}

// Name implements cordis.Plugin.
func (compositionWorldRow) Name() string { return worldRow }

// Inject implements cordis.Plugin.
func (compositionWorldRow) Inject() []string {
	return []string{llm.ServiceName, session.ServiceName,
		sessionpersistence.ServiceName, agentloop.ServiceName, coreagent.ServiceName, ServiceName}
}

// Activate implements cordis.Plugin.
func (compositionWorldRow) Activate(ctx cordis.Context, _ cordis.Value) error {
	llmService, ok := cordis.Get(ctx, llm.Key)
	if !ok || llmService == nil {
		return errors.New("llm service missing")
	}
	world := &compositionWorld{adapter: &compositionAdapter{}}
	if _, err := llmService.RegisterAdapter(ctx, []string{"source-fixture"}, world.adapter); err != nil {
		return err
	}
	loop, ok := cordis.Get(ctx, agentloop.Key)
	if !ok || loop == nil {
		return errors.New("agent loop missing")
	}
	created, err := loop.Create("source-composition-session",
		&coreagent.AgentOptions{Provider: "source-fixture", Model: "deterministic"}, nil)
	if err != nil {
		return err
	}
	world.agent = created
	service, ok := cordis.Get(ctx, Key)
	if !ok || service == nil {
		return errors.New("schedule service missing")
	}
	create := func(title string) (string, error) {
		var timing ScheduleTiming
		if err := json.Unmarshal([]byte(`{"kind":"at","at":"2099-01-01T00:00:00.000Z"}`), &timing); err != nil {
			return "", err
		}
		entry, err := service.Create(ScheduleCreateRequest{
			Title: title, Prompt: "Inspect the observation and report its result.", Timing: timing,
			Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: string(world.agent.ID())},
		}, nil)
		if err != nil {
			return "", err
		}
		return entry.ID, nil
	}
	// The fixture Host resolves its own Session through the activation
	// waterfall (DSH `ctx.on('schedule/resolve-agent', …)`); every other
	// identity falls through to the next listener.
	if _, err := ctx.OnWaterfallAsync(EvResolveAgent, func(_ context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		if len(args) > 0 {
			if id, ok := args[0].(string); ok && id == string(world.agent.ID()) {
				return NewAgentResolution(world.agent, nil)
			}
		}
		return next.Next()
	}); err != nil {
		return err
	}
	if world.firstID, err = create("Inspect build observation"); err != nil {
		return err
	}
	if world.secondID, err = create("Inspect test observation"); err != nil {
		return err
	}
	_, err = ctx.Provide(compositionWorldKey, world)
	return err
}

// compositionOwnerRow mounts the two producers (DSH `source-owner.ts`).
type compositionOwnerRow struct{}

// Name implements cordis.Plugin.
func (compositionOwnerRow) Name() string { return ownerRow }

// Inject implements cordis.Plugin.
func (compositionOwnerRow) Inject() []string { return []string{ServiceName, "sourceComposition"} }

// Activate implements cordis.Plugin.
func (compositionOwnerRow) Activate(ctx cordis.Context, _ cordis.Value) error {
	world, ok := cordis.Get(ctx, compositionWorldKey)
	if !ok || world == nil {
		return errors.New("source composition missing")
	}
	service, ok := cordis.Get(ctx, Key)
	if !ok || service == nil {
		return errors.New("schedule service missing")
	}
	firstID, secondID := world.firstID, world.secondID
	world.first = &observationSource{owner: ctx, submit: func(candidate AutomationCandidate) error {
		return service.Submit(firstID, candidate)
	}}
	world.second = &observationSource{owner: ctx, submit: func(candidate AutomationCandidate) error {
		return service.Submit(secondID, candidate)
	}}
	return nil
}

// compositionLookup resolves the fixture rows to this file's plugins and every
// other row through the production registry.
func compositionLookup(name string) (registry.Factory, bool) {
	switch name {
	case worldRow:
		return func() cordis.Plugin { return compositionWorldRow{} }, true
	case ownerRow:
		return func() cordis.Plugin { return compositionOwnerRow{} }, true
	}
	return registry.Lookup(name)
}

// compositionMount starts the real Loader with the production rows plus the
// two fixture rows (DSH's `cordis.yml`) and returns the row tree.
func compositionMount(t *testing.T, root string) (cordis.Context, *cordisloader.Loader) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	loader, _, err := cordisloader.Start(ctx, cordisloader.Options{Lookup: compositionLookup})
	if err != nil {
		t.Fatal(err)
	}
	row := func(id, name string, config map[string]any) cordisloader.EntryOptions {
		entry := cordisloader.EntryOptions{"id": id, "name": name}
		if config != nil {
			entry["config"] = config
		}
		return entry
	}
	entries := []cordisloader.EntryOptions{
		row("llm", llm.PackageName, nil),
		row("session", session.PackageName, nil),
		row("session-projection", sessionprojection.PackageName, nil),
		row("agent", coreagent.PackageName, nil),
		row("system-prompt", systemprompt.PackageName, nil),
		row("tools", tools.PackageName, nil),
		row("tool-registry-native", toolregistrynative.PackageName, nil),
		row("session-persistence-jsonl", sessionpersistencejsonl.PackageName, map[string]any{
			"root": filepath.Join(root, "sessions"), "compression": "none",
		}),
		row("agent-loop", agentloop.PackageName, nil),
		row("storage", storage.PackageName, nil),
		row("storage-json", storagejson.PackageName, map[string]any{"root": filepath.Join(root, "storage")}),
		row("storage-domain", storagedomain.PackageName, map[string]any{"backend": "json"}),
		row("schedule", PackageName, nil),
		row("world", worldRow, nil),
		row("source-owner", ownerRow, nil),
	}
	if err := loader.Mount(entries); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	return ctx, loader
}

// compositionMessageText joins one message's text blocks.
func compositionMessageText(message llm.Message) string {
	parts := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// compositionLoaderEntry finds one Loader row by local id.
func compositionLoaderEntry(loader *cordisloader.Loader, id string) (*cordisloader.Entry, bool) {
	for _, entry := range loader.Entries() {
		if entry.LocalID() == id {
			return entry, true
		}
	}
	return nil, false
}

// compositionUserMessages lists the persisted user messages of one Session.
func compositionUserMessages(t *testing.T, ctx cordis.Context, id session.SessionID) []llm.Message {
	t.Helper()
	store, ok := cordis.Get(ctx, session.Key)
	if !ok || store == nil {
		t.Fatal("session store missing")
	}
	live, ok := store.Get(id)
	if !ok {
		t.Fatal("session is not live")
	}
	messages := []llm.Message{}
	for _, event := range live.Events() {
		if event.Type != "user/message" {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			continue
		}
		messages = append(messages, message)
	}
	return messages
}

func TestCompositionSourceInstancesThroughTheLoader(t *testing.T) {
	root := t.TempDir()
	ctx, loader := compositionMount(t, root)
	world, ok := cordis.Get(ctx, compositionWorldKey)
	if !ok || world == nil {
		t.Fatal("the Loader did not publish the source fixture")
	}
	service, ok := cordis.Get(ctx, Key)
	if !ok || service == nil {
		t.Fatal("the Loader did not mount the Schedule service")
	}
	if world.first == nil || world.second == nil || world.first == world.second {
		t.Fatalf("the producers are not distinct instances: %+v %+v", world.first, world.second)
	}
	if world.firstID == world.secondID {
		t.Fatal("the two producers share one task")
	}
	compositionQueueCreationNotices(t, world)
	type sample struct {
		source *observationSource
		task   string
		value  string
	}
	samples := []sample{
		{world.first, world.firstID, "build passed"},
		{world.second, world.secondID, "tests failed\n\"review\" \\ observed"},
	}
	delivered := make([]ScheduleDeliveryRecord, 0, len(samples))
	for _, item := range samples {
		before, err := service.History(ScheduleDeliveryHistoryRequest{ID: item.task, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if page, ok := before.(ScheduleDeliveryHistoryPage); !ok || len(page.Records) != 0 {
			t.Fatalf("unexpected initial history: %+v", before)
		}
		if err := item.source.sample(item.value); err != nil {
			t.Fatal(err)
		}
		history, err := service.History(ScheduleDeliveryHistoryRequest{ID: item.task, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		page, ok := history.(ScheduleDeliveryHistoryPage)
		if !ok || len(page.Records) != 1 {
			t.Fatalf("unexpected history: %+v", history)
		}
		receipt := page.Records[0]
		if receipt.TargetSessionID != string(world.agent.ID()) {
			t.Fatalf("unexpected receipt target: %+v", receipt)
		}
		if receipt.ScheduledAt != "2026" && !strings.HasPrefix(receipt.ScheduledAt, "20") {
			t.Fatalf("unexpected receipt instant: %+v", receipt)
		}
		delivered = append(delivered, receipt)
		// The receipt acknowledges persistence; DSH reads the log only after
		// the whole agent is idle and the Session is flushed
		// (`await world.agent.whenIdle(); await sessions.flush(agent.session)`),
		// because `followup` only splices the Inbox: the driver materializes
		// the `user/message` event of that identity when it opens the turn, on
		// its own goroutine.
		if err := world.agent.WhenIdle(context.Background()); err != nil {
			t.Fatal(err)
		}
		compositionFlushSession(t, ctx, world.agent.ID())
		// The receipt names exactly one persisted input, and the model request
		// carries that exact input.
		inputs := 0
		for _, message := range compositionUserMessages(t, ctx, world.agent.ID()) {
			if string(message.ID) != receipt.MessageID {
				continue
			}
			inputs++
			if message.Source.Kind != "schedule" {
				t.Fatalf("unexpected source: %+v", message.Source)
			}
			text := compositionMessageText(message)
			if !strings.Contains(text, "source_input_json: "+encodeJSON(item.value)) {
				t.Fatalf("unexpected input text: %q", text)
			}
		}
		if inputs != 1 {
			t.Fatalf("the receipt identifies %d persisted inputs", inputs)
		}
		// The latest model request carries every ordinary producer's input so
		// far, and each one is the message reread from the log.
		request := world.adapter.requestAt(len(delivered) - 1)
		if request == nil {
			t.Fatalf("missing model request %d", len(delivered)-1)
		}
		seen := []string{}
		for _, message := range request.Messages {
			if message.Role != "user" {
				continue
			}
			text := compositionMessageText(message)
			if !strings.Contains(text, "source_input_json:") {
				continue
			}
			seen = append(seen, string(message.ID))
			if text != compositionMessageText(compositionUserMessagesByID(t, ctx, world.agent.ID(), string(message.ID))) {
				t.Fatal("the adapter did not see the input reread from the log")
			}
		}
		receiptIDs := make([]string, 0, len(delivered))
		for _, item := range delivered {
			receiptIDs = append(receiptIDs, item.MessageID)
		}
		if !reflect.DeepEqual(seen, receiptIDs) {
			t.Fatalf("the model saw %v, want %v", seen, receiptIDs)
		}
		view, err := service.View(ScheduleViewRequest{ID: item.task})
		if err != nil {
			t.Fatal(err)
		}
		entry, ok := view.(ScheduleCatalogEntry)
		if !ok || entry.Status != StatusActive || entry.ScheduledAt != "2099-01-01T00:00:00.000Z" {
			t.Fatalf("unexpected view: %+v", view)
		}
	}
	if got := world.adapter.callCount(); got != len(delivered) {
		t.Fatalf("model calls = %d, want %d", got, len(delivered))
	}
	owner, ok := compositionLoaderEntry(loader, "source-owner")
	if !ok || owner.Fiber() == nil {
		t.Fatal("the ordinary producers need a real Loader owner")
	}
	eventsBefore := len(compositionUserMessages(t, ctx, world.agent.ID()))
	if err := owner.Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	for _, item := range samples {
		if err := item.source.sample("after owner disposal"); !cordis.IsCode(err, cordis.CodeInactiveEffect) {
			t.Fatalf("unexpected sample failure: %v", err)
		}
	}
	if got := len(compositionUserMessages(t, ctx, world.agent.ID())); got != eventsBefore {
		t.Fatalf("an inactive owner appended Session input: %d → %d", eventsBefore, got)
	}
	if got := world.adapter.callCount(); got != 2 {
		t.Fatalf("model calls after disposal = %d", got)
	}
	// The stored unit keeps the timed occurrence and one receipt per task.
	rows := storedRows(t, readUnit(t, filepath.Join(root, "storage", "schedule.json")))
	for _, item := range samples {
		row, ok := rows[item.task].(map[string]any)
		if !ok {
			t.Fatalf("task %q is not stored", item.task)
		}
		record, _ := row["record"].(map[string]any)
		if record["scheduledAt"] != "2099-01-01T00:00:00.000Z" {
			t.Fatalf("the stored occurrence moved: %+v", record)
		}
		if row["status"] != StatusActive {
			t.Fatalf("unexpected stored status: %+v", row["status"])
		}
	}
}

// compositionQueueCreationNotices waits until both `[SCHEDULE CHANGE]` notices
// are queued in the fixture Agent's Inbox.
//
// The world row creates the two tasks through the service, whose notice worker
// delivers one `agent.inject` per task asynchronously (DSH queues the notice so
// a management call never waits on Session I/O). Injected input joins the next
// model step without opening a turn, so a queued notice is consumed by the next
// delivery turn; one that is delivered only *after* a delivery turn has taken
// its step becomes a turn of its own and shifts the model-request indexing
// below (DSH's driver relies on the notices being ahead of the deliveries for
// the same reason). Waiting for the queue here sequences the fixture's own
// asynchronous bookkeeping; it does not change any delivery assertion.
func compositionQueueCreationNotices(t *testing.T, world *compositionWorld) {
	t.Helper()
	waitFor(t, func() bool {
		inbox := world.agent.Inbox()
		pending := 0
		for _, list := range [][]llm.Message{inbox.NextTurn(), inbox.NextStep()} {
			for _, message := range list {
				if strings.Contains(compositionMessageText(message), "[SCHEDULE CHANGE]") {
					pending++
				}
			}
		}
		return pending == 2
	})
}

// compositionFlushSession is DSH's `await sessions.flush(agent.session)`:
// the persisted-input assertions run after the Session's pending events are
// durable, not only after the driver published them in memory.
func compositionFlushSession(t *testing.T, ctx cordis.Context, id session.SessionID) {
	t.Helper()
	store, ok := cordis.Get(ctx, session.Key)
	if !ok || store == nil {
		t.Fatal("session store missing")
	}
	live, ok := store.Get(id)
	if !ok {
		t.Fatal("session is not live")
	}
	if _, err := store.Flush(context.Background(), live); err != nil {
		t.Fatal(err)
	}
}

func compositionUserMessagesByID(t *testing.T, ctx cordis.Context, id session.SessionID, messageID string) llm.Message {
	t.Helper()
	for _, message := range compositionUserMessages(t, ctx, id) {
		if string(message.ID) == messageID {
			return message
		}
	}
	t.Fatalf("missing persisted input %q", messageID)
	return llm.Message{}
}

// --- source-controller-lifecycle.expected.e2e.ts ---
//
// The DSH script boots the real Session Controller and measures a Source
// creation that overlaps the provider's shutdown: whether the provider is
// visible before or after the create reaches persistence, and whether it is
// kept or disposed. Go's `sessionController` is a concrete service whose fiber
// shutdown also cannot be gated inside its own persistence write, so the port
// drives the *same matrix* over the fixture provider row: `before` disposes the
// row before the submission starts, `after` disposes it while the fixture's
// create is held open, and the assertions are the DSH ones (nothing persisted
// and the task still active for `dispose`; a durable receipt and one Session
// input for `keep`; a replacement provider retries the reservation).

// lifecycleController is the fixture Session activation provider of the
// lifecycle matrix; `createGate` holds the create open so a case can withdraw
// the provider at that exact point.
type lifecycleController struct {
	mu         sync.Mutex
	agents     map[string]coreagent.Agent
	creates    []sessioncontroller.SessionCreateRequest
	createHook func(sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error)
}

// ResolveAgent implements the Session activation provider.
func (c *lifecycleController) ResolveAgent(id session.SessionID) sessioncontroller.ApiSessionAgentResult {
	c.mu.Lock()
	agent, ok := c.agents[string(id)]
	c.mu.Unlock()
	if !ok {
		return sessioncontroller.ApiSessionAgentResult{
			Error: gateway.NewRemoteError("session/not-found", "No Session", map[string]any{"sessionId": string(id)}),
		}
	}
	return sessioncontroller.ApiSessionAgentResult{Agent: agent}
}

// Create implements the Session activation provider.
func (c *lifecycleController) Create(_ *gateway.Invocation, request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
	c.mu.Lock()
	c.creates = append(c.creates, request)
	hook := c.createHook
	c.mu.Unlock()
	if hook != nil {
		return hook(request)
	}
	return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
}

// createCount reports how many creations ran.
func (c *lifecycleController) createCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.creates)
}

// lifecycleHarness is the real composition of one lifecycle scenario: the
// production Session, projection, tools, AgentLoop and JSONL persistence with
// a Schedule service row and a provider row.
type lifecycleHarness struct {
	ctx        cordis.Context
	service    *ScheduleService
	agent      coreagent.Agent
	adapter    *compositionAdapter
	controller *lifecycleController
	row        *cordis.Fiber
}

// lifecycleMount builds one scenario's composition.
func lifecycleMount(t *testing.T) *lifecycleHarness {
	t.Helper()
	root := t.TempDir()
	ctx := loopDependencies(t)
	if _, err := ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": filepath.Join(root, "sessions"), "compression": "none",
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
	if _, err := hub.Backend.Register("json", storagejson.NewJSONStorageBackend(filepath.Join(root, "storage"))); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}
	controller := &lifecycleController{agents: map[string]coreagent.Agent{}}
	row, err := ctx.Plugin(testScheduleRow{options: ActivateOptions{Clock: SystemClock{}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(ctx, Key)
	if !ok || service == nil {
		t.Fatalf("the Schedule service did not activate: %v", row.Error())
	}
	llmService, _ := cordis.Get(ctx, llm.Key)
	adapter := &compositionAdapter{}
	if _, err := llmService.RegisterAdapter(ctx, []string{"lifecycle-fixture"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := loop.Create("lifecycle-session",
		&coreagent.AgentOptions{Provider: "lifecycle-fixture", Model: "deterministic"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &lifecycleHarness{ctx: ctx, service: service, agent: agent, adapter: adapter, controller: controller, row: row}
}

// mounted reports whether the provider service is currently visible.
func (h *lifecycleHarness) mounted() bool {
	_, ok := h.ctx.GetNamed(sessioncontroller.ServiceName)
	return ok
}

// userInputs counts the delivered Session's persisted user messages naming a
// source observation.
func (h *lifecycleHarness) userInputs(t *testing.T, sessionID string) int {
	t.Helper()
	if sessionID == "" {
		return 0
	}
	store, ok := cordis.Get(h.ctx, session.Key)
	if !ok || store == nil {
		return 0
	}
	if _, live := store.Get(session.SessionID(sessionID)); !live {
		return 0
	}
	count := 0
	for _, message := range compositionUserMessages(t, h.ctx, session.SessionID(sessionID)) {
		if strings.Contains(compositionMessageText(message), "source_input_json:") {
			count++
		}
	}
	return count
}

func TestCompositionSourceControllerLifecycle(t *testing.T) {
	for _, kind := range []string{TargetNewOnce, TargetNew} {
		for _, phase := range []string{"before", "after"} {
			for _, disposition := range []string{"keep", "dispose"} {
				t.Run(kind+"/"+phase+"/"+disposition, func(t *testing.T) {
					h := lifecycleMount(t)
					complete := func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
						id := string(request.SessionID)
						created, err := h.createAgent(id)
						if err != nil {
							return sessioncontroller.SessionCreateValue{}, err
						}
						h.controller.mu.Lock()
						h.controller.agents[id] = created
						h.controller.mu.Unlock()
						return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
					}
					// The provider must exist before a `new_once`/`new` target
					// can be armed, exactly like the Loader-provided controller.
					var timing ScheduleTiming
					if err := json.Unmarshal([]byte(`{"kind":"at","at":"2099-01-01T00:00:00.000Z"}`), &timing); err != nil {
						t.Fatal(err)
					}
					provider := h.mountProviderFixture(t, complete)
					entry, err := h.service.Create(ScheduleCreateRequest{
						Title: "Inspect build", Prompt: "Inspect the reported build.", Timing: timing,
						Target: &ScheduleTargetRequest{Kind: kind, Create: &ScheduleSessionCreateSpec{}},
					}, nil)
					if err != nil {
						t.Fatal(err)
					}
					candidate := AutomationCandidate{Text: "Inspect the completed build."}
					switch {
					case disposition == "keep":
						if err := h.service.Submit(entry.ID, candidate); err != nil {
							t.Fatalf("unexpected failure: %v", err)
						}
						h.requireDelivered(t, entry, kind)
					case phase == "before":
						// The provider withdrew before the submission started.
						if err := provider.Dispose(); err != nil {
							t.Fatal(err)
						}
						submitErr := h.service.Submit(entry.ID, candidate)
						h.requireRejected(t, submitErr, entry, kind)
						h.recover(t, entry)
					default:
						// The create is held open while the provider withdraws.
						entered := make(chan struct{})
						release := make(chan struct{})
						var once sync.Once
						if err := provider.Dispose(); err != nil {
							t.Fatal(err)
						}
						provider = h.mountProviderFixture(t, func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
							once.Do(func() { close(entered) })
							<-release
							if !h.mounted() {
								return sessioncontroller.SessionCreateValue{}, errInactiveCreateContext
							}
							return complete(request)
						})
						output := make(chan error, 1)
						go func() { output <- h.service.Submit(entry.ID, candidate) }()
						select {
						case <-entered:
						case <-stdtime.After(5 * stdtime.Second):
							t.Fatal("the create gate never opened")
						}
						if err := provider.Dispose(); err != nil {
							t.Fatal(err)
						}
						close(release)
						submitErr := <-output
						h.requireRejected(t, submitErr, entry, kind)
						h.recover(t, entry)
					}
				})
			}
		}
	}
}

// mountProviderFixture loads a provider row with the fixture controller. The
// real Session Controller creates a Session effect inside its provider
// Context, so a create that begins after the provider withdrew fails; the
// fixture reproduces that by refusing while its own fiber is not active.
func (h *lifecycleHarness) mountProviderFixture(t *testing.T, create func(sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error)) *cordis.Fiber {
	t.Helper()
	handle := &fiberHandle{}
	wrapped := func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
		// The real controller registers the Session effect inside its provider
		// Context: a provider that unloaded before or during the create cannot
		// publish the Session.
		if !handle.active() {
			return sessioncontroller.SessionCreateValue{}, errInactiveCreateContext
		}
		if create == nil {
			return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
		}
		return create(request)
	}
	h.controller.mu.Lock()
	h.controller.createHook = wrapped
	h.controller.mu.Unlock()
	fiber, err := h.ctx.Plugin(testControllerRow{controller: h.controller}, nil)
	if err != nil {
		t.Fatal(err)
	}
	handle.set(fiber)
	return fiber
}

// errInactiveCreateContext is the DSH refusal of a create that reaches a
// provider whose fiber already unloaded.
var errInactiveCreateContext = errors.New(
	"failed to create session: cannot create effect on inactive context")

// fiberHandle is one provider fiber observed from a create hook.
type fiberHandle struct {
	mu    sync.Mutex
	fiber *cordis.Fiber
}

// set records the fiber.
func (h *fiberHandle) set(fiber *cordis.Fiber) {
	h.mu.Lock()
	h.fiber = fiber
	h.mu.Unlock()
}

// active reports whether the provider is still able to create an effect.
func (h *fiberHandle) active() bool {
	h.mu.Lock()
	fiber := h.fiber
	h.mu.Unlock()
	if fiber == nil {
		return false
	}
	state := fiber.State()
	return state == cordis.Active || state == cordis.Loading
}

// createAgent creates the reserved Session's real Agent.
func (h *lifecycleHarness) createAgent(id string) (coreagent.Agent, error) {
	loop, _ := cordis.Get(h.ctx, agentloop.Key)
	return loop.Create(session.SessionID(id),
		&coreagent.AgentOptions{Provider: "lifecycle-fixture", Model: "deterministic"}, nil)
}

// requireDelivered asserts the durable outcome of a kept provider.
func (h *lifecycleHarness) requireDelivered(t *testing.T, entry ScheduleCatalogEntry, kind string) {
	t.Helper()
	task, ok, err := taskTableOf(h).Get(entry.ID)
	if err != nil || !ok {
		t.Fatalf("task lookup: %v %v", ok, err)
	}
	if task.Status != StatusActive || !reflect.DeepEqual(task.Record, entry.ScheduleRecord) {
		t.Fatalf("unexpected task: %+v", task)
	}
	if task.PendingDelivery != nil {
		t.Fatalf("a completed delivery kept its reservation: %+v", task.PendingDelivery)
	}
	wantKind := kind
	if kind == TargetNewOnce {
		wantKind = TargetSession
	}
	if task.Target.Kind != wantKind {
		t.Fatalf("unexpected target: %+v", task.Target)
	}
	if task.LastDelivery == nil {
		t.Fatal("missing receipt")
	}
	if got := h.userInputs(t, task.LastDelivery.TargetSessionID); got != 1 {
		t.Fatalf("persisted source inputs = %d", got)
	}
	// Every model request that saw a source input saw this one identity only
	// (DSH reports one inbox insertion and one user message per receipt).
	seen := map[string]bool{}
	h.adapter.mu.Lock()
	requests := append([]*llm.GenerateOptions{}, h.adapter.requests...)
	h.adapter.mu.Unlock()
	for _, request := range requests {
		if request == nil {
			continue
		}
		for _, message := range request.Messages {
			if message.Role != "user" || !strings.Contains(compositionMessageText(message), "source_input_json:") {
				continue
			}
			seen[string(message.ID)] = true
		}
	}
	if len(seen) != 1 || !seen[task.LastDelivery.MessageID] {
		t.Fatalf("the model saw %v, want only %q", seen, task.LastDelivery.MessageID)
	}
}

// requireRejected asserts the withdrawal outcome of a disposed provider.
func (h *lifecycleHarness) requireRejected(t *testing.T, err error, entry ScheduleCatalogEntry, kind string) {
	t.Helper()
	if err == nil {
		t.Fatal("a withdrawn provider still delivered")
	}
	task, ok, taskErr := taskTableOf(h).Get(entry.ID)
	if taskErr != nil || !ok {
		t.Fatalf("task lookup: %v %v", ok, taskErr)
	}
	if task.Status != StatusActive || !reflect.DeepEqual(task.Record, entry.ScheduleRecord) {
		t.Fatalf("unexpected task: %+v", task)
	}
	if task.LastDelivery != nil {
		t.Fatalf("a rejected creation kept a receipt: %+v", task.LastDelivery)
	}
	if got := h.userInputs(t, task.Target.SessionID); got != 0 {
		t.Fatalf("persisted source inputs = %d", got)
	}
	if got := h.userInputs(t, sessionIDOfPending(task)); got != 0 {
		t.Fatalf("persisted source inputs = %d", got)
	}
	if got := h.adapter.callCount(); got != 0 {
		t.Fatalf("model calls = %d", got)
	}
	if kind == TargetNew {
		if task.PendingDelivery == nil || task.PendingDelivery.TargetSessionID == "" {
			t.Fatalf("the `new` target lost its reservation: %+v", task.PendingDelivery)
		}
	} else if task.PendingDelivery != nil {
		t.Fatalf("a `new_once` target reserved a Session: %+v", task.PendingDelivery)
	}
}

// recover retries the reservation with a replacement provider and exercises
// the management FIFO afterwards.
func (h *lifecycleHarness) recover(t *testing.T, entry ScheduleCatalogEntry) {
	t.Helper()
	attemptsBefore := h.controller.createCount()
	h.mountProviderFixture(t, func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
		id := string(request.SessionID)
		created, err := h.createAgent(id)
		if err != nil {
			return sessioncontroller.SessionCreateValue{}, err
		}
		h.controller.mu.Lock()
		h.controller.agents[id] = created
		h.controller.mu.Unlock()
		return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
	})
	if err := h.service.Submit(entry.ID, AutomationCandidate{Text: "Inspect the replacement build."}); err != nil {
		t.Fatalf("the replacement submission failed: %v", err)
	}
	task, _, err := taskTableOf(h).Get(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.PendingDelivery != nil {
		t.Fatalf("the recovery kept its reservation: %+v", task.PendingDelivery)
	}
	if task.LastDelivery == nil {
		t.Fatal("the recovery has no receipt")
	}
	if attemptsBefore+1 != h.controller.createCount() {
		t.Fatalf("creation attempts = %d", h.controller.createCount())
	}
	if got := h.userInputs(t, task.LastDelivery.TargetSessionID); got != 1 {
		t.Fatalf("persisted source inputs = %d", got)
	}
	// The management FIFO keeps working after the failure.
	title := "Edited after failed creation"
	if _, err := h.service.Edit(ScheduleEditRequest{ID: entry.ID, Action: EditUpdate, Patch: &SchedulePatch{Title: &title}}, nil); err != nil {
		t.Fatal(err)
	}
	result, err := h.service.Edit(ScheduleEditRequest{ID: entry.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if deleted, ok := result.(ScheduleDeleteResult); !ok || !deleted.Deleted {
		t.Fatalf("unexpected deletion: %+v", result)
	}
}

// sessionIDOfPending reports the reserved Session of an in-flight `new`
// delivery.
func sessionIDOfPending(task ScheduleTask) string {
	if task.PendingDelivery == nil {
		return ""
	}
	return task.PendingDelivery.TargetSessionID
}

// taskTableOf reads the running service's task table.
func taskTableOf(h *lifecycleHarness) storagedomain.Typed[ScheduleTask] {
	return h.service.tasks
}
