// Ports DSH packages/shell/tool-pwsh/tests/tools.spec.ts: registration,
// argument validation, execution through the fake executor, the per-call
// sandbox policy resolution, sandbox escalation, background execution, UI
// presentation, and the pwsh render markers.

package toolpwsh

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/shell/tool-bash"
)

// pwshHarness mounts the fake executor and this package.
func pwshHarness(t *testing.T, config map[string]any) (*env, *scriptedExecutor) {
	t.Helper()
	e := base(t).withFs(t.TempDir()).withSubprocess()
	executor := &scriptedExecutor{}
	e.withShell(executor)
	e.toolPwsh(config)
	return e, executor
}

// pwshJobsHarness adds the generic job runtime and its controller.
func pwshJobsHarness(t *testing.T, config map[string]any) (*env, *scriptedExecutor) {
	t.Helper()
	e := base(t).withFs(t.TempDir()).withJobs().withAgents().withSubprocess()
	executor := &scriptedExecutor{}
	e.withShell(executor)
	e.toolPwsh(config)
	return e, executor
}

func TestRegistersThePwshToolWithItsPromptSectionAndSchema(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	if names := e.toolNames(); len(names) != 1 || names[0] != "pwsh" {
		t.Fatalf("tools = %v", names)
	}
	definition := e.definition("pwsh")
	if order := propertyOrder(t, definition.Parameters); strings.Join(order, ",") != "description,command,timeoutMs,workdir" {
		t.Fatalf("property order = %v", order)
	}
	if !strings.Contains(definition.Description, "`pwsh -Command`") || !strings.Contains(definition.Description, "$env:NAME") {
		t.Fatalf("description = %q", definition.Description)
	}
	assembly, err := e.prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, section := range assembly.Sections {
		if section.Name == "tool:pwsh" {
			found = true
			if !strings.Contains(section.Text, "[exit code: N]") {
				t.Fatalf("section = %q", section.Text)
			}
		}
	}
	if !found {
		t.Fatal("no tool:pwsh prompt section")
	}
}

func TestRegistersAForegroundOnlySchemaWithoutAJobRegistry(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	parameters := string(e.definition("pwsh").Parameters)
	if strings.Contains(parameters, "run_in_background") || !strings.Contains(parameters, "kills the command on expiry") {
		t.Fatalf("parameters = %s", parameters)
	}
}

func TestStaysPendingUntilCtxShellExists(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withSubprocess()
	if _, err := mountErr(e.root, &Plugin{}, nil); err == nil {
		t.Fatal("expected the plugin to stay pending without ctx.shell")
	}
	if names := e.toolNames(); len(names) != 0 {
		t.Fatalf("tools = %v", names)
	}
	e.withShell(&scriptedExecutor{})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(e.toolNames()) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tools = %v", e.toolNames())
}

func TestUnregistersEverythingOnFiberDisposal(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withSubprocess()
	e.withShell(&scriptedExecutor{})
	fiber := mount(t, e.root, &Plugin{}, nil)
	if names := e.toolNames(); len(names) != 1 {
		t.Fatalf("tools = %v", names)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if names := e.toolNames(); len(names) != 0 {
		t.Fatalf("tools after disposal = %v", names)
	}
}

func TestRejectsABlankCommandOrDescriptionAndANonPositiveTimeout(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": " ", "description": "d"}, "invalid command"},
		{map[string]any{"command": "Write-Output ok", "description": " "}, "invalid description"},
		{map[string]any{"command": "Write-Output ok", "description": "d", "timeoutMs": 0}, "invalid timeoutMs"},
	}
	for _, test := range cases {
		result := e.call(nil, "pwsh", test.args)
		if !result.IsError || info(result).Name != "ToolArgsError" || info(result).Code != "INVALID_ARGS" {
			t.Fatalf("%v: %+v", test.args, info(result))
		}
		if !strings.Contains(text(result), test.want) {
			t.Fatalf("%v: %s", test.args, text(result))
		}
	}
}

