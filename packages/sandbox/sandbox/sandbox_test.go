// Ports DSH packages/sandbox/sandbox/tests/{vocabulary,roots,diagnostics,escalation}.spec.ts.

package sandbox

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func code(err error) string { c, _ := dsherror.CodeOf(err); return c }

func intp(v int) *int { return &v }

func strp(v string) *string { return &v }

// --- vocabulary.spec.ts

func TestSandboxUnavailableErrorIdentity(t *testing.T) {
	err := NewSandboxUnavailableError("read-only", "")
	if err.Name != "SandboxUnavailableError" || err.Code != SANDBOX_UNAVAILABLE {
		t.Fatalf("%+v", err.HarnessError)
	}
	ww := NewSandboxUnavailableError("workspace-write", "")
	if !strings.Contains(ww.Error(), `"workspace-write"`) || !strings.Contains(ww.Error(), "danger-full-access") || strings.Contains(ww.Error(), "Runner failure") {
		t.Fatal(ww.Error())
	}
	late := NewSandboxUnavailableError("read-only", "landlock-run: landlock is not enforced by this kernel")
	if !strings.Contains(late.Error(), "Runner failure: landlock-run: landlock is not enforced by this kernel") {
		t.Fatal(late.Error())
	}
}

func TestSandboxPreparationError(t *testing.T) {
	cause := errors.New("SetNamedSecurityInfoW failed (Win32 5)")
	err := NewSandboxPreparationError("cannot grant the workspace", "SANDBOX_PREPARATION_FAILED", cause)
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) || err.Name != "SandboxPreparationError" || err.Code != "SANDBOX_PREPARATION_FAILED" || !errors.Is(err, cause) {
		t.Fatalf("%+v", err)
	}
	if !reflect.DeepEqual(SANDBOX_PREPARATION_ERROR_CODES, []string{"SANDBOX_PREPARATION_FAILED", "SANDBOX_INVALID_TEMP_ROOT"}) {
		t.Fatal(SANDBOX_PREPARATION_ERROR_CODES)
	}
}

// --- roots.spec.ts

func realpath(t *testing.T, p string) string {
	t.Helper()
	r, err := realpathNative(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCanonicalPath(t *testing.T) {
	dir := t.TempDir()
	if CanonicalPath(dir) != realpath(t, dir) {
		t.Fatal("not resolved")
	}
	if CanonicalPath("/does/not/exist/anywhere-xyz") != "/does/not/exist/anywhere-xyz" {
		t.Fatal("missing path not kept")
	}
}

func TestWorkspaceWritableRoots(t *testing.T) {
	ws := t.TempDir()
	got, _ := WorkspaceWritableRoots(SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: ws})
	if !reflect.DeepEqual(got, []string{realpath(t, ws)}) {
		t.Fatal(got)
	}
	extra := realpath(t, t.TempDir())
	alias := filepath.Join(ws, "alias")
	if err := os.Symlink(extra, alias); err != nil {
		t.Fatal(err)
	}
	got, err := WorkspaceWritableRoots(SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{extra, extra}})
	if err != nil || !reflect.DeepEqual(got, []string{realpath(t, ws), extra}) {
		t.Fatal(got, err)
	}
	_, err = WorkspaceWritableRoots(SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{alias}})
	if err == nil || !strings.Contains(err.Error(), "use the physical directory path") || code(err) != "SANDBOX_INVALID_ROOT" {
		t.Fatal(err)
	}
}

func TestInvalidExtraRootsRecheckedEachCall(t *testing.T) {
	ws := realpath(t, t.TempDir())
	file := filepath.Join(ws, "file.txt")
	extra := filepath.Join(ws, "extra")
	os.WriteFile(file, []byte("file"), 0o644)
	for _, path := range []string{file, filepath.Join(file, "child"), extra} {
		_, err := WorkspaceWritableRoots(SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{path}})
		if err == nil || !strings.Contains(err.Error(), "Invalid additional writable directory") {
			t.Fatal(path, err)
		}
	}
	policy := SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{extra}}
	os.Mkdir(extra, 0o755)
	if got, _ := WorkspaceWritableRoots(policy); !reflect.DeepEqual(got, []string{ws, extra}) {
		t.Fatal(got)
	}
	os.RemoveAll(extra)
	if _, err := WorkspaceWritableRoots(policy); err == nil || !strings.Contains(err.Error(), "cannot read the directory") {
		t.Fatal(err)
	}
	// Node renders the realpath failure the way String(error) does.
	if _, err := WorkspaceWritableRoots(policy); !strings.Contains(err.Error(), "Error: ENOENT: no such file or directory, realpath '"+extra+"'") {
		t.Fatal(err)
	}
}

