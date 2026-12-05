// Port of DSH packages/schedule/tool-schedule/tests/tool-schedule.spec.ts: the
// four tools over the real Host Schedule service, dispatched through the tools
// pipeline with a live Agent as the caller.

package toolschedule

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

const suiteStart = "2026-09-16T00:00:00.000Z"

const dailyRule = "DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY"

// fixedClock is the suite's wall clock (DSH vi.setSystemTime).
type fixedClock struct {
	mu  sync.Mutex
	now int64
}

// Now implements schedule.Clock.
func (c *fixedClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc implements schedule.Clock; the suite never waits on a timer.
func (c *fixedClock) AfterFunc(stdtime.Duration, func()) schedule.Timer { return noTimer{} }

func (c *fixedClock) set(value int64) {
	c.mu.Lock()
	c.now = value
	c.mu.Unlock()
}

// noTimer is an inert armed wakeup.
type noTimer struct{}

// Stop implements schedule.Timer.
func (noTimer) Stop() bool { return true }

// fakePersistence serves header-only session snapshots.
type fakePersistence struct {
	sessionpersistence.SessionPersistence
	mu      sync.Mutex
	headers map[string]session.SessionHeader
}

// Stat implements SessionPersistence.
func (p *fakePersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	header, ok := p.headers[string(id)]
	if !ok {
		return nil, nil
	}
	return &sessionpersistence.SessionPersistenceSnapshot{Header: header}, nil
}

// add registers one stored Session header.
func (p *fakePersistence) add(id, cwd string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.headers == nil {
		p.headers = map[string]session.SessionHeader{}
	}
	p.headers[id] = session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), Cwd: cwd,
	}
}

// fixture is one mounted tool surface.
type fixture struct {
	ctx     cordis.Context
	service *schedule.ScheduleService
	agent   coreagent.Agent
	clock   *fixedClock
}

// setup mounts storage, the Schedule service, the tool runtime, the tool
// surface, and one caller Agent.
func setup(t *testing.T, cwd string) *fixture {
	t.Helper()
	return setupWith(t, cwd, true)
}

// setupWith is setup with control over where the tool surface is mounted: at
// the root (every Agent sees it) or not at all (the caller mounts it in one
// Agent's own scope, as DSH's `mountToolSchedule` does).
func setupWith(t *testing.T, cwd string, mountTools bool) *fixture {
	t.Helper()
	return setupAll(t, fixtureOptions{cwd: cwd, mountTools: mountTools})
}

// fixtureOptions configure setupAll.
type fixtureOptions struct {
	cwd        string
	mountTools bool
	// wrapBackend wraps the JSON backend (DSH's `MemoryMediaPool` failure
	// injection).
	wrapBackend func(storage.StorageBackend) storage.StorageBackend
}

// setupAll mounts one fixture with the given options.
func setupAll(t *testing.T, options fixtureOptions) *fixture {
	t.Helper()
	cwd, mountTools := options.cwd, options.mountTools
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, storage.Plugin{}, nil)
	hub, _ := ctx.Get(storage.Key)
	var backend storage.StorageBackend = storagejson.NewJSONStorageBackend(t.TempDir())
	if options.wrapBackend != nil {
		backend = options.wrapBackend(backend)
	}
	if _, err := hub.Backend.Register("json", backend); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}
	persistence := &fakePersistence{}
	if _, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(persistence)); err != nil {
		t.Fatal(err)
	}
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &coreagent.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	clock := &fixedClock{now: mustMillis(t, suiteStart)}
	if err := schedule.ActivateWith(ctx, schedule.ActivateOptions{Clock: clock}); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(ctx, coreagent.Key)
	agent := agenttest.New(ctx, "original", "")
	if cwd != "" {
		persistence.add("original", cwd)
	}
	if _, err := agents.Register(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if mountTools {
		mount(t, ctx, &Plugin{}, nil)
	}
	service, _ := cordis.Get(ctx, schedule.Key)
	if service == nil {
		t.Fatal("the schedule service is missing")
	}
	return &fixture{ctx: ctx, service: service, agent: agent, clock: clock}
}

