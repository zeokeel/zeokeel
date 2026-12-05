//go:build !windows

// Port of DSH packages/experimental/cua-windows/tests/native-runtime.spec.ts:
// real local pipes exercise Host ownership, Agent isolation, cancellation and
// startup admission. As in DSH off Windows, the helper's pipe is a
// Unix-domain socket served by the fixture; the WSL bridge is a fixture
// process copying its standard streams to that socket.

package cuawindows

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// frame is one request the fixture helper received.
type frame struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	Method     string         `json:"method"`
	RuntimeKey string         `json:"runtimeKey"`
	Config     map[string]any `json:"config"`
}

// fixtureOptions are DSH's FixtureOptions.
type fixtureOptions struct {
	transport         WindowsTransport
	bridgeExitJoined  *bool
	startupDiagnostic string
	startup           string // wrong-runtime | wrong-instance | extra | malformed | oversized | invalid-utf8 | exit | silent | stdout-error | stdout-close
	handshake         string // wrong-instance | wrong-pid | extra | malformed | oversized | silent | initial-result
	ignoreClose       bool
	eofOnClose        bool
	connectionCleanup chan struct{}
	ignoreParent      bool
	processCleanup    string // "" | "false" | "reject"
	cleanupGate       chan struct{}
	onSpawn           func()
	split             bool
}

// peer is one server-side helper connection (allowHalfOpen).
type peer struct {
	conn       *net.UnixConn
	mu         sync.Mutex
	readEnded  bool
	writeEnded bool
	closed     chan struct{}
	gen        *generation
}

func (p *peer) write(text string) { _, _ = p.conn.Write([]byte(text)) }

// end ends the writable side (DSH `socket.end()`).
func (p *peer) end() {
	p.mu.Lock()
	already := p.writeEnded
	p.writeEnded = true
	both := p.readEnded
	p.mu.Unlock()
	if !already {
		_ = p.conn.CloseWrite()
	}
	// Both directions ended: the socket closes.
	if both {
		p.destroy()
	}
}

func (p *peer) readEnd() {
	p.mu.Lock()
	p.readEnded = true
	p.mu.Unlock()
	// DSH: socket.on('end', () => socket.end())
	p.end()
}

func (p *peer) destroy() {
	p.mu.Lock()
	select {
	case <-p.closed:
		p.mu.Unlock()
		return
	default:
	}
	close(p.closed)
	p.mu.Unlock()
	_ = p.conn.Close()
	p.gen.mu.Lock()
	delete(p.gen.peers, p)
	p.gen.mu.Unlock()
}

// eofSignal closes reached when its reader returns EOF (DSH `once(stdout, 'end')`).
type eofSignal struct {
	io.ReadCloser
	once    sync.Once
	reached chan struct{}
}

func (r *eofSignal) Read(buffer []byte) (int, error) {
	count, err := r.ReadCloser.Read(buffer)
	if errors.Is(err, io.EOF) {
		r.once.Do(func() { close(r.reached) })
	}
	return count, err
}

// generation is one fixture helper process.
type generation struct {
	options  *fixtureOptions
	endpoint string
	pid      int
	handle   *fakeHandle
	stdout   *io.PipeWriter
	eof      *eofSignal
	listener *net.UnixListener
	ready    chan struct{}

	mu             sync.Mutex
	peers          map[*peer]struct{}
	received       []frame
	diagnostic     string
	nextConnection int
	stopOnce       sync.Once
	stopped        chan struct{}
}

func (g *generation) frames() []frame {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]frame(nil), g.received...)
}

func (g *generation) peerList() []*peer {
	g.mu.Lock()
	defer g.mu.Unlock()
	list := make([]*peer, 0, len(g.peers))
	for p := range g.peers {
		list = append(list, p)
	}
	return list
}

func (g *generation) peerCount() int { return len(g.peerList()) }

// methods lists the received desktop requests.
func (g *generation) methods() []string {
	var methods []string
	for _, f := range g.frames() {
		if f.Method != "" {
			methods = append(methods, f.Method)
		}
	}
	return methods
}

// stop is the fixture helper's orderly exit.
func (g *generation) stop() {
	g.stopOnce.Do(func() {
		go func() {
			defer close(g.stopped)
			<-g.ready
			for _, p := range g.peerList() {
				p.destroy()
			}
			_ = g.listener.Close()
			_ = g.stdout.Close()
			if g.options.startup == "exit" {
				select {
				case <-g.eof.reached:
				case <-time.After(5 * time.Second):
				}
			}
			g.mu.Lock()
			g.diagnostic = g.options.startupDiagnostic
			g.mu.Unlock()
			code := 0
			if g.options.startup == "exit" {
				code = 1
			}
			g.handle.resolve(exit(code), "")
		}()
	})
	<-g.stopped
}

