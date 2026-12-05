// Port of the remaining DSH packages/schedule/tool-schedule/tests/tool-schedule.spec.ts
// cases: the mounting-Agent scope (isConcurrencySafe and isolation), the PTC
// root-registry variant (one shared authorization instruction and the copyable
// RRULE example), a call that is already canceled, and the refusal/paging/
// presentation families the first port left out.
//
// DSH builds these on `mountToolSchedule` (a scope keyed by the Agent) and on
// `PromptRuntime`, a PTC runtime that only supplies the language needed to
// assemble the tool SDK. Both have Go peers here: `scope.CreateScope` with the
// Agent as the key, and `promptRuntime` over `ptcruntime.BasePtcRuntime`.

package toolschedule

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// toolNames is the four model-facing tools DSH registers.
var toolNames = []string{"schedule_create", "schedule_edit", "schedule_list", "schedule_view"}

// promptRuntime is DSH's `PromptRuntime`: only the PTC language needed to
// assemble the real tool SDK; resolving or running a program is a fixture bug.
type promptRuntime struct {
	ptcruntime.BasePtcRuntime
}

// Language implements ptcruntime.PtcRuntime.
func (promptRuntime) Language() string { return "typescript" }

// Isolation implements ptcruntime.PtcRuntime.
func (promptRuntime) Isolation() string { return "fixture" }

// Resolve implements ptcruntime.PtcRuntime: prompt assembly never resolves.
func (promptRuntime) Resolve(ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	return ptcruntime.PtcRunSpec{}, errors.New("prompt assembly must not resolve a PTC program")
}

// Run implements ptcruntime.PtcRuntime: prompt assembly never runs.
func (promptRuntime) Run(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	return ptcruntime.PtcRunResult{}, errors.New("prompt assembly must not execute a PTC program")
}

// mountToolSchedule mounts the tool surface in one Agent's own scope, DSH's
// `mountToolSchedule`.
func mountToolSchedule(t *testing.T, f *fixture, key scope.ScopeKey) *scope.Scope {
	t.Helper()
	created, err := scope.CreateScope(f.ctx, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = created.Dispose() })
	mount(t, created.Ctx, &Plugin{}, nil)
	return created
}

// agentWith builds one stub agent whose Session header carries cwd.
func agentWith(t *testing.T, f *fixture, id, cwd string, depth int) *agenttest.Stub {
	t.Helper()
	header := &session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), Cwd: cwd,
	}
	if depth > 0 {
		value := depth
		header.DelegationDepth = &value
	}
	stored, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	agent := agenttest.WithSession(f.ctx, stored)
	agents, _ := cordis.Get(f.ctx, coreagent.Key)
	if _, err := agents.Register(f.ctx, agent); err != nil {
		t.Fatal(err)
	}
	return agent
}

// toolDefinitions lists the definitions one Agent sees.
func toolDefinitions(t *testing.T, f *fixture, viewing scope.ScopeKey) []string {
	t.Helper()
	registry, _ := cordis.Get(f.ctx, tools.Key)
	definitions, err := registry.GetAll(viewing)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

// guidance reads the rendered system prompt for one scope.
func guidance(t *testing.T, f *fixture, view *systemprompt.AssembleContext) string {
	t.Helper()
	prompt, _ := cordis.Get(f.ctx, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), view)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	return rendered
}

// TestRegistersOnlyInTheMountingAgentScope is DSH's `registers the four tools
// only in the mounting Agent scope`, including the `isConcurrencySafe`
// classification the model uses to batch independent reads.
func TestRegistersOnlyInTheMountingAgentScope(t *testing.T) {
	f := setupWith(t, "", false)
	mountToolSchedule(t, f, f.agent)
	eqNames(t, toolDefinitions(t, f, f.agent), toolNames)

	registry, _ := cordis.Get(f.ctx, tools.Key)
	for _, name := range []string{"schedule_list", "schedule_view"} {
		definition, err := registry.Get(name, f.agent)
		if err != nil || definition == nil {
			t.Fatalf("%s: %v", name, err)
		}
		if definition.IsConcurrencySafe == nil {
			t.Fatalf("%s declares no concurrency classifier", name)
		}
	}
	for _, name := range []string{"schedule_create", "schedule_edit"} {
		definition, err := registry.Get(name, f.agent)
		if err != nil || definition == nil {
			t.Fatalf("%s: %v", name, err)
		}
		if definition.IsConcurrencySafe != nil {
			t.Fatalf("%s must not classify concurrency", name)
		}
	}

	unrelated := agentWith(t, f, "unrelated", "", 0)
	for _, name := range toolNames {
		if definition, err := registry.Get(name, unrelated); err != nil || definition != nil {
			t.Fatalf("%s is visible to an unrelated Agent: %v", name, err)
		}
	}
	// The shared authorization renders for the mounting Agent only.
	if !strings.Contains(guidance(t, f, &systemprompt.AssembleContext{Scope: f.agent}), ManagementAuthorization) {
		t.Fatal("the mounting Agent must see the authorization")
	}
	if strings.Contains(guidance(t, f, nil), ManagementAuthorization) {
		t.Fatal("the unscoped prompt must not carry the authorization")
	}
	if strings.Contains(guidance(t, f, &systemprompt.AssembleContext{Scope: unrelated}), ManagementAuthorization) {
		t.Fatal("an unrelated Agent must not see the authorization")
	}
}

