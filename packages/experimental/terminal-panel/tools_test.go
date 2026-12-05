// Port of DSH packages/experimental/terminal-panel/tests/tools.spec.ts.
//
// User-terminal tools, plugin registration and disposal over the real tool
// and prompt registries.

package terminalpanel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fmt.Errorf("state %v: %v", fiber.State(), fiber.Error())
	}
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

// registries mounts the real tool, prompt and agent registries.
func registries(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, nil)
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	mount(t, root, &coreagent.Plugin{}, nil)
	return root
}

var callNumber atomic.Int64

func call(t *testing.T, root cordis.Context, agent coreagent.Agent, name string, args any) tools.ToolExecutionResult {
	t.Helper()
	encoded, _ := json.Marshal(args)
	service, _ := cordis.Get(root, tools.Key)
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(fmt.Sprintf("panel-%d", callNumber.Add(1))), Name: name, Arguments: string(encoded)}},
		Signal: context.Background(),
	}
	if agent != nil {
		input.Agent = agent
	}
	result, err := service.Execute(input)
	if err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return result.Results[0].Result
}

func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

func info(id string, change func(*terminalcontroller.WebTerminalInfo)) terminalcontroller.WebTerminalInfo {
	value := terminalcontroller.WebTerminalInfo{
		ID: id, Shell: terminalcontroller.TerminalShell{Name: "zsh", Path: "/bin/zsh", Args: []string{"-i"}}, Title: "zsh", Cwd: "/workspace",
		Rows: 24, Cols: 80, State: "running", Origin: "user", Control: "user",
	}
	if change != nil {
		change(&value)
	}
	return value
}

type readCall struct {
	agent   coreagent.Agent
	id      string
	request terminalcontroller.TerminalScreenRequest
}

type fakeUserTerminals struct {
	mu         sync.Mutex
	listed     []terminalcontroller.WebTerminalInfo
	lists      []string
	readCalls  []readCall
	activities []func() (string, error)
}

func (f *fakeUserTerminals) List(sessionID string) []terminalcontroller.WebTerminalInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, sessionID)
	return f.listed
}

func (f *fakeUserTerminals) ReadScreen(agent coreagent.Agent, id string, request terminalcontroller.TerminalScreenRequest) (terminalcontroller.TerminalScreenPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCalls = append(f.readCalls, readCall{agent, id, request})
	return terminalcontroller.TerminalScreenPage{Text: "npm ERR! missing script: dev", TotalLines: 3, LineBegin: 0, LineEnd: 1}, nil
}

func (f *fakeUserTerminals) InspectActivity(coreagent.Agent, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.activities) > 0 {
		next := f.activities[0]
		f.activities = f.activities[1:]
		return next()
	}
	return "busy", nil
}

type registerUserTools struct{ terminals UserTerminals }

func (registerUserTools) Name() string     { return "user-terminal-tools" }
func (registerUserTools) Inject() []string { return []string{tools.ServiceName} }
func (p registerUserTools) Activate(ctx cordis.Context, _ cordis.Value) error {
	return RegisterUserTerminalTools(ctx, p.terminals, 1000)
}

