//go:build darwin

// Ports DSH packages/sandbox/sandbox-local/tests/seatbelt.e2e.ts: keyless
// backend integration through Confine and a real macOS Seatbelt process, with
// the Linux rungs forced off. Assertions are world effects plus the kernel
// denial dialect the wrap advertises. Skips when the profile probe fails.
// HOME-based workspaces avoid Seatbelt's wholesale temp-directory grants, so
// workspace-write proves the workspace-root grant itself.

package sandboxlocal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

func seatbeltProvider(t *testing.T) *LocalSandboxProvider {
	t.Helper()
	if !defaultProbeSeatbelt("sandbox-exec", 5_000) {
		t.Skip("sandbox-exec cannot apply the read-only profile here")
	}
	return mustSetup(t, nil, SandboxInternals{
		ProbeBwrap:    func() bool { return false },
		ProbeLandlock: func([]string) string { return "unusable" },
	})
}

// tempIn is DSH mkdtemp(join(base, 'dsh-seatbelt-e2e-')) with cleanup.
func tempIn(t *testing.T, base string) string {
	t.Helper()
	dir, err := os.MkdirTemp(base, "dsh-seatbelt-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestSeatbeltE2E(t *testing.T) {
	p := seatbeltProvider(t)

	t.Run("grants explicit directories while denying unrelated and read-only writes", func(t *testing.T) {
		checkExtraWrites(t, p)
	})
	t.Run("rejects a directory grant redirected by a confined command", func(t *testing.T) {
		checkRedirectedRoot(t, p)
	})
	t.Run("read-only denies a write with the advertised dialect", func(t *testing.T) {
		ws := tempIn(t, os.TempDir())
		r := run(t, p, "echo hi > "+ws+"/denied.txt", sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: ws})
		if r.status == 0 || r.confined.Enforcement != "full" {
			t.Fatal(r)
		}
		if !strings.Contains(strings.ToLower(r.stderr), "operation not permitted") {
			t.Fatalf("stderr %q", r.stderr)
		}
		if exists(filepath.Join(ws, "denied.txt")) {
			t.Fatal("write landed")
		}
	})
	t.Run("read-only keeps the tree readable and /dev/null writable", func(t *testing.T) {
		r := run(t, p, "ls / > /dev/null && echo dev-ok", sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: tempIn(t, os.TempDir())})
		if r.status != 0 || r.stdout != "dev-ok\n" {
			t.Fatal(r)
		}
	})
	t.Run("read-only grants no temp area", func(t *testing.T) {
		target := filepath.Join(tempIn(t, os.TempDir()), "tmp-denied.txt")
		r := run(t, p, "echo hi > "+target, sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: homeDir(t)})
		if r.status == 0 || exists(target) {
			t.Fatal(r)
		}
	})
	t.Run("workspace-write inside and beside", func(t *testing.T) {
		ws, outside := homeDir(t), homeDir(t)
		policy := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws}
		if r := run(t, p, "printf seatbelt-ok > "+ws+"/allowed.txt", policy); r.status != 0 {
			t.Fatal(r)
		}
		if data, _ := os.ReadFile(filepath.Join(ws, "allowed.txt")); string(data) != "seatbelt-ok" {
			t.Fatal(string(data))
		}
		if r := run(t, p, "echo hi > "+outside+"/denied.txt", policy); r.status == 0 || exists(filepath.Join(outside, "denied.txt")) {
			t.Fatal(r)
		}
	})
	t.Run("workspace-write grants /tmp and the user temp dir", func(t *testing.T) {
		hostTmp, userTmp := tempIn(t, "/tmp"), tempIn(t, os.TempDir())
		r := run(t, p, "printf tmp-ok > "+quote(filepath.Join(hostTmp, "scratch.txt"))+" && printf user-tmp-ok > "+quote(filepath.Join(userTmp, "scratch.txt")),
			sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: homeDir(t)})
		if r.status != 0 {
			t.Fatal(r)
		}
		if data, _ := os.ReadFile(filepath.Join(hostTmp, "scratch.txt")); string(data) != "tmp-ok" {
			t.Fatal(string(data))
		}
		if data, _ := os.ReadFile(filepath.Join(userTmp, "scratch.txt")); string(data) != "user-tmp-ok" {
			t.Fatal(string(data))
		}
	})
	for _, placement := range []string{"inside", "outside"} {
		t.Run("linked worktree "+placement+" commits with an explicit git grant", func(t *testing.T) {
			checkLinkedWorktree(t, p, placement)
		})
	}
}

func checkLinkedWorktree(t *testing.T, p *LocalSandboxProvider, placement string) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	primary := homeDir(t)
	linked := filepath.Join(primary, ".agents", "worktrees", "linked")
	if placement == "outside" {
		linked = filepath.Join(homeDir(t), "linked")
	}
	gitEnv := []string{
		"GIT_AUTHOR_NAME=DSH Test", "GIT_AUTHOR_EMAIL=dsh-test@example.invalid",
		"GIT_COMMITTER_NAME=DSH Test", "GIT_COMMITTER_EMAIL=dsh-test@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), gitEnv...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q", "-b", "main", primary)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(primary, "tracked.txt"), "one\n")
	write(filepath.Join(primary, "source.txt"), "source\n")
	git("-C", primary, "add", "tracked.txt")
	git("-C", primary, "commit", "-qm", "init")
	git("-C", primary, "worktree", "add", "-q", linked)
	write(filepath.Join(linked, "linked.txt"), "linked\n")

	add := "cd " + quote(linked) + " && git add linked.txt && git -c commit.gpgSign=false commit -qm linked"
	runEnv := func(command string, policy sandbox.SandboxPolicy) runResult {
		t.Helper()
		r, err := runArgv(t, p, []string{"bash", "-c", command}, policy, gitEnv...)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	baseline := runEnv(add, sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: linked})
	if baseline.status == 0 || !strings.Contains(baseline.stderr, "index.lock") {
		t.Fatal(baseline)
	}
	gitDir, err := filepath.EvalSymlinks(filepath.Join(primary, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	granted := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: linked, AdditionalWritableRoots: []string{gitDir}}
	if r := runEnv(add, granted); r.status != 0 {
		t.Fatal(r)
	}
	if got := git("-C", linked, "show", "HEAD:linked.txt"); got != "linked\n" {
		t.Fatalf("HEAD:linked.txt = %q", got)
	}
	if r := runEnv("printf hijack > "+quote(filepath.Join(primary, "source.txt")), granted); r.status == 0 {
		t.Fatal(r)
	}
	if data, _ := os.ReadFile(filepath.Join(primary, "source.txt")); string(data) != "source\n" {
		t.Fatal(string(data))
	}
	readOnly := granted
	readOnly.Mode = "read-only"
	if r := runEnv("printf denied > "+quote(filepath.Join(gitDir, "denied.txt")), readOnly); r.status == 0 || exists(filepath.Join(gitDir, "denied.txt")) {
		t.Fatal(r)
	}
}
