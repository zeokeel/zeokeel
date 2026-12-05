// Ports DSH packages/ssh/ssh/tests/startup-behavior.spec.ts: SSH startup
// identity and request lifetimes over the actual administrative protocol,
// with the OpenSSH process, control commands, and forwarded sockets replaced
// through Internals (DSH mocks node:child_process / node:net / node:tls).

package ssh

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fakeChild struct {
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	errs    chan error
	closed  chan struct{}

	mu          sync.Mutex
	signals     []syscall.Signal
	ignoreTerm  bool
	closeOnce   sync.Once
	terminating chan struct{}
	termOnce    sync.Once
}

func newFakeChild() *fakeChild {
	c := &fakeChild{errs: make(chan error, 1), closed: make(chan struct{}), terminating: make(chan struct{})}
	c.stdinR, c.stdinW = io.Pipe()
	c.stdoutR, c.stdoutW = io.Pipe()
	return c
}

func (c *fakeChild) Stdin() io.WriteCloser   { return c.stdinW }
func (c *fakeChild) Stdout() io.ReadCloser   { return c.stdoutR }
func (c *fakeChild) Errors() <-chan error    { return c.errs }
func (c *fakeChild) Closed() <-chan struct{} { return c.closed }
func (c *fakeChild) Kill(signal syscall.Signal) {
	c.mu.Lock()
	c.signals = append(c.signals, signal)
	ignore := c.ignoreTerm && signal != syscall.SIGKILL
	c.mu.Unlock()
	c.termOnce.Do(func() { close(c.terminating) })
	if ignore {
		return
	}
	c.closeOnce.Do(func() {
		_ = c.stdoutW.Close()
		_ = c.stdinR.Close()
		close(c.closed)
	})
}

func (c *fakeChild) sawSignal(signal syscall.Signal) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.signals {
		if s == signal {
			return true
		}
	}
	return false
}

var testConfig = Config{
	Host: "test-alias", Launch: HelperLaunch{Kind: "node-script", Node: "/remote/node"}, Helper: "/remote/helper.js",
	HelperHash: strings.Repeat("a", 64), Workspace: "/remote/workspace",
	RequestTimeoutMs: 1000, MaxFrameBytes: 4096, MaxPending: 8, LeaseMs: 30_000,
}

func testHello() map[string]any {
	return map[string]any{
		"protocol": 3, "hash": strings.Repeat("a", 64), "platform": "linux", "nodeVersion": "v24.19.0",
		"kind": "node-script", "executable": "/canonical/node", "root": "/tmp/remote-helper", "workspace": "/canonical/workspace",
	}
}

type startupOptions struct {
	config            func(*Config)
	hello             map[string]any
	holdHello         bool
	holdConnect       bool
	forwardFailure    error
	heartbeatFailure  error
	directoryFailure  error
	removeFailureOnce error
}

type startupTest struct {
	service       *SshConnection
	child         *fakeChild
	helper        *SshRpcPeer
	calls         chan [2]any
	helloEntered  chan struct{}
	releaseHello  chan struct{}
	helloOnce     sync.Once
	releaseOnce   sync.Once
	requestCtx    chan context.Context
	release       chan struct{}
	mu            sync.Mutex
	spawned       [][]string
	execs         [][]string
	dials         int
	removed       []string
	raw, secure   net.Conn
	secureClosed  chan struct{}
	constructErr  error
	configuration Config
}

func (s *startupTest) execCalls() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string{}, s.execs...)
}