// exitNow settles the process with its pipe still open.
func (g *generation) exitNow() { g.handle.resolve(exit(1), "") }

func (g *generation) serve(p *peer, instanceID, runtimeKey string) {
	options := g.options
	g.mu.Lock()
	g.nextConnection++
	connection := g.nextConnection
	g.mu.Unlock()
	reply := func(value any) {
		encoded, _ := json.Marshal(value)
		p.write(string(encoded) + "\n")
	}
	reader := bufio.NewReader(p.conn)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				p.readEnd()
			} else {
				p.destroy()
			}
			return
		}
		var received frame
		if err := json.Unmarshal(line, &received); err != nil {
			continue
		}
		g.mu.Lock()
		g.received = append(g.received, received)
		g.mu.Unlock()
		switch {
		case received.Type == "hello":
			if options.handshake == "silent" {
				continue
			}
			response := map[string]any{"type": "ready", "protocol": 1, "runtimeKey": runtimeKey, "instanceId": instanceID, "pid": g.pid}
			if options.handshake == "wrong-instance" {
				response["instanceId"] = "other"
			}
			if options.handshake == "wrong-pid" {
				response["pid"] = g.pid + 1
			}
			if options.handshake == "extra" {
				response["extra"] = true
			}
			encoded, _ := json.Marshal(response)
			text := string(encoded) + "\n"
			switch options.handshake {
			case "malformed":
				text = "{bad}\n"
			case "oversized":
				text = strings.Repeat("x", 8193)
			}
			if options.split {
				p.write(text[:4])
				time.Sleep(5 * time.Millisecond)
				p.write(text[4:])
			} else if options.handshake == "initial-result" {
				p.write(text + `{"id":"early","result":true}` + "\n")
			} else {
				p.write(text)
			}
		case received.Type == "close":
			if options.ignoreClose {
				continue
			}
			go func() {
				if options.connectionCleanup != nil {
					<-options.connectionCleanup
				}
				if !options.eofOnClose {
					if options.split {
						p.write(`{"type":`)
						time.Sleep(5 * time.Millisecond)
						p.write(`"closed"}` + "\n")
					} else {
						p.write(`{"type":"closed"}` + "\n")
					}
				}
				p.end()
			}()
		case received.Type == "cancel":
			reply(map[string]any{"id": received.ID, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "Cancelled"}})
		case received.Method != "hold":
			reply(map[string]any{"id": received.ID, "result": map[string]any{"connection": connection, "pid": g.pid, "method": received.Method}})
		}
	}
}

// runtimeFixture is DSH's `fixture(options)`.
type runtimeFixture struct {
	t       *testing.T
	options *fixtureOptions
	config  cua.NativeClientConfig
	runtime *WindowsNativeRuntime

	mu          sync.Mutex
	generations []*generation
	spawns      []subprocess.SpawnSpec
	spawnHook   func(subprocess.SpawnSpec) (subprocess.Handle, error)
	clients     []*cua.NativeClient
}

func (f *runtimeFixture) generation(index int) *generation {
	f.mu.Lock()
	defer f.mu.Unlock()
	if index >= len(f.generations) {
		return nil
	}
	return f.generations[index]
}

func (f *runtimeFixture) spawned(flag string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, spec := range f.spawns {
		if flag == "" || slices.Contains(spec.Argv, flag) {
			count++
		}
	}
	return count
}