func TestReadOnlyGrantsNothing(t *testing.T) {
	policy := SandboxExecutionPolicy{Mode: "read-only", WorkspaceRoot: "/ws", AdditionalWritableRoots: []string{"/extra"}}
	a, _ := WorkspaceWritableRoots(policy)
	b, _ := WritableRoots(policy)
	if len(a) != 0 || len(b) != 0 || a == nil || b == nil {
		t.Fatal(a, b)
	}
}

func TestWritableRoots(t *testing.T) {
	ws := t.TempDir()
	extra := realpath(t, t.TempDir())
	writable, _ := WritableRoots(SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{extra}})
	for _, want := range []string{realpath(t, ws), CanonicalPath("/tmp"), realpath(t, NodeTmpdir()), extra} {
		if !slices.Contains(writable, want) {
			t.Fatal(want, writable)
		}
	}
	seen := map[string]bool{}
	for _, w := range writable {
		if seen[w] {
			t.Fatal("dup", writable)
		}
		seen[w] = true
	}
}

// --- diagnostics.spec.ts

type facts SpawnFacts

func (f facts) Error() string          { return "spawn failed" }
func (f facts) SpawnFacts() SpawnFacts { return SpawnFacts(f) }

func spawnErr(code, sys, path string) error {
	return facts{Code: code, Syscall: sys, Path: path, HasPath: true}
}

func TestIsRunnerSpawnFailure(t *testing.T) {
	spill := t.TempDir()
	cwd, _ := os.Getwd()
	runner := filepath.Join(spill, "runner")
	for _, c := range []string{"EACCES", "ENOENT"} {
		if !IsRunnerSpawnFailure(spawnErr(c, "spawn "+runner, runner), runner, cwd) {
			t.Fatal(c)
		}
	}
	for _, c := range []string{"ENOEXEC", "ENOTDIR", "EPERM"} {
		if IsRunnerSpawnFailure(spawnErr(c, "spawn "+runner, runner), runner, cwd) {
			t.Fatal(c)
		}
	}
	missing := filepath.Join(spill, "missing-workdir")
	for _, r := range []string{os.Args[0], "node", "./runner"} {
		if IsRunnerSpawnFailure(spawnErr("ENOENT", "spawn "+r, r), r, missing) {
			t.Fatal(r)
		}
	}
	file := filepath.Join(spill, "not-a-workdir")
	os.WriteFile(file, nil, 0o644)
	if IsRunnerSpawnFailure(spawnErr("ENOTDIR", "spawn node", "node"), "node", file) {
		t.Fatal("file workdir")
	}
	miss := filepath.Join(spill, "definitely-missing-runner")
	noPath := func(sys string) error { return facts{Code: "ENOENT", Syscall: sys} }
	for i, err := range []error{
		spawnErr("EMFILE", "spawn "+miss, miss), spawnErr("ENOMEM", "spawn "+miss, miss),
		spawnErr("ENOENT", "open", miss), spawnErr("ENOENT", "", miss),
		spawnErr("ENOENT", "spawn", os.Args[0]), spawnErr("ENOENT", "spawn", ""),
		noPath("spawn"), noPath("spawn other-runner"), nil, errors.New("unstructured"),
	} {
		if IsRunnerSpawnFailure(err, miss, cwd) {
			t.Fatal(i)
		}
	}
	if IsRunnerSpawnFailure(spawnErr("ENOENT", "spawn "+miss, miss), "", cwd) {
		t.Fatal("undefined runner")
	}
	spaced := filepath.Join(spill, "runner with spaces")
	if !IsRunnerSpawnFailure(spawnErr("ENOENT", "spawn", spaced), spaced, cwd) ||
		!IsRunnerSpawnFailure(spawnErr("ENOENT", "spawn "+spaced, spaced), spaced, cwd) ||
		!IsRunnerSpawnFailure(noPath("spawn "+spaced), spaced, cwd) ||
		IsRunnerSpawnFailure(spawnErr("ENOENT", "spawn other-runner", spaced), spaced, cwd) {
		t.Fatal("exact facts")
	}
}