func setupStartup(t *testing.T, options startupOptions) *startupTest {
	t.Helper()
	s := &startupTest{
		child: newFakeChild(), calls: make(chan [2]any, 16), helloEntered: make(chan struct{}), releaseHello: make(chan struct{}),
		requestCtx: make(chan context.Context, 1), release: make(chan struct{}), secureClosed: make(chan struct{}),
	}
	var helloOnce sync.Once
	s.helper = NewSshRpcPeer(s.child.stdinR, s.child.stdoutW, 4096, 8, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		s.calls <- [2]any{method, string(params)}
		switch method {
		case "hello":
			helloOnce.Do(func() { close(s.helloEntered) })
			if options.holdHello {
				<-s.releaseHello
			}
			hello := testHello()
			for k, v := range options.hello {
				hello[k] = v
			}
			return hello, nil
		case "held":
			s.requestCtx <- ctx
			<-s.release
			return nil, nil
		case "echo":
			return params, nil
		case "heartbeat":
			if options.heartbeatFailure != nil {
				return nil, options.heartbeatFailure
			}
			return nil, nil
		case "close":
			return nil, nil
		}
		return nil, errors.New("unexpected helper request " + method)
	})
	removeFailure := options.removeFailureOnce
	internals := &Internals{
		Platform: "linux",
		MkdirTemp: func() (string, error) {
			if options.directoryFailure != nil {
				return "", options.directoryFailure
			}
			return "/virtual/ssh-startup", nil
		},
		RemoveAll: func(path string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.removed = append(s.removed, path)
			if removeFailure != nil {
				err := removeFailure
				removeFailure = nil
				return err
			}
			return nil
		},
		Spawn: func(args []string) (ChildProcess, error) {
			s.mu.Lock()
			s.spawned = append(s.spawned, args)
			s.mu.Unlock()
			return s.child, nil
		},
		Exec: func(_ context.Context, args []string, _ float64) error {
			s.mu.Lock()
			s.execs = append(s.execs, args)
			s.mu.Unlock()
			for _, arg := range args {
				if arg == "forward" {
					return options.forwardFailure
				}
			}
			return nil
		},
		Dial: func(ctx context.Context, _ string) (net.Conn, error) {
			s.mu.Lock()
			s.dials++
			s.mu.Unlock()
			raw, _ := net.Pipe()
			s.raw = raw
			if options.holdConnect {
				<-ctx.Done()
				_ = raw.Close()
				return nil, context.Cause(ctx)
			}
			return raw, nil
		},
		Authenticate: func(_ context.Context, raw net.Conn, _ string, _ int) (net.Conn, error) {
			secure, peer := net.Pipe()
			go func() {
				buffer := make([]byte, 1)
				_, _ = secure.Read(buffer)
			}()
			_ = peer
			s.secure = &closeNotify{Conn: secure, closed: s.secureClosed}
			return s.secure, nil
		},
	}
	config := testConfig
	if options.config != nil {
		options.config(&config)
	}
	s.configuration = config
	t.Cleanup(func() {
		s.helloOnce.Do(func() { close(s.releaseHello) })
		s.releaseOnce.Do(func() { close(s.release) })
		if s.service != nil {
			_ = s.service.Dispose()
		}
		s.helper.Close(nil)
		s.child.Kill(syscall.SIGKILL)
	})
	s.service, s.constructErr = NewSshConnection(config, internals)
	return s
}

type closeNotify struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *closeNotify) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestRejectsInvalidDeploymentConfigurationBeforeSSHStarts(t *testing.T) {
	path, hash := "/remote/bootstrap.js", strings.Repeat("b", 64)
	for i, mutate := range []func(*Config){
		func(c *Config) { c.Host = "-option" },
		func(c *Config) { c.Host = "alias; command" },
		func(c *Config) { c.Launch = HelperLaunch{Kind: "node-script", Node: "relative"} },
		func(c *Config) { c.HelperHash = "bad" },
		func(c *Config) {
			c.Launch = HelperLaunch{Kind: "node-script", Node: "/remote/node", BootstrapPath: &path}
		},
		func(c *Config) {
			c.Launch = HelperLaunch{Kind: "node-script", Node: "/remote/node", BootstrapHash: &hash}
		},
		func(c *Config) { c.RequestTimeoutMs = 0 },
		func(c *Config) { c.RequestTimeoutMs = 2_147_483_648 },
		func(c *Config) { c.MaxFrameBytes = 64*1024*1024 + 1 },
		func(c *Config) { c.MaxPending = 129 },
		func(c *Config) { c.LeaseMs = 2999 },
	} {
		s := setupStartup(t, startupOptions{config: mutate})
		if s.constructErr == nil || len(s.spawned) != 0 {
			t.Fatal(i, s.constructErr)
		}
	}
}