// mount mounts one plugin and fails the test when it is not active.
func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// mustMillis parses one instant.
func mustMillis(t *testing.T, value string) int64 {
	t.Helper()
	parsed, err := stdtime.Parse(stdtime.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.UnixMilli()
}

// call executes one tool call and returns its canonical value.
func call(t *testing.T, f *fixture, name string, args map[string]any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(f.ctx, tools.ToolExecutionInput{
		CallID: "schedule-call", Name: name, Arguments: encoded, Agent: f.agent, Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("%s failed: %+v", name, result.Error)
	}
	// The model content is exactly the value's JSON.
	var content string
	for _, block := range result.Content {
		content += block.Text
	}
	if !json.Valid([]byte(content)) {
		t.Fatalf("%s rendered non-JSON content %q", name, content)
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(content), &value); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(result.Value, &decoded); err != nil {
		t.Fatalf("%s: the canonical value is not an object: %s", name, result.Value)
	}
	return value
}

func TestToolSurfaceRegistersTheFourTools(t *testing.T) {
	f := setup(t, "")
	registry, _ := cordis.Get(f.ctx, tools.Key)
	for _, name := range []string{"schedule_create", "schedule_edit", "schedule_list", "schedule_view"} {
		definition, err := registry.Get(name, f.agent)
		if err != nil {
			t.Fatal(err)
		}
		if definition == nil {
			t.Fatalf("tool %q is missing", name)
		}
	}
	// The management authorization renders while create or edit is available.
	prompt, _ := cordis.Get(f.ctx, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered, ManagementAuthorization) {
		t.Fatal("the shared management guidance must render")
	}
}

func TestCreateReportsTheStoredTask(t *testing.T) {
	f := setup(t, "")
	value := call(t, f, "schedule_create", map[string]any{
		"title": "Queue check", "prompt": "Check the queue", "rrule": dailyRule, "target": "this_session",
	})
	if value["kind"] != schedule.KindRRule || value["title"] != "Queue check" || value["status"] != schedule.StatusActive {
		t.Fatalf("unexpected value: %v", value)
	}
	if value["scheduledAtLocal"] != "2026-09-16T01:00:00+00:00" {
		t.Fatalf("unexpected local time: %v", value["scheduledAtLocal"])
	}
	target, _ := value["target"].(map[string]any)
	if target["kind"] != schedule.TargetSession || target["sessionId"] != "original" {
		t.Fatalf("unexpected target: %v", target)
	}
	// Host bookkeeping is withheld from the model.
	for _, member := range []string{"involvedSessionIds", "createdAt", "executionActive", "deliveryFloorEndsAt"} {
		if _, present := value[member]; present {
			t.Fatalf("the model view must withhold %q", member)
		}
	}
	if _, present := value["lastDelivery"]; present {
		t.Fatal("a fresh task has no delivery")
	}
}

func TestCreateRefusesAnInvalidRuleWithItsDeclaredCode(t *testing.T) {
	f := setup(t, "")
	value := call(t, f, "schedule_create", map[string]any{
		"title": "Bad", "prompt": "Bad", "rrule": "bad", "target": "this_session",
	})
	if value["code"] != schedule.CodeInvalidRule {
		t.Fatalf("unexpected error value: %v", value)
	}
	if value["message"] != "rrule must contain one DTSTART line followed by one RRULE line." {
		t.Fatalf("unexpected message: %v", value["message"])
	}
}

func TestViewListAndDeleteFlow(t *testing.T) {
	f := setup(t, "")
	created := call(t, f, "schedule_create", map[string]any{
		"title": "Typed task", "prompt": "Do the task", "rrule": dailyRule, "target": "this_session",
	})
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatal("the created task has no id")
	}
	viewed := call(t, f, "schedule_view", map[string]any{"id": id})
	if !sameJSON(t, viewed, created) {
		t.Fatalf("view differs from create: %v vs %v", viewed, created)
	}
	listed := call(t, f, "schedule_list", map[string]any{})
	items, _ := listed["items"].([]any)
	if len(items) != 1 || listed["total"].(float64) != 1 || listed["limit"].(float64) != schedule.DefaultListLimit {
		t.Fatalf("unexpected page: %v", listed)
	}
	if !sameJSON(t, items[0].(map[string]any), created) {
		t.Fatal("the listed task differs from the created one")
	}
	deleted := call(t, f, "schedule_edit", map[string]any{"id": id, "action": "delete"})
	if deleted["deleted"] != true || deleted["id"] != id {
		t.Fatalf("unexpected deletion: %v", deleted)
	}
	missing := call(t, f, "schedule_view", map[string]any{"id": id})
	if missing["code"] != schedule.CodeScheduleNotFound {
		t.Fatalf("unexpected miss: %v", missing)
	}
}

func TestEditRefusesUpdateFieldsOnDelete(t *testing.T) {
	f := setup(t, "")
	value := call(t, f, "schedule_edit", map[string]any{
		"id": "task-1", "action": "delete", "title": "No",
	})
	if value["code"] != schedule.CodeInvalidSelector ||
		value["message"] != "delete accepts only id, action, and expectedUpdatedAt." {
		t.Fatalf("unexpected refusal: %v", value)
	}
	empty := call(t, f, "schedule_edit", map[string]any{"id": "task-1", "action": "update"})
	if empty["code"] != schedule.CodeInvalidSelector ||
		empty["message"] != "update requires at least one of title, prompt, rrule, target, or active." {
		t.Fatalf("unexpected refusal: %v", empty)
	}
}

func TestEditUpdatesAndDetectsConflicts(t *testing.T) {
	f := setup(t, "")
	created := call(t, f, "schedule_create", map[string]any{
		"title": "Renamable", "prompt": "Prompt", "rrule": dailyRule, "target": "this_session",
	})
	id, _ := created["id"].(string)
	updated := call(t, f, "schedule_edit", map[string]any{
		"id": id, "action": "update", "title": "  Renamed  ",
	})
	if updated["title"] != "Renamed" || updated["scheduledAt"] != created["scheduledAt"] {
		t.Fatalf("unexpected update: %v", updated)
	}
	stale, _ := created["updatedAt"].(string)
	conflict := call(t, f, "schedule_edit", map[string]any{
		"id": id, "action": "update", "title": "Stale", "expectedUpdatedAt": stale,
	})
	if conflict["code"] != schedule.CodeScheduleConflict {
		t.Fatalf("unexpected conflict: %v", conflict)
	}
}

func TestListReportsAnInvalidPage(t *testing.T) {
	f := setup(t, "")
	value := call(t, f, "schedule_list", map[string]any{"limit": 0})
	if value["code"] != schedule.CodeInvalidRule {
		t.Fatalf("unexpected refusal: %v", value)
	}
}

// sameJSON compares two decoded JSON values.
func sameJSON(t *testing.T, left, right any) bool {
	t.Helper()
	leftEncoded, err := json.Marshal(left)
	if err != nil {
		t.Fatal(err)
	}
	rightEncoded, err := json.Marshal(right)
	if err != nil {
		t.Fatal(err)
	}
	return string(leftEncoded) == string(rightEncoded)
}