func TestIsRunnerSpawnFailureGoErrors(t *testing.T) {
	cwd, _ := os.Getwd()
	// A real Go lookup failure carries the Node facts `spawn <name>` / <name>.
	_, err := exec.LookPath("dsh-definitely-missing-runner")
	if err == nil {
		t.Skip("unexpected runner on PATH")
	}
	if !IsRunnerSpawnFailure(err, "dsh-definitely-missing-runner", cwd) {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		missing := filepath.Join(t.TempDir(), "runner")
		err := exec.Command(missing).Run()
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) && pathErr.Op == "fork/exec" {
			if !IsRunnerSpawnFailure(err, missing, cwd) {
				t.Fatal(err)
			}
		} else if !IsRunnerSpawnFailure(err, missing, cwd) {
			t.Fatal(err)
		}
		if IsRunnerSpawnFailure(&fs.PathError{Op: "fork/exec", Path: missing, Err: syscall.ENOEXEC}, missing, cwd) {
			t.Fatal("ENOEXEC")
		}
	}
}

const notice = "landlock-run: partial enforcement (older Landlock ABI)"

func TestClassifyRunnerFailure(t *testing.T) {
	empty := []RunnerFailureRule{{AllowedExitCodes: []int{125}, FatalSignatures: []string{"", " ", "\t"}}}
	if ClassifyRunnerFailure(intp(125), "", empty) != nil || ClassifyRunnerFailure(intp(125), notice, empty) != nil {
		t.Fatal("empty signatures")
	}
	fatal := "landlock-run: ruleset creation failed"
	mixed := []RunnerFailureRule{{AllowedExitCodes: []int{125}, FatalSignatures: []string{"", " ", "landlock-run: "}, InformationalLines: []string{notice}}}
	if got := ClassifyRunnerFailure(intp(125), notice+"\nchild diagnostic\n"+fatal, mixed); got == nil || got.Detail != fatal {
		t.Fatal(got)
	}
	rules := []RunnerFailureRule{{AllowedExitCodes: []int{125}, FatalSignatures: []string{"landlock-run: "}, InformationalLines: []string{notice}}}
	for _, c := range []int{1, 2, 125} {
		if ClassifyRunnerFailure(intp(c), notice, rules) != nil {
			t.Fatal(c)
		}
	}
	if ClassifyRunnerFailure(intp(125), strings.ToUpper(notice), rules) != nil {
		t.Fatal("upper notice")
	}
	if got := ClassifyRunnerFailure(intp(125), notice+": extra detail", rules); got == nil || got.Detail != notice+": extra detail" {
		t.Fatal(got)
	}
	if got := ClassifyRunnerFailure(intp(125), notice+"\r\nlandlock-run: exec failed: No such file or directory", rules); got == nil || got.Detail != "landlock-run: exec failed: No such file or directory" {
		t.Fatal(got)
	}
	for _, line := range []string{
		"landlock-run: usage error: missing `-- <argv>...` command",
		"landlock-run: landlock is not enforced by this kernel (ABI unsupported or disabled)",
		"landlock-run: cannot open rule path: /gone: No such file or directory",
		"landlock-run: landlock ruleset error: Invalid argument",
		"landlock-run: exec failed: Permission denied",
		"landlock-run: out of memory",
		"landlock-run: future fatal diagnostic",
	} {
		if got := ClassifyRunnerFailure(intp(125), line, rules); got == nil || got.Detail != line {
			t.Fatal(line)
		}
	}
	ungated := []RunnerFailureRule{{FatalSignatures: []string{"runner failed"}}}
	if ClassifyRunnerFailure(intp(0), "runner failed", ungated) != nil || ClassifyRunnerFailure(nil, "runner failed", ungated) != nil || ClassifyRunnerFailure(intp(1), "ordinary text", ungated) != nil {
		t.Fatal("status gates")
	}
	if got := ClassifyRunnerFailure(intp(1), "RUNNER FAILED: detail", ungated); got == nil || got.Detail != "RUNNER FAILED: detail" {
		t.Fatal(got)
	}
}

