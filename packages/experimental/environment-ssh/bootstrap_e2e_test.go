//go:build unix

// Port of DSH packages/experimental/environment-ssh/tests/bootstrap.e2e.ts,
// run against a real OpenSSH: a loopback-only `sshd` started from a temporary
// configuration, the real `ssh` client, a real upload of the daemon launcher
// over the channel, a real start of the daemon and one `run`.
//
// DSH drives this journey with its published `daemon.js`; here the artifact is
// the Go daemon launcher (see testdata/daemon/main.go and PARITY.md). The test
// skips with a reason when the machine has no sshd, no ssh-keygen or no Go
// toolchain: it never silently passes.

package environmentssh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"

	"github.com/zeokeel/zeokeel/internal/testenv"
)

// e2eDaemonSource is the launcher artifact's banner version.
const e2eDaemonSource = "0.0.0-e2e"

func TestE2EDaemonBootstrapAndRunOverLoopback(t *testing.T) {
	sshdPath := findTool(t, "sshd", "/usr/sbin/sshd", "/usr/local/sbin/sshd")
	sshPath := findTool(t, "ssh", "/usr/bin/ssh", "/usr/local/bin/ssh")
	keygenPath := findTool(t, "ssh-keygen", "/usr/bin/ssh-keygen", "/usr/local/bin/ssh-keygen")
	goPath := findTool(t, "go", "")

	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}

	// The daemon executable the launcher starts; built once for this test. It
	// runs before HOME is redirected so the build uses this machine's module
	// cache, and offline.
	daemonBinary := filepath.Join(root, "environment-daemon-bin")
	build := exec.Command(goPath, "build", "-tags", "purego", "-o", daemonBinary, "./testdata/daemon")
	build.Dir = "."
	build.Stderr = os.Stderr
	build.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off")
	if err := build.Run(); err != nil {
		t.Fatalf("build daemon: %v", err)
	}

	// Nothing below may read or write the real user's ssh data.
	t.Setenv("HOME", home)

	// Keys.
	hostKey := filepath.Join(root, "hostkey")
	userKey := filepath.Join(root, "id")
	keygen(t, keygenPath, "-t", "ed25519", "-f", hostKey, "-N", "")
	keygen(t, keygenPath, "-t", "ed25519", "-f", userKey, "-N", "")
	authorizedKeys := filepath.Join(root, "authorized_keys")
	publicKey, err := os.ReadFile(userKey + ".pub")
	if err != nil {
		t.Fatalf("read user key: %v", err)
	}
	if err := os.WriteFile(authorizedKeys, publicKey, 0o600); err != nil {
		t.Fatalf("write authorized_keys: %v", err)
	}

	port := freePort(t)
	sshdConfig := filepath.Join(root, "sshd_config")
	sshdLog := filepath.Join(root, "sshd.log")
	config := fmt.Sprintf(`ListenAddress 127.0.0.1
Port %d
HostKey %s
PidFile %s
AuthorizedKeysFile %s
StrictModes no
UsePAM no
UseDNS no
PasswordAuthentication no
PubkeyAuthentication yes
PermitRootLogin yes
LogLevel VERBOSE
`, port, hostKey, filepath.Join(root, "sshd.pid"), authorizedKeys)
	if err := os.WriteFile(sshdConfig, []byte(config), 0o600); err != nil {
		t.Fatalf("write sshd config: %v", err)
	}
	// Privilege separation needs its runtime directory; only root can create it.
	if _, statErr := os.Stat("/run/sshd"); statErr != nil {
		_ = os.MkdirAll("/run/sshd", 0o755)
	}
	logFile, err := os.Create(sshdLog)
	if err != nil {
		t.Fatalf("create sshd log: %v", err)
	}
	defer func() { _ = logFile.Close() }()
	sshd := exec.Command(sshdPath, "-f", sshdConfig, "-D", "-e")
	sshd.Stderr = logFile
	sshd.Stdout = logFile
	if err := sshd.Start(); err != nil {
		testenv.SkipDependency(t, "a loopback sshd", err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = sshd.Wait()
	}()
	t.Cleanup(func() {
		_ = sshd.Process.Kill()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
		}
		if t.Failed() {
			if output, readErr := os.ReadFile(sshdLog); readErr == nil {
				t.Logf("sshd log:\n%s", output)
			}
		}
	})
	waitForListener(t, port, stopped)

	hostPublic, err := os.ReadFile(hostKey + ".pub")
	if err != nil {
		t.Fatalf("read host key: %v", err)
	}
	fields := strings.Fields(string(hostPublic))
	if len(fields) < 2 {
		t.Fatalf("host public key %q", hostPublic)
	}
	knownHostsFile := filepath.Join(root, "known_hosts")
	knownHostsLine := fmt.Sprintf("[127.0.0.1]:%d %s %s\n", port, fields[0], fields[1])
	if err := os.WriteFile(knownHostsFile, []byte(knownHostsLine), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}

	// The client configuration supplies the alias, the identity and the port;
	// the transport still enforces strict host-key checking itself.
	clientConfig := filepath.Join(root, "ssh_config")
	clientSettings := fmt.Sprintf(`Host zeokeel-e2e
  HostName 127.0.0.1
  Port %d
  User %s
  IdentityFile %s
  IdentitiesOnly yes
`, port, currentUser(), userKey)
	if err := os.WriteFile(clientConfig, []byte(clientSettings), 0o600); err != nil {
		t.Fatalf("write client config: %v", err)
	}

	// The artifact that is uploaded: the self-extracting stub around the real
	// daemon executable.
	artifactPath := filepath.Join(root, "environment-daemon")
	payload, err := os.ReadFile(daemonBinary)
	if err != nil {
		t.Fatalf("read payload: %v", err)
	}
	artifact, err := BuildStub(StubOptions{Payload: payload, Version: e2eDaemonSource})
	if err != nil {
		t.Fatalf("build stub: %v", err)
	}
	if err := os.WriteFile(artifactPath, artifact, 0o700); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	t.Setenv("ZEOKEEL_ENVIRONMENT_DAEMON", artifactPath)

	daemonPath := filepath.Join(home, ".cache", "zeokeel", "environment", "daemon")

	// A real registry, a real local subprocess provider and the real transport.
	rootContext := cordis.Root()
	if _, err := rootContext.Plugin(&subprocessPlugin{}, nil); err != nil {
		t.Fatalf("mount subprocess: %v", err)
	}
	registries, err := environment.NewRegistry(rootContext, environment.Config{
		MaxFrameBytes: 1024 * 1024, MaxMessageBytes: 16 * 1024 * 1024, MaxPending: 8,
		CancelGraceMs: 10_000, KillGraceMs: 2000, ConnectTimeoutMs: 30_000,
	})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	t.Cleanup(func() { _ = registries.Dispose() })
	if _, err := rootContext.Provide(environment.Key, registries); err != nil {
		t.Fatalf("provide environments: %v", err)
	}
	if err := Apply(rootContext, Config{
		Host: "zeokeel-e2e", ConfigFile: clientConfig, DaemonPath: daemonPath,
		KnownHostsFile: knownHostsFile, Ssh: []string{sshPath}, SshKeygen: []string{keygenPath},
		KillGraceMs: 2000, MaxOutputBytes: 64 * 1024,
	}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	handle, err := registries.Handle("ssh-zeokeel-e2e")
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	runner := registries.Define(e2eFunction{}, environment.DefineOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	value, err := runner.Call(ctx, handle, nil, environment.CallOptions{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if value != "hello from the daemon\n" {
		t.Fatalf("value %q", value)
	}

	// The installer published the launcher at the destination path with the
	// digest the local artifact has.
	installed, err := os.ReadFile(daemonPath)
	if err != nil {
		t.Fatalf("read installed artifact: %v", err)
	}
	if !bytes.Equal(installed, artifact) {
		t.Fatalf("installed artifact differs:\n%s", installed)
	}
	bundle, err := LoadDaemon(artifactPath)
	if err != nil {
		t.Fatalf("load daemon: %v", err)
	}
	if bundle.Version != e2eDaemonSource || bundle.Protocol != environment.ProtocolVersion {
		t.Fatalf("bundle %#v", bundle)
	}

	// The installer now finds the same version and digest and leaves it alone.
	if _, err := BootstrapDaemon(func(command string, input []byte) (SshCommandResult, error) {
		return runInstallerOverSSH(t, sshPath, clientConfig, port, command, input)
	}, BootstrapConfig{Host: "zeokeel-e2e", DaemonPath: daemonPath}, bundle, context.Background()); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	afterReinstall, err := os.ReadFile(daemonPath)
	if err != nil {
		t.Fatalf("read artifact after reinstall: %v", err)
	}
	if !bytes.Equal(afterReinstall, installed) {
		t.Fatal("the installer rewrote an already matching daemon")
	}

	// A different artifact that claims the installed version is refused before
	// any upload: equal versions must match the digest.
	tampered, err := BuildStub(StubOptions{Payload: append(append([]byte{}, payload...), 'x'), Version: e2eDaemonSource})
	if err != nil {
		t.Fatalf("build tampered stub: %v", err)
	}
	tamperedDigest := sha256.Sum256(tampered)
	tamperedBundle := &DaemonBundle{
		Source: tampered, Version: e2eDaemonSource, Protocol: environment.ProtocolVersion,
		Digest: hex.EncodeToString(tamperedDigest[:]),
	}
	_, err = BootstrapDaemon(func(command string, input []byte) (SshCommandResult, error) {
		return runInstallerOverSSH(t, sshPath, clientConfig, port, command, input)
	}, BootstrapConfig{Host: "zeokeel-e2e", DaemonPath: daemonPath}, tamperedBundle, context.Background())
	var categorized *SshEnvironmentError
	if !errors.As(err, &categorized) || categorized.Code != CodeDaemonIncompatible {
		t.Fatalf("equal version with another digest: %v", err)
	}

	// With the destination empty again, an upload whose bytes do not match the
	// advertised digest is refused by the installer itself.
	if err := os.Remove(daemonPath); err != nil {
		t.Fatalf("remove installed artifact: %v", err)
	}
	lying := *tamperedBundle
	lying.Digest = bundle.Digest
	_, err = BootstrapDaemon(func(command string, input []byte) (SshCommandResult, error) {
		return runInstallerOverSSH(t, sshPath, clientConfig, port, command, input)
	}, BootstrapConfig{Host: "zeokeel-e2e", DaemonPath: daemonPath}, &lying, context.Background())
	if !errors.As(err, &categorized) || categorized.Code != CodeBootstrapFailed {
		t.Fatalf("tampered upload: %v", err)
	}
	if !strings.Contains(err.Error(), "Upload SHA-256 mismatch") {
		t.Fatalf("tampered upload message %q", err.Error())
	}
	if _, statErr := os.Stat(daemonPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a refused upload published the daemon: %v", statErr)
	}
}

// runInstallerOverSSH runs one installer phase with the real ssh client, the way
// the provider does.
func runInstallerOverSSH(t *testing.T, sshPath, clientConfig string, port int, command string, input []byte) (SshCommandResult, error) {
	t.Helper()
	knownHosts := filepath.Join(filepath.Dir(clientConfig), "known_hosts")
	args := append(connectionArgs([]string{knownHosts}), "-F", clientConfig, "--", "zeokeel-e2e", command)
	argv := append([]string{sshPath}, args...)
	cmd := exec.Command(argv[0], argv[1:]...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	code := cmd.ProcessState.ExitCode()
	if runErr != nil && cmd.ProcessState == nil {
		return SshCommandResult{}, runErr
	}
	return SshCommandResult{ExitCode: &code, Stdout: stdout.String(), Stderr: strings.TrimSpace(stderr.String())}, nil
}

// e2eFunction is the definition run inside the real daemon.
type e2eFunction struct{}

// Source implements environment.Function.
func (e2eFunction) Source() string { return "environment-ssh-e2e:echo" }

// Run implements environment.Function.
func (e2eFunction) Run(args environment.Value, env *environment.RunContext) (environment.Value, error) {
	result, err := env.Exec([]string{"echo", "hello from the daemon"}, nil)
	if err != nil {
		return nil, err
	}
	return result.Stdout, nil
}

// subprocessPlugin provides the real local subprocess runtime.
type subprocessPlugin struct{}

// Name implements cordis.Plugin.
func (*subprocessPlugin) Name() string { return "environment-ssh-e2e-subprocess" }

// Activate provides `ctx.subprocess`.
func (*subprocessPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local := subprocesslocal.NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = local.DisposeManagedProcesses() })}
	}); err != nil {
		return err
	}
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(local))
	return err
}