// endpointFor is a short local socket path (Unix-domain paths are limited
// to ~100 bytes; Linux uses the abstract namespace).
func endpointFor(t *testing.T) string {
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	if runtime.GOOS == "linux" {
		return "@cua-test-" + hex.EncodeToString(id)
	}
	directory, err := os.MkdirTemp("/tmp", "cuaw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	return filepath.Join(directory, "s")
}

func newRuntimeFixture(t *testing.T, options *fixtureOptions) *runtimeFixture {
	t.Helper()
	directory := t.TempDir()
	helperPath := filepath.Join(directory, "helper.exe")
	if err := os.WriteFile(helperPath, []byte("Windows helper identity fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &runtimeFixture{t: t, options: options}
	f.config = cua.NativeClientConfig{HelperPath: helperPath, Cwd: directory, TimeoutMs: 30000, ConnectTimeoutMs: 5000,
		ScreenshotTimeoutMs: 5000, AxTimeoutMs: 3000, MaxRequestBytes: 1048576, MaxResponseBytes: 1048576,
		GraceMs: 3000, TextEventIntervalMs: 0, MaxClickHoldMs: 10000}
	spawner := spawnFunc(func(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
		f.mu.Lock()
		f.spawns = append(f.spawns, spec)
		hook := f.spawnHook
		f.spawnHook = nil
		f.mu.Unlock()
		if hook != nil {
			return hook(spec)
		}
		if slices.Contains(spec.Argv, "--bridge") {
			return f.bridge()
		}
		return f.helper(spec)
	})
	transport := options.transport
	if transport == "" {
		transport = TransportPipe
	}
	f.runtime = NewWindowsNativeRuntime(spawner, 25, 750, transport)
	t.Cleanup(func() {
		f.mu.Lock()
		clients := append([]*cua.NativeClient(nil), f.clients...)
		f.mu.Unlock()
		for _, client := range clients {
			_ = client.Dispose()
		}
		_ = f.runtime.Dispose()
		f.mu.Lock()
		generations := append([]*generation(nil), f.generations...)
		f.mu.Unlock()
		for _, g := range generations {
			g.stop()
		}
	})
	return f
}

// argument reads the value after flag.
func argument(argv []string, flag string) string {
	index := slices.Index(argv, flag)
	return argv[index+1]
}

func (f *runtimeFixture) helper(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	options := f.options
	instanceID, runtimeKey := argument(spec.Argv, "--instance-id"), argument(spec.Argv, "--runtime-key")
	endpoint := endpointFor(f.t)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: endpoint, Net: "unix"})
	if err != nil {
		return nil, err
	}
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	f.mu.Lock()
	g := &generation{options: options, endpoint: endpoint, pid: 100 + len(f.generations), handle: newFakeHandle(),
		stdout: stdoutWriter, eof: &eofSignal{ReadCloser: stdoutReader, reached: make(chan struct{})},
		listener: listener, ready: make(chan struct{}), peers: map[*peer]struct{}{}, stopped: make(chan struct{})}
	f.generations = append(f.generations, g)
	f.mu.Unlock()
	handle := g.handle
	handle.stdin, handle.stdout = stdinWriter, g.eof
	handle.collected = subprocess.CollectedOutputs{Stderr: textOutput{func() string {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.diagnostic
	}}}
	handle.onTerminate = func() { go g.stop() }
	handle.waitForExit = func() (bool, error) {
		<-handle.settled
		if options.cleanupGate != nil {
			<-options.cleanupGate
		}
		if options.processCleanup == "reject" {
			return false, errors.New("cleanup failed")
		}
		return options.processCleanup != "false", nil
	}
	// The parent closing standard input asks the helper to stop.
	go func() {
		_, _ = io.Copy(io.Discard, stdinReader)
		if !options.ignoreParent {
			go g.stop()
		}
	}()
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			p := &peer{conn: conn, closed: make(chan struct{}), gen: g}
			g.mu.Lock()
			g.peers[p] = struct{}{}
			g.mu.Unlock()
			go g.serve(p, instanceID, runtimeKey)
		}
	}()
	close(g.ready)
	go func() {
		switch options.startup {
		case "silent":
			return
		case "stdout-error":
			_ = stdoutWriter.CloseWithError(errors.New("readiness IO failure"))
			return
		case "stdout-close":
			_ = stdoutWriter.Close()
			return
		case "exit":
			g.stop()
			return
		}
		response := map[string]any{"type": "ready", "protocol": 1, "endpoint": endpoint, "pid": g.pid,
			"runtimeKey": runtimeKey, "instanceId": instanceID, "launcherId": instanceID}
		if options.startup == "wrong-runtime" {
			response["runtimeKey"] = "other"
		}
		if options.startup == "wrong-instance" {
			response["launcherId"] = "other"
		}
		encoded, _ := json.Marshal(response)
		text := string(encoded) + "\n"
		switch options.startup {
		case "malformed":
			text = "{bad}\n"
		case "oversized":
			text = strings.Repeat("x", 8193)
		case "extra":
			text += "extra"
		}
		switch {
		case options.startup == "invalid-utf8":
			_, _ = stdoutWriter.Write([]byte{255, 10})
		case options.split:
			_, _ = stdoutWriter.Write([]byte(text[:5]))
			_, _ = stdoutWriter.Write([]byte(text[5:]))
		default:
			_, _ = stdoutWriter.Write([]byte(text))
		}
	}()
	if options.onSpawn != nil {
		options.onSpawn()
	}
	return handle, nil
}

