// Port of DSH packages/ssh/ssh/tests/live.e2e.ts: opt-in acceptance against a
// disposable POSIX SSH workspace over the real OpenSSH client and a real sshd.
//
// DSH's file gates on DSH_SSH_TEST_CONFIG and a `node-script` deployment; the
// Go port builds the packaged helper executable (`apps/ssh-helper`) instead,
// because this build carries no Node runtime (D10). Cases that assert DSH's
// Node-specific surfaces — the remote PTC worker, the remote language server,
// `hello.executable -e <js>` fixtures and the systemd/cgroup scope of a
// managed process — have no Go counterpart and stay in PARITY.
//
// The sshd instance listens on 127.0.0.1 only, uses a throwaway host key and
// authorized key file, allows key authentication only, and is killed when the
// test ends. `-F` supplies the client configuration because OpenSSH resolves
// `~/.ssh/config` from the passwd home directory rather than $HOME.

//go:build linux || darwin

package ssh_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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
	subprocessssh "github.com/zeokeel/zeokeel/packages/ssh/subprocess-ssh"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// LiveEnv opts into the acceptance run; without it the disposable sshd is not
// started (DSH `describe.skipIf(!enabled)`).
const LiveEnv = "ZEOKEEL_SSH_LIVE"

func liveEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv(LiveEnv) != "1" {
		t.Skipf("live SSH acceptance requires %s=1 (DSH live.e2e.ts)", LiveEnv)
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skipf("live SSH acceptance needs a POSIX host, not %s", runtime.GOOS)
	}
	for _, binary := range []string{"sshd", "ssh", "ssh-keygen", "go"} {
		if _, err := exec.LookPath(binary); err != nil {
			t.Fatalf("%s is required by the live acceptance: %v", binary, err)
		}
	}
}

// repoRoot walks up from the working directory to the module root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test working directory")
		}
		dir = parent
	}
}

// helperArtifact cross-compiles the deployment helper and returns its absolute
// path and digest (the `helper`/`helperHash` pair of a real deployment, D10).
func helperArtifact(t *testing.T) (string, string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "ssh-helper")
	build := exec.Command("go", "build", "-tags", "purego", "-trimpath", "-o", out, "./apps/ssh-helper")
	build.Dir = repoRoot(t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build apps/ssh-helper: %v\n%s", err, output)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return out, hex.EncodeToString(sum[:])
}

