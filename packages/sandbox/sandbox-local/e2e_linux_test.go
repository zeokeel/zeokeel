//go:build linux

// Ports DSH packages/sandbox/sandbox-local/tests/{bwrap,landlock}.e2e.ts and
// tests/extra-roots.ts: real confinement through Confine and a real runner
// process (bwrap, or the Go port of `landlock-run` run as this test binary's
// `__dsh-landlock-run` subcommand). Each suite skips with its reason when the
// host cannot run that rung.

package sandboxlocal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

func bwrapProvider(t *testing.T) *LocalSandboxProvider {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not installed")
	}
	if !defaultProbeBwrap(5_000) {
		t.Skip("bwrap cannot create the read-only profile here (user namespaces or mount denied)")
	}
	return mustSetup(t, nil, SandboxInternals{})
}

func landlockProvider(t *testing.T) *LocalSandboxProvider {
	t.Helper()
	if Probe(LauncherPath(), 5_000) == "unusable" {
		t.Skip("the running kernel does not enforce Landlock")
	}
	return mustSetup(t, nil, SandboxInternals{ProbeBwrap: func() bool { return false }})
}

func TestBwrapE2E(t *testing.T) {
	p := bwrapProvider(t)
	t.Run("extra roots", func(t *testing.T) { checkExtraWrites(t, p) })
	t.Run("redirected root", func(t *testing.T) { checkRedirectedRoot(t, p) })
	t.Run("natural selection", func(t *testing.T) {
		got := confine(t, p, []string{"true"}, sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: t.TempDir()})
		if got.Argv[0] != "bwrap" || got.Enforcement != "full" || !reflectEq(got.DenialSignatures, []string{"read-only file system"}) {
			t.Fatal(got)
		}
	})
	t.Run("read-only denies a write with the EROFS dialect", func(t *testing.T) {
		ws := t.TempDir()
		r := run(t, p, "echo hi > "+ws+"/denied.txt", sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: ws})
		if r.status == 0 || !strings.Contains(strings.ToLower(r.stderr), "read-only file system") || exists(filepath.Join(ws, "denied.txt")) {
			t.Fatal(r)
		}
	})
	t.Run("read-only keeps reads and /dev/null", func(t *testing.T) {
		r := run(t, p, "ls / > /dev/null && echo dev-ok", sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: t.TempDir()})
		if r.status != 0 || r.stdout != "dev-ok\n" {
			t.Fatal(r)
		}
	})
	for _, mode := range []string{"read-only", "workspace-write"} {
		t.Run(mode+" private PID namespace, no procfs root escape", func(t *testing.T) {
			ws, outside := homeDir(t), homeDir(t)
			target := filepath.Join(outside, "escaped.txt")
			host, _ := os.Readlink("/proc/self/ns/pid")
			vis := run(t, p, "readlink /proc/self/ns/pid", sandbox.SandboxPolicy{Mode: mode, WorkspaceRoot: ws})
			if vis.status != 0 || strings.TrimSpace(vis.stdout) == "" || strings.TrimSpace(vis.stdout) == host {
				t.Fatal(vis)
			}
			escape := run(t, p, "printf escaped > /proc/1/root"+target, sandbox.SandboxPolicy{Mode: mode, WorkspaceRoot: ws})
			if escape.status == 0 || exists(target) {
				t.Fatal(escape)
			}
		})
	}
	t.Run("descendants controllable", func(t *testing.T) {
		r := run(t, p, `sleep 30 & child=$!; kill -0 "$child" && kill "$child"; wait "$child"; status=$?; test "$status" -ge 128`, sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: homeDir(t)})
		if r.status != 0 {
			t.Fatal(r)
		}
	})
	t.Run("workspace-write inside and beside", func(t *testing.T) {
		ws, outside := homeDir(t), homeDir(t)
		policy := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws}
		if r := run(t, p, "printf bwrap-ok > "+ws+"/allowed.txt", policy); r.status != 0 {
			t.Fatal(r)
		}
		if data, _ := os.ReadFile(filepath.Join(ws, "allowed.txt")); string(data) != "bwrap-ok" {
			t.Fatal(string(data))
		}
		if r := run(t, p, "echo hi > "+outside+"/denied.txt", policy); r.status == 0 || exists(filepath.Join(outside, "denied.txt")) {
			t.Fatal(r)
		}
	})
	t.Run("ephemeral /tmp", func(t *testing.T) {
		target := "/tmp/dsh-bwrap-e2e-ephemeral-" + itoa(os.Getpid()) + ".txt"
		t.Cleanup(func() { os.Remove(target) })
		r := run(t, p, "printf tmp-ok > "+target+" && cat "+target, sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: homeDir(t)})
		if r.status != 0 || r.stdout != "tmp-ok" || exists(target) {
			t.Fatal(r)
		}
	})
}

func TestLandlockE2E(t *testing.T) {
	p := landlockProvider(t)
	enforcement := Probe(LauncherPath(), 5_000)
	t.Run("extra roots", func(t *testing.T) { checkExtraWrites(t, p) })
	t.Run("redirected root", func(t *testing.T) { checkRedirectedRoot(t, p) })
	t.Run("read-only denies a write", func(t *testing.T) {
		ws := t.TempDir()
		r := run(t, p, "echo hi > "+ws+"/denied.txt", sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: ws})
		if r.status == 0 || r.confined.Enforcement != enforcement || exists(filepath.Join(ws, "denied.txt")) || !strings.Contains(strings.ToLower(r.stderr), "permission denied") {
			t.Fatal(r)
		}
	})
	t.Run("read-only keeps reads and /dev/null", func(t *testing.T) {
		r := run(t, p, "ls / > /dev/null && echo dev-ok", sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: t.TempDir()})
		if r.status != 0 || r.stdout != "dev-ok\n" {
			t.Fatal(r)
		}
	})
	t.Run("read-only denies /dev/shm", func(t *testing.T) {
		target := "/dev/shm/dsh-landlock-e2e-" + itoa(os.Getpid())
		t.Cleanup(func() { os.Remove(target) })
		if r := run(t, p, "echo hi > "+target, sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: t.TempDir()}); r.status == 0 || exists(target) {
			t.Fatal(r)
		}
	})
	t.Run("workspace-write inside and beside", func(t *testing.T) {
		ws, outside := homeDir(t), homeDir(t)
		policy := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws}
		if r := run(t, p, "printf landlock-ok > "+ws+"/allowed.txt", policy); r.status != 0 {
			t.Fatal(r)
		}
		if data, _ := os.ReadFile(filepath.Join(ws, "allowed.txt")); string(data) != "landlock-ok" {
			t.Fatal(string(data))
		}
		if r := run(t, p, "echo hi > "+outside+"/denied.txt", policy); r.status == 0 || exists(filepath.Join(outside, "denied.txt")) {
			t.Fatal(r)
		}
	})
	t.Run("workspace-write grants the host /tmp", func(t *testing.T) {
		// The grant is the literal host /tmp (DSH), so the scratch dir must live
		// there even when TMPDIR points elsewhere.
		scratch, err := os.MkdirTemp("/tmp", "dsh-landlock-e2e-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(scratch) })
		r := run(t, p, "printf tmp-ok > "+scratch+"/scratch.txt", sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: homeDir(t)})
		if data, _ := os.ReadFile(filepath.Join(scratch, "scratch.txt")); r.status != 0 || string(data) != "tmp-ok" {
			t.Fatal(r)
		}
	})
}
