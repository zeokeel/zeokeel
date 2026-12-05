//go:build linux || darwin

// Ports the real-helper half of DSH
// packages/ssh/subprocess-ssh/tests/shell-discovery.spec.ts (DSH's
// tests/fixtures/helper.ts harness) and composes the three SSH providers as
// DSH's ssh-helper-runtime deployment does: a real SshConnection whose
// OpenSSH master is replaced by the in-process Go helper over pipes, with
// `-O forward` mapped to direct unix-socket dials and real TLS-PSK stream
// authentication. No network host is contacted.

package subprocessssh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	fsssh "github.com/zeokeel/zeokeel/packages/ssh/fs-ssh"
	sandboxssh "github.com/zeokeel/zeokeel/packages/ssh/sandbox-ssh"
	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type helperChild struct {
	stdin  *io.PipeWriter
	stdout *io.PipeReader
	closed chan struct{}
	cancel context.CancelCauseFunc
}

func (c *helperChild) Stdin() io.WriteCloser   { return c.stdin }
func (c *helperChild) Stdout() io.ReadCloser   { return c.stdout }
func (c *helperChild) Errors() <-chan error    { return nil }
func (c *helperChild) Closed() <-chan struct{} { return c.closed }
func (c *helperChild) Kill(signal syscall.Signal) {
	c.cancel(errors.New("helper " + signal.String()))
}

type e2e struct {
	workspace  string
	connection *ssh.SshConnection
	root       cordis.Context
	fs         dshfs.FileSystem
	sandbox    sandbox.SandboxProvider
	process    subprocess.Runtime
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	dir, err := os.MkdirTemp("", "ssh-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	workspace, _ := filepath.EvalSymlinks(dir)
	entry := filepath.Join(workspace, ".helper-entry")
	if err := os.WriteFile(entry, []byte("helper entry identity\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("helper entry identity\n"))

	var mu sync.Mutex
	forwards := map[string]string{}
	internals := &ssh.Internals{
		Platform: "linux",
		Spawn: func([]string) (ssh.ChildProcess, error) {
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			ctx, cancel := context.WithCancelCause(context.Background())
			child := &helperChild{stdin: inW, stdout: outR, closed: make(chan struct{}), cancel: cancel}
			go func() {
				_ = ssh.RunSshHelper(ssh.HelperTransport{Input: inR, Output: outW, EntryPath: entry, Kind: "node-script", Signal: ctx})
				_ = outW.Close()
				_ = inR.Close()
				close(child.closed)
			}()
			return child, nil
		},
		Exec: func(_ context.Context, args []string, _ float64) error {
			for i, arg := range args {
				if arg != "-L" || i+1 >= len(args) {
					continue
				}
				local, remote, _ := strings.Cut(args[i+1], ":")
				mu.Lock()
				if containsArg(args, "cancel") {
					delete(forwards, local)
				} else {
					forwards[local] = remote
				}
				mu.Unlock()
			}
			return nil
		},
		Dial: func(ctx context.Context, local string) (net.Conn, error) {
			mu.Lock()
			remote, ok := forwards[local]
			mu.Unlock()
			if !ok {
				return nil, errors.New("no forwarding for " + local)
			}
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", remote)
		},
	}
	connection, err := ssh.NewSshConnection(ssh.Config{
		Host: "e2e-host", Launch: ssh.HelperLaunch{Kind: "node-script", Node: "/remote/node"}, Helper: "/remote/helper.js",
		HelperHash: hex.EncodeToString(digest[:]), Workspace: workspace,
		RequestTimeoutMs: 10_000, MaxFrameBytes: 64 * 1024 * 1024, MaxPending: 128, LeaseMs: 30_000,
	}, internals)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Ready(); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	if _, err := root.Provide(ssh.Key, connection); err != nil {
		t.Fatal(err)
	}
	for _, mount := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write", "workspaceRoot": workspace}},
		{&fsssh.Plugin{}, nil},
		{&sandboxssh.Plugin{}, nil},
		{&Plugin{}, nil},
	} {
		fiber, err := root.Plugin(mount.plugin, mount.config)
		if err == nil {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = root.DisposeAll()
		_ = connection.Dispose()
	})
	h := &e2e{workspace: workspace, connection: connection, root: root}
	var ok bool
	if h.fs, ok = cordis.Get(root, dshfs.Key); !ok {
		t.Fatal("fs not provided")
	}
	if h.sandbox, ok = cordis.Get(root, sandbox.Key); !ok {
		t.Fatal("sandbox not provided")
	}
	if h.process, ok = cordis.Get(root, subprocess.Key); !ok {
		t.Fatal("subprocess not provided")
	}
	return h
}

func containsArg(args []string, value string) bool {
	for _, arg := range args {
		if arg == value {
			return true
		}
	}
	return false
}

func TestQueriesRealHelperAndResizesItsPTY(t *testing.T) {
	h := newE2E(t)
	facts, err := h.process.TerminalEnvironment(nil)
	if err != nil || facts.Platform != "posix" {
		t.Fatal(facts, err)
	}
	if _, err := h.process.ResolveExecutable(nil, h.workspace+"/absent", nil); !subprocess.IsSubprocessError(err, "SUBPROCESS_EXECUTABLE_NOT_FOUND") {
		t.Fatal(err)
	}
	terminal, err := h.process.SpawnTerminal(subprocess.TerminalSpawnSpec{Argv: []string{"/bin/sh", "-i"}, Cwd: h.workspace, Cols: 80, Rows: 24,
		TerminalType: "xterm-256color", GraceMs: 100, ShellActivity: true})
	if err != nil {
		t.Fatal(err)
	}
	output := &lockedBuffer{}
	go func() { _, _ = io.Copy(output, terminal.Output()) }()
	if activity, err := terminal.InspectActivity(); err != nil || activity.State != "unknown" {
		t.Fatal(activity, err)
	}
	if err := terminal.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if err := terminal.Write("printf \"REMOTE_TERM:%s\\n\" \"$TERM\"; stty size\n"); err != nil {
		t.Fatal(err)
	}
	size := regexp.MustCompile(`40\s+120`)
	eventually(t, func() bool {
		text := output.String()
		return strings.Contains(text, "REMOTE_TERM:xterm-256color") && size.MatchString(text)
	}, "remote terminal output")
	if err := terminal.Terminate(); err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.Done(); err != nil {
		t.Fatal(err)
	}
}

func TestRunsOrdinaryProcessesOverAuthenticatedStreams(t *testing.T) {
	h := newE2E(t)
	shell, err := h.process.ResolveExecutable(nil, "sh", nil)
	if err != nil || !strings.HasPrefix(shell, "/") {
		t.Fatal(shell, err)
	}
	handle, err := h.process.Spawn(subprocess.SpawnSpec{
		Argv: []string{shell, "-c", "read line; printf 'out:%s' \"$line\"; printf 'diagnostic' >&2; exit 3"}, Cwd: h.workspace, GraceMs: 1000,
		Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinPipe}, Stdout: subprocess.Pipe(), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 64})},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = handle.Stdin().Write([]byte("hello\n"))
	_ = handle.Stdin().Close()
	if got := readAll(t, handle.Stdout()); got != "out:hello" {
		t.Fatal(got)
	}
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 3 {
		t.Fatal(outcome, err)
	}
	if got := handle.Collected().Stderr.ReadFromByte(0); got.Text != "diagnostic" || got.NextOffset != 10 {
		t.Fatal(got)
	}
	if quiescent, err := handle.WaitForExit(nil); err != nil || !quiescent {
		t.Fatal(quiescent, err)
	}
}

