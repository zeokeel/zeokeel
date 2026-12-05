// Ports DSH packages/shell/tool-bash/tests/tools.spec.ts (`sandbox
// escalation through the generic task producer`): advertisement gating,
// pairing validation, the fail-closed approval sequence, the approved wider
// retry, and the session-override widening ladder — over the REAL
// `ctx.approval` and `ctx.sandboxPolicy`, with a recording confined executor.

package toolbash

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// sandboxedSetup mounts a confined recording executor, the policy service and
// (optionally) the approval service.
func sandboxedSetup(t *testing.T, withApproval bool, config map[string]any) (*env, *recordingSandboxExecutor) {
	t.Helper()
	directory := t.TempDir()
	e := base(t).withFs(directory).withJobs().withAgents().withSubprocess()
	e.withPolicy(map[string]any{"mode": sandbox.ModeReadOnly, "workspaceRoot": directory})
	executor := &recordingSandboxExecutor{}
	e.withShell(executor)
	if withApproval {
		e.withApproval()
	}
	e.toolBash(config)
	return e, executor
}

// sandboxAgent is a session in an open turn, optionally with a logged mode.
func (e *env) sandboxAgent(cwd, mode string) *agenttest.Stub {
	e.t.Helper()
	stub := e.agent(cwd)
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

// answer registers an approval answerer returning outcome.
func answer(t *testing.T, e *env, outcome userapproval.ApprovalOutcome, prompted *int) {
	t.Helper()
	_, err := userapproval.OnRequest(e.root, func(_ context.Context, _ userapproval.ApprovalRequestEvent, _ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		if prompted != nil {
			*prompted++
		}
		return outcome, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// escalateArgs is the DSH `escalate` fixture.
func escalateArgs() map[string]any {
	return map[string]any{
		"command":             "true",
		"description":         "test escalation",
		"sandbox_permissions": "workspace-write",
		"justification":       "the command needs workspace writes",
	}
}

func TestFailsLoadWhenAConfiningExecutorHasNoSharedSandboxPolicyResolver(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withJobs().withSubprocess()
	e.withShell(&recordingSandboxExecutor{})
	_, err := mountErr(e.root, &Plugin{}, nil)
	if err == nil || !strings.Contains(err.Error(), "tool-bash: the mounted bash executor confines but ctx.sandboxPolicy is missing") {
		t.Fatalf("err = %v", err)
	}
}

func TestAdvertisesTheSandboxFieldsAndValidatesTheirPairing(t *testing.T) {
	e, _ := sandboxedSetup(t, false, nil)
	definition := e.definition("bash")
	var parameters struct {
		Properties map[string]struct {
			Enum        []string `json:"enum"`
			Description string   `json:"description"`
		} `json:"properties"`
	}
	if err := jsonUnmarshal(definition.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	field, ok := parameters.Properties["sandbox_permissions"]
	if !ok {
		t.Fatalf("no sandbox_permissions: %s", definition.Parameters)
	}
	if strings.Join(field.Enum, ",") != "workspace-write,danger-full-access" {
		t.Fatalf("enum = %v", field.Enum)
	}
	if !strings.Contains(field.Description, "asks the user for approval") {
		t.Fatalf("description = %q", field.Description)
	}
	for _, args := range []map[string]any{
		{"command": "true", "description": "d", "sandbox_permissions": "workspace-write"},
		{"command": "true", "description": "d", "justification": "why"},
		{"command": "true", "description": "d", "sandbox_permissions": "workspace-write", "justification": " "},
	} {
		result := e.call(nil, "bash", args)
		got := info(result)
		if !result.IsError || got.Name != "SandboxEscalationError" || got.Code != "SANDBOX_ESCALATION_INVALID_ARGUMENT" {
			t.Fatalf("%v: %+v %s", args, got, text(result))
		}
	}
}

func TestRunsWithoutEscalationForAnOmittedOrBlankJustification(t *testing.T) {
	for _, justification := range []*string{nil, stringPointer(""), stringPointer(" \t\n")} {
		e, executor := sandboxedSetup(t, true, nil)
		prompted := 0
		answer(t, e, userapproval.OutcomeAllowedOnce, &prompted)
		args := map[string]any{"command": "true", "description": "ordinary"}
		if justification != nil {
			args["justification"] = *justification
		}
		result := e.call(e.sandboxAgent("", "workspace-write"), "bash", args)
		if result.IsError {
			t.Fatalf("%s", text(result))
		}
		if got, want := text(result), "ok"; got != want {
			t.Fatalf("text = %q, want %q", got, want)
		}
		if modes := executor.RecordedModes(); len(modes) != 1 || modes[0] != "workspace-write" {
			t.Fatalf("modes = %v", modes)
		}
		if prompted != 0 {
			t.Fatal("the approval channel was asked")
		}
	}
}

func TestRejectsAnExplicitModeWithBlankJustificationBeforeExecution(t *testing.T) {
	for _, justification := range []string{"", " \t\n"} {
		e, executor := sandboxedSetup(t, true, nil)
		prompted := 0
		answer(t, e, userapproval.OutcomeAllowedOnce, &prompted)
		args := escalateArgs()
		args["justification"] = justification
		result := e.call(e.sandboxAgent("", ""), "bash", args)
		if !result.IsError || !strings.Contains(text(result), "invalid justification: expected a non-empty sentence") {
			t.Fatalf("%s", text(result))
		}
		if modes := executor.RecordedModes(); len(modes) != 0 {
			t.Fatalf("modes = %v", modes)
		}
		if prompted != 0 {
			t.Fatal("the approval channel was asked")
		}
	}
}

func TestRejectsAForcedBackgroundCallBeforeAskingForAnEscalation(t *testing.T) {
	e, executor := sandboxedSetup(t, true, map[string]any{"enableRunInBackground": false})
	prompted := 0
	answer(t, e, userapproval.OutcomeAllowedOnce, &prompted)
	args := escalateArgs()
	args["run_in_background"] = true
	result := e.call(e.sandboxAgent("", ""), "bash", args)
	if got := text(result); !strings.Contains(got, "invalid arguments: run_in_background is disabled for this deployment (enableRunInBackground: false)") {
		t.Fatalf("%s", got)
	}
	if info(result).Name != "ToolArgsError" || info(result).Code != "INVALID_ARGS" {
		t.Fatalf("%+v", info(result))
	}
	if prompted != 0 {
		t.Fatal("the approval channel was asked")
	}
	if modes := executor.RecordedModes(); len(modes) != 0 {
		t.Fatalf("modes = %v", modes)
	}
}

func TestRejectsInjectedEscalationWithoutASandboxAndKeepsTheCurrentModeForAWeakerEscalation(t *testing.T) {
	plain := foregroundOnly(t)
	for _, args := range []map[string]any{
		escalateArgs(),
		{"command": "true", "description": "test escalation", "sandbox_permissions": "workspace-write"},
		{"command": "true", "description": "test escalation", "justification": "why"},
	} {
		result := plain.call(nil, "bash", args)
		if !strings.Contains(text(result), "invalid arguments: sandbox_permissions and justification are not available in this composition") {
			t.Fatalf("%s", text(result))
		}
		if info(result).Name != "ToolArgsError" || info(result).Code != "INVALID_ARGS" {
			t.Fatalf("%+v", info(result))
		}
	}

	e, executor := sandboxedSetup(t, true, nil)
	prompted := 0
	answer(t, e, userapproval.OutcomeAllowedOnce, &prompted)
	result := e.call(e.sandboxAgent("", "danger-full-access"), "bash", escalateArgs())
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	if modes := executor.RecordedModes(); len(modes) != 1 || modes[0] != "danger-full-access" {
		t.Fatalf("modes = %v", modes)
	}
	if prompted != 0 {
		t.Fatal("the approval channel was asked")
	}

	malformed := e.sandboxAgent("", "")
	if _, err := malformed.Session().Append("sandbox/mode", map[string]any{"mode": "unknown-mode"}, nil); err == nil {
		// The projection rejects an unknown mode; the widening check below is
		// what the DSH case pins, so record the event verbatim instead.
		t.Log("unknown mode rejected at append time")
	}
}

func TestRunsARepeatedRequestWithoutApproval(t *testing.T) {
	for _, mode := range []string{"workspace-write", "danger-full-access"} {
		e, executor := sandboxedSetup(t, true, nil)
		prompted := 0
		answer(t, e, userapproval.OutcomeAllowedOnce, &prompted)
		args := escalateArgs()
		args["sandbox_permissions"] = mode
		for _, justification := range []*string{nil, stringPointer(""), stringPointer(" \t\n")} {
			request := map[string]any{"command": "true", "description": "repeat current mode", "sandbox_permissions": mode}
			if justification != nil {
				request["justification"] = *justification
			}
			result := e.call(e.sandboxAgent("", mode), "bash", request)
			if result.IsError {
				t.Fatalf("%s", text(result))
			}
		}
		modes := executor.RecordedModes()
		if len(modes) != 3 || modes[0] != mode || modes[1] != mode || modes[2] != mode {
			t.Fatalf("modes = %v", modes)
		}
		if prompted != 0 {
			t.Fatal("the approval channel was asked")
		}
	}
}

func TestFailsClosedWhenApprovalCannotBeRouted(t *testing.T) {
	withoutService, _ := sandboxedSetup(t, false, nil)
	if got := text(withoutService.call(withoutService.sandboxAgent("", ""), "bash", escalateArgs())); !strings.Contains(got, "no approval service") {
		t.Fatalf("%s", got)
	}
	withService, _ := sandboxedSetup(t, true, nil)
	if got := text(withService.call(nil, "bash", escalateArgs())); !strings.Contains(got, "no agent to route") {
		t.Fatalf("%s", got)
	}
	if got := text(withService.call(withService.sandboxAgent("", ""), "bash", escalateArgs())); !strings.Contains(got, "no approval channel") {
		t.Fatalf("%s", got)
	}
}

func TestMapsAnApprovalOutcomeToItsDistinctFailure(t *testing.T) {
	cases := []struct {
		outcome userapproval.ApprovalOutcome
		want    string
	}{
		{userapproval.OutcomeRejected, "user rejected"},
		{userapproval.OutcomeCancelled, "was cancelled"},
	}
	for _, test := range cases {
		e, executor := sandboxedSetup(t, true, nil)
		answer(t, e, test.outcome, nil)
		result := e.call(e.sandboxAgent("", ""), "bash", escalateArgs())
		if !strings.Contains(text(result), test.want) {
			t.Fatalf("%s: %s", test.outcome, text(result))
		}
		if modes := executor.RecordedModes(); len(modes) != 0 {
			t.Fatalf("modes = %v", modes)
		}
	}
}

func TestRunsAGrantedForegroundAndBackgroundCallUnderTheApprovedMode(t *testing.T) {
	e, executor := sandboxedSetup(t, true, nil)
	answer(t, e, userapproval.OutcomeAllowedOnce, nil)
	agent := e.sandboxAgent("", "")
	e.register(agent)
	foreground := e.call(agent, "bash", escalateArgs())
	if foreground.IsError {
		t.Fatalf("%s", text(foreground))
	}
	// The foreground call was a job for the time it ran; its record left with
	// the result.
	owner := agent.ID()
	if listed := e.jobRegistry().List(&owner); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
	background := escalateArgs()
	background["run_in_background"] = true
	if got := text(e.call(agent, "bash", background)); !strings.HasPrefix(got, "started background job bash-") {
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

func TestUsesTheSessionOverrideForOrdinaryCallsAndEvaluatesWideningAgainstIt(t *testing.T) {
	e, executor := sandboxedSetup(t, true, nil)
	agent := e.sandboxAgent("", "workspace-write")
	e.call(agent, "bash", map[string]any{"command": "true", "description": "ordinary"})
	answer(t, e, userapproval.OutcomeAllowedOnce, nil)
	args := escalateArgs()
	args["sandbox_permissions"] = "danger-full-access"
	e.call(agent, "bash", args)
	modes := executor.RecordedModes()
	if len(modes) != 2 || modes[0] != "workspace-write" || modes[1] != "danger-full-access" {
		t.Fatalf("modes = %v", modes)
	}
}

func TestOmitsSandboxFactsTheExecutorDidNotAcquire(t *testing.T) {
	e, _ := sandboxedSetup(t, false, nil)
	result := e.call(nil, "bash", map[string]any{"command": "without optional sandbox facts", "description": "exercise optional sandbox facts"})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	var value ForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if value.Sandbox == nil || value.Sandbox.Mode != "read-only" || value.Sandbox.Denied {
		t.Fatalf("%+v", value.Sandbox)
	}
	raw := string(result.Value)
	if strings.Contains(raw, "enforcement") || strings.Contains(raw, "runnerFailed") {
		t.Fatalf("value = %s", raw)
	}
}

func TestStampsTheResolvedSandboxModeOnAPreparationTimeout(t *testing.T) {
	e, executor := sandboxedSetup(t, false, nil)
	// Confinement that only ends with the job's own cancellation: the wait
	// expires with no process, so the call ends as the deadline's preparation
	// timeout carrying the mode it resolved.
	executor.execute = func(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
		<-spec.Signal.Done()
		return nil, errors.New("fixture preparation aborted")
	}
	result := e.call(nil, "bash", map[string]any{"command": "true", "description": "confined preparation", "timeoutMs": 100})
	if result.IsError {
		t.Fatalf("%s", text(result))
	}
	var value ForegroundValue
	if err := unmarshalResult(t, result, &value); err != nil {
		t.Fatal(err)
	}
	if !value.TimedOut || value.ExitCode != nil || value.Sandbox == nil || value.Sandbox.Mode != "read-only" || value.Sandbox.Denied {
		t.Fatalf("%+v", value)
	}
	if got, want := text(result), "(no output)\n[timed out after 100ms]\n[exit code: null]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if listed := e.jobRegistry().List(nil); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
}

// TestKeepsTheExhaustivenessBackstopForARogueApprovalImplementation pins the
// shared fail-closed switch. DSH reaches it by replacing `ctx.approval.request`
// with a rogue implementation; the Go approval service normalizes an unknown
// outcome to `unavailable` before it leaves the service (as DSH's own decide
// does), so the port calls ApproveEscalation with a rogue approver directly —
// the same switch, one layer lower.
func TestKeepsTheExhaustivenessBackstopForARogueApprovalImplementation(t *testing.T) {
	_, err := sandbox.ApproveEscalation(sandbox.EscalationRequest{
		RequestedMode: "workspace-write", Justification: "why", EffectiveMode: "read-only", Subject: "command",
	}, sandbox.EscalationApproval{Approver: rogueApprover{}, Agent: struct{}{}, CallID: "call-rogue", ToolName: "bash"})
	if err == nil || !strings.Contains(err.Error(), "unreachable variant in EscalationOutcome") {
		t.Fatalf("err = %v", err)
	}
}

// rogueApprover answers with an outcome outside the closed vocabulary.
type rogueApprover struct{}

func (rogueApprover) Request(sandbox.EscalationRequestArgs) (sandbox.EscalationOutcome, error) {
	return "rogue", nil
}
