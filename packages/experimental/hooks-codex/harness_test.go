// Go test harness shared by the hooks-codex specs: DSH's
// `tests/bridge.spec.ts` `harness()` and `tests/coverage-cases.ts` `harness()`
// — a scripted mock model driving the REAL agent loop over the REAL local bash
// executor, with the REAL bridge pointed at a temp `hooks.json` and real
// executable shell scripts.

package hookscodex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	bashlocal "github.com/zeokeel/zeokeel/packages/shell/bash-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// mount mounts one plugin and fails the test when it does not activate.
func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	if m, ok := config.(map[string]any); ok && m == nil {
		config = nil
	}
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("%s did not activate (%v)", plugin.Name(), fiber.State())
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// mountErr mounts one plugin and returns its activation error instead of
// failing the test (the load-validation cases assert on it).
func mountErr(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	if m, ok := config.(map[string]any); ok && m == nil {
		config = nil
	}
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("%s did not activate (%v)", plugin.Name(), fiber.State())
		}
	}
	return fiber, err
}

// service fetches a required service or fails the test.
func service[T any](t *testing.T, ctx cordis.Context, key cordis.ServiceKey[T]) T {
	t.Helper()
	value, ok := cordis.Get(ctx, key)
	if !ok {
		t.Fatalf("service %q is unavailable", key.Name())
	}
	return value
}

// harnessOptions are the per-case plugin config and mount hooks.
type harnessOptions struct {
	// dir is the hook config directory (newHarness sets it).
	dir string
	// model is the payload model name (DSH's harness passes 'm').
	model *string
	// stderrSummaryMaxChars overrides the event summary cap.
	stderrSummaryMaxChars *float64
	// sessionRoot mounts JSONL session persistence at that root.
	sessionRoot *string
	// shellCwd is the bash executor's default directory ("" = process cwd).
	shellCwd *string
	// shell replaces the local bash executor with an explicit executor.
	shell shell.ShellExecutor
}

// harness is one fully mounted composition.
type harness struct {
	t         *testing.T
	root      cordis.Context
	loop      *agentloop.AgentLoop
	agents    *coreagent.AgentRegistry
	tools     *tools.ToolsService
	llm       *llm.LlmRuntime
	sessions  *session.SessionStore
	directory *workingdirectory.WorkingDirectoryService
	adapter   *agentlooptestkit.MockAdapter
	// fiber is the bridge's fiber, for the dispose cases.
	fiber *cordis.Fiber
	// dir is the hook config directory; configPath is its hooks.json.
	dir        string
	configPath string
}

// mountComposition mounts everything the bridge needs below the bridge itself.
func mountComposition(t *testing.T, options harnessOptions) (*harness, map[string]any) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if options.sessionRoot != nil {
		mount(t, root, sessionpersistencejsonl.Plugin{}, map[string]any{"root": *options.sessionRoot})
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	mount(t, root, subprocesslocal.Plugin{}, nil)
	if options.shell != nil {
		mount(t, root, &shellPlugin{executor: options.shell}, nil)
	} else {
		shellConfig := map[string]any{"timeoutMs": float64(10_000)}
		if options.shellCwd != nil {
			shellConfig["cwd"] = *options.shellCwd
		}
		mount(t, root, &bashlocal.Plugin{}, shellConfig)
	}
	h := &harness{
		t: t, root: root,
		dir:        options.dir,
		configPath: filepath.Join(options.dir, "hooks.json"),
		loop:       service(t, root, agentloop.Key),
		agents:     service(t, root, coreagent.Key),
		tools:      service(t, root, tools.Key),
		llm:        service(t, root, llm.Key),
		sessions:   service(t, root, session.Key),
		directory:  service(t, root, workingdirectory.Key),
	}
	config := map[string]any{}
	if options.model != nil {
		config["model"] = *options.model
	}
	if options.stderrSummaryMaxChars != nil {
		config["stderrSummaryMaxChars"] = *options.stderrSummaryMaxChars
	}
	return h, config
}