func TestRejectsANonPOSIXClientBeforeStartingSSH(t *testing.T) {
	if _, err := NewSshConnection(testConfig, &Internals{Platform: "win32"}); err == nil || !strings.Contains(err.Error(), "POSIX client") {
		t.Fatal(err)
	}
}

func TestPublishesOnlyVerifiedRemoteCoordinatesAndQuotesExecutablePaths(t *testing.T) {
	path, hash := "/remote/process.js", strings.Repeat("b", 64)
	s := setupStartup(t, startupOptions{holdHello: true, config: func(c *Config) {
		c.Helper = "/remote/helper's file.js"
		c.Launch = HelperLaunch{Kind: "node-script", Node: "/remote/node", BootstrapPath: &path, BootstrapHash: &hash}
	}, hello: map[string]any{"bootstrapHash": hash}})
	if _, err := s.service.PtcLaunch(); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatal(err)
	}
	<-s.helloEntered
	s.helloOnce.Do(func() { close(s.releaseHello) })
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	launch, err := s.service.PtcLaunch()
	if err != nil || launch != (PtcLaunch{Kind: "node-script", Executable: "/canonical/node", BootstrapPath: "/remote/process.js"}) {
		t.Fatal(launch, err)
	}
	argv := s.spawned[0]
	joined := strings.Join(argv, "\x00")
	if !strings.Contains(joined, "StrictHostKeyChecking=yes") || !strings.Contains(joined, "ForwardAgent=no") {
		t.Fatal(argv)
	}
	if argv[len(argv)-1] != `'/remote/node' '--disable-sigusr1' '/remote/helper'\''s file.js'` {
		t.Fatal(argv[len(argv)-1])
	}
	call := <-s.calls
	var params map[string]any
	_ = json.Unmarshal([]byte(call[1].(string)), &params)
	if params["protocol"] != 3.0 || params["workspace"] != "/remote/workspace" || params["leaseMs"] != 30_000.0 || params["bootstrapPath"] != "/remote/process.js" || len(params) != 4 {
		t.Fatal(params)
	}
}

func TestPermitsFilesystemOnlyDeploymentsAndRefusesAnUnconfiguredBootstrapGetter(t *testing.T) {
	s := setupStartup(t, startupOptions{})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.service.PtcLaunch(); err == nil || !strings.Contains(err.Error(), "verified bootstrapPath") {
		t.Fatal(err)
	}
	raw, err := s.service.Request(context.Background(), "echo", map[string]any{"value": 42}, false)
	if err != nil || string(raw) != `{"value":42}` {
		t.Fatal(string(raw), err)
	}
}

func TestLaunchesAnExecutableDirectlyAndPublishesItsEmbeddedPTCWorker(t *testing.T) {
	s := setupStartup(t, startupOptions{
		config: func(c *Config) { c.Launch = HelperLaunch{Kind: "executable"}; c.Helper = "/remote/helper with spaces" },
		hello:  map[string]any{"kind": "executable", "executable": "/canonical/dsh-ssh-helper"},
	})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	launch, _ := s.service.PtcLaunch()
	if launch != (PtcLaunch{Kind: "embedded", Executable: "/canonical/dsh-ssh-helper"}) {
		t.Fatal(launch)
	}
	argv := s.spawned[0]
	if argv[len(argv)-1] != `NODE_OPTIONS='--disable-sigusr1' '/remote/helper with spaces'` {
		t.Fatal(argv[len(argv)-1])
	}
	call := <-s.calls
	if call[1] != `{"leaseMs":30000,"protocol":3,"workspace":"/remote/workspace"}` {
		t.Fatal(call[1])
	}
}

