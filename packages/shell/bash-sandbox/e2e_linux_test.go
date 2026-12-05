//go:build linux

// Ports DSH packages/shell/bash-sandbox/tests/bwrap.e2e.ts and
// tests/landlock.e2e.ts: the REAL LocalSandboxProvider underneath the REAL
// SandboxBashExecutor, driven through the executor's public run/start paths.
// They verify the WORLD (files exist or don't) plus the stamped result
// facts. Each suite skips with its reason when the host cannot run that rung.
// HOME-based paths are intentional because bwrap replaces /tmp, which cannot
// prove the workspace-root boundary.

package bashsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// cLocale pins the confined command to the C locale so kernel/bash
// diagnostics are the English denial dialect the runners advertise.
var cLocale = map[string]string{"LC_ALL": "C", "LANG": "C", "LANGUAGE": ""}

func homeTemp(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	dir, err := os.MkdirTemp(home, "dsh-sandbox-e2e-")
	if err != nil {
		t.Skipf("cannot create a HOME-based workspace: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// hostTemp is a scratch directory under the host /tmp (not GOTMPDIR).
func hostTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dsh-landlock-e2e-")
	if err != nil {
		t.Skipf("cannot create a /tmp workspace: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	real, _ := filepath.EvalSymlinks(dir)
	return real
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func bwrapUsable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not installed")
	}
	profile, _ := sandboxlocal.BwrapProfileArgs(sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: "/"})
	if err := exec.Command("bwrap", append(profile, "--", "true")...).Run(); err != nil {
		t.Skipf("bwrap cannot create the read-only profile here: %v", err)
	}
}

// landlockEnforcement probes the real launcher (this test binary's hidden
// subcommand) and returns the stamped enforcement the facts must carry.
func landlockEnforcement(t *testing.T) string {
	t.Helper()
	switch verdict := sandboxlocal.Probe(sandboxlocal.LauncherPath(), 5_000); verdict {
	case "unusable":
		t.Skip("the running kernel does not enforce Landlock")
		return ""
	default:
		return verdict
	}
}

func sandboxedBash(t *testing.T, workspace, mode string, forceLandlock bool) env {
	t.Helper()
	var prepare func(*sandboxlocal.LocalSandboxProvider)
	if forceLandlock {
		prepare = func(p *sandboxlocal.LocalSandboxProvider) {
			p.Internals = sandboxlocal.SandboxInternals{ProbeBwrap: func() bool { return false }}
		}
	}
	bash := realSetup(t, nil, prepare, map[string]any{"mode": mode, "workspaceRoot": workspace}, map[string]any{"cwd": workspace, "timeoutMs": 30_000})
	return env{bash: bash}
}

// confinementSuite is the shared body of bwrap.e2e.ts and landlock.e2e.ts.
func confinementSuite(t *testing.T, forceLandlock bool, enforcement string, readOnlyBase func(*testing.T) string) {
	t.Run("read-only denies a write: the file must NOT exist, and the denial classifies", func(t *testing.T) {
		workdir := readOnlyBase(t)
		e := sandboxedBash(t, workdir, "read-only", forceLandlock)
		result := e.mustRun(t, shell.ShellExecRequest{Command: "echo hi > " + workdir + "/denied.txt", Env: cLocale})
		if *result.ExitCode == 0 {
			t.Fatalf("%+v", result)
		}
		eqInfo(t, result.Sandbox, info("read-only", true, enforcement))
		if exists(filepath.Join(workdir, "denied.txt")) {
			t.Fatal("read-only write landed")
		}
	})

	t.Run("workspace-write lands a write inside the root and still denies one beside it", func(t *testing.T) {
		workdir, outside := homeTemp(t), homeTemp(t)
		e := sandboxedBash(t, workdir, "workspace-write", forceLandlock)
		inside := e.mustRun(t, shell.ShellExecRequest{Command: "printf sandbox-ok > " + workdir + "/allowed.txt", Env: cLocale})
		if *inside.ExitCode != 0 {
			t.Fatalf("%+v", inside)
		}
		eqInfo(t, inside.Sandbox, info("workspace-write", false, enforcement))
		if data, _ := os.ReadFile(filepath.Join(workdir, "allowed.txt")); string(data) != "sandbox-ok" {
			t.Fatalf("%q", data)
		}
		denied := e.mustRun(t, shell.ShellExecRequest{Command: "echo hi > " + outside + "/denied.txt", Env: cLocale})
		if *denied.ExitCode == 0 {
			t.Fatalf("%+v", denied)
		}
		eqInfo(t, denied.Sandbox, info("workspace-write", true, enforcement))
		if exists(filepath.Join(outside, "denied.txt")) {
			t.Fatal("write beside the workspace landed")
		}
	})

	t.Run("classifies a background denial once the task settles", func(t *testing.T) {
		workdir := homeTemp(t)
		e := sandboxedBash(t, workdir, "read-only", forceLandlock)
		task := e.start(t, shell.ShellExecRequest{Command: "echo hi > " + workdir + "/bg-denied.txt", Env: cLocale})
		<-task.Done()
		eqInfo(t, task.Sandbox(), info("read-only", true, enforcement))
		if exists(filepath.Join(workdir, "bg-denied.txt")) {
			t.Fatal("background write landed")
		}
	})

	t.Run("an approved escalated retry lands the exact write read-only denied", func(t *testing.T) {
		workdir := homeTemp(t)
		e := sandboxedBash(t, workdir, "read-only", forceLandlock)
		command := "printf escalated > " + workdir + "/escalated.txt"
		strict := e.mustRun(t, shell.ShellExecRequest{Command: command, Env: cLocale})
		if *strict.ExitCode == 0 {
			t.Fatalf("%+v", strict)
		}
		eqInfo(t, strict.Sandbox, info("read-only", true, enforcement))
		if exists(filepath.Join(workdir, "escalated.txt")) {
			t.Fatal("strict write landed")
		}
		retried := e.mustRun(t, shell.ShellExecRequest{Command: command, Env: cLocale, SandboxPolicy: &sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: workdir}})
		if *retried.ExitCode != 0 {
			t.Fatalf("%+v", retried)
		}
		eqInfo(t, retried.Sandbox, info("workspace-write", false, enforcement))
		if data, _ := os.ReadFile(filepath.Join(workdir, "escalated.txt")); string(data) != "escalated" {
			t.Fatalf("%q", data)
		}
	})
}

func TestRealBwrapConfinementThroughCtxShell(t *testing.T) {
	bwrapUsable(t)
	confinementSuite(t, false, "full", homeTemp)
}

func TestRealLandlockConfinementThroughCtxShell(t *testing.T) {
	enforcement := landlockEnforcement(t)
	confinementSuite(t, true, enforcement, hostTemp)
}