func TestUserToolsListTheTerminalsThePersonControlsWithWhetherACommandRuns(t *testing.T) {
	root := registries(t)
	fake := &fakeUserTerminals{listed: []terminalcontroller.WebTerminalInfo{
		info("user-a", nil),
		info("user-b", func(i *terminalcontroller.WebTerminalInfo) { i.Title = "logs"; i.Cwd = "/var/log" }),
		info("user-c", func(i *terminalcontroller.WebTerminalInfo) { i.State = "exited"; i.ExitCode = intp(0) }),
		info("user-d", func(i *terminalcontroller.WebTerminalInfo) { i.Title = "fish" }),
		info("agent-a", func(i *terminalcontroller.WebTerminalInfo) { i.Origin = "agent"; i.Control = "agent" }),
		info("taken", func(i *terminalcontroller.WebTerminalInfo) {
			i.Origin = "agent"
			i.Control = "user"
			i.Title = "dev server"
		}),
	}, activities: []func() (string, error){
		func() (string, error) { return "busy", nil },
		func() (string, error) { return "idle", nil },
		func() (string, error) { return "unknown", nil },
		func() (string, error) { return "", errors.New("closing") },
	}}
	mount(t, root, registerUserTools{fake}, nil)
	agent := agentFor(root, "session", false)
	listed := call(t, root, agent, "user_terminal_list", map[string]any{})
	if listed.IsError || !reflect.DeepEqual(fake.lists, []string{"session"}) {
		t.Fatalf("%+v %v", listed, fake.lists)
	}
	var value []UserTerminal
	if err := json.Unmarshal(listed.Value, &value); err != nil {
		t.Fatal(err)
	}
	want := []UserTerminal{
		{ID: "user-a", Title: "zsh", Cwd: "/workspace", Running: "yes"},
		{ID: "user-b", Title: "logs", Cwd: "/var/log", Running: "no"},
		{ID: "user-c", Title: "zsh", Cwd: "/workspace", Running: "no"},
		{ID: "user-d", Title: "fish", Cwd: "/workspace", Running: "unknown"},
		{ID: "taken", Title: "dev server", Cwd: "/workspace", Running: "unknown"},
	}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("%+v", value)
	}
	if got := text(listed); got != strings.Join([]string{
		"user-a · zsh · /workspace · command running: yes",
		"user-b · logs · /var/log · command running: no",
		"user-c · zsh · /workspace · command running: no",
		"user-d · fish · /workspace · command running: unknown",
		"taken · dev server · /workspace · command running: unknown",
	}, "\n") {
		t.Fatalf("%q", got)
	}
}

func TestUserToolsReadAUserTerminalScreenAndRefuseOthers(t *testing.T) {
	root := registries(t)
	fake := &fakeUserTerminals{listed: []terminalcontroller.WebTerminalInfo{
		info("user-a", nil), info("agent-a", func(i *terminalcontroller.WebTerminalInfo) { i.Origin = "agent"; i.Control = "agent" }),
	}}
	mount(t, root, registerUserTools{fake}, nil)
	agent := agentFor(root, "session", false)
	read := call(t, root, agent, "user_terminal_read", map[string]any{"id": "user-a"})
	if got := fake.readCalls[0]; got.agent != agent || got.id != "user-a" || got.request != (terminalcontroller.TerminalScreenRequest{Offset: 0, Count: 500, MaxBytes: 1000}) {
		t.Fatalf("%+v", got)
	}
	if got := text(read); got != "npm ERR! missing script: dev\n[lines: 0-1 of 3]" {
		t.Fatalf("%q", got)
	}
	call(t, root, agent, "user_terminal_read", map[string]any{"id": "user-a", "lines": 20})
	if got := fake.readCalls[len(fake.readCalls)-1].request; got != (terminalcontroller.TerminalScreenRequest{Offset: 0, Count: 20, MaxBytes: 1000}) {
		t.Fatalf("%+v", got)
	}
	for _, tc := range []struct {
		agent coreagent.Agent
		name  string
		args  map[string]any
		want  string
	}{
		{agent, "user_terminal_read", map[string]any{"id": "agent-a"}, "No user terminal has id agent-a"},
		{agent, "user_terminal_read", map[string]any{"id": "gone"}, "call user_terminal_list for current ids"},
		{agent, "user_terminal_read", map[string]any{"id": "user-a", "lines": 0}, "lines must be a positive integer"},
		{nil, "user_terminal_list", map[string]any{}, "require an initiating agent"},
	} {
		if got := text(call(t, root, tc.agent, tc.name, tc.args)); !strings.Contains(got, tc.want) {
			t.Fatalf("%s %v: %q", tc.name, tc.args, got)
		}
	}
	child := agentFor(root, "child", true)
	if got := text(call(t, root, child, "user_terminal_list", map[string]any{})); !strings.Contains(got, SUBAGENT_USER_TERMINALS) {
		t.Fatalf("%q", got)
	}
	if got := text(call(t, root, child, "user_terminal_read", map[string]any{"id": "user-a"})); !strings.Contains(got, SUBAGENT_USER_TERMINALS) {
		t.Fatalf("%q", got)
	}
	for _, listed := range fake.lists {
		if listed == "child" {
			t.Fatal("listed the subagent's Session")
		}
	}
	service, _ := cordis.Get(root, tools.Key)
	list, _ := service.Get("user_terminal_list", nil)
	if view, ok := list.PresentCall(json.RawMessage(`{}`)).(tools.GenericCallView); !ok || view.Title != "List user terminals" || view.Kind != tools.KindRead {
		t.Fatalf("%+v", view)
	}
	readTool, _ := service.Get("user_terminal_read", nil)
	if view, ok := readTool.PresentCall(json.RawMessage(`{"id":"user-a"}`)).(tools.GenericCallView); !ok || view.Title != "Read user terminal user-a" || view.Kind != tools.KindRead {
		t.Fatalf("%+v", view)
	}
}