// bridge is the WSL bridge process: its standard streams are piped to the
// current generation's socket.
func (f *runtimeFixture) bridge() (subprocess.Handle, error) {
	f.mu.Lock()
	g := f.generations[len(f.generations)-1]
	f.mu.Unlock()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: g.endpoint, Net: "unix"})
	if err != nil {
		return nil, err
	}
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	handle := newFakeHandle()
	handle.stdin, handle.stdout = stdinWriter, stdoutReader
	go func() {
		_, _ = io.Copy(conn, stdinReader)
		_ = conn.CloseWrite()
	}()
	go func() {
		_, err := io.Copy(stdoutWriter, conn)
		_ = stdoutWriter.CloseWithError(err)
		_ = conn.Close()
		handle.resolve(exit(0), "")
	}()
	handle.onTerminate = func() { _ = conn.Close() }
	joined := true
	if f.options.bridgeExitJoined != nil {
		joined = *f.options.bridgeExitJoined
	}
	handle.waitForExit = func() (bool, error) {
		<-handle.settled
		return joined, nil
	}
	return handle, nil
}

// client is DSH's `client(maxDiffNotifications?)`.
func (f *runtimeFixture) client(maxDiffNotifications *float64) *cua.NativeClient {
	f.t.Helper()
	client, err := cua.NewNativeClient(cordis.Context{}, f.config, func(_ cordis.Context, native cua.NativeClientConfig) (cua.NativeChannel, error) {
		return f.runtime.ConnectWindows(WindowsClientConfig{NativeClientConfig: native, MaxDiffNotifications: maxDiffNotifications})
	}, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.clients = append(f.clients, client)
	f.mu.Unlock()
	return client
}

// connect is DSH's `f.runtime.connect(f.config)`.
func (f *runtimeFixture) connect() *windowsChannel {
	f.t.Helper()
	channel, err := f.runtime.Connect(f.config)
	if err != nil {
		f.t.Fatal(err)
	}
	return channel.(*windowsChannel)
}

// result is a decoded fixture reply.
type result struct {
	Connection int    `json:"connection"`
	Pid        int    `json:"pid"`
	Method     string `json:"method"`
}

func request(t *testing.T, client *cua.NativeClient, signal context.Context, method string) (result, error) {
	t.Helper()
	raw, err := client.Request(signal, method, map[string]any{}, "")
	if err != nil {
		return result{}, err
	}
	var decoded result
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("%s result %s: %v", method, raw, err)
	}
	return decoded, nil
}

func mustRequest(t *testing.T, client *cua.NativeClient, method string) result {
	t.Helper()
	value, err := request(t, client, context.Background(), method)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return value
}

func float(value float64) *float64 { return &value }

// readOnce reads the next chunk of a channel's output.
func readOnce(channel *windowsChannel) <-chan string {
	data := make(chan string, 1)
	go func() {
		buffer := make([]byte, 64*1024)
		count, _ := channel.Stdout().Read(buffer)
		data <- string(buffer[:count])
	}()
	return data
}

// write writes to a channel's input and delivers the result.
func write(channel *windowsChannel, text string) <-chan error {
	return async(func() error {
		_, err := channel.Stdin().Write([]byte(text))
		return err
	})
}

func expectError(t *testing.T, err error, substring string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), substring) {
		t.Fatalf("err = %v, want %q", err, substring)
	}
}

func TestSharesOneHostHelperWhileClosingOnlyTheSelectedAgentConnection(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{split: true})
	a := f.client(float(7))
	if got := mustRequest(t, a, "one"); got.Connection != 1 || got.Pid != 100 {
		t.Fatalf("a = %+v", got)
	}
	b := f.client(nil)
	if got := mustRequest(t, b, "two"); got.Connection != 2 || got.Pid != 100 {
		t.Fatalf("b = %+v", got)
	}
	if f.spawned("") != 1 {
		t.Fatalf("spawns = %d", f.spawned(""))
	}
	received := f.generation(0).frames()
	if received[0].Config["pollIntervalMs"] != 25.0 || received[0].Config["launchWaitMs"] != 750.0 {
		t.Fatalf("hello config = %v", received[0].Config)
	}
	var hellos []frame
	for _, f := range received {
		if f.Type == "hello" {
			hellos = append(hellos, f)
		}
	}
	if hellos[0].Config["maxDiffNotifications"] != 7.0 {
		t.Fatalf("first hello = %v", hellos[0].Config)
	}
	if _, ok := hellos[1].Config["maxDiffNotifications"]; ok {
		t.Fatalf("second hello = %v", hellos[1].Config)
	}
	if err := a.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := mustRequest(t, b, "after-close"); got.Connection != 2 {
		t.Fatalf("b after a closed = %+v", got)
	}
	if err := b.Dispose(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "peers closed", func() bool { return f.generation(0).peerCount() == 0 })
	if err := f.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runtime.Connect(f.config); err == nil || !strings.Contains(err.Error(), "disposed") {
		t.Fatalf("connect after dispose = %v", err)
	}
}

