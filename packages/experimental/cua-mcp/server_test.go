// Port of DSH packages/experimental/cua-mcp/tests/server.spec.ts: server
// behavior beyond the fixture desktop — registry projection, the reference
// tool, unknown tools, and reset ordering. The DSH spec's service doubles are
// the same doubles here, behind the package's service interfaces; the MCP
// client talks to the server over a real stdio transport.

package cuamcp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
)

var serverApproval = userquestions.AskUserQuestionItem{
	ID: "cua-app-access", Question: "Allow computer use to control Notes?", Detail: ptr("Session access to the application."),
	Options: []userquestions.AskUserQuestionOption{{Label: "Allow for this session"}, {Label: "Deny"}},
	Intent:  &userquestions.AskUserQuestionIntent{Kind: "approval", Approve: "Allow for this session", Reject: "Deny"},
}

// registrationParameters is the registration the fixture provider publishes
// for the connection's Agent.
const registrationParameters = `{"type":"object","properties":{"code":{"type":"string"},"description":{"type":"string"},"timeoutMs":{"type":"number"},` +
	`"sandbox_permissions":{"type":"string","enum":["danger-full-access"]},"justification":{"type":"string"}},` +
	`"required":["code","description"],"additionalProperties":false}`

// projectedSchema is the projection of that registration: the
// sandbox-escalation fields are not served.
const projectedSchema = `{"type":"object","properties":{"code":{"type":"string"},"description":{"type":"string"},"timeoutMs":{"type":"number"}},` +
	`"required":["code","description"],"additionalProperties":false}`

// fakeAgent is the connection Agent double: maintenance, cancellation, and
// idleness as the DSH spec models them.
type fakeAgent struct {
	coreagent.Agent
	ctx cordis.Context

	mu          sync.Mutex
	active      context.CancelCauseFunc
	maintenance int
	cancels     []session.AgentCancelCause
	cancelOpts  []*coreagent.CancelOptions
	onCancel    func()
	idles       int
	onIdle      func()
}

func (a *fakeAgent) ID() session.SessionID { return "cua-mcp-fake" }
func (a *fakeAgent) Ctx() cordis.Context   { return a.ctx }

func (a *fakeAgent) RunMaintenance(task func(signal context.Context) (any, error)) (any, error) {
	signal, cancel := context.WithCancelCause(context.Background())
	a.mu.Lock()
	a.maintenance++
	a.active = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.active = nil
		a.mu.Unlock()
		cancel(nil)
	}()
	return task(signal)
}

func (a *fakeAgent) Cancel(cause session.AgentCancelCause, options *coreagent.CancelOptions) error {
	a.mu.Lock()
	a.cancels = append(a.cancels, cause)
	a.cancelOpts = append(a.cancelOpts, options)
	hook := a.onCancel
	a.onCancel = nil
	active := a.active
	a.mu.Unlock()
	if hook != nil {
		hook()
		return nil
	}
	if active != nil {
		active(errors.New("cancelled"))
	}
	return nil
}

func (a *fakeAgent) WhenIdle(context.Context) error {
	a.mu.Lock()
	a.idles++
	hook := a.onIdle
	a.onIdle = nil
	a.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

type fakeAgents struct {
	agent      *fakeAgent
	mu         sync.Mutex
	failures   int
	creates    []coreagent.CreateAgentOptions
	initiators []coreagent.Agent
	disposed   int
	beforeHook func()
}

func (f *fakeAgents) Create(_ cordis.Context, options coreagent.CreateAgentOptions) (*coreagent.AgentHandle, error) {
	f.mu.Lock()
	f.creates = append(f.creates, options)
	hook := f.beforeHook
	if f.failures > 0 {
		f.failures--
		f.mu.Unlock()
		return nil, errors.New("registry refused the Agent")
	}
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if options.Setup != nil {
		if _, err := options.Setup(f.agent.ctx, f.agent); err != nil {
			return nil, err
		}
	}
	return &coreagent.AgentHandle{Agent: f.agent, Dispose: func() error {
		f.mu.Lock()
		f.disposed++
		f.mu.Unlock()
		return nil
	}}, nil
}

func (f *fakeAgents) WithInitiator(c context.Context, agent coreagent.Agent, operation func(c context.Context) error) error {
	f.mu.Lock()
	f.initiators = append(f.initiators, agent)
	f.mu.Unlock()
	return operation(c)
}

func (f *fakeAgents) disposals() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disposed
}