func TestUserToolsRenderEmptyListsEmptyScreensAndBoundedScreens(t *testing.T) {
	if got := RenderUserTerminals(nil); got != "(no user terminals)" {
		t.Fatal(got)
	}
	if got := RenderUserScreen(terminalcontroller.TerminalScreenPage{}, 100); got != "(empty screen)\n[lines: 0-0 of 0]" {
		t.Fatal(got)
	}
	if got := RenderUserScreen(terminalcontroller.TerminalScreenPage{Text: "tail", TotalLines: 9, LineBegin: 0, LineEnd: 1, Truncated: true}, 100); got != "tail\n[lines: 0-1 of 9]\n[output truncated]" {
		t.Fatal(got)
	}
	bounded := RenderUserScreen(terminalcontroller.TerminalScreenPage{Text: strings.Repeat("x", 100), TotalLines: 1, LineBegin: 0, LineEnd: 1}, 60)
	if len(bounded) > 60 || !regexp.MustCompile(`^x+\n\[lines: 0-1 of 1\]\n\[output truncated\]$`).MatchString(bounded) {
		t.Fatalf("%q", bounded)
	}
	page := terminalcontroller.TerminalScreenPage{Text: strings.Repeat("终端", 40), TotalLines: 123_456_789_012_345, LineBegin: 123_456_789_012_000, LineEnd: 123_456_789_012_345, Truncated: true}
	fixed := "\n[lines: 123456789012000-123456789012345 of 123456789012345]\n[output truncated]"
	for _, limit := range []int{len(fixed) - 1, 64} {
		tiny := RenderUserScreen(page, limit)
		if len(tiny) > limit || !strings.HasSuffix(fixed, tiny) {
			t.Fatalf("%d: %q", limit, tiny)
		}
	}
	if got := RenderUserScreen(page, len(fixed)); got != fixed {
		t.Fatalf("%q", got)
	}
	if got := RenderUserScreen(page, len(fixed)+3); got != "端"+fixed {
		t.Fatalf("%q", got)
	}
}

// plugin

type provideController struct {
	controller **terminalcontroller.TerminalController
}

func (provideController) Name() string { return "terminal-controller-fixture" }
func (p provideController) Activate(ctx cordis.Context, _ cordis.Value) error {
	controller, err := terminalcontroller.New(ctx, terminalcontroller.Options{
		ShellCandidates: []string{}, MaxTerminals: 8, MaxAgentTerminals: 4, MaxCols: 500, MaxRows: 200, Scrollback: 1000,
		MaxBufferedBytes: 2_097_152, MaxInputBytes: 65_536, DisposeGraceMs: 1000, UnattendedTimeoutMs: 0, ActivityPollIntervalMs: 30_000,
		CleanupRetryMs: 60_000,
	})
	if err != nil {
		return err
	}
	*p.controller = controller
	_, err = ctx.Provide(terminalcontroller.Key, controller)
	return err
}