// loopbackSSHD is one disposable sshd plus the matching client configuration.
type loopbackSSHD struct {
	port       int
	configPath string
	workspace  string
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// startLoopbackSSHD runs sshd on 127.0.0.1 with a throwaway host key,
// a key-only authorized_keys file, and no password or PAM authentication.
func startLoopbackSSHD(t *testing.T) *loopbackSSHD {
	t.Helper()
	// sshd refuses to start unless it is executed with an absolute path.
	sshdPath, err := exec.LookPath("sshd")
	if err != nil {
		t.Fatalf("sshd is required by the live acceptance: %v", err)
	}
	dir := t.TempDir()
	keygen := func(path string) {
		cmd := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen %s: %v\n%s", path, err, output)
		}
	}
	hostKey := filepath.Join(dir, "host_key")
	clientKey := filepath.Join(dir, "client_key")
	keygen(hostKey)
	keygen(clientKey)
	authorized := filepath.Join(dir, "authorized_keys")
	public, err := os.ReadFile(clientKey + ".pub")
	if err := os.WriteFile(authorized, public, 0o600); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	logPath := filepath.Join(dir, "sshd.log")
	configuration := strings.Join([]string{
		"Port " + strconv.Itoa(port),
		"ListenAddress 127.0.0.1",
		"HostKey " + hostKey,
		"PidFile " + filepath.Join(dir, "sshd.pid"),
		"AuthorizedKeysFile " + authorized,
		"PubkeyAuthentication yes",
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"ChallengeResponseAuthentication no",
		"UsePAM no",
		"PermitRootLogin yes",
		"StrictModes no",
		"PrintMotd no",
		"LogLevel VERBOSE",
		"",
	}, "\n")
	sshdConfig := filepath.Join(dir, "sshd_config")
	if err := os.WriteFile(sshdConfig, []byte(configuration), 0o600); err != nil {
		t.Fatal(err)
	}
	server := exec.Command(sshdPath, "-f", sshdConfig, "-E", logPath, "-D")
	if err := server.Start(); err != nil {
		t.Fatalf("start sshd: %v", err)
	}
	stopped := make(chan struct{})
	var exitErr error
	go func() { exitErr = server.Wait(); close(stopped) }()
	t.Cleanup(func() {
		if server.Process != nil {
			_ = server.Process.Kill()
		}
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("sshd did not stop")
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(logPath)
			select {
			case <-stopped:
				t.Fatalf("sshd exited (%v) before accepting on 127.0.0.1:%d: %v\nconfig:\n%s\nlog:\n%s", exitErr, port, err, configuration, log)
			default:
				t.Fatalf("sshd never accepted on 127.0.0.1:%d: %v\nlog:\n%s", port, err, log)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	hostPublic, err := os.ReadFile(hostKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(hostPublic))
	if len(fields) < 2 {
		t.Fatalf("host public key: %q", hostPublic)
	}
	knownHosts := filepath.Join(dir, "known_hosts")
	line := fmt.Sprintf("[127.0.0.1]:%d %s %s\n", port, fields[0], fields[1])
	if err := os.WriteFile(knownHosts, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "ssh_config")
	client := strings.Join([]string{
		"Host zeokeel-live",
		"  HostName 127.0.0.1",
		"  Port " + strconv.Itoa(port),
		"  User " + currentUser(t),
		"  IdentityFile " + clientKey,
		"  IdentitiesOnly yes",
		"  UserKnownHostsFile " + knownHosts,
		"  GlobalKnownHostsFile /dev/null",
		"  BatchMode yes",
		"",
	}, "\n")
	if err := os.WriteFile(configPath, []byte(client), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(dir, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	return &loopbackSSHD{port: port, configPath: configPath, workspace: resolved}
}

func currentUser(t *testing.T) string {
	t.Helper()
	output, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

// masterProcess remembers the real OpenSSH master so a case can lose the
// transport the way DSH kills its child process.
type masterProcess struct {
	mu   sync.Mutex
	last *exec.Cmd
}

func (m *masterProcess) record(cmd *exec.Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = cmd
}

func (m *masterProcess) killLast() error {
	m.mu.Lock()
	cmd := m.last
	m.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return errors.New("no OpenSSH master was started")
	}
	return cmd.Process.Kill()
}

// spawnClientSSH is the real `ssh` child with the test configuration.
func (m *masterProcess) spawn(configPath string, args []string) (ssh.ChildProcess, error) {
	cmd := exec.Command("ssh", append([]string{"-F", configPath}, args...)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	m.record(cmd)
	child := &liveChild{cmd: cmd, stdin: stdin, stdout: stdout, closed: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(child.closed)
	}()
	return child, nil
}

// execControlSSH mirrors the package's bounded control-command runner.
func execControlSSH(configPath string, ctx context.Context, args []string, graceMs float64) error {
	cmd := exec.CommandContext(ctx, "ssh", append([]string{"-F", configPath}, args...)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Duration(graceMs) * time.Millisecond
	var stderr strings.Builder
	cmd.Stdout = io.Discard
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return fmt.Errorf("command failed: ssh %s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return nil
}

type liveChild struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	closed chan struct{}
}

func (c *liveChild) Stdin() io.WriteCloser   { return c.stdin }
func (c *liveChild) Stdout() io.ReadCloser   { return c.stdout }
func (c *liveChild) Errors() <-chan error    { return nil }
func (c *liveChild) Closed() <-chan struct{} { return c.closed }
func (c *liveChild) Kill(signal syscall.Signal) {
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Signal(signal)
	}
}

// liveWorld is the mounted SSH deployment used by the acceptance cases.
type liveWorld struct {
	sshd       *loopbackSSHD
	connection *ssh.SshConnection
	hello      ssh.Hello
	fs         dshfs.FileSystem
	sandbox    sandbox.SandboxProvider
	process    subprocess.Runtime
	masters    *masterProcess
	root       cordis.Context
}

func newLiveWorld(t *testing.T, helperPath, helperHash string) *liveWorld {
	t.Helper()
	sshd := startLoopbackSSHD(t)
	masters := &masterProcess{}
	internals := &ssh.Internals{
		Platform: runtime.GOOS,
		Spawn:    func(args []string) (ssh.ChildProcess, error) { return masters.spawn(sshd.configPath, args) },
		Exec: func(ctx context.Context, args []string, graceMs float64) error {
			return execControlSSH(sshd.configPath, ctx, args, graceMs)
		},
	}
	connection, err := ssh.NewSshConnection(ssh.Config{
		Host: "zeokeel-live", Launch: ssh.HelperLaunch{Kind: "executable"},
		Helper: helperPath, HelperHash: helperHash, Workspace: sshd.workspace,
		RequestTimeoutMs: 30_000, MaxFrameBytes: 64 * 1024 * 1024, MaxPending: 128, LeaseMs: 30_000,
	}, internals)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Dispose() })
	hello, err := connection.Ready()
	if err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(ssh.Key, connection); err != nil {
		t.Fatal(err)
	}
	for _, mount := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{&sessionprojection.Plugin{}, nil},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write", "workspaceRoot": sshd.workspace}},
		{&fsssh.Plugin{}, nil},
		{&sandboxssh.Plugin{}, nil},
		{&subprocessssh.Plugin{}, nil},
	} {
		fiber, err := root.Plugin(mount.plugin, mount.config)
		if err == nil {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	world := &liveWorld{sshd: sshd, connection: connection, hello: hello, masters: masters, root: root}
	var ok bool
	if world.fs, ok = cordis.Get(root, dshfs.Key); !ok {
		t.Fatal("fs not provided")
	}
	if world.sandbox, ok = cordis.Get(root, sandbox.Key); !ok {
		t.Fatal("sandbox not provided")
	}
	if world.process, ok = cordis.Get(root, subprocess.Key); !ok {
		t.Fatal("subprocess not provided")
	}
	return world
}

// TestLiveSSHWorkspaceAcceptance runs DSH's live acceptance over the real
// OpenSSH client. It needs ZEOKEEL_SSH_LIVE=1 and a disposable sshd.
func TestLiveSSHWorkspaceAcceptance(t *testing.T) {
	liveEnabled(t)
	helperPath, helperHash := helperArtifact(t)
	world := newLiveWorld(t, helperPath, helperHash)

	t.Run("verifies the installed helper identity", func(t *testing.T) {
		if world.hello.Kind != "executable" || world.hello.Hash != helperHash {
			t.Fatalf("hello %+v", world.hello)
		}
		if world.hello.Workspace != world.sshd.workspace || world.hello.Platform == "" {
			t.Fatalf("hello %+v", world.hello)
		}
		launch, err := world.connection.PtcLaunch()
		if err != nil || launch.Kind != "embedded" || launch.Executable == "" {
			t.Fatalf("ptc launch %+v %v", launch, err)
		}
	})

	t.Run("shares guarded file mutations byte reads symlink identity and text streams", func(t *testing.T) {
		target, err := world.fs.Resolve(nil, "text.txt", dshfs.ResolveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		first, err := world.fs.WriteText(nil, target, "alpha\n", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
		if err != nil || first.Operation != "create" {
			t.Fatal(first, err)
		}
		stale := &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: "stale"}
		var fsErr *dshfs.FsError
		if _, err := world.fs.WriteText(nil, target, "stale", stale, nil); !errors.As(err, &fsErr) || fsErr.ErrorCode() != "FS_STALE_VERSION" {
			t.Fatalf("stale write: %v", err)
		}
		edited, err := world.fs.EditText(nil, target, dshfs.FsEditRequest{OldString: "alpha", NewString: "beta"}, &first.Version, nil)
		if err != nil || edited.Before != "alpha\n" || edited.After != "beta\n" {
			t.Fatal(edited, err)
		}
		window, err := world.fs.ReadByteRange(nil, target, dshfs.ByteRange{Offset: 1, Length: 3})
		if err != nil || string(window) != "eta" {
			t.Fatal(string(window), err)
		}
		stream, err := world.fs.StreamText(nil, target)
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		for chunk, err := range stream {
			if err != nil {
				t.Fatal(err)
			}
			text += chunk
		}
		if text != "beta\n" {
			t.Fatalf("streamed %q", text)
		}
		workspace, err := world.fs.Resolve(nil, world.sshd.workspace, dshfs.ResolveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		entries, err := world.fs.ListDir(nil, workspace)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		if strings.Join(names, ",") != "text.txt" {
			t.Fatalf("listing %v", names)
		}
		info, err := world.fs.Stat(nil, target)
		if err != nil || info == nil || info.Type != "file" {
			t.Fatal(info, err)
		}
		// Shell cwd and symlink identity: `link/..` resolves through the link
		// target, so the same file is addressed by its physical path.
		handle, err := world.process.Spawn(subprocess.SpawnSpec{
			Argv: []string{"/bin/sh", "-c", "mkdir -p physical/child lexical && ln -sfn " + world.sshd.workspace + "/physical/child lexical/link"},
			Cwd:  world.sshd.workspace, GraceMs: 2000,
			Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096})},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := handle.Done(); err != nil {
			t.Fatal(err)
		}
		// The lexical parent segment must reach the remote resolver untouched
		// (filepath.Join would clean it away).
		spelling := world.sshd.workspace + "/lexical/link/.."
		resolved, err := world.fs.Resolve(nil, "file.txt", dshfs.ResolveOptions{Cwd: spelling})
		if err != nil {
			t.Fatal(err)
		}
		physical := filepath.Join(world.sshd.workspace, "physical", "file.txt")
		if world.fs.ProcessPath(resolved) != physical {
			t.Fatalf("process path %q, want %q", world.fs.ProcessPath(resolved), physical)
		}
		if url := world.fs.FileURL(resolved); url != "file://"+physical {
			t.Fatalf("file url %q", url)
		}
		if _, err := world.fs.WriteText(nil, resolved, "physical", nil, nil); err != nil {
			t.Fatal(err)
		}
		onDisk, err := os.ReadFile(physical)
		if err != nil || string(onDisk) != "physical" {
			t.Fatalf("physical file %q %v", onDisk, err)
		}
	})

	t.Run("runs a confined process and reports its collected output", func(t *testing.T) {
		marker := filepath.Join(world.sshd.workspace, "marker")
		outcome := runConfined(t, world, []string{"/bin/sh", "-c", "echo x > " + marker}, sandbox.ModeReadOnly)
		if outcome.ExitCode == nil || *outcome.ExitCode == 0 {
			t.Fatalf("read-only write was not denied: %+v", outcome)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("read-only sandbox let the workspace write through")
		}
		if outcome := runConfined(t, world, []string{"/bin/sh", "-c", "echo x > " + marker}, sandbox.ModeWorkspaceWrite); outcome.ExitCode == nil || *outcome.ExitCode != 0 {
			t.Fatalf("workspace-write: %+v", outcome)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("pipes stdin and reports a process exit code", func(t *testing.T) {
		handle, err := world.process.Spawn(subprocess.SpawnSpec{
			Argv: []string{"/bin/sh", "-c", "read line; printf 'out:%s' \"$line\"; printf diagnostic >&2; exit 3"},
			Cwd:  world.sshd.workspace, GraceMs: 2000,
			Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinPipe}, Stdout: subprocess.Pipe(), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096})},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := handle.Stdin().Write([]byte("hello\n")); err != nil {
			t.Fatal(err)
		}
		_ = handle.Stdin().Close()
		read, err := io.ReadAll(handle.Stdout())
		if err != nil || string(read) != "out:hello" {
			t.Fatalf("stdout %q %v", read, err)
		}
		outcome, err := handle.Done()
		if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 3 {
			t.Fatal(outcome, err)
		}
		if got := handle.Collected().Stderr.ReadFromByte(0); got.Text != "diagnostic" {
			t.Fatalf("stderr %q", got.Text)
		}
	})

	t.Run("preserves binary control bytes through a read-only confinement", func(t *testing.T) {
		// The control descriptor is fd 7 (a duplex socket): the child echoes the
		// exact payload length back through it, so the test compares every byte
		// after it crossed SSH without needing a half-close.
		argv := []string{"/bin/sh", "-c", "head -c 131072 <&7 >&7"}
		confined, err := world.sandbox.Confine(nil, argv, sandbox.SandboxPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: world.sshd.workspace})
		if err != nil {
			var unavailable *sandbox.SandboxUnavailableError
			if errors.As(err, &unavailable) {
				t.Skipf("no sandbox backend on this host: %v", err)
			}
			t.Fatal(err)
		}
		handle, err := world.process.Spawn(subprocess.SpawnSpec{
			Argv: confined.Argv, Cwd: world.sshd.workspace, GraceMs: 2000,
			Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}), Control: "pipe"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if handle.Control() == nil {
			t.Fatal("no control descriptor")
		}
		payload := make([]byte, 128*1024)
		for index := range payload {
			payload[index] = byte(index % 256)
		}
		echoed := make(chan []byte, 1)
		go func() {
			received := make([]byte, len(payload))
			if _, err := io.ReadFull(handle.Control(), received); err != nil {
				echoed <- nil
				return
			}
			echoed <- received
		}()
		if _, err := handle.Control().Write(payload); err != nil {
			t.Fatal(err)
		}
		select {
		case received := <-echoed:
			if string(received) != string(payload) {
				t.Fatalf("control delivered %d of %d bytes", len(received), len(payload))
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the control channel never returned the payload")
		}
		outcome, err := handle.Done()
		if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
			t.Fatalf("done exit=%v err=%v", outcome.ExitCode, err)
		}
	})

	t.Run("owns a remote terminal through input inspection and teardown", func(t *testing.T) {
		terminal, err := world.process.SpawnTerminal(subprocess.TerminalSpawnSpec{
			Argv: []string{"/bin/bash", "--noprofile", "--norc", "-i"}, Cwd: world.sshd.workspace,
			Rows: 24, Cols: 80, GraceMs: 2000, TerminalType: "dumb",
		})
		if err != nil {
			t.Fatal(err)
		}
		output := make(chan string, 1)
		var lock sync.Mutex
		collected := ""
		go func() {
			buffer := make([]byte, 4096)
			for {
				n, err := terminal.Output().Read(buffer)
				if n > 0 {
					lock.Lock()
					collected += string(buffer[:n])
					ready := strings.Contains(collected, "terminal-proof")
					lock.Unlock()
					if ready {
						select {
						case output <- collected:
						default:
						}
					}
				}
				if err != nil {
					return
				}
			}
		}()
		if err := terminal.Write("printf \"terminal-proof\\n\"\n"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-output:
		case <-time.After(20 * time.Second):
			t.Fatal("the remote terminal never produced its marker")
		}
		if foreground, err := terminal.InspectForeground(); err != nil || foreground == nil || foreground.ProcessGroupID <= 0 {
			t.Fatalf("foreground %+v %v", foreground, err)
		}
		if err := terminal.Terminate(); err != nil {
			t.Fatal(err)
		}
		if _, err := terminal.Done(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("refuses another capability without consuming the reservation", func(t *testing.T) {
		body := map[string]any{
			"argv": []string{"/bin/sh", "-c", "cat"}, "cwd": world.sshd.workspace, "graceMs": 2000,
			"stdio": map[string]any{"stdin": "pipe", "stdout": "pipe", "stderr": "pipe"},
		}
		prepared, err := ssh.RequestAs(context.Background(), world.connection, "process.prepare", body, ssh.ParsePrepared, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(prepared.Streams["stdout"].Path, world.hello.Root+"/") {
			t.Fatalf("stream path %q", prepared.Streams["stdout"].Path)
		}
		raw, err := net.Dial("unix", prepared.Streams["stdout"].Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ssh.AuthenticateStream(context.Background(), raw, strings.Repeat("0", 64), 5000); err == nil {
			t.Fatal("a foreign capability authenticated")
		}
		// The reservation is still usable by the legitimate capability.
		streams := map[string]net.Conn{}
		for name, endpoint := range prepared.Streams {
			streams[name], err = world.connection.ConnectStream(context.Background(), endpoint)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if name == "stdin" {
				continue
			}
			go func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) }(streams[name])
		}
		if _, err := ssh.RequestAs(context.Background(), world.connection, "process.start", map[string]any{"id": prepared.ID}, ssh.Unknown, false); err != nil {
			t.Fatal(err)
		}
		if _, err := streams["stdin"].Write([]byte("legitimate-target")); err != nil {
			t.Fatal(err)
		}
		_ = streams["stdin"].(interface{ CloseWrite() error }).CloseWrite()
		completion, err := ssh.RequestAs(context.Background(), world.connection, "process.done", map[string]any{"id": prepared.ID}, ssh.ParseCompletion, true)
		if err != nil || completion.Outcome.ExitCode == nil || *completion.Outcome.ExitCode != 0 {
			t.Fatalf("done %+v %v", completion, err)
		}
		for _, stream := range streams {
			_ = stream.Close()
		}
	})

	t.Run("reports unknown outcomes on disconnect and stops managed descendants", func(t *testing.T) {
		pidFile := filepath.Join(world.sshd.workspace, "child.pid")
		handle, err := world.process.Spawn(subprocess.SpawnSpec{
			Argv: []string{"/bin/sh", "-c", "echo $$ > " + pidFile + "; sleep 60"}, Cwd: world.sshd.workspace, GraceMs: 1000,
			Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Pipe(), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096})},
		})
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, _ = io.Copy(io.Discard, handle.Stdout()) }()
		pid := waitForPID(t, pidFile)
		if err := world.masters.killLast(); err != nil {
			t.Fatal(err)
		}
		if _, err := handle.Done(); err == nil {
			t.Fatal("done resolved after the transport was killed")
		}
		if _, err := handle.WaitForExit(nil); err == nil {
			t.Fatal("wait reported a quiescent process after the transport was killed")
		}
		deadline := time.Now().Add(20 * time.Second)
		for {
			if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the remote managed process %d survived the disconnect", pid)
			}
			time.Sleep(50 * time.Millisecond)
		}
	})

	t.Run("rejects a mismatched helper artifact before exposing remote operations", func(t *testing.T) {
		masters := &masterProcess{}
		internals := &ssh.Internals{
			Platform: runtime.GOOS,
			Spawn:    func(args []string) (ssh.ChildProcess, error) { return masters.spawn(world.sshd.configPath, args) },
			Exec: func(ctx context.Context, args []string, graceMs float64) error {
				return execControlSSH(world.sshd.configPath, ctx, args, graceMs)
			},
		}
		connection, err := ssh.NewSshConnection(ssh.Config{
			Host: "zeokeel-live", Launch: ssh.HelperLaunch{Kind: "executable"},
			Helper: helperPath, HelperHash: strings.Repeat("0", 64), Workspace: world.sshd.workspace,
			RequestTimeoutMs: 30_000, MaxFrameBytes: 64 * 1024 * 1024, MaxPending: 128, LeaseMs: 30_000,
		}, internals)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = connection.Dispose() }()
		if _, err := connection.Ready(); err == nil || !strings.Contains(err.Error(), "digest differs") {
			t.Fatalf("mismatched digest: %v", err)
		}
	})
}

// runConfined confines argv under mode and returns the process outcome.
func runConfined(t *testing.T, world *liveWorld, argv []string, mode sandbox.SandboxMode) subprocess.Outcome {
	t.Helper()
	confined, err := world.sandbox.Confine(nil, argv, sandbox.SandboxPolicy{Mode: mode, WorkspaceRoot: world.sshd.workspace})
	if err != nil {
		var unavailable *sandbox.SandboxUnavailableError
		if errors.As(err, &unavailable) {
			t.Skipf("no sandbox backend on this host: %v", err)
		}
		t.Fatal(err)
	}
	handle, err := world.process.Spawn(subprocess.SpawnSpec{
		Argv: confined.Argv, Cwd: world.sshd.workspace, GraceMs: 2000,
		Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096})},
	})
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := handle.Done()
	if err != nil {
		t.Fatal(err)
	}
	return outcome
}

// waitForPID reads the pid a remote process wrote.
func waitForPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the remote process never reported its pid: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