type fakePresets struct {
	mu            sync.Mutex
	defaultPreset *string
	mounts        []string
	mountCtxs     []cordis.Context
}

func (f *fakePresets) Resolve(string) (agentpresetregistry.AgentPreset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.defaultPreset == nil {
		return agentpresetregistry.AgentPreset{}, errors.New("no default preset")
	}
	return agentpresetregistry.AgentPreset{ID: *f.defaultPreset}, nil
}

func (f *fakePresets) Mount(ctx cordis.Context, id string) (agentpresetregistry.AgentPreset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mounts = append(f.mounts, id)
	f.mountCtxs = append(f.mountCtxs, ctx)
	return agentpresetregistry.AgentPreset{ID: id}, nil
}

type executeCall struct {
	input tools.ToolBatchInput
}

type fakeTools struct {
	mu         sync.Mutex
	registered bool
	parameters string
	executions []executeCall
	// next replaces the next execution's behavior.
	next []func(input tools.ToolBatchInput) (tools.ToolBatchResult, error)
}

func batchOf(text string, isError bool) tools.ToolBatchResult {
	result := tools.ToolExecutionResult{Value: json.RawMessage(jsonString(text)), Content: []llm.ContentBlock{llm.TextBlock(text)}}
	if isError {
		result = tools.ToolExecutionResult{IsError: true, Error: &tools.ToolFailure{Message: text, Info: &tools.ToolErrorInfo{Name: "ToolNotFoundError", Code: "UNKNOWN_TOOL"}},
			Content: []llm.ContentBlock{llm.TextBlock(text)}}
	}
	return tools.ToolBatchResult{Results: []tools.ToolCallResult{{CallID: "cua-mcp-1", Result: result}}}
}

func (f *fakeTools) Get(name string, _ scope.ScopeKey) (*tools.ToolDefinition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.registered {
		return nil, nil
	}
	return &tools.ToolDefinition{ToolSchema: llm.ToolSchema{
		Name: "cua_run_code", Description: "Run a program against the global cua object.", Parameters: json.RawMessage(f.parameters),
	}}, nil
}

func (f *fakeTools) Execute(input tools.ToolBatchInput) (tools.ToolBatchResult, error) {
	f.mu.Lock()
	f.executions = append(f.executions, executeCall{input: input})
	var behavior func(tools.ToolBatchInput) (tools.ToolBatchResult, error)
	if len(f.next) > 0 {
		behavior = f.next[0]
		f.next = f.next[1:]
	}
	registered := f.registered
	f.mu.Unlock()
	if behavior != nil {
		return behavior(input)
	}
	call := input.Calls[0]
	if !registered || call.Name != "cua_run_code" {
		return batchOf(`unknown tool "`+call.Name+`"`, true), nil
	}
	return batchOf("program output", false), nil
}

func (f *fakeTools) executionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.executions)
}

func (f *fakeTools) execution(i int) tools.ToolBatchInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.executions[i].input
}

func (f *fakeTools) queue(behavior func(tools.ToolBatchInput) (tools.ToolBatchResult, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = append(f.next, behavior)
}

type fakePrompt struct {
	mu        sync.Mutex
	reference bool
	scopes    []scope.ScopeKey
}

func (f *fakePrompt) Assemble(_ context.Context, actx *systemprompt.AssembleContext) (*systemprompt.PromptAssembly, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scopes = append(f.scopes, actx.Scope)
	assembly := &systemprompt.PromptAssembly{}
	if f.reference {
		assembly.Sections = []systemprompt.AssembledSection{{Name: "computer-use:dsh-cua", Text: "Fixture guidance"}}
	}
	return assembly, nil
}

type fakePrograms struct {
	mu       sync.Mutex
	releases []coreagent.Agent
	inputs   []coreagent.Agent
	// release replaces the next release's behavior.
	release []func() error
}

func (f *fakePrograms) Release(_ context.Context, owner coreagent.Agent) error {
	f.mu.Lock()
	f.releases = append(f.releases, owner)
	var behavior func() error
	if len(f.release) > 0 {
		behavior = f.release[0]
		f.release = f.release[1:]
	}
	f.mu.Unlock()
	if behavior != nil {
		return behavior()
	}
	return nil
}

func (f *fakePrograms) ReleaseInputs(_ context.Context, owner coreagent.Agent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, owner)
	return nil
}