func composed(t *testing.T, config map[string]any, plugin *Plugin) (cordis.Context, *cordis.Fiber) {
	t.Helper()
	root := registries(t)
	mount(t, root, &terminal.Plugin{}, nil)
	mount(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write", "workspaceRoot": "/workspace"})
	var controller *terminalcontroller.TerminalController
	mount(t, root, provideController{&controller}, nil)
	if plugin == nil {
		plugin = &Plugin{}
	}
	return root, mount(t, root, plugin, config)
}

func TestPluginOpensRegistrySessionsThroughTheControllerUnderTheSessionSandboxPolicy(t *testing.T) {
	var mu sync.Mutex
	var opened []openCall
	plugin := &Plugin{wrapOpen: func(openFunc) openFunc {
		return func(agent coreagent.Agent, request terminalcontroller.AgentTerminalRequest, signal context.Context) (PanelTerminal, error) {
			mu.Lock()
			opened = append(opened, openCall{agent, request, signal})
			mu.Unlock()
			return nil, errors.New("no shell in this test")
		}
	}}
	root, _ := composed(t, map[string]any{}, plugin)
	owner := agentFor(root, "session", false)
	agents, _ := cordis.Get(root, coreagent.Key)
	if _, err := agents.Register(root, owner); err != nil {
		t.Fatal(err)
	}
	terminals, _ := cordis.Get(root, terminal.Key)
	if _, err := terminals.Spawn(owner, terminal.TerminalSpawnRequest{Type: "shell", Name: strp("watch")}, context.Background()); err == nil || err.Error() != "no shell in this test" {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0].agent != owner || opened[0].request.Title != "watch" ||
		opened[0].request.Policy.Mode != "workspace-write" || opened[0].request.Policy.WorkspaceRoot != "/workspace" {
		t.Fatalf("%+v", opened)
	}
}

func assembledSections(t *testing.T, root cordis.Context) map[string]string {
	t.Helper()
	prompt, _ := cordis.Get(root, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]string{}
	for _, section := range assembly.Sections {
		sections[section.Name] = section.Text
	}
	return sections
}

func TestPluginRegistersTheShellBackendGuidanceAndUserToolsAndRemovesThemOnDisposal(t *testing.T) {
	root, fiber := composed(t, map[string]any{}, nil)
	terminals, _ := cordis.Get(root, terminal.Key)
	if got := terminals.ListBackends(); !reflect.DeepEqual(got, []string{"shell"}) {
		t.Fatal(got)
	}
	service, _ := cordis.Get(root, tools.Key)
	for _, name := range []string{"user_terminal_list", "user_terminal_read"} {
		if tool, _ := service.Get(name, nil); tool == nil {
			t.Fatalf("%s missing", name)
		}
	}
	if got := assembledSections(t, root)["tool:pty-panel"]; got != GUIDANCE {
		t.Fatalf("%q", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := terminals.ListBackends(); len(got) != 0 {
		t.Fatal(got)
	}
	if tool, _ := service.Get("user_terminal_list", nil); tool != nil {
		t.Fatal("user_terminal_list survived disposal")
	}
	if _, ok := assembledSections(t, root)["tool:pty-panel"]; ok {
		t.Fatal("guidance survived disposal")
	}
}

func TestPluginOmitsTheUserToolsWhenReadingUserTerminalsIsOffAndRejectsInconsistentTiming(t *testing.T) {
	root, _ := composed(t, map[string]any{"readUserTerminals": false}, nil)
	terminals, _ := cordis.Get(root, terminal.Key)
	if got := terminals.ListBackends(); !reflect.DeepEqual(got, []string{"shell"}) {
		t.Fatal(got)
	}
	service, _ := cordis.Get(root, tools.Key)
	if tool, _ := service.Get("user_terminal_list", nil); tool != nil {
		t.Fatal("user_terminal_list registered")
	}
	for _, tc := range []struct {
		timing  map[string]any
		message string
	}{
		{map[string]any{"promptSilenceMs": 5000}, "promptSilenceMs must not exceed idleSilenceMs"},
		{map[string]any{"idleSilenceMs": 40_000}, "idleSilenceMs must not exceed timeoutMs"},
		{map[string]any{"startupSilenceMs": 20_000}, "startupSilenceMs must not exceed startupTimeoutMs"},
	} {
		config, err := ResolveConfig(tc.timing)
		if err != nil {
			t.Fatal(err)
		}
		if err := Apply(root, config); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatalf("%v: %v", tc.timing, err)
		}
	}
}