func TestMatchesSignature(t *testing.T) {
	for _, c := range []struct {
		code   *int
		stderr string
		want   bool
	}{{nil, "Permission denied", false}, {intp(0), "Permission denied", false}, {intp(1), "PERMISSION DENIED", true}, {intp(1), "ordinary output", false}} {
		if MatchesSignature(c.code, c.stderr, []string{"permission denied"}) != c.want {
			t.Fatal(c)
		}
	}
}

// --- escalation.spec.ts

func TestLadder(t *testing.T) {
	if !reflect.DeepEqual(WIDER_MODES["read-only"], []string{"workspace-write", "danger-full-access"}) ||
		!reflect.DeepEqual(WIDER_MODES["workspace-write"], []string{"danger-full-access"}) || WIDER_MODES["danger-full-access"] != nil {
		t.Fatal(WIDER_MODES)
	}
	if !reflect.DeepEqual(ESCALATION_TARGETS, []string{"workspace-write", "danger-full-access"}) {
		t.Fatal(ESCALATION_TARGETS)
	}
}

func TestValidateEscalationArgs(t *testing.T) {
	if ValidateEscalationArgs(nil, nil) != nil || ValidateEscalationArgs(strp("workspace-write"), strp("because the workspace needs it")) != nil {
		t.Fatal("valid rejected")
	}
	for _, c := range []struct {
		mode, why *string
		msg       string
	}{{strp("workspace-write"), nil, "requires a justification"}, {nil, strp("orphan reason"), "only valid together with sandbox_permissions"}, {strp("workspace-write"), strp("   "), "non-empty sentence"}} {
		err := ValidateEscalationArgs(c.mode, c.why)
		var esc *SandboxEscalationError
		if !errors.As(err, &esc) || esc.Name != "SandboxEscalationError" || esc.Code != "SANDBOX_ESCALATION_INVALID_ARGUMENT" || !strings.Contains(err.Error(), c.msg) {
			t.Fatal(err)
		}
	}
}

func TestMarkers(t *testing.T) {
	if SandboxDenialMarker("read-only") != "[sandbox: file access denied under read-only mode]" || SandboxDenialMarker("workspace-write") != "[sandbox: file access denied under workspace-write mode]" {
		t.Fatal()
	}
	if SandboxPermissionsDescription("command") != "The narrowest wider sandbox mode for a one-shot retry of the exact command the sandbox just denied; the retry asks the user for approval." {
		t.Fatal()
	}
	if !strings.Contains(EscalationHintMarker("operation"), "retry this exact operation once with sandbox_permissions") {
		t.Fatal()
	}
}

type approver struct {
	outcome string
	seen    *[]EscalationRequestArgs
}

func (a approver) Request(req EscalationRequestArgs) (string, error) {
	if a.seen != nil {
		*a.seen = append(*a.seen, req)
	}
	return a.outcome, nil
}

func req(over func(*EscalationRequest)) EscalationRequest {
	r := EscalationRequest{RequestedMode: "workspace-write", Justification: "the user asked to write in the workspace", EffectiveMode: "read-only", Subject: "command"}
	if over != nil {
		over(&r)
	}
	return r
}

func ingredients(a EscalationApprover) EscalationApproval {
	return EscalationApproval{Approver: a, Agent: struct{}{}, CallID: "call-1", ToolName: "bash"}
}