func TestForwardsCommandSessionCwdTimeoutAndManagedEnvironment(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	directory := t.TempDir()
	agent := e.agent(directory)
	result := e.call(agent, "pwsh", map[string]any{"command": "Write-Output ok", "description": "d", "timeoutMs": 1234})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	requests := executor.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	request := requests[0]
	if request.Command != "Write-Output ok" || request.Workdir == nil || *request.Workdir != directory {
		t.Fatalf("%+v", request)
	}
	if request.TimeoutMs == nil || *request.TimeoutMs != 1234 {
		t.Fatalf("timeoutMs = %v", request.TimeoutMs)
	}
	if request.DshEnv["DSH_SESSION_ID"] != string(agent.ID()) {
		t.Fatalf("dshEnv = %v", request.DshEnv)
	}
	// The model's arguments never forward trusted-only fields.
	if request.Stdin != nil || request.Env != nil {
		t.Fatalf("trusted-only fields forwarded: %+v", request)
	}
}

func TestResolvesARelativeWorkdirAgainstTheSessionCwd(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	directory := t.TempDir()
	e.call(e.agent(directory), "pwsh", map[string]any{"command": "Get-Location", "description": "d", "workdir": "sub"})
	// DSH: resolvePath(cwd, 'sub') and resolvePath('/abs/path') — platform paths.
	if request := executor.Requests()[0]; request.Workdir == nil || *request.Workdir != filepath.Join(directory, "sub") {
		t.Fatalf("workdir = %v", request.Workdir)
	}
	absolute, err := filepath.Abs("/absolute/x")
	if err != nil {
		t.Fatal(err)
	}
	e.call(e.agent(directory), "pwsh", map[string]any{"command": "Get-Location", "description": "d", "workdir": absolute})
	if request := executor.Requests()[1]; request.Workdir == nil || *request.Workdir != absolute {
		t.Fatalf("workdir = %v", request.Workdir)
	}
}

func TestOmitsWorkdirAndSessionIDWithoutAnAgent(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	e.call(nil, "pwsh", map[string]any{"command": "Get-Location", "description": "d"})
	request := executor.Requests()[0]
	if request.Workdir != nil {
		t.Fatalf("workdir = %v", request.Workdir)
	}
	if _, ok := request.DshEnv["DSH_SESSION_ID"]; ok {
		t.Fatalf("session id forwarded: %v", request.DshEnv)
	}
}

func TestForwardsTheCallSignalIntoTheResolvedRequest(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.callSignal(signal, nil, "pwsh", map[string]any{"command": "Get-Location", "description": "d"})
	if requests := executor.Requests(); requests[0].Signal != signal {
		t.Fatal("the call signal was not forwarded")
	}
	if specs := executor.Specs(); specs[0].Signal != signal {
		t.Fatal("the resolved spec did not carry the signal")
	}
}

func TestProjectsTheCanonicalForegroundResult(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	executor.Handler = func(spec shell.ShellExecSpec) shell.ShellRunResult {
		return shell.ShellRunResult{
			ExitCode: intPointer(3), Signal: "", TimeoutMs: spec.TimeoutMs,
			Stdout: shell.CollectedOutput{Text: "out\n"}, Stderr: shell.CollectedOutput{Text: "err\n"},
		}
	}
	result := e.call(nil, "pwsh", map[string]any{"command": "Write-Output out", "description": "d"})
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.Kind != KindForeground || value.Cwd != "/" || value.ExitCode == nil || *value.ExitCode != 3 ||
		value.Signal == nil || *value.Signal != "" || value.Stdout.Text != "out\n" || value.Stderr.Text != "err\n" {
		t.Fatalf("%+v", value)
	}
	// The wire order puts cwd before kind (the pwsh projection's own order).
	if raw := string(result.Value); !strings.HasPrefix(raw, `{"cwd":"/","kind":"foreground"`) {
		t.Fatalf("value = %s", raw)
	}
	if got, want := text(result), "out\n[stderr]\nerr\n[exit code: 3]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRendersACleanExitWithoutAMarkerAndAnEmptyBodyAsNoOutput(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	if got := text(e.call(nil, "pwsh", map[string]any{"command": "Write-Output ''", "description": "d"})); got != "(no output)" {
		t.Fatalf("%q", got)
	}
}

