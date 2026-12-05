//go:build linux

// Not in DSH's spec set: the persistent `bash` tool under the REAL
// sandbox-local provider (bwrap, and Landlock with bwrap probed away) in
// read-only and workspace-write, asserting the world the way
// packages/shell/bash-sandbox's e2e suites do — denied writes leave no file,
// allowed writes land — plus the kernel/bash denial text in the tool result.

package toolbashpersistent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

// homeTemp is a HOME-based scratch directory: bwrap replaces /tmp, which
// cannot prove the workspace-root boundary.
func homeTemp(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	dir, err := os.MkdirTemp(home, "dsh-persistent-bash-sandbox-")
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
	dir, err := os.MkdirTemp("/tmp", "dsh-persistent-bash-landlock-")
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

func landlockUsable(t *testing.T) {
	t.Helper()
	if verdict := sandboxlocal.Probe(sandboxlocal.LauncherPath(), 5_000); verdict == "unusable" {
		t.Skip("the running kernel does not enforce Landlock")
	}
}

func confinedToolSuite(t *testing.T, choice sandboxChoice, denial string, readOnlyBase func(*testing.T) string) {
	t.Run("read-only denies a write in the workspace: the file must NOT exist", func(t *testing.T) {
		workspace := readOnlyBase(t)
		w := realComposition(t, workspace, "read-only", choice)
		w.run(t, "export LC_ALL=C LANG=C")
		if got := w.run(t, "pwd"); got != workspace+"\n[Command finished with exit code 0]" {
			t.Fatalf("%q", got)
		}
		got := w.run(t, "echo hi > denied.txt || echo DENIED_INSIDE")
		if !strings.Contains(got, denial) || !strings.Contains(got, "DENIED_INSIDE") || exists(filepath.Join(workspace, "denied.txt")) {
			t.Fatalf("%q (file exists: %v)", got, exists(filepath.Join(workspace, "denied.txt")))
		}
		// Reads still work under read-only.
		if got := w.run(t, "cat /etc/passwd >/dev/null && echo READ_OK"); !strings.Contains(got, "READ_OK") {
			t.Fatalf("%q", got)
		}
	})

	t.Run("workspace-write lands a write inside the root and denies one beside it", func(t *testing.T) {
		workspace, outside := homeTemp(t), homeTemp(t)
		w := realComposition(t, workspace, "workspace-write", choice)
		w.run(t, "export LC_ALL=C LANG=C")
		inside := w.run(t, "printf sandbox-ok > allowed.txt && echo WROTE_INSIDE")
		if !strings.Contains(inside, "WROTE_INSIDE\n[Command finished with exit code 0]") {
			t.Fatalf("%q", inside)
		}
		if data, _ := os.ReadFile(filepath.Join(workspace, "allowed.txt")); string(data) != "sandbox-ok" {
			t.Fatalf("%q", data)
		}
		beside := w.run(t, "echo hi > "+outside+"/denied.txt")
		if !strings.Contains(beside, denial) || !strings.Contains(beside, "[Command finished with exit code 1]") || exists(filepath.Join(outside, "denied.txt")) {
			t.Fatalf("%q (file exists: %v)", beside, exists(filepath.Join(outside, "denied.txt")))
		}
		// The confinement persists across calls in the same shell.
		w.run(t, "cd "+outside)
		again := w.run(t, "echo hi > again.txt || echo DENIED_AGAIN")
		if !strings.Contains(again, "DENIED_AGAIN") || exists(filepath.Join(outside, "again.txt")) {
			t.Fatalf("%q", again)
		}
	})
}

func TestRealBwrapConfinesThePersistentBashTool(t *testing.T) {
	bwrapUsable(t)
	confinedToolSuite(t, realBwrap, "Read-only file system", homeTemp)
}

func TestRealLandlockConfinesThePersistentBashTool(t *testing.T) {
	landlockUsable(t)
	confinedToolSuite(t, realLandlock, "Permission denied", hostTemp)
}

// TestModeFenceBlocksThePersistentShellEscape is the regression for audit
// finding #1 (2026-12-03): a shell started under danger-full-access stayed
// usable after the session switched to read-only. DSH's terminal-bash
// sandbox-mode fence refuses the switch while the owner has a live PTY, so the
// escape is impossible; once the shell is closed the switch commits and the
// next shell is confined.
func TestModeFenceBlocksThePersistentShellEscape(t *testing.T) {
	bwrapUsable(t)
	workspace, outside := homeTemp(t), homeTemp(t)
	w := realComposition(t, workspace, "danger-full-access", realBwrap)
	w.run(t, "export LC_ALL=C LANG=C")

	// The unconfined shell can write outside the workspace — that is what a
	// danger-full-access shell is for, and why tightening the mode must not
	// leave it running.
	if got := w.run(t, "echo escape > "+outside+"/escaped.txt && echo WROTE_OUTSIDE"); !strings.Contains(got, "WROTE_OUTSIDE") || !exists(filepath.Join(outside, "escaped.txt")) {
		t.Fatalf("%q (file exists: %v)", got, exists(filepath.Join(outside, "escaped.txt")))
	}

	policy, ok := cordis.Get(w.root, sandboxpolicy.Key)
	if !ok {
		t.Fatal("sandboxPolicy service missing")
	}
	session := w.owner.Session()
	err := sandboxpolicy.SetSandboxMode(session, "read-only")
	want := `cannot change sandbox mode from "danger-full-access" to "read-only" while persistent terminal sessions are open or being created; wait for creation to settle and close them first`
	if err == nil || err.Error() != want {
		t.Fatalf("mode change with the persistent shell open: %v", err)
	}
	if mode, ok := policy.OverrideOf(session); ok {
		t.Fatalf("refused mode change committed: %v", mode)
	}
	// The persistent shell is still the same unconfined shell; the fence kept
	// the UI's requested mode and the shell's actual confinement in agreement.
	if got := w.run(t, "echo still-alive"); got != "still-alive\n[Command finished with exit code 0]" {
		t.Fatalf("%q", got)
	}

	// Close the shell, then the switch commits and the next shell is confined.
	if got := w.run(t, "exit"); !strings.Contains(got, "next bash call starts from the workspace") {
		t.Fatalf("%q", got)
	}
	if err := sandboxpolicy.SetSandboxMode(session, "read-only"); err != nil {
		t.Fatalf("mode change after the shell closed: %v", err)
	}
	w.run(t, "export LC_ALL=C LANG=C")
	denied := w.run(t, "echo hi > "+filepath.Join(workspace, "denied.txt")+" || echo DENIED")
	if !strings.Contains(denied, "Read-only file system") || !strings.Contains(denied, "DENIED") || exists(filepath.Join(workspace, "denied.txt")) {
		t.Fatalf("%q (file exists: %v)", denied, exists(filepath.Join(workspace, "denied.txt")))
	}
}