func TestRemoteFilesystemRoundTripsThroughTheHelper(t *testing.T) {
	h := newE2E(t)
	if h.fs.SandboxMode() != sandbox.ModeWorkspaceWrite {
		t.Fatal(h.fs.SandboxMode())
	}
	target, err := h.fs.Resolve(nil, "note.txt", dshfs.ResolveOptions{Cwd: h.workspace})
	if err != nil || h.fs.ProcessPath(target) != filepath.Join(h.workspace, "note.txt") {
		t.Fatal(target, err)
	}
	written, err := h.fs.WriteText(nil, target, "remote text\n", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
	if err != nil || written.Operation != "create" {
		t.Fatal(written, err)
	}
	if text, err := h.fs.ReadText(nil, target); err != nil || text != "remote text\n" {
		t.Fatal(text, err)
	}
	if _, err := h.fs.WriteText(nil, target, "again", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil); err == nil {
		t.Fatal("createIfAbsent replaced an existing file")
	}
	info, err := h.fs.Stat(nil, target)
	if err != nil || info == nil || info.Type != "file" || info.Version != written.Version {
		t.Fatal(info, err)
	}
	root, _ := h.fs.Resolve(nil, h.workspace, dshfs.ResolveOptions{})
	if !h.fs.Contains(root, target) {
		t.Fatal("workspace does not contain its file")
	}
	readOnly := &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: h.workspace}
	var fsErr *dshfs.FsError
	if _, err := h.fs.WriteText(nil, target, "denied", nil, readOnly); !errors.As(err, &fsErr) {
		t.Fatal(err)
	}
	if text, _ := h.fs.ReadText(nil, target); text != "remote text\n" {
		t.Fatal(text)
	}
}

// TestConfinesRemoteProcessesOnTheHelperHost runs the helper-selected
// sandbox argv through the SSH subprocess provider: read-only denies a
// workspace write, workspace-write permits it.
func TestConfinesRemoteProcessesOnTheHelperHost(t *testing.T) {
	h := newE2E(t)
	marker := filepath.Join(h.workspace, "marker")
	run := func(mode sandbox.SandboxMode) (int, error) {
		confined, err := h.sandbox.Confine(nil, []string{"/bin/sh", "-c", "echo x > " + marker}, sandbox.SandboxPolicy{Mode: mode, WorkspaceRoot: h.workspace})
		if err != nil {
			return 0, err
		}
		handle, err := h.process.Spawn(subprocess.SpawnSpec{Argv: confined.Argv, Cwd: h.workspace, GraceMs: 1000,
			Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096})}})
		if err != nil {
			return 0, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		go func() { <-ctx.Done(); handle.Terminate() }()
		outcome, err := handle.Done()
		if err != nil || outcome.ExitCode == nil {
			return -1, err
		}
		return *outcome.ExitCode, nil
	}
	code, err := run(sandbox.ModeReadOnly)
	var unavailable *sandbox.SandboxUnavailableError
	if errors.As(err, &unavailable) {
		t.Skipf("no sandbox backend on this host: %v", err)
	}
	if err != nil || code == 0 {
		t.Fatal("read-only write was not denied", code, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("read-only sandbox let the write through")
	}
	if code, err := run(sandbox.ModeWorkspaceWrite); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}