func TestCancelsARequestWithoutReplacingTheConnectionOrReplayingInput(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	client := f.client(nil)
	signal, cancel := context.WithCancel(context.Background())
	pending := async(func() error { _, err := request(t, client, signal, "hold"); return err })
	eventually(t, "hold received", func() bool {
		g := f.generation(0)
		return g != nil && slices.Contains(g.methods(), "hold")
	})
	cancel()
	expectError(t, await(t, "hold", pending), "cancelled")
	if client.Disposed() {
		t.Fatal("the client was disposed")
	}
	if got := mustRequest(t, client, "next"); got.Connection != 1 {
		t.Fatalf("next = %+v", got)
	}
	holds := 0
	for _, method := range f.generation(0).methods() {
		if method == "hold" {
			holds++
		}
	}
	if holds != 1 {
		t.Fatalf("holds = %d", holds)
	}
}

func TestStartsAFreshHelperAfterProcessLossAndMakesTheOldClientUnusable(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	first := f.client(nil)
	mustRequest(t, first, "first")
	f.generation(0).stop()
	eventually(t, "first disposed", first.Disposed)
	expectError(t, first.Dispose(), "cleanup acknowledgement")
	next := f.client(nil)
	if got := mustRequest(t, next, "fresh"); got.Pid != 101 || got.Connection != 1 {
		t.Fatalf("fresh = %+v", got)
	}
	if f.spawned("") != 2 {
		t.Fatalf("spawns = %d", f.spawned(""))
	}
}

func TestRejectsStartupBeforeSendingAnyDesktopRequest(t *testing.T) {
	for _, startup := range []string{"wrong-runtime", "wrong-instance", "extra", "malformed", "oversized", "invalid-utf8", "exit"} {
		t.Run(startup, func(t *testing.T) {
			f := newRuntimeFixture(t, &fixtureOptions{startup: startup})
			if _, err := request(t, f.client(nil), context.Background(), "input"); err == nil {
				t.Fatal("the request was admitted")
			}
			if methods := f.generation(0).methods(); len(methods) != 0 {
				t.Fatalf("methods = %v", methods)
			}
		})
	}
}

func TestIgnoresUnusedHandshakeMetadata(t *testing.T) {
	for _, handshake := range []string{"wrong-pid", "extra"} {
		t.Run(handshake, func(t *testing.T) {
			f := newRuntimeFixture(t, &fixtureOptions{handshake: handshake})
			if got := mustRequest(t, f.client(nil), "input"); got.Connection != 1 {
				t.Fatalf("input = %+v", got)
			}
		})
	}
}

func TestRejectsAnAgentHandshakeBeforeDispatch(t *testing.T) {
	for _, handshake := range []string{"wrong-instance", "malformed", "oversized"} {
		t.Run(handshake, func(t *testing.T) {
			f := newRuntimeFixture(t, &fixtureOptions{handshake: handshake})
			if _, err := request(t, f.client(nil), context.Background(), "input"); err == nil {
				t.Fatal("the request was admitted")
			}
			if methods := f.generation(0).methods(); len(methods) != 0 {
				t.Fatalf("methods = %v", methods)
			}
		})
	}
}