// finish mounts the bridge at configPath, then the mock adapter.
func (h *harness) finish(config map[string]any, adapter *agentlooptestkit.MockAdapter) {
	h.t.Helper()
	h.adapter = adapter
	h.fiber = mount(h.t, h.root, &Plugin{}, config)
	if adapter != nil {
		if _, err := h.llm.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
			h.t.Fatal(err)
		}
	}
}

// newHarness mounts DSH's `harness()` composition for one hook config
// directory, returning the harness and its bridge fiber. The model name
// defaults to the spec's 'test-model'.
func newHarness(t *testing.T, dir string, adapter *agentlooptestkit.MockAdapter, options harnessOptions) (*harness, *cordis.Fiber) {
	t.Helper()
	if options.model == nil {
		options.model = stringPointer("test-model")
	}
	options.dir = dir
	h, config := mountComposition(t, options)
	config["configPath"] = h.configPath
	h.finish(config, adapter)
	return h, h.fiber
}

// configDir makes a fresh hooks directory holding only shell scripts.
func configDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// script writes an executable helper script into dir and returns its path.
func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeHooks writes `{ hooks: <hooks> }` into dir/hooks.json and returns dir.
func writeHooks(t *testing.T, dir string, hooks any) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"hooks": hooks})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// createAgent creates a production agent (DSH `ctx.agentLoop.create`).
func (h *harness) createAgent(id string) coreagent.Agent {
	h.t.Helper()
	agent, err := h.loop.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return agent
}

// createHandle creates a production agent through the registry factory, which
// honours the session cwd metadata (DSH `ctx.agents.create`).
func (h *harness) createHandle(id, cwd string) *coreagent.AgentHandle {
	h.t.Helper()
	var meta *coreagent.CreateAgentMeta
	if cwd != "" {
		meta = &coreagent.CreateAgentMeta{Cwd: cwd}
	}
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: session.SessionID(id), Meta: meta,
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return handle
}

// followup queues one user prompt and waits for the turn to settle.
func (h *harness) followup(agent coreagent.Agent, text string) {
	h.t.Helper()
	if err := agent.Followup(userMessage(text)); err != nil {
		h.t.Fatal(err)
	}
	h.waitIdle(agent)
}

func (h *harness) waitIdle(agent coreagent.Agent) {
	h.t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := agent.WhenIdle(c); err != nil {
		h.t.Fatalf("agent did not become idle: %v", err)
	}
}

// events returns the agent's session log.
func events(agent coreagent.Agent) []session.SessionEvent {
	return agent.Session().Events()
}

// eventTypes returns the log's event types in order.
func eventTypes(agent coreagent.Agent) []string {
	var types []string
	for _, event := range events(agent) {
		types = append(types, event.Type)
	}
	return types
}

// turnEventTypes narrows the log to the turn boundary and hook records the
// blocked-turn cases assert on.
func turnEventTypes(agent coreagent.Agent) []string {
	var types []string
	for _, event := range events(agent) {
		switch event.Type {
		case "turn/start", "hook/invoked", "hook/result", "turn/end":
			types = append(types, event.Type)
		}
	}
	return types
}

// findEvent returns the first event of a type, or nil.
func findEvent(agent coreagent.Agent, eventType string) *session.SessionEvent {
	for _, event := range events(agent) {
		if event.Type == eventType {
			found := event
			return &found
		}
	}
	return nil
}

// findEvents returns every event of a type in log order.
func findEvents(agent coreagent.Agent, eventType string) []session.SessionEvent {
	var found []session.SessionEvent
	for _, event := range events(agent) {
		if event.Type == eventType {
			found = append(found, event)
		}
	}
	return found
}

// dataObject returns one event's data as the order-preserving JSON object, so
// the cases can assert member presence.
func dataObject(t *testing.T, event session.SessionEvent) *sf.Object {
	t.Helper()
	object, ok := event.Data.(*sf.Object)
	if !ok {
		t.Fatalf("%s: data is %T, not an object", event.Type, event.Data)
	}
	return object
}