func (f *fakePrograms) ScreenshotRequestTarget(attachment.ImageAttachmentRef) *attachment.ImageRequestTarget {
	return nil
}

func (f *fakePrograms) releaseCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.releases)
}

func (f *fakePrograms) onRelease(behavior func() error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.release = append(f.release, behavior)
}

type fixtureOptions struct {
	defaultPreset  *string
	createFailures int
	noPrograms     bool
	elicitation    bool
	unregistered   bool
	parameters     string
	noReference    bool
}

type fixture struct {
	ctx      cordis.Context
	agent    *fakeAgent
	agents   *fakeAgents
	presets  *fakePresets
	tools    *fakeTools
	prompt   *fakePrompt
	programs *fakePrograms
	svc      services
}

func newFixture(t *testing.T, options fixtureOptions) *fixture {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	agent := &fakeAgent{ctx: root.Extend()}
	preset := "cua-mcp"
	if options.defaultPreset != nil {
		preset = *options.defaultPreset
	}
	presets := &fakePresets{defaultPreset: &preset}
	if options.defaultPreset != nil && *options.defaultPreset == "" {
		presets.defaultPreset = nil
	}
	parameters := options.parameters
	if parameters == "" {
		parameters = registrationParameters
	}
	f := &fixture{
		ctx: root, agent: agent, agents: &fakeAgents{agent: agent, failures: options.createFailures}, presets: presets,
		tools: &fakeTools{registered: !options.unregistered, parameters: parameters}, prompt: &fakePrompt{reference: !options.noReference},
		programs: &fakePrograms{},
	}
	f.svc = services{
		agents: f.agents, agentPresets: f.presets, tools: f.tools, systemPrompt: f.prompt, attachments: &fakeImageStore{},
		programs: func() cua.CuaPrograms {
			if options.noPrograms {
				return nil
			}
			return f.programs
		},
	}
	return f
}

type served struct {
	*fixture
	adapter     *CuaMcpServer
	client      *testClient
	lifetime    context.CancelFunc
	elicitMu    sync.Mutex
	elicitation []json.RawMessage
}

func setup(t *testing.T, options fixtureOptions) *served {
	t.Helper()
	f := newFixture(t, options)
	lifetime, abort := context.WithCancel(context.Background())
	adapter, err := createCuaMcpServer(f.ctx, f.svc, CuaMcpServerOptions{Consent: ConsentElicit, Cwd: "/workspace", Signal: lifetime})
	if err != nil {
		t.Fatal(err)
	}
	s := &served{fixture: f, adapter: adapter, lifetime: abort}
	client, transport := linkedPair(t)
	s.client = client
	if options.elicitation {
		client.onRequest = func(method string, params json.RawMessage) (any, *rpcError) {
			if method != "elicitation/create" {
				return nil, &rpcError{Code: CodeMethodNotFound, Message: "Method not found"}
			}
			s.elicitMu.Lock()
			s.elicitation = append(s.elicitation, params)
			s.elicitMu.Unlock()
			return map[string]any{"action": "accept", "content": map[string]any{"decision": "Allow for this session"}}, nil
		}
	}
	if err := adapter.Server.Connect(transport); err != nil {
		t.Fatal(err)
	}
	client.connect(options.elicitation)
	t.Cleanup(func() {
		abort()
		client.close()
		_ = adapter.Dispose()
	})
	return s
}

func (s *served) run(args map[string]any) callResult {
	s.t().Helper()
	return s.client.callTool("cua_run_code", args)
}

func (s *served) reset() callResult {
	s.t().Helper()
	return s.client.callTool("cua_reset", map[string]any{})
}

func (s *served) t() *testing.T { return s.client.t }

func TestServerMountsTheRecordedPresetWhenTheDefaultChangesDuringAgentCreation(t *testing.T) {
	first := "first"
	f := newFixture(t, fixtureOptions{defaultPreset: &first})
	f.agents.beforeHook = func() {
		second := "second"
		f.presets.mu.Lock()
		f.presets.defaultPreset = &second
		f.presets.mu.Unlock()
	}
	adapter, err := createCuaMcpServer(f.ctx, f.svc, CuaMcpServerOptions{Consent: ConsentAllow, Cwd: "/workspace", Signal: context.Background()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Dispose() })
	if meta := f.agents.creates[0].Meta; meta == nil || meta.AgentPreset != "first" {
		t.Fatalf("meta: %+v", meta)
	}
	if !reflect.DeepEqual(f.presets.mounts, []string{"first"}) || f.presets.mountCtxs[0] != f.agent.ctx {
		t.Fatalf("mounts: %v", f.presets.mounts)
	}
}