func TestReportsTheHelperExitDiagnosticWhenStdoutEndsBeforeProcessSettlement(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{startup: "exit", startupDiagnostic: "Application-control policy refused the executable"})
	_, err := request(t, f.client(nil), context.Background(), "getCapabilities")
	var native *cua.NativeError
	if !errors.As(err, &native) || native.Code != "NATIVE_EXITED" {
		t.Fatalf("err = %#v", err)
	}
	expectError(t, err, "Application-control policy refused the executable")
	expectError(t, err, "Windows helper exited before readiness (1): Application-control policy refused the executable. "+
		"Check Windows application-control policy and helper signing.")
	if received := f.generation(0).frames(); len(received) != 0 {
		t.Fatalf("received = %v", received)
	}
	if err := f.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestJoinsAConnectionClosedBeforeHelperReadiness(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	client := f.client(nil)
	if err := client.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !client.Disposed() {
		t.Fatal("the client is not disposed")
	}
	if err := f.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestSettlesAQueuedWriteWhenItsConnectionIsClosedBeforeReadiness(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	channel := f.connect()
	written := write(channel, "input\n")
	channel.Close()
	if err := await(t, "write", written); err == nil {
		t.Fatal("the queued write succeeded")
	}
	if err := channel.WaitForClose(); err != nil {
		t.Fatal(err)
	}
}

func TestEndsTheNativeConnectionWhenItsWritableStreamIsFinalized(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	channel := f.connect()
	if closer, ok := channel.Stdin().(io.Closer); !ok {
		t.Fatal("stdin cannot be ended")
	} else if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	<-channel.Done()
	if err := channel.Err(); err != nil {
		t.Fatal(err)
	}
	if err := channel.WaitForClose(); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsUnsolicitedProcessOutputAndClosesTheAdmittedAgent(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	client := f.client(nil)
	mustRequest(t, client, "ready")
	_, _ = f.generation(0).stdout.Write([]byte("unexpected\n"))
	eventually(t, "client disposed", client.Disposed)
	expectError(t, client.Dispose(), "cleanup acknowledgement")
}

func TestClosesAllActiveAgentConnectionsWhenTheHostUnloads(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	client := f.client(nil)
	mustRequest(t, client, "ready")
	if err := f.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "client disposed", client.Disposed)
}

func TestSettlesProcessStartupAndJoinsCleanup(t *testing.T) {
	for _, startup := range []string{"silent", "stdout-error", "stdout-close"} {
		t.Run(startup, func(t *testing.T) {
			f := newRuntimeFixture(t, &fixtureOptions{startup: startup})
			f.config.ConnectTimeoutMs = 100
			if _, err := request(t, f.client(nil), context.Background(), "input"); err == nil {
				t.Fatal("the request was admitted")
			}
			_ = f.runtime.Dispose()
			if received := f.generation(0).frames(); len(received) != 0 {
				t.Fatalf("received = %v", received)
			}
		})
	}
}

func TestBoundsASilentAgentHandshakeWithoutSendingDesktopInput(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{handshake: "silent"})
	f.config.ConnectTimeoutMs = 100
	_, err := request(t, f.client(nil), context.Background(), "input")
	expectError(t, err, "Windows native connection exceeded connectTimeoutMs")
	var types []string
	for _, received := range f.generation(0).frames() {
		types = append(types, received.Type)
	}
	if !slices.Equal(types, []string{"hello"}) {
		t.Fatalf("frames = %v", types)
	}
}

func TestPreservesBytesAfterPipeReadinessForTheRequestParser(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{handshake: "initial-result"})
	channel := f.connect()
	if data := await(t, "data", readOnce(channel)); !strings.Contains(data, `"id":"early"`) {
		t.Fatalf("data = %q", data)
	}
	channel.Close()
	if err := channel.WaitForClose(); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsAConnectionCleanupDeadlineAndStopsTheHostProcess(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{ignoreClose: true, ignoreParent: true})
	f.config.GraceMs = 100
	channel := f.connect()
	response := readOnce(channel)
	written := write(channel, `{"id":"one","method":"probe"}`+"\n")
	await(t, "response", response)
	if err := await(t, "write", written); err != nil {
		t.Fatal(err)
	}
	expectError(t, f.runtime.Dispose(), "cleanup failed")
	<-channel.Done()
	expectError(t, channel.Err(), "cleanup")
	expectError(t, channel.WaitForClose(), "cleanup acknowledgement")
}

func TestReportsUnsuccessfulProcessRangeCleanup(t *testing.T) {
	for _, processCleanup := range []string{"false", "reject"} {
		t.Run(processCleanup, func(t *testing.T) {
			f := newRuntimeFixture(t, &fixtureOptions{processCleanup: processCleanup})
			mustRequest(t, f.client(nil), "one")
			expectError(t, f.runtime.Dispose(), "cleanup failed")
		})
	}
}

func TestRefusesWritesAfterAReadyConnectionStartsClosing(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	channel := f.connect()
	response := readOnce(channel)
	write(channel, `{"id":"one","method":"probe"}`+"\n")
	await(t, "response", response)
	channel.Close()
	expectError(t, await(t, "late write", write(channel, "late\n")), "closing")
	if err := channel.WaitForClose(); err != nil {
		t.Fatal(err)
	}
}

func TestJoinsShutdownRequestedSynchronouslyWhileTheSubprocessIsBeingAcquired(t *testing.T) {
	options := &fixtureOptions{}
	f := newRuntimeFixture(t, options)
	var closing <-chan error
	// DSH's dispose() closes every channel synchronously before it awaits;
	// the spawn returns only after that first step.
	options.onSpawn = func() {
		closing = async(f.runtime.Dispose)
		eventually(t, "channels closing", func() bool {
			r := f.runtime
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.disposal == nil {
				return false
			}
			for channel := range r.channels {
				if !channel.isClosing() {
					return false
				}
			}
			return true
		})
	}
	if _, err := request(t, f.client(nil), context.Background(), "input"); err == nil {
		t.Fatal("the request was admitted")
	}
	await(t, "dispose", closing)
}

func TestReportsAnUntypedSubprocessRejectionAsARequestFailure(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	f.spawnHook = func(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, errors.New("subprocess failure") }
	channel := f.connect()
	<-channel.Done()
	expectError(t, channel.Err(), "subprocess failure")
	if err := channel.WaitForClose(); err != nil {
		t.Fatal(err)
	}
}