func TestRefusesAMismatchedHelperIdentityBeforeReadiness(t *testing.T) {
	for _, c := range []struct {
		hello map[string]any
		error string
	}{
		{map[string]any{"hash": strings.Repeat("c", 64)}, "helper digest"},
		{map[string]any{"bootstrapHash": strings.Repeat("c", 64)}, "bootstrap digest"},
		{map[string]any{"protocol": 2}, "Invalid"},
		{map[string]any{"kind": "executable"}, "launch kind"},
	} {
		s := setupStartup(t, startupOptions{hello: c.hello})
		if _, err := s.service.Ready(); err == nil || !strings.Contains(err.Error(), c.error) {
			t.Fatal(c.error, err)
		}
		if _, err := s.service.PtcLaunch(); err == nil || !strings.Contains(err.Error(), "not ready") {
			t.Fatal(err)
		}
		if _, err := s.service.Request(context.Background(), "echo", map[string]any{}, false); err == nil {
			t.Fatal("request after failed startup")
		}
	}
}

func TestJoinsDisposalRequestedBeforeDirectoryAllocationPublishesAChild(t *testing.T) {
	gate := make(chan struct{})
	s := setupStartup(t, startupOptions{})
	// Hold directory allocation until disposal has begun.
	internals := s.service.internals
	internals.MkdirTemp = func() (string, error) { <-gate; return "/virtual/ssh-startup", nil }
	s2, err := NewSshConnection(testConfig, &internals)
	if err != nil {
		t.Fatal(err)
	}
	disposed := make(chan error, 1)
	go func() { disposed <- s2.Dispose() }()
	time.Sleep(20 * time.Millisecond)
	close(gate)
	if _, err := s2.Ready(); err == nil || !strings.Contains(err.Error(), "closed before startup") {
		t.Fatal(err)
	}
	<-disposed
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.spawned) > 1 {
		t.Fatal("spawned after disposal")
	}
	if s.removed[len(s.removed)-1] != "/virtual/ssh-startup" {
		t.Fatal(s.removed)
	}
}

func TestPreservesTheFirstSSHProcessErrorAndClosesLaterRequests(t *testing.T) {
	s := setupStartup(t, startupOptions{})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("SSH transport refused")
	s.child.errs <- failure
	deadline := time.Now().Add(5 * time.Second)
	for !s.child.sawSignal(syscall.SIGTERM) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := s.service.Request(context.Background(), "echo", map[string]any{}, false); err != failure {
		t.Fatal(err)
	}
}

func TestCancelsBoundedAdministrativeWorkAndAllowsExplicitProcessWaits(t *testing.T) {
	s := setupStartup(t, startupOptions{config: func(c *Config) { c.RequestTimeoutMs = 100 }})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := s.service.Request(context.Background(), "held", map[string]any{}, false)
		result <- err
	}()
	remote := <-s.requestCtx
	if err := <-result; err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatal(err)
	}
	select {
	case <-remote.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("remote handler was not cancelled")
	}
	s.releaseOnce.Do(func() { close(s.release) })
	raw, err := s.service.Request(context.Background(), "echo", 42, true)
	if err != nil || string(raw) != "42" {
		t.Fatal(string(raw), err)
	}
	caller, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller cancelled"))
	if _, err := s.service.Request(caller, "echo", map[string]any{}, false); err == nil || err.Error() != "caller cancelled" {
		t.Fatal(err)
	}
}