func TestApproveEscalation(t *testing.T) {
	var seen []EscalationRequestArgs
	granted, err := ApproveEscalation(req(nil), ingredients(approver{"allowed-once", &seen}))
	if err != nil || granted != "workspace-write" {
		t.Fatal(granted, err)
	}
	if seen[0].Reason != "escalate sandbox to workspace-write: the user asked to write in the workspace" ||
		seen[0].DisplayReason["zh"] != "允许本次操作使用 workspace-write 权限：the user asked to write in the workspace" ||
		seen[0].DisplayReason["ja"] != "workspace-write 権限でこの操作を許可します：the user asked to write in the workspace" ||
		seen[0].DisplayReason["en"] != "Allow this operation with workspace-write permissions: the user asked to write in the workspace" {
		t.Fatal(seen[0])
	}
	// Repeating the effective mode or asking for a weaker one never asks.
	for _, pair := range [][2]string{{"workspace-write", "workspace-write"}, {"danger-full-access", "danger-full-access"}, {"read-only", "workspace-write"}, {"read-only", "danger-full-access"}, {"workspace-write", "danger-full-access"}} {
		seen = nil
		r := req(func(r *EscalationRequest) { r.RequestedMode, r.EffectiveMode = pair[0], pair[1] })
		got, err := ApproveEscalation(r, ingredients(approver{"rejected", &seen}))
		got2, err2 := ApproveEscalation(r, EscalationApproval{})
		if err != nil || err2 != nil || got != pair[1] || got2 != pair[1] || len(seen) != 0 {
			t.Fatal(pair)
		}
	}
	seen = nil
	_, err = ApproveEscalation(req(func(r *EscalationRequest) { r.RequestedMode = "unknown-mode" }), ingredients(approver{"allowed-once", &seen}))
	if err == nil || err.Error() != `unsupported sandbox escalation from "read-only" to "unknown-mode"` || code(err) != "SANDBOX_ESCALATION_INVALID_ARGUMENT" {
		t.Fatal(err)
	}
	_, err = ApproveEscalation(req(func(r *EscalationRequest) { r.RequestedMode, r.EffectiveMode = "read-only", "unknown-mode" }), ingredients(approver{"allowed-once", &seen}))
	if err == nil || err.Error() != `unsupported sandbox escalation from "unknown-mode" to "read-only"` || len(seen) != 0 {
		t.Fatal(err)
	}
	noApprover := ingredients(nil)
	noApprover.Approver = nil
	if _, err := ApproveEscalation(req(nil), noApprover); err == nil || !strings.Contains(err.Error(), "no approval service is composed") || code(err) != "SANDBOX_ESCALATION_UNAVAILABLE" {
		t.Fatal(err)
	}
	noAgent := ingredients(approver{outcome: "allowed-once"})
	noAgent.Agent = nil
	if _, err := ApproveEscalation(req(nil), noAgent); err == nil || !strings.Contains(err.Error(), "no agent to route it through") || code(err) != "SANDBOX_ESCALATION_UNAVAILABLE" {
		t.Fatal(err)
	}
	for _, c := range []struct{ outcome, msg, code string }{
		{"rejected", `the user rejected escalating this operation to "workspace-write"; it stays denied, so stop and explain instead of working around it`, "SANDBOX_ESCALATION_REJECTED"},
		{"cancelled", `approval for escalating to "workspace-write" was cancelled`, "SANDBOX_ESCALATION_CANCELLED"},
		{"unavailable", `sandbox escalation to "workspace-write" requires approval, but no approval channel is available`, "SANDBOX_ESCALATION_UNAVAILABLE"},
	} {
		_, err := ApproveEscalation(req(func(r *EscalationRequest) { r.Subject = "operation" }), ingredients(approver{outcome: c.outcome}))
		if err == nil || err.Error() != c.msg || code(err) != c.code {
			t.Fatal(c.outcome, err)
		}
	}
	// A cancelled approval for an aborted call returns the call's cancellation.
	reason := errors.New("caller stopped")
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(reason)
	aborted := ingredients(approver{outcome: "cancelled"})
	aborted.Signal = signal
	if _, err := ApproveEscalation(req(nil), aborted); err != reason {
		t.Fatal(err)
	}
	if _, err := ApproveEscalation(req(nil), ingredients(approver{outcome: "bogus"})); err == nil {
		t.Fatal("exhaustiveness")
	}
}