func TestForcesAHelperThatIgnoresParentClosureToStopAfterMalformedReadiness(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{startup: "malformed", ignoreParent: true})
	f.config.GraceMs = 100
	if _, err := request(t, f.client(nil), context.Background(), "input"); err == nil {
		t.Fatal("the request was admitted")
	}
	_ = f.runtime.Dispose()
	if f.generation(0).handle.terminated.Load() == 0 {
		t.Fatal("the helper was not terminated")
	}
}

func TestContainsACleanupFailureAfterUnsolicitedProcessOutput(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{processCleanup: "reject"})
	client := f.client(nil)
	mustRequest(t, client, "ready")
	_, _ = f.generation(0).stdout.Write([]byte("unexpected\n"))
	eventually(t, "client disposed", client.Disposed)
	expectError(t, f.runtime.Dispose(), "cleanup failed")
}

func TestDoesNotRestartAStoppedHelperWhileTheHostIsUnloading(t *testing.T) {
	release := make(chan struct{})
	var released atomic.Bool
	t.Cleanup(func() {
		if released.CompareAndSwap(false, true) {
			close(release)
		}
	})
	f := newRuntimeFixture(t, &fixtureOptions{cleanupGate: release})
	mustRequest(t, f.client(nil), "ready")
	f.generation(0).stop()
	eventually(t, "stdout ended", func() bool {
		select {
		case <-f.generation(0).eof.reached:
			// DSH's poll runs after the exit continuation marked the
			// lease ended; wait for the same observation.
			f.runtime.mu.Lock()
			defer f.runtime.mu.Unlock()
			return f.runtime.helper.ended()
		default:
			return false
		}
	})
	channel := f.connect()
	closing := async(f.runtime.Dispose)
	// DSH's dispose() marks the runtime disposed synchronously.
	eventually(t, "disposal started", func() bool {
		f.runtime.mu.Lock()
		defer f.runtime.mu.Unlock()
		return f.runtime.disposal != nil
	})
	released.Store(true)
	close(release)
	<-channel.Done()
	if err := channel.Err(); err != nil {
		t.Fatalf("channel = %v", err)
	}
	await(t, "dispose", closing)
	if f.spawned("") != 1 {
		t.Fatalf("spawns = %d", f.spawned(""))
	}
}

func TestWaitsForTheNativeCleanupFrameEvenAfterAnOperationHasCompleted(t *testing.T) {
	release := make(chan struct{})
	f := newRuntimeFixture(t, &fixtureOptions{connectionCleanup: release})
	client := f.client(nil)
	mustRequest(t, client, "one")
	var settled atomic.Bool
	closing := async(func() error {
		defer settled.Store(true)
		return client.Dispose()
	})
	eventually(t, "close frame", func() bool {
		return slices.ContainsFunc(f.generation(0).frames(), func(f frame) bool { return f.Type == "close" })
	})
	time.Sleep(20 * time.Millisecond)
	if settled.Load() {
		close(release)
		t.Fatal("disposal settled before the cleanup frame")
	}
	close(release)
	if err := await(t, "dispose", closing); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesEOFAsEvidenceThatNativeConnectionCleanupCompleted(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{eofOnClose: true})
	client := f.client(nil)
	mustRequest(t, client, "one")
	expectError(t, client.Dispose(), "cleanup acknowledgement")
}

func TestRejectsAnUnsolicitedCleanupFrameWhileAnAgentIsStillActive(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	client := f.client(nil)
	mustRequest(t, client, "one")
	for _, p := range f.generation(0).peerList() {
		p.write(`{"type":"closed"}` + "\n")
	}
	eventually(t, "client disposed", client.Disposed)
	expectError(t, client.Dispose(), "cleanup acknowledgement")
}

func TestRecognizesFragmentedCleanupControlsWithoutBufferingOperationPayloads(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{ignoreClose: true})
	channel := f.connect()
	ready := readOnce(channel)
	write(channel, `{"id":"one","method":"probe"}`+"\n")
	await(t, "ready", ready)
	p := f.generation(0).peerList()[0]
	send := func(part string) {
		received := readOnce(channel)
		p.write(part)
		if got := await(t, "part", received); got != part {
			t.Fatalf("forwarded %q, want %q", got, part)
		}
	}
	send(`{"id":`)
	send(`"two","result":"a long `)
	send(`fragmented operation payload`)
	send(`"}` + "\n")
	channel.Close()
	p.write(`{"type":`)
	time.Sleep(5 * time.Millisecond)
	p.write(`"closed"}` + "\n")
	p.end()
	if err := channel.WaitForClose(); err != nil {
		t.Fatal(err)
	}
}