func TestRendersTheTruncationNoticeWithTheSpillPathThenMarkers(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	executor.Handler = func(shell.ShellExecSpec) shell.ShellRunResult {
		return shell.ShellRunResult{
			ExitCode: intPointer(1), TimeoutMs: 60_000,
			Stdout: shell.CollectedOutput{Text: "tail", Truncated: true, SpillPath: `C:\spill\out.log`},
		}
	}
	got := text(e.call(nil, "pwsh", map[string]any{"command": "x", "description": "d"}))
	if !strings.Contains(got, "tail\n[output truncated; full output: C:\\spill\\out.log]") || !strings.Contains(got, "[exit code: 1]") {
		t.Fatalf("%q", got)
	}
}

func TestTranslatesAnAbortedRunIntoToolAborted(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	executor.Handler = func(shell.ShellExecSpec) shell.ShellRunResult {
		return shell.ShellRunResult{Aborted: true, TimeoutMs: 1000}
	}
	result := e.call(nil, "pwsh", map[string]any{"command": "x", "description": "d"})
	if !result.IsError || info(result).Name != "AbortError" || info(result).Code != tools.ToolAborted {
		t.Fatalf("%s %+v", text(result), info(result))
	}
}

func TestStampsTheCallingSessionsResolvedPolicy(t *testing.T) {
	directory := t.TempDir()
	e := base(t).withFs(directory).withSubprocess()
	e.withPolicy(map[string]any{"mode": sandbox.ModeReadOnly, "workspaceRoot": directory})
	executor := &recordingSandboxExecutor{}
	e.withShell(executor)
	e.toolPwsh(nil)
	agent := e.agent(directory)
	result := e.call(agent, "pwsh", map[string]any{"command": "Get-Location", "description": "d"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if modes := executor.RecordedModes(); len(modes) != 1 || modes[0] != "read-only" {
		t.Fatalf("modes = %v", modes)
	}
}

func TestOmitsThePolicyWithoutAConfiningExecutor(t *testing.T) {
	e, executor := pwshHarness(t, nil)
	e.call(nil, "pwsh", map[string]any{"command": "Get-Location", "description": "d"})
	if request := executor.Requests()[0]; request.SandboxPolicy != nil {
		t.Fatalf("policy = %+v", request.SandboxPolicy)
	}
}

func TestFailsLoadWhenAConfiningExecutorHasNoSharedSandboxPolicyResolver(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withSubprocess()
	e.withShell(&recordingSandboxExecutor{})
	_, err := mountErr(e.root, &Plugin{}, nil)
	if err == nil || !strings.Contains(err.Error(), "tool-pwsh: the mounted bash executor confines but ctx.sandboxPolicy is missing") {
		t.Fatalf("err = %v", err)
	}
}

// escalateArgs is the DSH pwsh `escalate` fixture.
func escalateArgs() map[string]any {
	return map[string]any{
		"command":             "Write-Output ok",
		"description":         "test escalation",
		"sandbox_permissions": "workspace-write",
		"justification":       "the command needs workspace writes",
	}
}

// sandboxedHarness mounts the policy service, a confining fake and (optionally)
// the approval service.
func sandboxedHarness(t *testing.T, withApproval bool, config map[string]any) (*env, *recordingSandboxExecutor) {
	t.Helper()
	directory := t.TempDir()
	e := base(t).withFs(directory).withJobs().withAgents().withSubprocess()
	e.withPolicy(map[string]any{"mode": sandbox.ModeReadOnly, "workspaceRoot": directory})
	executor := &recordingSandboxExecutor{}
	e.withShell(executor)
	if withApproval {
		e.withApproval()
	}
	e.toolPwsh(config)
	return e, executor
}

// sandboxAgent is a session in an open turn, optionally with a logged mode.
func (e *env) sandboxAgent(mode string) *agenttest.Stub {
	e.t.Helper()
	stub := e.agent("")
	if _, err := stub.Session().Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		e.t.Fatal(err)
	}
	if mode != "" {
		if _, err := stub.Session().Append("sandbox/mode", map[string]any{"mode": mode}, nil); err != nil {
			e.t.Fatal(err)
		}
	}
	return stub
}

func TestAdvertisesTheSandboxFieldsAndTheConfinedModeContracts(t *testing.T) {
	e, _ := sandboxedHarness(t, false, nil)
	definition := e.definition("pwsh")
	var parameters struct {
		Properties map[string]struct {
			Enum        []string `json:"enum"`
			Description string   `json:"description"`
		} `json:"properties"`
	}
	if err := jsonUnmarshal(definition.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	field := parameters.Properties["sandbox_permissions"]
	if strings.Join(field.Enum, ",") != "workspace-write,danger-full-access" || !strings.Contains(field.Description, "asks the user for approval") {
		t.Fatalf("%+v", field)
	}
	for _, fragment := range []string{"ConstrainedLanguage", "workspace-write stays in FullLanguage", "In both confined modes, programs cannot open named pipes", "fails with EPERM"} {
		if !strings.Contains(definition.Description, fragment) {
			t.Fatalf("description misses %q: %q", fragment, definition.Description)
		}
	}
	for _, args := range []map[string]any{
		{"command": "Write-Output ok", "description": "d", "sandbox_permissions": "workspace-write"},
		{"command": "Write-Output ok", "description": "d", "justification": "why"},
		{"command": "Write-Output ok", "description": "d", "sandbox_permissions": "workspace-write", "justification": " "},
	} {
		if result := e.call(nil, "pwsh", args); !result.IsError {
			t.Fatalf("%v: %s", args, text(result))
		}
	}
}

func TestKeepsTheEscalationFieldsOutOfSandboxLessCompositions(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	definition := e.definition("pwsh")
	for _, fragment := range []string{"ConstrainedLanguage", "named pipes", "sandbox_permissions"} {
		if strings.Contains(definition.Description, fragment) {
			t.Fatalf("description contains %q", fragment)
		}
	}
	if strings.Contains(string(definition.Parameters), "sandbox_permissions") {
		t.Fatalf("parameters = %s", definition.Parameters)
	}
}

func TestRejectsAForcedBackgroundCallBeforeAskingForAnEscalation(t *testing.T) {
	e, executor := sandboxedHarness(t, true, map[string]any{"enableRunInBackground": false})
	answer(t, e, userapproval.OutcomeAllowedOnce)
	args := escalateArgs()
	args["run_in_background"] = true
	result := e.call(e.sandboxAgent(""), "pwsh", args)
	if !strings.Contains(text(result), "invalid arguments: run_in_background is disabled for this deployment (enableRunInBackground: false)") {
		t.Fatalf("%s", text(result))
	}
	if modes := executor.RecordedModes(); len(modes) != 0 {
		t.Fatalf("modes = %v", modes)
	}
}

func TestRejectsInjectedEscalationWithoutASandbox(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	for _, args := range []map[string]any{
		escalateArgs(),
		{"command": "Write-Output ok", "description": "d", "sandbox_permissions": "workspace-write"},
		{"command": "Write-Output ok", "description": "d", "justification": "why"},
	} {
		result := e.call(nil, "pwsh", args)
		if !strings.Contains(text(result), "sandbox_permissions and justification are not available in this composition") {
			t.Fatalf("%s", text(result))
		}
	}
}

func TestKeepsTheCurrentModeForAWeakerEscalationWithoutPrompting(t *testing.T) {
	e, executor := sandboxedHarness(t, true, nil)
	prompted := 0
	answerCounted(t, e, userapproval.OutcomeAllowedOnce, &prompted)
	args := escalateArgs()
	args["sandbox_permissions"] = "workspace-write"
	result := e.call(e.sandboxAgent("danger-full-access"), "pwsh", args)
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if modes := executor.RecordedModes(); len(modes) != 1 || modes[0] != "danger-full-access" {
		t.Fatalf("modes = %v", modes)
	}
	if prompted != 0 {
		t.Fatal("the approval channel was asked")
	}
}

func TestRunsARepeatedModeRequestWithoutApproval(t *testing.T) {
	for _, mode := range []string{"workspace-write", "danger-full-access"} {
		e, executor := sandboxedHarness(t, true, nil)
		prompted := 0
		answerCounted(t, e, userapproval.OutcomeAllowedOnce, &prompted)
		args := escalateArgs()
		args["sandbox_permissions"] = mode
		if result := e.call(e.sandboxAgent(mode), "pwsh", args); result.IsError {
			t.Fatalf("%s", text(result))
		}
		if modes := executor.RecordedModes(); len(modes) != 1 || modes[0] != mode {
			t.Fatalf("modes = %v", modes)
		}
		if prompted != 0 {
			t.Fatal("the approval channel was asked")
		}
	}
}

func TestFailsClosedWhenApprovalCannotBeRouted(t *testing.T) {
	withoutService, _ := sandboxedHarness(t, false, nil)
	if got := text(withoutService.call(withoutService.sandboxAgent(""), "pwsh", escalateArgs())); !strings.Contains(got, "no approval service") {
		t.Fatalf("%s", got)
	}
	withService, _ := sandboxedHarness(t, true, nil)
	if got := text(withService.call(nil, "pwsh", escalateArgs())); !strings.Contains(got, "no agent to route") {
		t.Fatalf("%s", got)
	}
	if got := text(withService.call(withService.sandboxAgent(""), "pwsh", escalateArgs())); !strings.Contains(got, "no approval channel") {
		t.Fatalf("%s", got)
	}
}

func TestRunsAGrantedForegroundAndBackgroundCallUnderTheApprovedMode(t *testing.T) {
	e, executor := sandboxedHarness(t, true, nil)
	answer(t, e, userapproval.OutcomeAllowedOnce)
	agent := e.sandboxAgent("")
	e.register(agent)
	if result := e.call(agent, "pwsh", escalateArgs()); result.IsError {
		t.Fatalf("%s", text(result))
	}
	owner := agent.ID()
	if listed := e.jobRegistry().List(&owner); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
	background := escalateArgs()
	background["run_in_background"] = true
	if got := text(e.call(agent, "pwsh", background)); !strings.HasPrefix(got, "started background job pwsh-") {
		t.Fatalf("%q", got)
	}
	// The job's starter spawns asynchronously; the ack precedes it.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if modes := executor.RecordedModes(); len(modes) == 2 {
			if modes[0] != "workspace-write" || modes[1] != "workspace-write" {
				t.Fatalf("modes = %v", modes)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("modes = %v", executor.RecordedModes())
}

func TestUsesTheSessionOverrideAndEvaluatesWideningAgainstIt(t *testing.T) {
	e, executor := sandboxedHarness(t, true, nil)
	agent := e.sandboxAgent("workspace-write")
	e.call(agent, "pwsh", map[string]any{"command": "Write-Output ok", "description": "ordinary"})
	answer(t, e, userapproval.OutcomeAllowedOnce)
	args := escalateArgs()
	args["sandbox_permissions"] = "danger-full-access"
	e.call(agent, "pwsh", args)
	if modes := executor.RecordedModes(); len(modes) != 2 || modes[0] != "workspace-write" || modes[1] != "danger-full-access" {
		t.Fatalf("modes = %v", modes)
	}
}

func TestOmitsSandboxFactsTheExecutorDidNotAcquire(t *testing.T) {
	e, _ := sandboxedHarness(t, false, nil)
	result := e.call(nil, "pwsh", map[string]any{"command": "without optional sandbox facts", "description": "d"})
	if raw := string(result.Value); strings.Contains(raw, "enforcement") || strings.Contains(raw, "runnerFailed") {
		t.Fatalf("value = %s", raw)
	}
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.Sandbox == nil || value.Sandbox.Mode != "read-only" || value.Sandbox.Denied {
		t.Fatalf("%+v", value.Sandbox)
	}
}

func TestStampsTheResolvedModeOnAPreparationTimeout(t *testing.T) {
	e, executor := sandboxedHarness(t, false, nil)
	executor.execute = func(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
		<-spec.Signal.Done()
		return nil, errPreparation
	}
	result := e.call(nil, "pwsh", map[string]any{"command": "Write-Output ok", "description": "d", "timeoutMs": 100})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	var value PwshForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if !value.TimedOut || value.ExitCode != nil || value.Sandbox == nil || value.Sandbox.Mode != "read-only" {
		t.Fatalf("%+v", value)
	}
	if got, want := text(result), "(no output)\n[timed out after 100ms]\n[exit code: null]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRunInBackgroundAcksAndIsReadableThroughTheRealJobOutput(t *testing.T) {
	e, executor := pwshJobsHarness(t, nil)
	executor.BackgroundHandler = func(shell.ShellExecSpec) shell.ShellProcess {
		return &fakeExecution{result: shell.ShellRunResult{ExitCode: intPointer(0), Stdout: shell.CollectedOutput{Text: "bg-ok\n"}}}
	}
	started := e.call(nil, "pwsh", map[string]any{"command": "Write-Output bg-ok", "description": "d", "run_in_background": true})
	if started.IsError {
		t.Fatalf("%s", text(started))
	}
	listed := e.jobRegistry().List(nil)
	if len(listed) != 1 || listed[0].Kind != "pwsh" {
		t.Fatalf("jobs = %+v", listed)
	}
	id := string(listed[0].ID)
	if got, want := text(started), "started background job "+id; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	read := e.callUntilText(nil, "job_output", map[string]any{"job_id": id, "wait": true}, "bg-ok")
	if read.IsError {
		t.Fatalf("%s", read.text)
	}
}

func TestFailsLoudWhenTheJobRuntimeIsNotLoaded(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	result := e.call(nil, "pwsh", map[string]any{"command": "Start-Sleep 60", "description": "d", "run_in_background": true})
	if !result.IsError || info(result).Name != "ToolContextUnavailableError" || info(result).Code != "TOOL_CONTEXT_UNAVAILABLE" {
		t.Fatalf("%s %+v", text(result), info(result))
	}
	if !strings.Contains(text(result), "background jobs unavailable") {
		t.Fatalf("%s", text(result))
	}
}

func TestEnableRunInBackgroundFalseRemovesTheParameterAndRejectsTheCall(t *testing.T) {
	e, _ := pwshHarness(t, map[string]any{"enableRunInBackground": false})
	definition := e.definition("pwsh")
	if strings.Contains(string(definition.Parameters), "run_in_background") {
		t.Fatalf("parameters = %s", definition.Parameters)
	}
	forced := e.call(nil, "pwsh", map[string]any{"command": "Write-Output hi", "description": "d", "run_in_background": true})
	if !forced.IsError || info(forced).Code != "INVALID_ARGS" || !strings.Contains(text(forced), "run_in_background is disabled") {
		t.Fatalf("%s", text(forced))
	}
}

func TestActivationAppliesTheBuiltInBackgroundDefault(t *testing.T) {
	e, _ := pwshJobsHarness(t, map[string]any{})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if definition := e.definition("pwsh"); definition != nil {
			if !strings.Contains(string(definition.Parameters), "run_in_background") {
				t.Fatalf("parameters = %s", definition.Parameters)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("pwsh is not registered")
}

func TestPresentResultAPromotedCallIsAGenericCard(t *testing.T) {
	e, _ := pwshHarness(t, nil)
	definition := e.definition("pwsh")
	args := json.RawMessage(`{"command":"x","description":"x"}`)
	raw := "so far\n[still running after 100ms; moved to background job pwsh-1]"
	view := definition.PresentResult(args, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock(raw)}})
	if view == nil || view.ResultCard() != "generic" {
		t.Fatalf("%v", view)
	}
	if got := toJSON(t, view); !strings.Contains(got, "moved to background job pwsh-1") {
		t.Fatalf("%s", got)
	}
}

func TestRenderPwshResultReportsTheDenialMarkerBeforeTheExitMarker(t *testing.T) {
	result := RenderablePwshResult{
		ExitCode: intPointer(2), TimeoutMs: 1000,
		Stdout:  shell.CollectedOutput{Text: "out\n"},
		Sandbox: &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true},
	}
	if got, want := RenderPwshResult(result, nil), "out\n[sandbox: file access denied under read-only mode]\n[exit code: 2]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderPwshResultHintsOnlyWhenEscalationIsAdvertised(t *testing.T) {
	result := RenderablePwshResult{
		ExitCode: intPointer(0), TimeoutMs: 1000,
		Stdout:  shell.CollectedOutput{Text: "out\n"},
		Sandbox: &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true},
	}
	want := "out\n" + sandbox.SandboxDenialMarker(sandbox.ModeReadOnly) + "\n" + sandbox.EscalationHintMarker("command")
	if got := RenderPwshResult(result, []sandbox.SandboxMode{sandbox.ModeWorkspaceWrite}); got != want {
		t.Fatalf("%q != %q", got, want)
	}
	result.Sandbox = &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly}
	if got, want := RenderPwshResult(result, nil), "out\n"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestRenderPwshJobReadAppendsTheRunnerFailureNoticeAheadOfTheDenial(t *testing.T) {
	runnerFailed := true
	got := RenderPwshJobRead("x", false, nil, &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true, RunnerFailed: &runnerFailed}, nil)
	want := "x\n[sandbox: the sandbox runner itself failed under read-only mode — the command did not run; this is a sandbox problem, not a command failure]"
	if got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if got, want := RenderPwshJobRead("x", false, nil, &shell.ShellSandboxInfo{Mode: sandbox.ModeReadOnly, Denied: true}, nil),
		"x\n"+sandbox.SandboxDenialMarker(sandbox.ModeReadOnly); got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestProcessOutcomeSharesTheShellVocabulary(t *testing.T) {
	outcome := ProcessOutcome(&fakeExecution{result: shell.ShellRunResult{ExitCode: intPointer(0)}}, nil)
	if outcome.Status != jobs.StatusCompleted || outcome.Detail == nil || *outcome.Detail != "exit code: 0" {
		t.Fatalf("%+v", outcome)
	}
	if got := RingDelta(nil); got != "" {
		t.Fatalf("%q", got)
	}
}

var errPreparation = errorString("fixture preparation aborted")

// errorString is a minimal error value.
type errorString string

func (e errorString) Error() string { return string(e) }

var _ = toolbash.KindForeground

// TestDescriptionMatchesDSHByteForByte pins the model-facing description
// against the DSH source text (`src/index.ts` `pwshDescription`), both with and
// without the confining-executor clauses.
func TestDescriptionMatchesDSHByteForByte(t *testing.T) {
	base := "Execute a PowerShell command (`pwsh -Command`) and return its stdout/stderr. " +
		"Each call runs in a fresh pwsh process; pass `workdir` instead of using `cd`. Paths use native Windows form (`C:\\...`); read environment " +
		"variables with `$env:NAME`. " +
		"Managed `$env:DSH_*` variables expose current harness environment facts. " +
		"Long output is truncated to its tail; the full output is saved to a file whose path is reported when available. " +
		"On Windows a force-killed command settles as `[exit code: 1]` without a signal marker — treat it as an interruption, not a command failure. " +
		"Provide `description` before `command` in the arguments. " +
		"Before any delete or move, verify that the resolved absolute target path is the intended one; never run it against a computed path you have not checked. " +
		"Do not assign to automatic variables such as `$HOME`; variable names are case-insensitive, so `$home` is the same read-only variable. " +
		"Commands may run under a file sandbox; a blocked file operation is reported as `[sandbox: file access denied under <mode> mode]`, a policy denial: do not retry another way."
	if got := pwshDescription(false); got != base {
		t.Fatalf("description mismatch:\n got: %q\nwant: %q", got, base)
	}
	confined := base + " Under the Windows sandbox, read-only pwsh runs in PowerShell ConstrainedLanguage mode, while " +
		"workspace-write stays in FullLanguage unless host policy says otherwise. In read-only, prefer cmdlets and core types (`[string]`, `[datetime]`, `[regex]`, `[guid]`); " +
		".NET static calls (`[System.IO.*]::`, `[math]::`), `Add-Type`, COM objects, and reflection fail " +
		"with \"only core types\" errors. `-f` formatting, property access, and core cmdlets work. " +
		"In both confined modes, programs cannot open named pipes, so a command that captures another " +
		"program's output through piped stdio (Node.js `child_process.spawn`/`exec` with the default " +
		"`stdio: 'pipe'`) fails with EPERM, while `stdio: 'inherit'` and `stdio: 'ignore'` spawns " +
		"work and PowerShell's own pipelines are unaffected. That EPERM is the documented boundary: " +
		"do not retry the command another way — escalate the exact command once or restructure it to " +
		"avoid capturing output."
	if got := pwshDescription(true); got != confined {
		t.Fatalf("confined description mismatch:\n got: %q\nwant: %q", got, confined)
	}
}
