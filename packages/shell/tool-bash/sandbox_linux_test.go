//go:build linux

// The real-sandbox leg the M2 hand-off requires of the non-persistent bash
// tool: the SAME command the model calls lands inside the workspace and is
// refused beside it, through the REAL sandbox-local provider (bwrap/Landlock),
// the REAL sandbox-policy service and the REAL SandboxBashExecutor.

package toolbash

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	bashsandbox "github.com/zeokeel/zeokeel/packages/shell/bash-sandbox"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// bwrapUsable skips when the real bwrap profile cannot be created here.
func bwrapUsable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not installed")
	}
	profile, err := sandboxlocal.BwrapProfileArgs(sandbox.SandboxPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: "/"})
	if err != nil {
		t.Fatalf("bwrap profile: %v", err)
	}
	if err := exec.Command("bwrap", append(profile, "--", "true")...).Run(); err != nil {
		t.Skipf("bwrap cannot create a profile here: %v", err)
	}
}

// homeTemp is a scratch directory under HOME (bwrap replaces /tmp, so a
// /tmp-based workspace cannot prove the boundary).
func homeTemp(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	directory, err := os.MkdirTemp(home, "dsh-tool-bash-sandbox-")
	if err != nil {
		t.Skipf("cannot create a HOME-based workspace: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	real, err := filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// confinedHarness mounts the real confinement stack under this tool.
func confinedHarness(t *testing.T, workspace, mode string) *env {
	t.Helper()
	e := base(t).withFs(workspace)
	mount(t, e.root, &sandboxlocal.Plugin{}, nil)
	e.withPolicy(map[string]any{"mode": mode, "workspaceRoot": workspace})
	mount(t, e.root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(e.root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = e.spillDir
	mount(t, e.root, &shellenv.Plugin{}, nil)
	mount(t, e.root, &bashsandbox.Plugin{}, map[string]any{"cwd": workspace, "timeoutMs": 30_000})
	e.toolBash(nil)
	return e
}

func TestRealSandboxLandsTheWorkspaceWriteAndRefusesTheEscape(t *testing.T) {
	bwrapUsable(t)
	workspace, outside := homeTemp(t), homeTemp(t)
	e := confinedHarness(t, workspace, sandbox.ModeWorkspaceWrite)
	agent := e.agent(workspace)

	// The command the model calls writes inside the workspace: it lands.
	inside := e.call(agent, "bash", map[string]any{
		"command":     "export LC_ALL=C LANG=C; printf inside > " + filepath.Join(workspace, "allowed.txt"),
		"description": "write the marker inside the workspace",
	})
	if inside.IsError {
		t.Fatalf("inside: %s", text(inside))
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "allowed.txt")); err != nil || string(data) != "inside" {
		t.Fatalf("allowed.txt = %q (%v), want the confined write to land", data, err)
	}

	// The same command writing beside the workspace is refused by the kernel,
	// leaves no file, and reports the sandbox denial plus the failing exit.
	denied := e.call(agent, "bash", map[string]any{
		"command":     "export LC_ALL=C LANG=C; printf escaped > " + filepath.Join(outside, "escaped.txt"),
		"description": "attempt the escape beside the workspace",
	})
	if denied.IsError {
		t.Fatalf("a denial is a reported exit, not an infrastructure error: %s", text(denied))
	}
	saw := text(denied)
	if !strings.Contains(saw, "[sandbox: file access denied under workspace-write mode]") {
		t.Fatalf("result = %q, want the sandbox denial marker", saw)
	}
	if !strings.Contains(saw, "[exit code: 1]") {
		t.Fatalf("result = %q, want the failing exit code", saw)
	}
	if _, err := os.Lstat(filepath.Join(outside, "escaped.txt")); err == nil {
		t.Fatalf("%s/escaped.txt exists: the sandbox did not confine the shell", outside)
	}
}

func TestRealSandboxReadOnlyRefusesTheWorkspaceWrite(t *testing.T) {
	bwrapUsable(t)
	workspace := homeTemp(t)
	e := confinedHarness(t, workspace, sandbox.ModeReadOnly)
	agent := e.agent(workspace)
	result := e.call(agent, "bash", map[string]any{
		"command":     "export LC_ALL=C LANG=C; printf denied > " + filepath.Join(workspace, "denied.txt"),
		"description": "attempt a write under read-only",
	})
	if result.IsError {
		t.Fatalf("a denial is a reported exit: %s", text(result))
	}
	if got := text(result); !strings.Contains(got, "[sandbox: file access denied under read-only mode]") {
		t.Fatalf("result = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(workspace, "denied.txt")); err == nil {
		t.Fatal("read-only write landed")
	}
}