// findTool locates one executable, skipping the test when it is absent.
func findTool(t *testing.T, name string, candidates ...string) string {
	t.Helper()
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	testenv.SkipDependency(t, "the "+name+" executable", nil)
	return ""
}

// keygen runs ssh-keygen for one key pair.
func keygen(t *testing.T, keygenPath string, args ...string) {
	t.Helper()
	command := exec.Command(keygenPath, args...)
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("ssh-keygen %v: %v", args, err)
	}
}

// freePort reserves and releases one loopback TCP port.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}
	return port
}

// waitForListener waits until the loopback port accepts connections, and fails
// the test when sshd exited instead.
func waitForListener(t *testing.T, port int, stopped <-chan struct{}) {
	t.Helper()
	address := "127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-stopped:
			testenv.SkipDependency(t, "a loopback sshd", errors.New("sshd exited before accepting connections"))
		default:
		}
		connection, err := net.DialTimeout("tcp", address, 200*time.Millisecond)
		if err == nil {
			_ = connection.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("sshd did not listen on %s", address)
}

// currentUser is the login name the client authenticates as.
func currentUser() string {
	if user := os.Getenv("USER"); user != "" {
		return user
	}
	if user := os.Getenv("LOGNAME"); user != "" {
		return user
	}
	return "root"
}
