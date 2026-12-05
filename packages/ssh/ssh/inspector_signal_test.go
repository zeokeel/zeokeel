// Port of DSH packages/ssh/ssh/tests/inspector-signal.spec.ts: a same-user
// confined process may send signals to the unconfined helper, so the helper
// must not turn that signal into a debugging surface.
//
// DSH pins this by launching Node with `--disable-sigusr1` and observing that
// the inspector never starts; a Go helper has no debugger at all, and its
// remaining exposure is the opposite failure: SIGUSR1's default action
// terminates the process. The test therefore proves the packaged executable
// keeps serving a same-user SIGUSR1 instead of dying, and that `hello`
// reports the packaged artifact's own digest (the D10 deployment contract).

//go:build linux || darwin

package ssh_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/testenv"
	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
)

// debugSurface matches diagnostics an inspector would print.
var debugSurface = regexp.MustCompile(`(?i)debugger listening|inspector|ws://127\.0\.0\.1`)

// TestPackagedHelperSurvivesASameUserSignal drives the packaged executable the
// way a deployment does (D10 helper + helperHash) and signals it.
func TestPackagedHelperSurvivesASameUserSignal(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		testenv.SkipDependency(t, "go (builds apps/ssh-helper)", err)
	}
	helper, digest := helperArtifact(t)
	workspace := t.TempDir()
	process := startPackagedHelper(t, helper, workspace)

	peer := ssh.NewSshRpcPeer(process.stdout, process.stdin, 64*1024*1024, 128, nil)
	t.Cleanup(func() { peer.Close(nil) })
	hello, err := ssh.Call(context.Background(), peer, "hello", map[string]any{
		"protocol": 3, "workspace": workspace, "leaseMs": 30_000,
	}, ssh.ParseHello)
	if err != nil {
		t.Fatal(err)
	}
	if hello.Kind != "executable" || hello.Hash != digest {
		t.Fatalf("hello %+v", hello)
	}
	// The helper reports its own resolved executable path (os.Executable,
	// like Node's process.execPath), so compare the realpath.
	realHelper, err := filepath.EvalSymlinks(helper)
	if err != nil {
		t.Fatal(err)
	}
	if hello.Executable != realHelper {
		t.Fatalf("hello.executable = %q, want %q", hello.Executable, realHelper)
	}
	// The helper entry is the packaged artifact itself: hello reports the
	// digest a deployment puts into `helperHash`.
	data, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hello.Hash {
		t.Fatalf("hello.hash %q", hello.Hash)
	}

	// A confined same-user process can signal the unconfined helper at any
	// time; `--disable-sigusr1` is DSH's equivalent of surviving it.
	if err := process.cmd.Process.Signal(syscall.SIGUSR1); err != nil {
		t.Fatalf("SIGUSR1: %v", err)
	}
	if err := process.cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the helper exited after SIGUSR1: %v", err)
	}
	resolved, err := ssh.Call(context.Background(), peer, "fs.resolve", map[string]any{"path": "probe.txt"}, ssh.ParseTarget)
	if err != nil {
		t.Fatalf("the helper stopped serving after SIGUSR1: %v", err)
	}
	if string(resolved.TargetKey) == "" {
		t.Fatal("fs.resolve returned an empty target")
	}
	diagnostics := process.stderr.String()
	if debugSurface.MatchString(diagnostics) {
		t.Fatalf("the helper exposed a debug surface: %q", diagnostics)
	}
	// A graceful close removes the helper's private root; ending stdin then lets
	// the helper process exit on its own (DSH's client ends the channel).
	if _, err := ssh.Call(context.Background(), peer, "close", map[string]any{}, ssh.Null); err != nil {
		t.Fatalf("close: %v", err)
	}
	_ = process.stdin.Close()
	select {
	case <-process.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the packaged helper did not exit after close")
	}
}

// safeBuffer collects a child's diagnostics while the copier may still write.
type safeBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// packagedHelper is one running `apps/ssh-helper` process.
type packagedHelper struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *safeBuffer
	closed chan struct{}
	done   chan struct{}
}

// startPackagedHelper launches the artifact with pipes.
func startPackagedHelper(t *testing.T, helper, workspace string) *packagedHelper {
	t.Helper()
	cmd := exec.Command(helper)
	cmd.Dir = workspace
	cmd.Env = append(os.Environ(), "HOME="+workspace, "TMPDIR="+workspace)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &safeBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	process := &packagedHelper{cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr, closed: make(chan struct{}), done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(process.closed); close(process.done) }()
	t.Cleanup(func() {
		_ = process.cmd.Process.Kill()
		select {
		case <-process.done:
		case <-time.After(10 * time.Second):
			t.Error("the packaged helper did not stop")
		}
		_ = os.RemoveAll(filepath.Join(workspace, "probe.txt"))
	})
	return process
}
