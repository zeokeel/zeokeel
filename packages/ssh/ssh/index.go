// Port of DSH packages/ssh/ssh/src/index.ts.
//
// OpenSSH connection owner for one version-matched POSIX helper and its
// independent forwarded streams. Transport is the system `ssh` client
// (ControlMaster) exactly as in DSH; no Go SSH library is involved.

package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.ssh`).
const ServiceName = "ssh"

// Key is the typed handle of the `ssh` service.
var Key = cordis.NewServiceKey[*SshConnection](ServiceName)

// HelperLaunch is the installed helper invocation: `node-script` runs the
// installed script with a separately installed Node executable (Node and an
// optional PTC bootstrap path/hash pair); `executable` runs the helper
// executable with its embedded Node and PTC worker.
type HelperLaunch struct {
	Kind          string  `json:"kind"`
	Node          string  `json:"node,omitempty"`
	BootstrapPath *string `json:"bootstrapPath,omitempty"`
	BootstrapHash *string `json:"bootstrapHash,omitempty"`
}

// Config is the deployment-owned SSH identity and installed helper; no model
// argument selects these values.
type Config struct {
	// Host is the OpenSSH host alias, including its existing user, key and known-host configuration.
	Host string `json:"host"`
	// Launch is the explicit script or self-contained executable invocation.
	Launch HelperLaunch `json:"launch"`
	// Helper is the absolute path to the installed, bundled helper entry.
	Helper string `json:"helper"`
	// HelperHash is the SHA-256 of that bundled helper; mismatches refuse the connection.
	HelperHash string `json:"helperHash"`
	// Workspace is the absolute remote default workspace.
	Workspace string `json:"workspace"`
	// RequestTimeoutMs is the connection and administrative-request deadline.
	RequestTimeoutMs float64 `json:"requestTimeoutMs"`
	// MaxFrameBytes is the maximum JSON payload bytes per helper request or response.
	MaxFrameBytes float64 `json:"maxFrameBytes"`
	// MaxPending is the maximum ordinary requests; heartbeat and bounded resource cleanup have reserved capacity.
	MaxPending float64 `json:"maxPending"`
	// LeaseMs is the remote helper lease; loss of heartbeats starts remote managed cleanup.
	LeaseMs float64 `json:"leaseMs"`
	// launchExtra records unknown launch keys for the strict check.
	launchExtra bool
}

// ConfigSchema is DSH `SshConnection.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("host", schemastery.String().Required()),
	schemastery.Field("helper", schemastery.String().Required()),
	schemastery.Field("launch", schemastery.Union(
		schemastery.Object(
			schemastery.Field("kind", schemastery.Const("node-script").Required()),
			schemastery.Field("node", schemastery.String().Required()),
			schemastery.Field("bootstrapPath", schemastery.String()),
			schemastery.Field("bootstrapHash", schemastery.String()),
		),
		schemastery.Object(schemastery.Field("kind", schemastery.Const("executable").Required())),
	).Required()),
	schemastery.Field("helperHash", schemastery.String().Required()),
	schemastery.Field("workspace", schemastery.String().Required()),
	schemastery.Field("requestTimeoutMs", schemastery.Number().Default(30_000)),
	schemastery.Field("maxFrameBytes", schemastery.Number().Default(64*1024*1024)),
	schemastery.Field("maxPending", schemastery.Number().Default(128)),
	schemastery.Field("leaseMs", schemastery.Number().Default(30_000)),
)

var hostPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@-]*$`)

func isInt(value float64) bool { return value == float64(int64(value)) }

// validateConfig is the zod `.strict().parse(config)` of the constructor.
func validateConfig(config Config) error {
	switch {
	case !hostPattern.MatchString(config.Host):
		return invalid("Invalid string: must match pattern at host")
	case config.launchExtra:
		return invalid("Unrecognized key at launch")
	}
	switch config.Launch.Kind {
	case "node-script":
		if !strings.HasPrefix(config.Launch.Node, "/") {
			return invalid("Invalid string: must start with \"/\" at launch.node")
		}
		if config.Launch.BootstrapPath != nil && !strings.HasPrefix(*config.Launch.BootstrapPath, "/") {
			return invalid("Invalid string: must start with \"/\" at launch.bootstrapPath")
		}
		if config.Launch.BootstrapHash != nil && !hex64Pattern.MatchString(*config.Launch.BootstrapHash) {
			return invalid("Invalid string: must match pattern at launch.bootstrapHash")
		}
		if (config.Launch.BootstrapPath == nil) != (config.Launch.BootstrapHash == nil) {
			return invalid("bootstrapPath and bootstrapHash must be paired")
		}
	case "executable":
		if config.Launch.Node != "" || config.Launch.BootstrapPath != nil || config.Launch.BootstrapHash != nil {
			return invalid("Unrecognized key at launch")
		}
	default:
		return invalid("Invalid discriminator value at launch.kind")
	}
	switch {
	case !strings.HasPrefix(config.Helper, "/"):
		return invalid("Invalid string: must start with \"/\" at helper")
	case !hex64Pattern.MatchString(config.HelperHash):
		return invalid("Invalid string: must match pattern at helperHash")
	case !strings.HasPrefix(config.Workspace, "/"):
		return invalid("Invalid string: must start with \"/\" at workspace")
	case !isInt(config.RequestTimeoutMs) || config.RequestTimeoutMs <= 0 || config.RequestTimeoutMs > 2_147_483_647:
		return invalid("Invalid number at requestTimeoutMs")
	case !isInt(config.MaxFrameBytes) || config.MaxFrameBytes <= 0 || config.MaxFrameBytes > 64*1024*1024:
		return invalid("Invalid number at maxFrameBytes")
	case !isInt(config.MaxPending) || config.MaxPending <= 0 || config.MaxPending > 128:
		return invalid("Invalid number at maxPending")
	case !isInt(config.LeaseMs) || config.LeaseMs < 3000 || config.LeaseMs > 600_000:
		return invalid("Invalid number at leaseMs")
	}
	return nil
}

// ChildProcess is the spawned OpenSSH master (DSH ChildProcess events
// `error` and `close`).
type ChildProcess interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	// Kill delivers SIGTERM or SIGKILL.
	Kill(signal syscall.Signal)
	// Errors delivers asynchronous process errors (may be nil).
	Errors() <-chan error
	// Closed is closed after the process exited and its stdio closed.
	Closed() <-chan struct{}
}

// Internals is the Go test seam replacing DSH's mocked node modules.
type Internals struct {
	// Platform replaces runtime.GOOS.
	Platform string
	// MkdirTemp replaces `mkdtemp('/tmp/dsh-ssh-')`.
	MkdirTemp func() (string, error)
	// RemoveAll replaces `rm(path, { recursive, force })`.
	RemoveAll func(path string) error
	// Spawn replaces `spawn('ssh', args)`.
	Spawn func(args []string) (ChildProcess, error)
	// Exec replaces `execFile('ssh', args)` for control commands.
	Exec func(ctx context.Context, args []string, graceMs float64) error
	// Dial replaces `net.createConnection({ path })`.
	Dial func(ctx context.Context, path string) (net.Conn, error)
	// Authenticate replaces AuthenticateStream.
	Authenticate func(ctx context.Context, raw net.Conn, capability string, timeoutMs int) (net.Conn, error)
}

// PtcLaunch is the verified remote PTC launch configuration: `embedded`
// (Executable) or `node-script` (Executable + BootstrapPath).
type PtcLaunch struct {
	Kind          string `json:"kind"`
	Executable    string `json:"executable"`
	BootstrapPath string `json:"bootstrapPath,omitempty"`
}

// SshConnection is one non-reconnecting SSH session; loss invalidates all
// active operations.
type SshConnection struct {
	config    Config
	internals Internals

	readyDone chan struct{}
	readyErr  error
	hello     Hello

	lifetime context.Context
	abort    context.CancelCauseFunc

	mu          sync.Mutex
	rpc         *SshRpcPeer
	child       ChildProcess
	directory   string
	closed      bool
	failure     error
	remote      *Hello
	sockets     []net.Conn
	nextSocket  int
	heartbeat   *time.Ticker
	stopBeat    chan struct{}
	operations  operationTracker
	disposeOnce sync.Once
	disposeErr  error
}

// NewSshConnection validates config and starts the master connection; Ready
// reports the verified helper identity. A nil internals uses the real
// OpenSSH client.
func NewSshConnection(config Config, internals *Internals) (*SshConnection, error) {
	c := &SshConnection{config: config, readyDone: make(chan struct{})}
	if internals != nil {
		c.internals = *internals
	}
	c.defaults()
	if c.internals.Platform != "linux" && c.internals.Platform != "darwin" {
		return nil, errors.New("SSH runtime requires a POSIX client")
	}
	if err := validateConfig(config); err != nil {
		return nil, err
	}
	c.lifetime, c.abort = context.WithCancelCause(context.Background())
	go func() {
		hello, err := c.start()
		c.hello, c.readyErr = hello, err
		close(c.readyDone)
		// Startup uses local I/O, local validation, and Error-valued RPC failures.
		if err != nil {
			c.fail(err)
		}
	}()
	return c, nil
}

func (c *SshConnection) defaults() {
	in := &c.internals
	if in.Platform == "" {
		in.Platform = runtime.GOOS
	}
	if in.MkdirTemp == nil {
		in.MkdirTemp = func() (string, error) { return os.MkdirTemp("/tmp", "dsh-ssh-") }
	}
	if in.RemoveAll == nil {
		in.RemoveAll = os.RemoveAll
	}
	if in.Spawn == nil {
		in.Spawn = spawnSSH
	}
	if in.Exec == nil {
		in.Exec = execSSH
	}
	if in.Dial == nil {
		in.Dial = func(ctx context.Context, path string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", path)
		}
	}
	if in.Authenticate == nil {
		in.Authenticate = AuthenticateStream
	}
}

// Ready blocks until the remote identity and helper digest are verified
// (DSH `ready`; callers must await this before launch).
func (c *SshConnection) Ready() (Hello, error) {
	<-c.readyDone
	return c.hello, c.readyErr
}

// PtcLaunch is the verified remote PTC launch configuration; script
// deployments require a verified bootstrap.
func (c *SshConnection) PtcLaunch() (PtcLaunch, error) {
	c.mu.Lock()
	remote := c.remote
	c.mu.Unlock()
	if remote == nil {
		return PtcLaunch{}, errors.New("SSH helper is not ready")
	}
	launch := c.config.Launch
	if launch.Kind == "executable" {
		return PtcLaunch{Kind: "embedded", Executable: remote.Executable}, nil
	}
	if launch.BootstrapPath == nil {
		return PtcLaunch{}, errors.New("SSH PTC requires a verified bootstrapPath and bootstrapHash")
	}
	return PtcLaunch{Kind: "node-script", Executable: remote.Executable, BootstrapPath: *launch.BootstrapPath}, nil
}

func (c *SshConnection) requestTimeout() time.Duration {
	return time.Duration(c.config.RequestTimeoutMs) * time.Millisecond
}

// Request sends a helper operation; cancellation never replays an
// ambiguous mutation. wait lets a process observation outlast the
// administrative deadline. The raw result is returned (see RequestAs).
func (c *SshConnection) Request(ctx context.Context, method string, params any, wait bool) (json.RawMessage, error) {
	if err := c.assertOpen(); err != nil {
		return nil, err
	}
	if _, err := c.Ready(); err != nil {
		return nil, err
	}
	if err := c.assertOpen(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.requestTimeout())
		defer cancel()
	}
	c.mu.Lock()
	rpc := c.rpc
	c.mu.Unlock()
	return rpc.Request(ctx, method, params)
}

// RequestAs is Request with response validation before returning
// provider-visible data.
func RequestAs[T any](ctx context.Context, c *SshConnection, method string, params any, schema Schema[T], wait bool) (T, error) {
	var zero T
	raw, err := c.Request(ctx, method, params, wait)
	if err != nil {
		return zero, err
	}
	return schema(raw)
}

func (c *SshConnection) assertOpen() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("SSH connection is closed")
	}
	return c.failure
}

func (c *SshConnection) controlPath() string { return filepath.Join(c.directory, "master") }

// operationTracker joins in-flight operations like a WaitGroup but, unlike
// sync.WaitGroup, allows new operations (e.g. forward cancellation started
// by a failing socket) to begin while Dispose is already waiting; Wait
// returns once the count reaches zero.
type operationTracker struct {
	mu    sync.Mutex
	count int
	idle  chan struct{}
}

func (o *operationTracker) Add(delta int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.count += delta
	if o.count == 0 && o.idle != nil {
		close(o.idle)
		o.idle = nil
	}
}

func (o *operationTracker) Done() { o.Add(-1) }

func (o *operationTracker) Wait() {
	o.mu.Lock()
	if o.count == 0 {
		o.mu.Unlock()
		return
	}
	if o.idle == nil {
		o.idle = make(chan struct{})
	}
	idle := o.idle
	o.mu.Unlock()
	<-idle
}

func (c *SshConnection) track(work func()) {
	c.operations.Add(1)
	go func() {
		defer c.operations.Done()
		work()
	}()
}

func (c *SshConnection) addSocket(conn net.Conn) {
	c.mu.Lock()
	c.sockets = append(c.sockets, conn)
	c.mu.Unlock()
}

func (c *SshConnection) removeSocket(conn net.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, socket := range c.sockets {
		if socket == conn {
			c.sockets = append(c.sockets[:i], c.sockets[i+1:]...)
			return
		}
	}
}

// streamConn is the authenticated stream; closing it closes the forwarded
// socket and cancels its forwarding.
type streamConn struct {
	net.Conn
	once    sync.Once
	onClose func()
}

func (s *streamConn) Close() error {
	err := s.Conn.Close()
	s.once.Do(s.onClose)
	return err
}

// CloseWrite half-closes an authenticated stream (Node `socket.end()`).
func (s *streamConn) CloseWrite() error {
	if half, ok := s.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return errors.New("stream does not support half-close")
}

var invalidStreamPath = regexp.MustCompile("[:\r\n\x00]")

// ConnectStream forwards one authenticated stream through an independent
// SSH channel. ctx cancels allocation and the resulting socket.
func (c *SshConnection) ConnectStream(ctx context.Context, endpoint SshStreamEndpoint) (net.Conn, error) {
	c.operations.Add(1)
	defer c.operations.Done()
	return c.establishStream(ctx, endpoint)
}

func (c *SshConnection) establishStream(ctx context.Context, endpoint SshStreamEndpoint) (net.Conn, error) {
	hello, err := c.Ready()
	if err != nil {
		return nil, err
	}
	if err := c.assertOpen(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	signal, cancelSignal := context.WithCancelCause(ctx)
	stopLifetime := context.AfterFunc(c.lifetime, func() { cancelSignal(context.Cause(c.lifetime)) })
	release := func() { stopLifetime(); cancelSignal(nil) }
	remote := endpoint.Path
	if !strings.HasPrefix(remote, hello.Root+"/") || invalidStreamPath.MatchString(remote) {
		release()
		return nil, errors.New("SSH helper returned an invalid stream path")
	}
	if signal.Err() != nil {
		release()
		return nil, context.Cause(signal)
	}
	c.mu.Lock()
	local := filepath.Join(c.directory, fmt.Sprintf("s%d", c.nextSocket))
	c.nextSocket++
	c.mu.Unlock()
	forward := local + ":" + remote
	cancelForward := func() {
		// An unavailable master already removed its forwarding listeners.
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if !closed {
			_ = c.controlCommand(nil, "-O", "cancel", "-L", forward)
		}
		_ = c.internals.RemoveAll(local)
	}
	if err := c.controlCommand(signal, "-O", "forward", "-o", "ExitOnForwardFailure=yes", "-L", forward); err != nil {
		cancelForward()
		release()
		return nil, err
	}
	if signal.Err() != nil {
		cancelForward()
		release()
		return nil, context.Cause(signal)
	}
	raw, err := c.internals.Dial(signal, local)
	if err != nil {
		cancelForward()
		release()
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		return nil, err
	}
	c.addSocket(raw)
	rawClosed := sync.OnceFunc(func() {
		_ = raw.Close()
		c.removeSocket(raw)
		c.track(cancelForward)
	})
	authenticated, err := c.internals.Authenticate(signal, raw, endpoint.Capability, int(c.config.RequestTimeoutMs))
	if err != nil {
		rawClosed()
		release()
		return nil, err
	}
	stream := &streamConn{Conn: authenticated}
	stream.onClose = func() {
		c.removeSocket(stream)
		rawClosed()
		release()
	}
	c.addSocket(stream)
	// The caller's signal still destroys the resulting socket.
	context.AfterFunc(signal, func() { _ = stream.Close() })
	return stream, nil
}

// Dispose tears down the helper's remote managed ranges before releasing
// the SSH master when reachable; it is idempotent.
func (c *SshConnection) Dispose() error {
	c.disposeOnce.Do(func() { c.disposeErr = c.disposeOnceImpl() })
	return c.disposeErr
}

func (c *SshConnection) disposeOnceImpl() (result error) {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.abort(errors.New("SSH connection is closing"))
	c.stopHeartbeat()
	defer func() {
		c.mu.Lock()
		rpc, child, directory := c.rpc, c.child, c.directory
		sockets := append([]net.Conn{}, c.sockets...)
		c.mu.Unlock()
		if rpc != nil {
			rpc.Close(nil)
		}
		// TLS wrappers release their reads before their underlying sockets close.
		for i := len(sockets) - 1; i >= 0; i-- {
			_ = sockets[i].Close()
		}
		if child != nil {
			child.Kill(syscall.SIGTERM)
			force := time.AfterFunc(c.requestTimeout(), func() { child.Kill(syscall.SIGKILL) })
			<-child.Closed()
			force.Stop()
		}
		c.operations.Wait()
		if directory != "" {
			if err := c.internals.RemoveAll(directory); err != nil && result == nil {
				result = err
			}
		}
	}()
	_, _ = c.Ready()
	c.mu.Lock()
	failure, rpc := c.failure, c.rpc
	c.mu.Unlock()
	if failure == nil && rpc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), c.requestTimeout())
		defer cancel()
		if _, err := Call(ctx, rpc, "close", map[string]any{}, Null); err != nil {
			return err
		}
	}
	return nil
}

// controlCommand runs `ssh -S <control> <args> <host>` bounded by the
// connection lifetime, the request deadline, and the optional ctx.
func (c *SshConnection) controlCommand(ctx context.Context, args ...string) error {
	combined, cancel := context.WithTimeout(c.lifetime, c.requestTimeout())
	defer cancel()
	if ctx != nil {
		stop := context.AfterFunc(ctx, func() { cancel() })
		defer stop()
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
	}
	if combined.Err() != nil {
		return context.Cause(combined)
	}
	argv := append(append([]string{"-S", c.controlPath()}, args...), c.config.Host)
	return c.internals.Exec(combined, argv, c.config.RequestTimeoutMs)
}

func (c *SshConnection) stopHeartbeat() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.heartbeat != nil {
		c.heartbeat.Stop()
		close(c.stopBeat)
		c.heartbeat = nil
	}
}

func (c *SshConnection) fail(err error) {
	c.mu.Lock()
	if c.failure != nil {
		c.mu.Unlock()
		return
	}
	c.failure = err
	rpc, child := c.rpc, c.child
	sockets := append([]net.Conn{}, c.sockets...)
	c.mu.Unlock()
	c.abort(err)
	c.stopHeartbeat()
	if rpc != nil {
		rpc.Close(err)
	}
	for i := len(sockets) - 1; i >= 0; i-- {
		_ = sockets[i].Close()
	}
	if child != nil {
		child.Kill(syscall.SIGTERM)
	}
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

func (c *SshConnection) start() (Hello, error) {
	directory, err := c.internals.MkdirTemp()
	if err != nil {
		return Hello{}, err
	}
	c.mu.Lock()
	c.directory = directory
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return Hello{}, errors.New("SSH connection closed before startup")
	}
	launch := c.config.Launch
	var command string
	var bootstrapPath, bootstrapHash *string
	switch launch.Kind {
	case "node-script":
		quoted := []string{shellQuote(launch.Node), shellQuote("--disable-sigusr1"), shellQuote(c.config.Helper)}
		command = strings.Join(quoted, " ")
		bootstrapPath, bootstrapHash = launch.BootstrapPath, launch.BootstrapHash
	default:
		command = "NODE_OPTIONS='--disable-sigusr1' " + shellQuote(c.config.Helper)
	}
	child, err := c.internals.Spawn([]string{
		"-T", "-M", "-S", c.controlPath(), "-o", "ControlPersist=no", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes", "-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes",
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", c.config.Host, command,
	})
	if err != nil {
		return Hello{}, err
	}
	rpc := NewSshRpcPeer(child.Stdout(), child.Stdin(), int(c.config.MaxFrameBytes), int(c.config.MaxPending), nil)
	c.mu.Lock()
	c.child, c.rpc = child, rpc
	c.mu.Unlock()
	go func() {
		select {
		case err := <-child.Errors():
			c.fail(err)
		case <-child.Closed():
			c.fail(errors.New("SSH helper disconnected; remote outcomes and cleanup are unknown"))
		}
	}()
	rpc.OnClosed(c.fail)
	params := map[string]any{"protocol": SSH_PROTOCOL_VERSION, "workspace": c.config.Workspace, "leaseMs": c.config.LeaseMs}
	if bootstrapPath != nil {
		params["bootstrapPath"] = *bootstrapPath
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.requestTimeout())
	hello, err := Call(ctx, rpc, "hello", params, ParseHello)
	cancel()
	if err != nil {
		return Hello{}, err
	}
	if hello.Hash != c.config.HelperHash {
		return Hello{}, errors.New("SSH helper digest differs from the configured artifact")
	}
	if hello.Kind != launch.Kind {
		return Hello{}, errors.New("SSH helper runtime differs from the configured launch kind")
	}
	expectedBootstrap := ""
	if bootstrapHash != nil {
		expectedBootstrap = *bootstrapHash
	}
	if hello.BootstrapHash != expectedBootstrap {
		return Hello{}, errors.New("SSH PTC bootstrap digest differs from the configured artifact")
	}
	c.mu.Lock()
	c.remote = &hello
	if c.failure == nil && !c.closed {
		c.heartbeat = time.NewTicker(time.Duration(int64(c.config.LeaseMs)/3) * time.Millisecond)
		c.stopBeat = make(chan struct{})
		go c.beat(rpc, c.heartbeat.C, c.stopBeat)
	}
	c.mu.Unlock()
	return hello, nil
}

func (c *SshConnection) beat(rpc *SshRpcPeer, ticks <-chan time.Time, stop <-chan struct{}) {
	var pending sync.Mutex
	for {
		select {
		case <-stop:
			return
		case <-ticks:
			if !pending.TryLock() {
				continue
			}
			go func() {
				defer pending.Unlock()
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(c.config.LeaseMs/2)*time.Millisecond)
				defer cancel()
				if _, err := Call(ctx, rpc, "heartbeat", map[string]any{}, Null); err != nil {
					c.fail(err)
				}
			}()
		}
	}
}

// sshChild is the real OpenSSH child process.
type sshChild struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	closed chan struct{}
}

func (s *sshChild) Stdin() io.WriteCloser   { return s.stdin }
func (s *sshChild) Stdout() io.ReadCloser   { return s.stdout }
func (s *sshChild) Errors() <-chan error    { return nil }
func (s *sshChild) Closed() <-chan struct{} { return s.closed }
func (s *sshChild) Kill(signal syscall.Signal) {
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(signal)
	}
}

func spawnSSH(args []string) (ChildProcess, error) {
	cmd := exec.Command("ssh", args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// SSH diagnostics can contain configured paths; operation errors remain structured.
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	child := &sshChild{cmd: cmd, stdin: stdin, stdout: stdout, closed: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(child.closed)
	}()
	return child, nil
}

// execSSH is Node `execFile('ssh', args, { signal, maxBuffer: 64 KiB })`
// with SIGKILL escalation after graceMs.
func execSSH(ctx context.Context, args []string, graceMs float64) error {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Duration(graceMs) * time.Millisecond
	var stderr bytes.Buffer
	cmd.Stdout = io.Discard
	cmd.Stderr = &limitedWriter{buffer: &stderr, limit: 64 * 1024}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return fmt.Errorf("Command failed: ssh %s\n%s", strings.Join(args, " "), stderr.String())
	}
	return nil
}

type limitedWriter struct {
	buffer *bytes.Buffer
	limit  int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if room := w.limit - w.buffer.Len(); room > 0 {
		w.buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// Plugin mounts SshConnection as `ctx.ssh` (DSH default export).
type Plugin struct {
	// Internals replaces the OpenSSH transport (Go-only test seam).
	Internals *Internals
	// Connection is the mounted connection after Activate.
	Connection *SshConnection
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "SshConnection" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin: it holds plugin readiness until the
// remote identity and helper digest are verified (DSH `Service.init`).
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if launch, ok := value.(map[string]any)["launch"].(map[string]any); ok {
		for key := range launch {
			if !containsString([]string{"kind", "node", "bootstrapPath", "bootstrapHash"}, key) {
				config.launchExtra = true
			}
		}
	}
	connection, err := NewSshConnection(config, p.Internals)
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = connection.Dispose() })}
	}); err != nil {
		_ = connection.Dispose()
		return err
	}
	if _, err := connection.Ready(); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, connection); err != nil {
		return err
	}
	p.Connection = connection
	return nil
}