// hookResultData is the decoded `hook/result` payload.
type hookResultData struct {
	Turn          float64  `json:"turn"`
	Point         string   `json:"point"`
	HandlerID     string   `json:"handlerId"`
	Decision      string   `json:"decision"`
	ExitCode      *float64 `json:"exitCode"`
	StderrSummary *string  `json:"stderrSummary"`
	DurationMs    float64  `json:"durationMs"`
}

// hookResult decodes the (last) `hook/result` event.
func hookResult(t *testing.T, agent coreagent.Agent) (hookResultData, *sf.Object) {
	t.Helper()
	results := findEvents(agent, "hook/result")
	if len(results) == 0 {
		t.Fatalf("no hook/result event in %v", eventTypes(agent))
	}
	event := results[len(results)-1]
	data, err := session.DecodeData[hookResultData](event)
	if err != nil {
		t.Fatalf("decode hook/result: %v", err)
	}
	return data, dataObject(t, event)
}

// hookInvokedData is the decoded `hook/invoked` payload.
type hookInvokedData struct {
	Turn      float64 `json:"turn"`
	Point     string  `json:"point"`
	Dialect   string  `json:"dialect"`
	HandlerID string  `json:"handlerId"`
	Matcher   *string `json:"matcher"`
}

// hookInvoked decodes the first `hook/invoked` event.
func hookInvoked(t *testing.T, agent coreagent.Agent) (hookInvokedData, *sf.Object) {
	t.Helper()
	invocations := findEvents(agent, "hook/invoked")
	if len(invocations) == 0 {
		t.Fatalf("no hook/invoked event in %v", eventTypes(agent))
	}
	data, err := session.DecodeData[hookInvokedData](invocations[0])
	if err != nil {
		t.Fatalf("decode hook/invoked: %v", err)
	}
	return data, dataObject(t, invocations[0])
}

// toolResult decodes the first `tool/result` event.
func toolResult(t *testing.T, agent coreagent.Agent) session.ToolResultData {
	t.Helper()
	event := findEvent(agent, "tool/result")
	if event == nil {
		t.Fatalf("no tool/result event in %v", eventTypes(agent))
	}
	data, err := session.DecodeData[session.ToolResultData](*event)
	if err != nil {
		t.Fatalf("decode tool/result: %v", err)
	}
	return data
}

// runtimeContextSource is the loop's runtime-context snapshot source kind. The
// working-directory fixture contributes one per turn; DSH's stub collaborator
// contributes none, so the cases that count injected contexts skip it (see
// PARITY, test mapping).
const runtimeContextSource = "runtime-context"

// contextMessages returns the injected (non-user-source) user/message events,
// excluding the loop's runtime-context snapshot.
func contextMessages(t *testing.T, agent coreagent.Agent) []llm.Message {
	t.Helper()
	var messages []llm.Message
	for _, event := range findEvents(agent, "user/message") {
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatalf("decode user/message: %v", err)
		}
		if message.Source.Kind != llm.SourceUser && message.Source.Kind != runtimeContextSource {
			messages = append(messages, message)
		}
	}
	return messages
}

// bridgeContexts returns the contexts THIS bridge injected (source kind
// `hooks-codex`).
func bridgeContexts(t *testing.T, agent coreagent.Agent) []llm.Message {
	t.Helper()
	var messages []llm.Message
	for _, message := range contextMessages(t, agent) {
		if message.Source.Kind == SourceKind {
			messages = append(messages, message)
		}
	}
	return messages
}

// messageIsError reports DSH's `message.isError` on a decoded tool-result
// message (Go keeps the flag optional, nil = absent).
func messageIsError(message llm.Message) bool {
	return message.IsError != nil && *message.IsError
}