func TestReturnsAuthenticatedStreamsAndRejectsPathsOutsideTheHelperRoot(t *testing.T) {
	s := setupStartup(t, startupOptions{})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/tmp/other/control", "/tmp/remote-helper/control:extra", "/tmp/remote-helper/control\n"} {
		if _, err := s.service.ConnectStream(context.Background(), SshStreamEndpoint{Path: path, Capability: strings.Repeat("b", 64)}); err == nil || !strings.Contains(err.Error(), "invalid stream path") {
			t.Fatal(path, err)
		}
	}
	if len(s.execCalls()) != 0 {
		t.Fatal(s.execCalls())
	}
	stream, err := s.service.ConnectStream(context.Background(), SshStreamEndpoint{Path: "/tmp/remote-helper/control", Capability: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if stream.(*streamConn).Conn != s.secure {
		t.Fatal("not the authenticated stream")
	}
	forward := s.execCalls()[0]
	if strings.Join(forward, " ") != "-S /virtual/ssh-startup/master -O forward -o ExitOnForwardFailure=yes -L /virtual/ssh-startup/s0:/tmp/remote-helper/control test-alias" {
		t.Fatal(forward)
	}
	_ = stream.Close()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.execCalls()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls := s.execCalls(); len(calls) != 2 || calls[1][2] != "-O" || calls[1][3] != "cancel" {
		t.Fatal(calls)
	}
}

func TestCancelsAFailedForwardingReservationBeforeSurfacingItsError(t *testing.T) {
	failure := errors.New("forwarding refused")
	s := setupStartup(t, startupOptions{forwardFailure: failure})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.service.ConnectStream(context.Background(), SshStreamEndpoint{Path: "/tmp/remote-helper/control", Capability: strings.Repeat("b", 64)}); err != failure {
		t.Fatal(err)
	}
	if calls := s.execCalls(); calls[1][3] != "cancel" || s.dials != 0 {
		t.Fatal(calls, s.dials)
	}
}

func TestKeepsCallerCancellationAttachedWhileAForwardedSocketIsConnecting(t *testing.T) {
	s := setupStartup(t, startupOptions{holdConnect: true})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := s.service.ConnectStream(ctx, SshStreamEndpoint{Path: "/tmp/remote-helper/control", Capability: strings.Repeat("b", 64)})
		result <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancel(errors.New("caller stopped"))
	if err := <-result; err == nil || err.Error() != "caller stopped" {
		t.Fatal(err)
	}
}

func TestReportsDirectoryCreationFailureWithoutStartingAHelperProcess(t *testing.T) {
	failure := errors.New("temporary directory unavailable")
	s := setupStartup(t, startupOptions{directoryFailure: failure})
	if _, err := s.service.Ready(); err != failure {
		t.Fatal(err)
	}
	_ = s.service.Dispose()
	if len(s.spawned) != 0 || len(s.removed) != 0 {
		t.Fatal(s.spawned, s.removed)
	}
}

func TestInvalidatesRequestsWhenAHeartbeatReportsAFailedHelper(t *testing.T) {
	s := setupStartup(t, startupOptions{heartbeatFailure: errors.New("helper unhealthy"), config: func(c *Config) { c.LeaseMs = 3000 }})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !s.child.sawSignal(syscall.SIGTERM) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := s.service.Request(context.Background(), "echo", map[string]any{}, false); err == nil || !strings.Contains(err.Error(), "helper unhealthy") {
		t.Fatal(err)
	}
}

func TestForceKillsAHelperProcessThatDoesNotExitAfterTermination(t *testing.T) {
	s := setupStartup(t, startupOptions{config: func(c *Config) { c.RequestTimeoutMs = 50 }})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	s.child.mu.Lock()
	s.child.ignoreTerm = true
	s.child.mu.Unlock()
	_ = s.service.Dispose()
	if !s.child.sawSignal(syscall.SIGKILL) {
		t.Fatal(s.child.signals)
	}
}

func TestClosesAuthenticatedSocketsWhenTheSSHProcessFails(t *testing.T) {
	s := setupStartup(t, startupOptions{})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.service.ConnectStream(context.Background(), SshStreamEndpoint{Path: "/tmp/remote-helper/control", Capability: strings.Repeat("b", 64)}); err != nil {
		t.Fatal(err)
	}
	s.child.errs <- errors.New("transport lost")
	_ = s.service.Dispose()
	select {
	case <-s.secureClosed:
	default:
		t.Fatal("authenticated socket left open")
	}
}

func TestContainsAFailedLocalForwardingPathRemovalAndStillDisposes(t *testing.T) {
	s := setupStartup(t, startupOptions{removeFailureOnce: errors.New("forwarding path already removed")})
	if _, err := s.service.Ready(); err != nil {
		t.Fatal(err)
	}
	stream, err := s.service.ConnectStream(context.Background(), SshStreamEndpoint{Path: "/tmp/remote-helper/control", Capability: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.Close()
	if err := s.service.Dispose(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.removed[len(s.removed)-1] != "/virtual/ssh-startup" {
		t.Fatal(s.removed)
	}
}