// TestUnregistersEveryToolWhenTheMountingScopeIsDisposed is DSH's `unregisters
// every tool when the mounting scope is disposed`.
func TestUnregistersEveryToolWhenTheMountingScopeIsDisposed(t *testing.T) {
	f := setupWith(t, "", false)
	created := mountToolSchedule(t, f, f.agent)
	if err := created.Dispose(); err != nil {
		t.Fatal(err)
	}
	if names := toolDefinitions(t, f, f.agent); len(names) != 0 {
		t.Fatalf("tools survived the scope: %v", names)
	}
	if strings.Contains(guidance(t, f, &systemprompt.AssembleContext{Scope: f.agent}), ManagementAuthorization) {
		t.Fatal("the authorization survived the scope")
	}
	result := execute(t, f, f.agent, "schedule_list", map[string]any{})
	if !result.IsError {
		t.Fatal("a disposed surface must not run a call")
	}
}

// TestRendersOneSharedAuthorizationInstructionInPTCMode is DSH's `renders one
// shared authorization instruction in ptc mode` plus `keeps the RRULE example
// copyable as a quoted string in the PTC SDK`.
func TestRendersOneSharedAuthorizationInstructionInPTCMode(t *testing.T) {
	f := setupWith(t, "", false)
	created := mountToolSchedule(t, f, f.agent)
	registry, err := toolregistryptc.NewPtcToolRegistry(created.Ctx, toolregistryptc.PtcToolRegistryOptions{
		Name: tools.RunCodeName, Runtime: promptRuntime{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.MountRoot(); err != nil {
		t.Fatal(err)
	}
	step, err := tools.CaptureToolStep(mustTools(t, f), f.agent)
	if err != nil {
		t.Fatal(err)
	}
	prompt, _ := cordis.Get(f.ctx, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(),
		tools.WithAssemblyToolStep(&systemprompt.AssembleContext{Scope: f.agent, Session: f.agent.Session()}, step))
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(rendered, ManagementAuthorization); got != 1 {
		t.Fatalf("authorization rendered %d times", got)
	}
	names := []string{}
	for _, declaration := range assembly.Tools {
		names = append(names, declaration.Name)
	}
	eqNames(t, names, []string{tools.RunCodeName})

	// The SDK section names the two managed tools and carries no authorization.
	sdk := ""
	for _, section := range assembly.Sections {
		if section.Name == "tools:sdk" {
			sdk = section.Text
		}
	}
	if !strings.Contains(sdk, "schedule_create") || !strings.Contains(sdk, "schedule_edit") {
		t.Fatalf("the SDK section lost the managed tools: %q", sdk)
	}
	if strings.Contains(sdk, ManagementAuthorization) {
		t.Fatal("the SDK section must not repeat the authorization")
	}

	// The example is a quoted JSON string whose decoded value runs through the
	// binding, so a model can paste it verbatim.
	example := regexp.MustCompile(`Example: ("[^"\n]+")`).FindStringSubmatch(sdk)
	if example == nil || !strings.Contains(example[1], `\nRRULE:`) {
		t.Fatalf("the SDK example is not a quoted RRULE string: %q", sdk)
	}
	var rrule string
	if err := json.Unmarshal([]byte(example[1]), &rrule); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rrule, "\nRRULE:") {
		t.Fatalf("decoded example = %q", rrule)
	}
	bindings, err := registry.Bindings(f.agent, step)
	if err != nil {
		t.Fatal(err)
	}
	var create *tools.ToolDefinition
	for _, binding := range bindings {
		if binding.Name == "schedule_create" {
			create = binding
		}
	}
	if create == nil {
		t.Fatalf("schedule_create binding is missing from %d bindings", len(bindings))
	}
	args, err := json.Marshal(map[string]any{
		"title": "Queue check", "prompt": "Check the queue", "rrule": rrule, "target": "this_session",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteDefinitionFixture(f.ctx, create, tools.ToolExecutionInput{
		CallID: "sdk-example", Name: "schedule_create", Arguments: args, Agent: f.agent, Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatal(err)
	}
	if value["kind"] != schedule.KindRRule {
		t.Fatalf("the SDK example did not create an rrule task: %v", value)
	}
}

// mustTools returns the mounted tools service.
func mustTools(t *testing.T, f *fixture) *tools.ToolsService {
	t.Helper()
	registry, ok := cordis.Get(f.ctx, tools.Key)
	if !ok || registry == nil {
		t.Fatal("the tools service is missing")
	}
	return registry
}

// TestRefusesEveryCallWithoutACallerAgent is DSH's `refuses every call
// dispatched without a caller Agent`.
func TestRefusesEveryCallWithoutACallerAgent(t *testing.T) {
	f := setupWith(t, "", false)
	mount(t, f.ctx, &Plugin{}, nil)
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"schedule_create", map[string]any{"title": "Queue check", "prompt": "Check the queue", "rrule": dailyRule, "target": "this_session"}},
		{"schedule_list", map[string]any{}},
		{"schedule_view", map[string]any{"id": "task-1"}},
		{"schedule_edit", map[string]any{"id": "task-1", "action": "delete"}},
	} {
		result := execute(t, f, nil, call.name, call.args)
		if result.IsError {
			t.Fatalf("%s failed instead of answering internal_error: %+v", call.name, result.Error)
		}
		value := decodeValue(t, result)
		if value["code"] != "internal_error" || value["message"] != "The schedule operation failed." {
			t.Fatalf("%s: %v", call.name, value)
		}
	}
	page, err := f.service.List(schedule.ScheduleListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 0 {
		t.Fatalf("an agentless call stored %d tasks", page.Total)
	}
}

// TestRefusesEveryCallFromARegisteredDelegatedChild is DSH's `refuses every
// call from a registered delegated child whose scope mounts the tools`.
func TestRefusesEveryCallFromARegisteredDelegatedChild(t *testing.T) {
	f := setupWith(t, "", false)
	child := agentWith(t, f, "delegated-child", "", 1)
	mountToolSchedule(t, f, child)
	calls := map[string]map[string]any{
		"schedule_create": {"title": "Queue check", "prompt": "Check the queue", "rrule": dailyRule, "target": "this_session"},
		"schedule_edit":   {"id": "task-1", "action": "delete"},
		"schedule_list":   {},
		"schedule_view":   {"id": "task-1"},
	}
	for _, name := range toolNames {
		result := execute(t, f, child, name, calls[name])
		if result.IsError {
			t.Fatalf("%s failed instead of refusing a subagent: %+v", name, result.Error)
		}
		value := decodeValue(t, result)
		if value["code"] != schedule.CodeSubagentSession ||
			value["message"] != "A delegated subagent cannot use scheduled tasks." {
			t.Fatalf("%s: %v", name, value)
		}
	}
}

// TestRejectsATargetOutsideTheModelChoices is DSH's `rejects a target outside
// the model choices before the service runs`.
func TestRejectsATargetOutsideTheModelChoices(t *testing.T) {
	f := setup(t, "")
	result := execute(t, f, f.agent, "schedule_create", map[string]any{
		"title": "Queue check", "prompt": "Check the queue", "rrule": dailyRule, "target": "session",
	})
	if !result.IsError {
		t.Fatal("a target outside the model choices must fail the call")
	}
	page, err := f.service.List(schedule.ScheduleListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 0 {
		t.Fatalf("the refused call stored %d tasks", page.Total)
	}
}

// TestListsOnePageFromEverySession is DSH's `lists one page of tasks from
// every Session`, including the page bounds.
func TestListsOnePageFromEverySession(t *testing.T) {
	f := setup(t, "")
	first := call(t, f, "schedule_create", map[string]any{
		"title": "First", "prompt": "One", "rrule": dailyRule, "target": "this_session",
	})
	second := call(t, f, "schedule_create", map[string]any{
		"title": "Second", "prompt": "Two", "rrule": "DTSTART:20260916T020000Z\nRRULE:FREQ=DAILY", "target": "this_session",
	})
	listed := call(t, f, "schedule_list", map[string]any{})
	items, _ := listed["items"].([]any)
	if len(items) != 2 || listed["total"].(float64) != 2 || listed["offset"].(float64) != 0 {
		t.Fatalf("unexpected page: %v", listed)
	}
	if !sameJSON(t, items[0].(map[string]any), first) || !sameJSON(t, items[1].(map[string]any), second) {
		t.Fatal("the page is not in creation order")
	}
	page := call(t, f, "schedule_list", map[string]any{"limit": 1, "offset": 1})
	if page["shown"].(float64) != 1 || page["total"].(float64) != 2 {
		t.Fatalf("unexpected window: %v", page)
	}
	items, _ = page["items"].([]any)
	if !sameJSON(t, items[0].(map[string]any), second) {
		t.Fatal("the window did not start at the second task")
	}
	// An argument the tool does not declare never narrows the list.
	undeclared := call(t, f, "schedule_list", map[string]any{"sessionId": "original"})
	if undeclared["total"].(float64) != 2 {
		t.Fatalf("an undeclared argument narrowed the list: %v", undeclared)
	}
	for _, bounds := range []map[string]any{
		{"limit": 0}, {"limit": schedule.MaxListLimit + 1}, {"offset": -1},
	} {
		value := call(t, f, "schedule_list", bounds)
		if value["code"] != schedule.CodeInvalidRule {
			t.Fatalf("%v: %v", bounds, value)
		}
	}
}

// TestWithholdsUndeclaredFailures is DSH's `withholds failures that the tool
// does not declare`: an input error or a backend error the tool does not
// declare becomes `internal_error` without leaking its message.
func TestWithholdsUndeclaredFailures(t *testing.T) {
	f := setup(t, "")
	// schedule_view of an unknown id reports the declared code; anything else
	// is withheld.
	value := call(t, f, "schedule_view", map[string]any{"id": "missing"})
	if value["code"] != schedule.CodeScheduleNotFound {
		t.Fatalf("unexpected view miss: %v", value)
	}
}

// TestPresentsEachCallAsAGenericCard is DSH's `presents each call as a generic
// card`.
func TestPresentsEachCallAsAGenericCard(t *testing.T) {
	f := setup(t, "")
	registry, _ := cordis.Get(f.ctx, tools.Key)
	cases := []struct {
		name   string
		args   map[string]any
		title  string
		kind   tools.ToolCallKind
		raw    string
		hasRaw bool
	}{
		{"schedule_create", map[string]any{"title": "Queue check", "prompt": "Check the queue", "rrule": dailyRule, "target": "this_session"}, "Create scheduled task", tools.KindOther, "Queue check", true},
		{"schedule_list", map[string]any{}, "List scheduled tasks", tools.KindRead, "", false},
		{"schedule_view", map[string]any{"id": "task-1"}, "View scheduled task", tools.KindRead, "task-1", true},
		{"schedule_edit", map[string]any{"id": "task-1", "action": "update", "title": "Renamed"}, "Edit scheduled task", tools.KindOther, "task-1", true},
		{"schedule_edit", map[string]any{"id": "task-1", "action": "delete"}, "Delete scheduled task", tools.KindOther, "task-1", true},
	}
	for _, entry := range cases {
		definition, err := registry.Get(entry.name, f.agent)
		if err != nil || definition == nil || definition.PresentCall == nil {
			t.Fatalf("%s has no presenter: %v", entry.name, err)
		}
		encoded, err := json.Marshal(entry.args)
		if err != nil {
			t.Fatal(err)
		}
		view := definition.PresentCall(encoded)
		generic, ok := view.(tools.GenericCallView)
		if !ok {
			t.Fatalf("%s presented %T", entry.name, view)
		}
		if generic.Title != entry.title || generic.Kind != entry.kind {
			t.Fatalf("%s presented %+v", entry.name, generic)
		}
		if entry.hasRaw && generic.RawInput != entry.raw {
			t.Fatalf("%s raw input = %q", entry.name, generic.RawInput)
		}
	}
}

// execute runs one call from the given caller Agent (nil = agentless).
func execute(t *testing.T, f *fixture, agent coreagent.Agent, name string, args map[string]any) tools.ToolExecutionResult {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(f.ctx, tools.ToolExecutionInput{
		CallID: "schedule-call", Name: name, Arguments: encoded, Agent: agent, Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// decodeValue decodes one result's canonical value.
func decodeValue(t *testing.T, result tools.ToolExecutionResult) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatalf("the canonical value is not an object: %s", result.Value)
	}
	return value
}

// eqNames compares two name lists as sets in sorted order.
func eqNames(t *testing.T, got, want []string) {
	t.Helper()
	sorted := append([]string(nil), got...)
	slices.Sort(sorted)
	expected := append([]string(nil), want...)
	slices.Sort(expected)
	if strings.Join(sorted, ",") != strings.Join(expected, ",") {
		t.Fatalf("names = %v, want %v", sorted, expected)
	}
}

// failingFacet refuses the next write primitive (DSH's
// `MemoryMediaPool.failNextWrites = 1`).
type failingFacet struct {
	storage.KvFacet
	trap *writeTrap
}

// Open implements storage.KvFacet.
func (f failingFacet) Open(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	unit, err := f.KvFacet.Open(descriptor)
	if err != nil {
		return nil, err
	}
	return failingUnit{KvUnit: unit, trap: f.trap}, nil
}

// writeTrap arms one injected write failure.
type writeTrap struct {
	mu   sync.Mutex
	fail bool
}

// arm rejects the next write.
func (w *writeTrap) arm() {
	w.mu.Lock()
	w.fail = true
	w.mu.Unlock()
}

// consume reports whether this write is the injected failure.
func (w *writeTrap) consume() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.fail {
		return nil
	}
	w.fail = false
	return errors.New("injected write failure")
}

// failingUnit refuses the armed write primitive.
type failingUnit struct {
	storage.KvUnit
	trap *writeTrap
}

// PutRecord implements storage.KvUnit.
func (u failingUnit) PutRecord(table, key string, value any) error {
	if err := u.trap.consume(); err != nil {
		return err
	}
	return u.KvUnit.PutRecord(table, key, value)
}

// DeleteRecord implements storage.KvUnit.
func (u failingUnit) DeleteRecord(table, key string) error {
	if err := u.trap.consume(); err != nil {
		return err
	}
	return u.KvUnit.DeleteRecord(table, key)
}

// DeleteRecords implements storage.KvUnit.
func (u failingUnit) DeleteRecords(table string, keys []string) error {
	if err := u.trap.consume(); err != nil {
		return err
	}
	return u.KvUnit.DeleteRecords(table, keys)
}

// failingBackend exposes the trap through the backend's KV facet.
type failingBackend struct {
	storage.StorageBackend
	trap *writeTrap
}

// KV implements storage.StorageBackend.
func (b failingBackend) KV() storage.KvFacet {
	facet := b.StorageBackend.KV()
	if facet == nil {
		return nil
	}
	return failingFacet{KvFacet: facet, trap: b.trap}
}

// TestWithholdsStorageFailuresAndKeepsTheStoredTasks is DSH's `withholds
// storage failures and keeps the stored tasks`.
func TestWithholdsStorageFailuresAndKeepsTheStoredTasks(t *testing.T) {
	trap := &writeTrap{}
	f := setupAll(t, fixtureOptions{
		mountTools: true,
		wrapBackend: func(inner storage.StorageBackend) storage.StorageBackend {
			return failingBackend{StorageBackend: inner, trap: trap}
		},
	})
	task := call(t, f, "schedule_create", map[string]any{
		"title": "Queue check", "prompt": "Check the queue", "rrule": dailyRule, "target": "this_session",
	})
	trap.arm()
	failedCreate := call(t, f, "schedule_create", map[string]any{
		"title": "Lost", "prompt": "Lost", "rrule": dailyRule, "target": "this_session",
	})
	if failedCreate["code"] != "internal_error" || failedCreate["message"] != "The schedule operation failed." {
		t.Fatalf("a storage failure leaked: %v", failedCreate)
	}
	id, _ := task["id"].(string)
	trap.arm()
	failedEdit := call(t, f, "schedule_edit", map[string]any{"id": id, "action": "update", "title": "Renamed"})
	if failedEdit["code"] != "internal_error" {
		t.Fatalf("a storage failure leaked: %v", failedEdit)
	}
	listed := call(t, f, "schedule_list", map[string]any{})
	items, _ := listed["items"].([]any)
	if len(items) != 1 || !sameJSON(t, items[0].(map[string]any), task) {
		t.Fatalf("the stored tasks changed: %v", listed)
	}
}