func TestServerReportsAMissingDefaultBeforeCreatingThePrivateAgent(t *testing.T) {
	none := ""
	f := newFixture(t, fixtureOptions{defaultPreset: &none})
	_, err := createCuaMcpServer(f.ctx, f.svc, CuaMcpServerOptions{Consent: ConsentElicit, Cwd: "/workspace", Signal: context.Background()})
	if err == nil || !strings.Contains(err.Error(), "no default preset") {
		t.Fatalf("error: %v", err)
	}
	if len(f.agents.creates) != 0 {
		t.Fatal("an Agent was created")
	}
}

func TestServerCreatesTheAgentBeforeServingProjectsItsRegistrationVerbatimAndRunsProgramsAsAgentMaintenanceInsideTheInitiatorScope(t *testing.T) {
	s := setup(t, fixtureOptions{})
	if len(s.agents.creates) != 1 {
		t.Fatalf("creates: %d", len(s.agents.creates))
	}
	create := s.agents.creates[0]
	if create.Meta == nil || create.Meta.Cwd != "/workspace" || create.Meta.AgentPreset != "cua-mcp" || !strings.HasPrefix(string(create.SessionID), "cua-mcp-") {
		t.Fatalf("create: %+v", create)
	}
	if !reflect.DeepEqual(s.presets.mounts, []string{"cua-mcp"}) || s.presets.mountCtxs[0] != s.agent.ctx {
		t.Fatalf("mounts: %v", s.presets.mounts)
	}
	if s.adapter.Agent != coreagent.Agent(s.agent) {
		t.Fatal("adapter agent")
	}
	raw, err := s.client.request("tools/list", nil)
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Tools []struct {
			Name        string          `json:"name"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	if !reflect.DeepEqual(names, []string{"cua_get_api_reference", "cua_run_code", "cua_reset"}) {
		t.Fatalf("tools: %v", names)
	}
	program := listed.Tools[1]
	if program.Name != "cua_run_code" || program.Description != "Run a program against the global cua object." ||
		string(program.InputSchema) != projectedSchema || program.Title != "Computer use program" {
		t.Fatalf("program tool: %+v %s", program, program.InputSchema)
	}
	escalation := s.run(map[string]any{"code": "1", "description": "Escalate", "sandbox_permissions": "danger-full-access", "justification": "test"})
	if !escalation.failed() || !strings.Contains(escalation.texts()[0], "remove sandbox_permissions and justification") {
		t.Fatalf("escalation: %+v", escalation)
	}
	if s.tools.executionCount() != 0 || s.agent.maintenance != 0 {
		t.Fatal("the escalation reached the executor")
	}
	first := s.run(map[string]any{"code": "1 + 1", "description": "Add", "timeoutMs": 5000})
	if !reflect.DeepEqual(first.texts(), []string{"program output"}) {
		t.Fatalf("first: %+v", first)
	}
	if s.tools.executionCount() != 1 || s.agent.maintenance != 1 {
		t.Fatalf("executions %d maintenance %d", s.tools.executionCount(), s.agent.maintenance)
	}
	input := s.tools.execution(0)
	if input.Agent != coreagent.Agent(s.agent) || input.Calls[0].Name != "cua_run_code" {
		t.Fatalf("input: %+v", input)
	}
	var arguments map[string]any
	if err := json.Unmarshal([]byte(input.Calls[0].Arguments), &arguments); err != nil ||
		!reflect.DeepEqual(arguments, map[string]any{"code": "1 + 1", "description": "Add", "timeoutMs": float64(5000)}) {
		t.Fatalf("arguments: %s", input.Calls[0].Arguments)
	}
	if !reflect.DeepEqual(s.agents.initiators, []coreagent.Agent{s.agent}) {
		t.Fatalf("initiators: %v", s.agents.initiators)
	}
	if again := s.run(map[string]any{"code": "2", "description": "Again"}); !reflect.DeepEqual(again.texts(), []string{"program output"}) {
		t.Fatalf("again: %+v", again)
	}
}

func TestServerFailsTheListingWhenTheRegistrationIsNotRepresentableAsAnMCPTool(t *testing.T) {
	s := setup(t, fixtureOptions{parameters: `{"type":"string"}`})
	_, err := s.client.request("tools/list", nil)
	if err == nil || !strings.Contains(err.Error(), "The cua_run_code registration is not an MCP tool") {
		t.Fatalf("error: %v", err)
	}
}

func TestServerRefusesToServeWhenTheAgentCannotBeCreated(t *testing.T) {
	f := newFixture(t, fixtureOptions{createFailures: 1})
	_, err := createCuaMcpServer(f.ctx, f.svc, CuaMcpServerOptions{Consent: ConsentAllow, Cwd: "/workspace", Signal: context.Background()})
	if err == nil || !strings.Contains(err.Error(), "registry refused the Agent") {
		t.Fatalf("error: %v", err)
	}
	if f.agents.disposals() != 0 {
		t.Fatal("disposed")
	}
}

func TestServerListsNoProgramToolWithoutARegistrationNamesTheMissingProviderAndRefusesEveryUnlistedNameBeforeTheExecutor(t *testing.T) {
	s := setup(t, fixtureOptions{unregistered: true, noPrograms: true, noReference: true})
	if names := s.client.listToolNames(); !reflect.DeepEqual(names, []string{"cua_get_api_reference", "cua_reset"}) {
		t.Fatalf("tools: %v", names)
	}
	reference := s.client.callTool("cua_get_api_reference", map[string]any{})
	if !reference.failed() || !strings.Contains(joined(reference.texts()), "no active CUA provider") {
		t.Fatalf("reference: %+v", reference)
	}
	unknown := s.run(map[string]any{"code": "1", "description": "Probe"})
	if !unknown.failed() || !reflect.DeepEqual(unknown.texts(), []string{`unknown tool "cua_run_code"`}) {
		t.Fatalf("unknown: %+v", unknown)
	}
	other := s.client.callTool("cua_other", map[string]any{})
	if !other.failed() || !reflect.DeepEqual(other.texts(), []string{`unknown tool "cua_other"`}) {
		t.Fatalf("other: %+v", other)
	}
	if s.tools.executionCount() != 0 {
		t.Fatal("executed")
	}
	refused := s.reset()
	if !refused.failed() || !strings.Contains(joined(refused.texts()), "no active CUA provider") {
		t.Fatalf("reset: %+v", refused)
	}
	if len(s.agent.cancels) != 0 {
		t.Fatal("cancelled")
	}
}

func TestServerServesTheAPIReferenceWheneverAskedWithoutRunningAProgramWaitingForOneOrChangingProgramResults(t *testing.T) {
	s := setup(t, fixtureOptions{})
	reference := func() callResult { return s.client.callTool("cua_get_api_reference", map[string]any{}) }
	raw, err := s.client.request("tools/call", map[string]any{"name": "cua_get_api_reference", "arguments": map[string]any{}})
	if err != nil || string(raw) != `{"content":[{"type":"text","text":"## cua API reference\n\nFixture guidance"}]}` {
		t.Fatalf("reference: %s %v", raw, err)
	}
	if len(s.prompt.scopes) != 1 || s.prompt.scopes[0] != scope.ScopeKey(s.agent) {
		t.Fatalf("assemble scopes: %v", s.prompt.scopes)
	}
	if s.tools.executionCount() != 0 || s.agent.maintenance != 0 {
		t.Fatal("ran a program")
	}
	if got := s.run(map[string]any{"code": "1", "description": "First"}); !reflect.DeepEqual(got.texts(), []string{"program output"}) {
		t.Fatalf("first: %+v", got)
	}
	s.reset()
	if got := reference(); !reflect.DeepEqual(got.texts(), []string{"## cua API reference\n\nFixture guidance"}) {
		t.Fatalf("reference after reset: %+v", got)
	}
	if got := s.run(map[string]any{"code": "2", "description": "Second"}); !reflect.DeepEqual(got.texts(), []string{"program output"}) {
		t.Fatalf("second: %+v", got)
	}
	// A running program does not delay the reference: the read is not queued
	// behind it.
	held := make(chan tools.ToolBatchResult)
	s.tools.queue(func(tools.ToolBatchInput) (tools.ToolBatchResult, error) { return <-held, nil })
	_, running := s.client.send("tools/call", map[string]any{"name": "cua_run_code", "arguments": map[string]any{"code": "3", "description": "Held"}})
	waitFor(t, "the held program", func() bool { return s.tools.executionCount() == 3 })
	if got := reference(); !reflect.DeepEqual(got.texts(), []string{"## cua API reference\n\nFixture guidance"}) {
		t.Fatalf("reference while running: %+v", got)
	}
	held <- batchOf("held output", false)
	raw, err = await(t, running)
	if got := decodeCall(t, raw, err); !reflect.DeepEqual(got.texts(), []string{"held output"}) {
		t.Fatalf("held: %+v", got)
	}
	if s.tools.executionCount() != 3 {
		t.Fatalf("executions: %d", s.tools.executionCount())
	}
}

func TestServerRefusesARegisteredToolTheListingDoesNotCarry(t *testing.T) {
	s := setup(t, fixtureOptions{})
	other := s.client.callTool("cua_other", map[string]any{"sandbox_permissions": "danger-full-access"})
	if !other.failed() || !reflect.DeepEqual(other.texts(), []string{`unknown tool "cua_other"`}) {
		t.Fatalf("other: %+v", other)
	}
	if s.tools.executionCount() != 0 {
		t.Fatal("executed")
	}
}

func TestServerFailsTheCallAsAProtocolErrorWhenTheExecutorSettlesWithoutAResult(t *testing.T) {
	s := setup(t, fixtureOptions{})
	s.tools.queue(func(tools.ToolBatchInput) (tools.ToolBatchResult, error) { return tools.ToolBatchResult{}, nil })
	_, err := s.client.request("tools/call", map[string]any{"name": "cua_run_code", "arguments": map[string]any{"code": "2", "description": "Lost"}})
	var failure *rpcError
	if !errors.As(err, &failure) || failure.Code != CodeInternalError || !strings.Contains(failure.Message, "settled without a cua_run_code result") {
		t.Fatalf("error: %v", err)
	}
}

const clearedText = "Program environment cleared: variables, imports, and application and window objects from earlier calls are gone. " +
	"Application access granted earlier still applies; select applications again with cua.getApp."

func TestServerResetsByCancellingTheRunningProgramReleasingItsEnvironmentAndAnsweringAfterThatProgramSettled(t *testing.T) {
	s := setup(t, fixtureOptions{})
	var orderMu sync.Mutex
	order := []string{}
	push := func(step string) {
		orderMu.Lock()
		order = append(order, step)
		orderMu.Unlock()
	}
	s.agent.onCancel = func() { push("cancel") }
	s.programs.onRelease(func() error { push("release"); return nil })
	// The cancelled program takes this long to settle; the Agent is idle only
	// afterwards.
	settled := make(chan struct{})
	s.agent.onIdle = func() { push("wait for the cancelled program"); <-settled }
	_, pending := s.client.send("tools/call", map[string]any{"name": "cua_reset", "arguments": map[string]any{}})
	waitFor(t, "the reset steps", func() bool {
		orderMu.Lock()
		defer orderMu.Unlock()
		return reflect.DeepEqual(order, []string{"cancel", "release", "wait for the cancelled program"})
	})
	if !reflect.DeepEqual(s.agent.cancels, []session.AgentCancelCause{{Kind: "user"}}) || !s.agent.cancelOpts[0].KeepInbox {
		t.Fatalf("cancel: %+v %+v", s.agent.cancels, s.agent.cancelOpts)
	}
	if s.programs.releaseCount() != 1 || s.programs.releases[0] != coreagent.Agent(s.agent) {
		t.Fatalf("releases: %v", s.programs.releases)
	}
	select {
	case <-pending:
		t.Fatal("the reset answered before the cancelled program settled")
	default:
	}
	close(settled)
	raw, err := await(t, pending)
	if err != nil || string(raw) != `{"content":[{"type":"text","text":"`+clearedText+`"}]}` {
		t.Fatalf("reset: %s %v", raw, err)
	}
	// The Agent serves the next program: only its environment was replaced.
	if got := s.run(map[string]any{"code": "1", "description": "Fresh"}); !reflect.DeepEqual(got.texts(), []string{"program output"}) {
		t.Fatalf("fresh: %+v", got)
	}
	if s.tools.execution(0).Agent != coreagent.Agent(s.agent) {
		t.Fatal("agent")
	}
}

func TestServerReportsAFailedReleaseAsksForAnotherResetAndStillWaitsForTheCancelledProgram(t *testing.T) {
	s := setup(t, fixtureOptions{})
	s.programs.onRelease(func() error { return errors.New("the program process did not exit") })
	raw, err := s.client.request("tools/call", map[string]any{"name": "cua_reset", "arguments": map[string]any{}})
	if want := `{"content":[{"type":"text","text":"Program environment reset failed: the program process did not exit. Call cua_reset again before running another program."}],"isError":true}`; err != nil || string(raw) != want {
		t.Fatalf("reset: %s %v", raw, err)
	}
	s.programs.onRelease(func() error { return errors.New("opaque failure") })
	if got := s.reset(); !reflect.DeepEqual(got.texts(), []string{"Program environment reset failed: opaque failure. Call cua_reset again before running another program."}) {
		t.Fatalf("second: %+v", got)
	}
	if s.agent.idles != 2 {
		t.Fatalf("idles: %d", s.agent.idles)
	}
	if got := s.reset(); got.failed() {
		t.Fatalf("third: %+v", got)
	}
	if s.programs.releaseCount() != 3 {
		t.Fatalf("releases: %d", s.programs.releaseCount())
	}
}

func TestServerSharesOneReleaseBetweenConcurrentResetsAndHoldsBackProgramsThatArriveDuringIt(t *testing.T) {
	s := setup(t, fixtureOptions{})
	released := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-released:
		default:
			close(released)
		}
	})
	s.programs.onRelease(func() error { <-released; return nil })
	_, first := s.client.send("tools/call", map[string]any{"name": "cua_reset", "arguments": map[string]any{}})
	_, second := s.client.send("tools/call", map[string]any{"name": "cua_reset", "arguments": map[string]any{}})
	_, program := s.client.send("tools/call", map[string]any{"name": "cua_run_code", "arguments": map[string]any{"code": "1", "description": "Arrives during the reset"}})
	waitFor(t, "the release", func() bool { return s.programs.releaseCount() == 1 })
	// The runtime rejects a program while the previous process is still
	// exiting, so the call has not reached it.
	if s.tools.executionCount() != 0 {
		t.Fatal("the program reached the executor during the reset")
	}
	close(released)
	firstRaw, err := await(t, first)
	firstResult := decodeCall(t, firstRaw, err)
	secondRaw, err := await(t, second)
	if firstResult.failed() || string(secondRaw) != string(firstRaw) || err != nil {
		t.Fatalf("resets: %s %s", firstRaw, secondRaw)
	}
	raw, err := await(t, program)
	if got := decodeCall(t, raw, err); !reflect.DeepEqual(got.texts(), []string{"program output"}) {
		t.Fatalf("program: %+v", got)
	}
	if s.programs.releaseCount() != 1 || len(s.agent.cancels) != 1 {
		t.Fatalf("releases %d cancels %d", s.programs.releaseCount(), len(s.agent.cancels))
	}
	// A later reset is a release of its own.
	s.reset()
	if s.programs.releaseCount() != 2 {
		t.Fatalf("releases: %d", s.programs.releaseCount())
	}
}

func TestServerAnswersConsentOnlyForItsOwnAgentAndForwardsARequestWithoutASignal(t *testing.T) {
	s := setup(t, fixtureOptions{elicitation: true})
	delegated := 0
	next := func(context.Context) (userquestions.AskUserQuestionAnswer, error) {
		delegated++
		return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{}}, nil
	}
	ask := func(agent coreagent.Agent) (userquestions.AskUserQuestionAnswer, error) {
		return coreagent.Waterfall(coreagent.AgentEvents(s.ctx, agent, nil), nil, userquestions.EventRequest,
			userquestions.AskUserQuestionRequestEvent{Questions: []userquestions.AskUserQuestionItem{serverApproval}}, next)
	}
	if got, err := ask(nil); err != nil || len(got.Answers) != 0 {
		t.Fatalf("no agent: %+v %v", got, err)
	}
	if got, err := ask(&stubAgent{id: "other"}); err != nil || len(got.Answers) != 0 {
		t.Fatalf("other agent: %+v %v", got, err)
	}
	if delegated != 2 {
		t.Fatalf("delegated %d", delegated)
	}
	got, err := ask(s.agent)
	if err != nil || !reflect.DeepEqual(got, answers(item("cua-app-access", "Allow for this session"))) {
		t.Fatalf("own agent: %+v %v", got, err)
	}
	s.elicitMu.Lock()
	defer s.elicitMu.Unlock()
	if len(s.elicitation) != 1 || delegated != 2 {
		t.Fatalf("elicitations %d delegated %d", len(s.elicitation), delegated)
	}
	want := `{"mode":"form","message":"Allow computer use to control Notes?\n\nSession access to the application.",` +
		`"requestedSchema":{"type":"object","properties":{"decision":{"type":"string","title":"Decision","enum":["Allow for this session","Deny"]}},"required":["decision"]}}`
	if string(s.elicitation[0]) != want {
		t.Fatalf("elicitation params\n got %s\nwant %s", s.elicitation[0], want)
	}
}

func TestServerDisposesTheAgentAfterTheConnectionCloses(t *testing.T) {
	s := setup(t, fixtureOptions{})
	s.client.close()
	if err := s.adapter.Dispose(); err != nil {
		t.Fatal(err)
	}
	if s.agents.disposals() != 1 {
		t.Fatalf("disposals: %d", s.agents.disposals())
	}
}

func TestServerLetsAResetInProgressSettleBeforeDisposingTheAgent(t *testing.T) {
	s := setup(t, fixtureOptions{})
	released := make(chan struct{})
	s.programs.onRelease(func() error { <-released; return nil })
	// The client's request ends with its connection; the server finishes the
	// release regardless.
	_, reset := s.client.send("tools/call", map[string]any{"name": "cua_reset", "arguments": map[string]any{}})
	waitFor(t, "the release", func() bool { return s.programs.releaseCount() == 1 })
	disposed := make(chan error, 1)
	go func() { disposed <- s.adapter.Dispose() }()
	waitFor(t, "the closed connection", func() bool {
		s.adapter.Server.mu.Lock()
		defer s.adapter.Server.mu.Unlock()
		return s.adapter.Server.transport == nil
	})
	s.client.close()
	if _, err := await(t, reset); err == nil {
		t.Fatal("the reset was answered after the connection closed")
	}
	if s.agents.disposals() != 0 {
		t.Fatal("disposed during the reset")
	}
	close(released)
	if err := <-disposed; err != nil {
		t.Fatal(err)
	}
	if s.agents.disposals() != 1 {
		t.Fatalf("disposals: %d", s.agents.disposals())
	}
}

// failingTransport is a transport whose close fails.
type failingTransport struct {
	Transport
}

func (failingTransport) Close() error { return errors.New("transport is broken") }

func TestServerDisposesTheAgentWhenClosingTheProtocolServerFails(t *testing.T) {
	s := setup(t, fixtureOptions{})
	s.adapter.Server.mu.Lock()
	s.adapter.Server.transport = failingTransport{s.adapter.Server.transport}
	s.adapter.Server.mu.Unlock()
	if err := s.adapter.Dispose(); err == nil || err.Error() != "transport is broken" {
		t.Fatalf("dispose: %v", err)
	}
	if s.agents.disposals() != 1 {
		t.Fatalf("disposals: %d", s.agents.disposals())
	}
}

func TestServerSettlesAQueuedRequestCancelledBeforeAdmissionEvenWithoutOptionalInputControls(t *testing.T) {
	s := setup(t, fixtureOptions{noPrograms: true})
	entered := make(chan struct{})
	finish := make(chan struct{})
	s.tools.queue(func(tools.ToolBatchInput) (tools.ToolBatchResult, error) {
		close(entered)
		<-finish
		return batchOf("first", false), nil
	})
	_, first := s.client.send("tools/call", map[string]any{"name": "cua_run_code", "arguments": map[string]any{"code": "first"}})
	<-entered
	id, queued := s.client.send("tools/call", map[string]any{"name": "cua_run_code", "arguments": map[string]any{"code": "queued"}})
	s.client.listToolNames()
	s.client.notify("notifications/cancelled", map[string]any{"requestId": id, "reason": "AbortError: This operation was aborted"})
	// Requests and notifications are read in order: once the ping answers,
	// the cancellation has been applied.
	if _, err := s.client.request("ping", nil); err != nil {
		t.Fatal(err)
	}
	close(finish)
	if _, err := await(t, first); err != nil {
		t.Fatal(err)
	}
	// The cancelled request is never answered; the next program still runs.
	s.run(map[string]any{"code": "after cancellation"})
	select {
	case reply := <-queued:
		t.Fatalf("the cancelled request was answered: %s %v", reply.result, reply.err)
	default:
	}
	if s.tools.executionCount() != 3 || s.tools.execution(1).Signal.Err() == nil {
		t.Fatalf("executions %d", s.tools.executionCount())
	}
}