func TestJoinsWSLBridgeEOFAfterCleanupWhileKeepingOtherAgentsUsable(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{transport: TransportStdio, split: true})
	a, b := f.client(nil), f.client(nil)
	// The two bridges connect concurrently, so the helper may accept either
	// first (DSH's single event loop orders them); each keeps its own pipe.
	first, second := mustRequest(t, a, "first"), mustRequest(t, b, "second")
	if first.Connection+second.Connection != 3 || first.Connection == second.Connection {
		t.Fatalf("a = %+v, b = %+v", first, second)
	}
	if f.spawned("--serve") != 1 || f.spawned("--bridge") != 2 {
		t.Fatalf("serve %d, bridge %d", f.spawned("--serve"), f.spawned("--bridge"))
	}
	if err := a.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := mustRequest(t, b, "still-open"); got.Connection != second.Connection {
		t.Fatalf("b = %+v", got)
	}
	if err := b.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := f.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	// The fixture helper drops a peer on its own goroutine once it reads the
	// bridge's EOF, which can land just after Dispose returns.
	deadline := time.Now().Add(5 * time.Second)
	for f.generation(0).peerCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("peers = %d", f.generation(0).peerCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestForwardsCancellationOverWSLWithoutReplayingTheRequest(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{transport: TransportStdio})
	client := f.client(nil)
	signal, cancel := context.WithCancel(context.Background())
	pending := async(func() error { _, err := request(t, client, signal, "hold"); return err })
	eventually(t, "hold received", func() bool {
		g := f.generation(0)
		return g != nil && slices.Contains(g.methods(), "hold")
	})
	cancel()
	expectError(t, await(t, "hold", pending), "cancelled")
	if got := mustRequest(t, client, "next"); got.Connection != 1 {
		t.Fatalf("next = %+v", got)
	}
	holds := 0
	for _, method := range f.generation(0).methods() {
		if method == "hold" {
			holds++
		}
	}
	if holds != 1 {
		t.Fatalf("holds = %d", holds)
	}
}

func TestRejectsWSLEOFWithoutADesktopCleanupAcknowledgement(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{transport: TransportStdio, eofOnClose: true})
	client := f.client(nil)
	mustRequest(t, client, "ready")
	expectError(t, client.Dispose(), "cleanup acknowledgement")
}

func TestClosesAConnectedAgentWhenTheHelperExitsWithItsPipeStillOpen(t *testing.T) {
	f := newRuntimeFixture(t, &fixtureOptions{})
	client := f.client(nil)
	mustRequest(t, client, "first")
	f.generation(0).exitNow()
	eventually(t, "client disposed", client.Disposed)
	expectError(t, client.Dispose(), "cleanup acknowledgement")
}

func TestReportsAnUnjoinedWSLBridgeAfterNativeCleanupWasAcknowledged(t *testing.T) {
	joined := false
	f := newRuntimeFixture(t, &fixtureOptions{transport: TransportStdio, bridgeExitJoined: &joined})
	client := f.client(nil)
	mustRequest(t, client, "first")
	expectError(t, client.Dispose(), "Windows bridge process did not exit")
}

// Go-only: the exception log tail is appended once with DSH's 64 KiB bound
// and partial-character skip.
func TestAppendsTheWindowsExceptionLogTailOnce(t *testing.T) {
	directory := t.TempDir()
	logPath := filepath.Join(directory, "dsh-cua-windows.log")
	content := strings.Repeat("é", 40*1024) + "z" // the cut falls inside a character
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	err := withWindowsLog(cua.NewNativeError("NATIVE_EOF", "Windows pipe closed", nil), logPath)
	text := err.Error()
	prefix := "NATIVE_EOF: Windows pipe closed\nWindows CUA exception log (" + logPath + "):\n[Earlier log content omitted; showing the tail.]\n"
	if !strings.HasPrefix(text, prefix) {
		t.Fatalf("text = %.200q", text)
	}
	tail := strings.TrimPrefix(text, prefix)
	if len(tail) != 64*1024-1 || !strings.HasPrefix(tail, "é") {
		t.Fatalf("tail length %d", len(tail))
	}
	if again := withWindowsLog(err, logPath); again.Error() != text {
		t.Fatal("the log was appended twice")
	}
	missing := withWindowsLog(errors.New("socket hang up"), filepath.Join(directory, "absent.log"))
	if want := "NATIVE_IO: socket hang up\nWindows CUA exception log (" + filepath.Join(directory, "absent.log") +
		"):\nCould not read the exception log: ENOENT: no such file or directory, open '" + filepath.Join(directory, "absent.log") + "'"; missing.Error() != want {
		t.Fatalf("missing = %q", missing.Error())
	}
}
