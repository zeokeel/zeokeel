//go:build linux || darwin

// Shared helpers for the real-confinement suites (DSH packages/sandbox/
// sandbox-local/tests/extra-roots.ts and the run/quote helpers every *.e2e.ts
// declares): confine through the provider, then run the wrapped argv for real.

package sandboxlocal

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

type runResult struct {
	status         int
	stdout, stderr string
	confined       sandbox.ConfinedArgv
}

// cEnv pins children to the C locale so kernel/bash diagnostics are the
// English denial dialect DSH advertises.
func cEnv(extra ...string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LC_") || strings.HasPrefix(kv, "LANG") {
			continue
		}
		env = append(env, kv)
	}
	return append(append(env, "LC_ALL=C", "LANG=C", "LANGUAGE="), extra...)
}

func runArgv(t *testing.T, p *LocalSandboxProvider, argv []string, policy sandbox.SandboxPolicy, env ...string) (runResult, error) {
	t.Helper()
	confined, err := p.Confine(context.Background(), argv, policy)
	if err != nil {
		return runResult{}, err
	}
	cmd := exec.Command(confined.Argv[0], confined.Argv[1:]...)
	cmd.Env = cEnv(env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	status := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			t.Fatal(runErr)
		}
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			t.Fatalf("signalled: %v", runErr)
		}
		status = exitErr.ExitCode()
	}
	return runResult{status: status, stdout: stdout.String(), stderr: stderr.String(), confined: confined}, nil
}

func run(t *testing.T, p *LocalSandboxProvider, command string, policy sandbox.SandboxPolicy) runResult {
	t.Helper()
	r, err := runArgv(t, p, []string{"bash", "-c", command}, policy)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func homeDir(t *testing.T) string {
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
	return realpath(t, dir)
}

func quote(path string) string { return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" }

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// checkExtraWrites is DSH tests/extra-roots.ts checkExtraWrites.
func checkExtraWrites(t *testing.T, p *LocalSandboxProvider) {
	ws, extra, outside := homeDir(t), homeDir(t), homeDir(t)
	policy := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{extra}}
	allowed := filepath.Join(extra, "allowed.txt")
	r := run(t, p, "printf allowed > "+quote(allowed), policy)
	if data, _ := os.ReadFile(allowed); r.status != 0 || string(data) != "allowed" {
		t.Fatal(r)
	}
	denied := filepath.Join(outside, "denied.txt")
	r = run(t, p, "printf denied > "+quote(denied), policy)
	if r.status == 0 || !sandbox.MatchesSignature(&r.status, r.stderr, r.confined.DenialSignatures) || exists(denied) {
		t.Fatal(r)
	}
	readOnly := filepath.Join(extra, "read-only.txt")
	policy.Mode = "read-only"
	if r := run(t, p, "printf denied > "+quote(readOnly), policy); r.status == 0 || exists(readOnly) {
		t.Fatal(r)
	}
}

// checkRedirectedRoot is DSH tests/extra-roots.ts checkRedirectedRoot.
func checkRedirectedRoot(t *testing.T, p *LocalSandboxProvider) {
	ws, outside := homeDir(t), homeDir(t)
	extra := filepath.Join(ws, "extra")
	os.Mkdir(extra, 0o755)
	policy := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: ws, AdditionalWritableRoots: []string{extra}}
	replaced := run(t, p, "rmdir "+quote(extra)+" && ln -s "+quote(outside)+" "+quote(extra), policy)
	target := filepath.Join(outside, "escape.txt")
	if replaced.status == 0 {
		if info, _ := os.Lstat(extra); info.Mode()&os.ModeSymlink == 0 {
			t.Fatal("not a symlink")
		}
		_, err := runArgv(t, p, []string{"bash", "-c", "printf denied > " + quote(target)}, policy)
		if code(err) != "SANDBOX_INVALID_ROOT" {
			t.Fatal(err)
		}
	} else {
		// bwrap protects the bind mount itself, before the next-call path check.
		if info, _ := os.Lstat(extra); !info.IsDir() {
			t.Fatal("replaced")
		}
		if r := run(t, p, "printf allowed > "+quote(filepath.Join(extra, "still-granted.txt")), policy); r.status != 0 {
			t.Fatal(r)
		}
		denied := run(t, p, "printf denied > "+quote(target), policy)
		if denied.status == 0 || !sandbox.MatchesSignature(&denied.status, denied.stderr, denied.confined.DenialSignatures) {
			t.Fatal(denied)
		}
	}
	if exists(target) {
		t.Fatal("escaped")
	}
}

func reflectEq(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }

func itoa(n int) string { return strconv.Itoa(n) }