// containsText reports whether any text block of the message contains text.
func containsText(message llm.Message, text string) bool {
	for _, block := range message.Content {
		if block.Type == llm.BlockText && strings.Contains(block.Text, text) {
			return true
		}
	}
	return false
}

// anyContextContains reports whether any injected context contains text.
func anyContextContains(t *testing.T, agent coreagent.Agent, text string) bool {
	t.Helper()
	for _, message := range contextMessages(t, agent) {
		if containsText(message, text) {
			return true
		}
	}
	return false
}

// sourceKinds lists the source kinds of decoded messages (diagnostics).
func sourceKinds(messages []llm.Message) []string {
	var kinds []string
	for _, message := range messages {
		kinds = append(kinds, message.Source.Kind)
	}
	return kinds
}

// requestText is the JSON rendering of the model requests seen so far.
func (h *harness) requestText() string {
	h.t.Helper()
	encoded, err := json.Marshal(h.adapter.Requests())
	if err != nil {
		h.t.Fatal(err)
	}
	return string(encoded)
}

// registerTool registers a content tool fixture; execute receives the parsed
// arguments and the execution.
func (h *harness) registerTool(name, description string, parameters tools.ParameterSchemaSpec, execute func(args json.RawMessage, exec *tools.ToolExecution) ([]llm.ContentBlock, error)) {
	h.t.Helper()
	definition, err := tooltestkit.DefineContentToolFixture[struct{}](tooltestkit.ContentToolFixtureOptions[struct{}]{
		Name: name, Description: description, Parameters: parameters,
		Execute: func(_ struct{}, exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return execute(exec.Arguments, exec)
		},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		h.t.Fatal(err)
	}
}

// userMessage builds an ordinary user prompt.
func userMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
}

// waitFor polls predicate until it holds or the deadline passes.
func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("waitFor: condition not met before deadline")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stringPointer / numberPointer build the optional config members.
func stringPointer(value string) *string { return &value }

func numberPointer(value float64) *float64 { return &value }

// shellPlugin provides an explicit executor as `ctx.shell`.
type shellPlugin struct {
	executor shell.ShellExecutor
}

// Name implements cordis.Plugin.
func (*shellPlugin) Name() string { return "test-shell" }

// Activate implements cordis.Plugin.
func (p *shellPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(shell.Key, shell.ShellExecutor(p.executor))
	return err
}

// realPath resolves a directory the way `pwd` reports it.
func realPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}

// recordingAgent is a structural agent double that records the contexts the
// bridge injects and the steering it submits.
type recordingAgent struct {
	*agenttest.Stub
	mu       sync.Mutex
	injected []llm.Message
	steered  []llm.Message
	// injectErr makes Inject fail (DSH spies on `agent.inject` to throw).
	injectErr error
}

// Inject implements agent.Agent.
func (a *recordingAgent) Inject(message llm.Message) error {
	if a.injectErr != nil {
		return a.injectErr
	}
	a.mu.Lock()
	a.injected = append(a.injected, message)
	a.mu.Unlock()
	return nil
}

// Steer implements agent.Agent.
func (a *recordingAgent) Steer(message llm.Message) error {
	a.mu.Lock()
	a.steered = append(a.steered, message)
	a.mu.Unlock()
	return nil
}

// injectedTexts returns the text of every injected context.
func (a *recordingAgent) injectedTexts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var texts []string
	for _, message := range a.injected {
		var joined strings.Builder
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				joined.WriteString(block.Text)
			}
		}
		texts = append(texts, joined.String())
	}
	return texts
}

// recordingChild registers a recording structural agent in the registry and
// returns it.
func (h *harness) recordingChild(id string) *recordingAgent {
	h.t.Helper()
	child := &recordingAgent{Stub: agenttest.New(h.root, id, "")}
	release, err := h.agents.Enter(child)
	if err != nil {
		h.t.Fatalf("enter %s: %v", id, err)
	}
	h.t.Cleanup(release)
	return child
}
