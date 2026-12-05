//go:build unix

// Port of DSH packages/experimental/cua-macos/tests/shared-native.spec.ts:
// real Unix sockets exercise connection isolation and native startup
// ownership. DSH mocks `node:fs/promises` and `node:path` to move
// `/tmp/dsh-cua-<uid>` into the test directory; Go passes the directory, the
// owner uid, the launcher spawn and (for injected socket faults) the dialer
// through the channel's unexported options.

package cuamacos

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type peerReady func(conn net.Conn, ready []byte)

type nativeOptions struct {
	ready            peerReady
	close            func(conn net.Conn)
	root             string // "", missing, symlink, file, public, foreign
	launch           func() *fakeHandle
	connectTimeoutMs float64
	graceMs          float64
	noListen         bool
	dial             func(ctx context.Context, path string) (net.Conn, error)
}

type nativeFixture struct {
	t          *testing.T
	options    nativeOptions
	root       string
	directory  string
	uid        int
	helperPath string
	runtimeKey string
	socketPath string
	config     cua.NativeClientConfig
	listener   net.Listener
	spawned    chan struct{}
	spawnOnce  sync.Once
	handlers   sync.WaitGroup

	mu         sync.Mutex
	hellos     []map[string]any
	helloCh    chan struct{}
	operations []string
	sockets    map[net.Conn]bool
	specs      []subprocess.SpawnSpec
	handles    []*fakeHandle
	channels   []*SharedNativeChannel
}

// launcherFixture is a launcher that confirms the shared process.
func launcherFixture() *fakeHandle { return newFakeHandle() }

func newNativeFixture(t *testing.T, options nativeOptions) *nativeFixture {
	t.Helper()
	// Unix socket paths are short; DSH also uses /tmp/cua-*.
	root, err := os.MkdirTemp("/tmp", "cua-")
	if err != nil {
		t.Fatal(err)
	}
	f := &nativeFixture{t: t, options: options, root: root, directory: filepath.Join(root, "r"), uid: os.Getuid(),
		spawned: make(chan struct{}), helloCh: make(chan struct{}, 64), sockets: map[net.Conn]bool{}}
	t.Cleanup(f.dispose)
	switch options.root {
	case "symlink":
		target := filepath.Join(root, "target")
		mustDo(t, os.Mkdir(target, 0o700))
		mustDo(t, os.Symlink(target, f.directory))
	case "file":
		mustDo(t, os.WriteFile(f.directory, []byte("not a directory"), 0o600))
	case "missing":
	default:
		mustDo(t, os.Mkdir(f.directory, 0o700))
	}
	if options.root == "public" {
		mustDo(t, os.Chmod(f.directory, 0o755))
	}
	if options.root == "foreign" {
		f.uid++
	}
	f.helperPath = filepath.Join(root, "helper")
	binary := make([]byte, 16)
	_, _ = rand.Read(binary)
	identity := hex.EncodeToString(binary)
	mustDo(t, os.WriteFile(f.helperPath, []byte(identity), 0o700))
	sum := sha256.Sum256([]byte(identity))
	f.runtimeKey = hex.EncodeToString(sum[:])
	f.socketPath = filepath.Join(f.directory, f.runtimeKey+".sock")
	f.config = cua.NativeClientConfig{
		HelperPath: f.helperPath, Cwd: root, ConnectTimeoutMs: 5000, ScreenshotTimeoutMs: 5000,
		TimeoutMs: 30000, GraceMs: 1000, AxTimeoutMs: 3000,
		MaxRequestBytes: 65536, MaxResponseBytes: 1048576, TextEventIntervalMs: 0.5, MaxClickHoldMs: 7000,
	}
	if options.connectTimeoutMs != 0 {
		f.config.ConnectTimeoutMs = options.connectTimeoutMs
	}
	if options.graceMs != 0 {
		f.config.GraceMs = options.graceMs
	}
	if !options.noListen && options.root != "file" && options.root != "missing" {
		f.listen()
	}
	return f
}

func (f *nativeFixture) dispose() {
	f.mu.Lock()
	channels := append([]*SharedNativeChannel(nil), f.channels...)
	f.mu.Unlock()
	for _, channel := range channels {
		channel.Close()
	}
	f.mu.Lock()
	for conn := range f.sockets {
		_ = conn.Close()
	}
	f.mu.Unlock()
	for _, channel := range channels {
		_ = channel.WaitForClose()
	}
	if f.listener != nil {
		_ = f.listener.Close()
	}
	f.handlers.Wait()
	_ = os.RemoveAll(f.root)
}

// listen starts the fake shared helper on the runtime socket.
func (f *nativeFixture) listen() {
	listener, err := net.Listen("unix", f.socketPath)
	if err != nil {
		f.t.Fatal(err)
	}
	f.listener = listener
	f.handlers.Add(1)
	go func() {
		defer f.handlers.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.sockets[conn] = true
			f.mu.Unlock()
			f.handlers.Add(1)
			go f.serve(conn)
		}
	}()
}

// end closes the helper side of one connection (DSH `socket.end()`).
func (f *nativeFixture) end(conn net.Conn) {
	_ = conn.Close()
	f.mu.Lock()
	delete(f.sockets, conn)
	f.mu.Unlock()
}

func (f *nativeFixture) serve(conn net.Conn) {
	defer f.handlers.Done()
	reader := bufio.NewReader(conn)
	hello, sequence := true, 0
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if f.options.close != nil && !errors.Is(err, net.ErrClosed) {
				f.options.close(conn)
			} else {
				f.end(conn)
			}
			return
		}
		line = strings.TrimSuffix(line, "\n")
		if hello {
			hello = false
			var frame map[string]any
			_ = json.Unmarshal([]byte(line), &frame)
			f.mu.Lock()
			f.hellos = append(f.hellos, frame)
			f.mu.Unlock()
			f.helloCh <- struct{}{}
			ready, _ := json.Marshal(struct {
				Type       string `json:"type"`
				Protocol   int    `json:"protocol"`
				RuntimeKey string `json:"runtimeKey"`
				PID        int    `json:"pid"`
				InstanceID string `json:"instanceId"`
			}{"ready", 1, f.runtimeKey, os.Getpid(), "instance-" + f.runtimeKey[:8]})
			ready = append(ready, '\n')
			if f.options.ready != nil {
				f.options.ready(conn, ready)
			} else {
				_, _ = conn.Write(ready)
			}
			continue
		}
		f.mu.Lock()
		f.operations = append(f.operations, line)
		f.mu.Unlock()
		sequence++
		reply, _ := json.Marshal(map[string]any{"sequence": sequence, "request": line})
		_, _ = conn.Write(append(reply, '\n'))
	}
}

func (f *nativeFixture) spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	var handle *fakeHandle
	if f.options.launch != nil {
		handle = f.options.launch()
	} else {
		handle = launcherFixture()
	}
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.handles = append(f.handles, handle)
	f.mu.Unlock()
	handle.start()
	f.spawnOnce.Do(func() { close(f.spawned) })
	return handle, nil
}

func (f *nativeFixture) spawnCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

func (f *nativeFixture) helloCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.hellos)
}

func (f *nativeFixture) ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.operations...)
}

// open creates one Agent connection with a stdout reader.
func (f *nativeFixture) open() *openChannel {
	channel := newSharedNativeChannel(cordis.Context{}, f.config, 60000.0, channelOptions{
		spawn: f.spawn, directory: f.directory, uid: f.uid, dial: f.options.dial,
	})
	f.mu.Lock()
	f.channels = append(f.channels, channel)
	f.mu.Unlock()
	return startReader(channel)
}

// openChannel reads a channel's stdout as it arrives.
type openChannel struct {
	*SharedNativeChannel
	data   chan []byte
	ended  chan struct{}
	endErr error
}

func startReader(channel *SharedNativeChannel) *openChannel {
	open := &openChannel{SharedNativeChannel: channel, data: make(chan []byte, 256), ended: make(chan struct{})}
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, err := channel.Stdout().Read(buffer)
			if n > 0 {
				open.data <- append([]byte(nil), buffer[:n]...)
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					open.endErr = err
				}
				close(open.ended)
				return
			}
		}
	}()
	return open
}

// next returns the bytes up to the given number of newlines.
func (c *openChannel) next(t *testing.T, lines int) []byte {
	t.Helper()
	var collected []byte
	for strings.Count(string(collected), "\n") < lines {
		select {
		case chunk := <-c.data:
			collected = append(collected, chunk...)
		case <-time.After(5 * time.Second):
			t.Fatalf("stdout produced %q", collected)
		}
	}
	return collected
}

func (c *openChannel) write(text string) error {
	_, err := c.Stdin().Write([]byte(text))
	return err
}

func (c *openChannel) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the channel did not finish")
	}
}

// nativeCode returns a NativeError's code ("" for other errors).
func nativeCode(err error) string {
	var native *cua.NativeError
	if errors.As(err, &native) {
		return native.Code
	}
	return ""
}

func decodeReply(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("%q: %v", raw, err)
	}
	return reply
}

func TestKeepsConcurrentAgentScopesIndependentAndLeavesOtherSocketsAliveWhenOneCloses(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{})
	first, second := f.open(), f.open()
	errs := make(chan error, 2)
	go func() { errs <- first.write("one\n") }()
	go func() { errs <- second.write("two\n") }()
	for range 2 {
		mustDo(t, <-errs)
	}
	if got := decodeReply(t, first.next(t, 1)); !reflect.DeepEqual(got, map[string]any{"sequence": 1.0, "request": "one"}) {
		t.Fatal(got)
	}
	if got := decodeReply(t, second.next(t, 1)); !reflect.DeepEqual(got, map[string]any{"sequence": 1.0, "request": "two"}) {
		t.Fatal(got)
	}
	first.Close()
	mustDo(t, first.WaitForClose())
	mustDo(t, second.write("three\n"))
	if got := decodeReply(t, second.next(t, 1)); !reflect.DeepEqual(got, map[string]any{"sequence": 2.0, "request": "three"}) {
		t.Fatal(got)
	}
	if f.spawnCount() != 2 {
		t.Fatal(f.spawnCount())
	}
	for _, handle := range f.handles {
		if handle.terminated.Load() != 0 {
			t.Fatal("a finished launcher was terminated")
		}
	}
	limits := map[string]any{"axTimeoutMs": 3000.0, "timeoutMs": 30000.0, "screenshotTimeoutMs": 5000.0, "graceMs": 1000.0,
		"recentActivityWindowMs": 60000.0, "maxRequestBytes": 65536.0, "maxResponseBytes": 1048576.0, "textEventIntervalMs": 0.5, "maxClickHoldMs": 7000.0}
	if f.helloCount() != 2 {
		t.Fatal(f.helloCount())
	}
	for _, hello := range f.hellos {
		if hello["type"] != "hello" || hello["protocol"] != 1.0 || !reflect.DeepEqual(hello["config"], limits) {
			t.Fatal(hello)
		}
	}
}

func TestWaitsForBothLauncherOutcomeAndManagedRangeReleaseBeforeSendingAnyBytes(t *testing.T) {
	outcome, release := make(chan struct{}), make(chan struct{})
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { <-outcome; return exitOutcome(0), nil }
		handle.waitForExit = func() (bool, error) { <-release; return true, nil }
		return handle
	}})
	channel := f.open()
	pending := make(chan error, 1)
	go func() { pending <- channel.write("after-ready\n") }()
	<-f.spawned
	close(outcome)
	time.Sleep(50 * time.Millisecond)
	if f.helloCount() != 0 || len(f.ops()) != 0 {
		t.Fatal("bytes were sent before the managed range closed")
	}
	close(release)
	mustDo(t, <-pending)
	if got := string(channel.next(t, 1)); !strings.Contains(got, "after-ready") {
		t.Fatal(got)
	}
	helper, err := filepath.EvalSymlinks(f.helperPath)
	mustDo(t, err)
	argv := f.specs[0].Argv
	if len(argv) != 8 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(argv[3]) ||
		!reflect.DeepEqual([]string{argv[0], argv[1], argv[2], argv[4], argv[5], argv[6], argv[7]},
			[]string{helper, "--ensure-shared", "--runtime-key", "--runtime-directory", f.directory, "--startup-timeout-ms", "5000"}) {
		t.Fatal(argv)
	}
}

// signalConn reports the first successful read of a dialed socket.
type signalConn struct {
	net.Conn
	once     sync.Once
	consumed chan struct{}
}

func (c *signalConn) Read(buffer []byte) (int, error) {
	n, err := c.Conn.Read(buffer)
	if n > 0 {
		c.once.Do(func() { close(c.consumed) })
	}
	return n, err
}

func (c *signalConn) CloseWrite() error { return c.Conn.(*net.UnixConn).CloseWrite() }

func TestRemovesTheReadyFrameWhilePreservingResponseBytesFromItsFinalChunk(t *testing.T) {
	result := []byte("{\"diagnostic\":{\"stage\":\"hello\"}}\n{\"id\":\"one\",\"result\":true}\n")
	type fragment struct {
		conn  net.Conn
		ready []byte
	}
	fragments := make(chan fragment, 1)
	consumed := make(chan struct{})
	var dialer net.Dialer
	f := newNativeFixture(t, nativeOptions{
		ready: func(conn net.Conn, ready []byte) {
			_, _ = conn.Write(ready[:7])
			fragments <- fragment{conn, ready}
		},
		dial: func(ctx context.Context, path string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, "unix", path)
			if err != nil {
				return nil, err
			}
			return &signalConn{Conn: conn, consumed: consumed}, nil
		},
	})
	channel := f.open()
	<-consumed
	part := <-fragments
	_, _ = part.conn.Write(append(append([]byte(nil), part.ready[7:]...), result...))
	if got := channel.next(t, 2); string(got) != string(result) {
		t.Fatalf("%q", got)
	}
	channel.Close()
	mustDo(t, channel.WaitForClose())
}

func TestRejectsInvalidHandshakesBeforeWritingOperations(t *testing.T) {
	pidField := regexp.MustCompile(`"pid":[0-9]+,`)
	cases := []struct {
		name  string
		reply func(frame string) string
		code  string
	}{
		{"protocol", func(frame string) string { return strings.Replace(frame, `"protocol":1`, `"protocol":2`, 1) }, ""},
		{"identity", func(frame string) string {
			return regexp.MustCompile(`"runtimeKey":"[^"]*"`).ReplaceAllString(frame, `"runtimeKey":"other"`)
		}, ""},
		{"missing PID", func(frame string) string { return pidField.ReplaceAllString(frame, "") }, ""},
		{"zero PID", func(frame string) string { return pidField.ReplaceAllString(frame, `"pid":0,`) }, ""},
		{"fractional PID", func(frame string) string { return pidField.ReplaceAllString(frame, `"pid":1.5,`) }, ""},
		{"string PID", func(frame string) string { return pidField.ReplaceAllString(frame, `"pid":"1",`) }, ""},
		{"unknown field", func(frame string) string { return strings.Replace(frame, "{", `{"extra":true,`, 1) }, ""},
		{"json", func(string) string { return "{broken}\n" }, ""},
		{"utf8", func(string) string { return string([]byte{0xff, 10}) }, ""},
		{"oversized", func(string) string { return strings.Repeat("x", 8193) }, ""},
		{"refusal", func(string) string {
			return `{"type":"error","code":"CONFIG_REFUSED","message":"invalid limits"}` + "\n"
		}, "CONFIG_REFUSED"},
		{"refusal-retry-code", func(string) string { return `{"type":"error","code":"NATIVE_EOF","message":"explicit refusal"}` + "\n" }, "NATIVE_EOF"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := newNativeFixture(t, nativeOptions{ready: func(conn net.Conn, ready []byte) {
				_, _ = conn.Write([]byte(test.reply(string(ready))))
			}})
			channel := f.open()
			if err := channel.write("never\n"); err == nil {
				t.Fatal("an operation was written")
			}
			channel.wait(t)
			code := test.code
			if code == "" {
				code = "NATIVE_PROTOCOL"
			}
			if got := nativeCode(channel.Err()); got != code {
				t.Fatalf("%v", channel.Err())
			}
			mustDo(t, channel.WaitForClose())
			if len(f.ops()) != 0 || f.spawnCount() != 1 {
				t.Fatal(f.ops(), f.spawnCount())
			}
		})
	}
}

func TestRejectsAnUnsafeRuntimeDirectoryWithoutLaunchingNativeCode(t *testing.T) {
	for _, root := range []string{"symlink", "file", "public", "foreign"} {
		t.Run(root, func(t *testing.T) {
			f := newNativeFixture(t, nativeOptions{root: root, noListen: true})
			channel := f.open()
			channel.wait(t)
			if got := nativeCode(channel.Err()); got != "NATIVE_RUNTIME_DIRECTORY" {
				t.Fatal(channel.Err())
			}
			mustDo(t, channel.WaitForClose())
			if f.spawnCount() != 0 {
				t.Fatal("native code was launched")
			}
		})
	}
}

func TestCreatesAPrivateRuntimeDirectoryBeforeStartingTheLauncher(t *testing.T) {
	outcome := make(chan struct{})
	f := newNativeFixture(t, nativeOptions{root: "missing", launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { <-outcome; return exitOutcome(0), nil }
		return handle
	}})
	channel := f.open()
	pending := make(chan error, 1)
	go func() { pending <- channel.write("created\n") }()
	<-f.spawned
	info, err := os.Lstat(f.directory)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatal(info, err)
	}
	f.listen()
	close(outcome)
	mustDo(t, <-pending)
	if got := string(channel.next(t, 1)); !strings.Contains(got, "created") {
		t.Fatal(got)
	}
}

func TestPreservesTheNativeStartupFailureCodeAndMessageAfterManagedCleanup(t *testing.T) {
	output := `{"type":"error","code":"NATIVE_RUNTIME_CONFLICT","message":"Another helper version is using this executable path"}`
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { return exitOutcome(1), nil }
		handle.collected = subprocess.CollectedOutputs{Stdout: textReader(output)}
		return handle
	}})
	channel := f.open()
	channel.wait(t)
	var native *cua.NativeError
	if !errors.As(channel.Err(), &native) || native.Code != "NATIVE_RUNTIME_CONFLICT" ||
		native.Message != "NATIVE_RUNTIME_CONFLICT: Another helper version is using this executable path" {
		t.Fatal(channel.Err())
	}
	mustDo(t, channel.WaitForClose())
	if f.helloCount() != 0 {
		t.Fatal(f.hellos)
	}
}

func TestReturnsAFailedLauncherOutcomeWithItsRetainedStderrAndReleasesTheManagedRange(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { return exitOutcome(12), nil }
		handle.collected = subprocess.CollectedOutputs{Stderr: textReader("launcher refused private root")}
		return handle
	}})
	channel := f.open()
	channel.wait(t)
	if err := channel.Err(); err == nil || err.Error() != "NATIVE_STARTUP: Native launcher failed (exit 12, signal null): launcher refused private root" {
		t.Fatal(err)
	}
	mustDo(t, channel.WaitForClose())
	if f.helloCount() != 0 {
		t.Fatal(f.hellos)
	}
}

func TestReportsUnobservableOrNotEmptyStartupRangesAsCleanupFailures(t *testing.T) {
	for _, kind := range []string{"unobservable", "not-empty"} {
		t.Run(kind, func(t *testing.T) {
			failure := errors.New("native range is no longer observable")
			f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
				handle := launcherFixture()
				handle.waitForExit = func() (bool, error) {
					if kind == "unobservable" {
						return false, failure
					}
					return false, nil
				}
				return handle
			}})
			channel := f.open()
			channel.wait(t)
			want := "process range did not close"
			if kind == "unobservable" {
				want = failure.Error()
			}
			if err := channel.Err(); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
			if err := channel.WaitForClose(); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
			if f.helloCount() != 0 {
				t.Fatal(f.hellos)
			}
		})
	}
}

func TestPreservesSpawnFailuresAfterAnEmptyManagedRangeHasSettled(t *testing.T) {
	failure := errors.New("native executable failed to start")
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { return subprocess.Outcome{}, failure }
		return handle
	}})
	channel := f.open()
	channel.wait(t)
	if channel.Err() != failure {
		t.Fatal(channel.Err())
	}
	mustDo(t, channel.WaitForClose())
	if f.helloCount() != 0 {
		t.Fatal(f.hellos)
	}
}

func TestRejectsAnUnsuccessfulLauncherWithNoCapturedStderr(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { return exitOutcome(1), nil }
		return handle
	}})
	channel := f.open()
	channel.wait(t)
	if err := channel.Err(); err == nil || !strings.Contains(err.Error(), "Native launcher failed (exit 1, signal null)") || strings.HasSuffix(err.Error(), ": ") {
		t.Fatal(err)
	}
	mustDo(t, channel.WaitForClose())
}

func TestPreservesRuntimeDirectoryCreationErrorsBeforeStartingAnyNativeProcess(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{noListen: true})
	f.directory = filepath.Join(f.root, "absent-parent", "runtime")
	channel := f.open()
	channel.wait(t)
	if !errors.Is(channel.Err(), syscall.ENOENT) {
		t.Fatal(channel.Err())
	}
	mustDo(t, channel.WaitForClose())
	if f.spawnCount() != 0 {
		t.Fatal("native code was launched")
	}
}

func TestHandlesCancellationDispatchedSynchronouslyByTheManagedLauncherProvider(t *testing.T) {
	var channel atomic.Pointer[openChannel]
	ready := make(chan struct{})
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		<-ready
		channel.Load().Close()
		return launcherFixture()
	}})
	channel.Store(f.open())
	close(ready)
	channel.Load().wait(t)
	if got := nativeCode(channel.Load().Err()); got != "NATIVE_CLOSED" {
		t.Fatal(channel.Load().Err())
	}
	mustDo(t, channel.Load().WaitForClose())
	if f.helloCount() != 0 {
		t.Fatal(f.hellos)
	}
}

func TestBoundsAPeerThatAcceptsTheSocketButNeverCompletesItsHandshake(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{ready: func(net.Conn, []byte) {}, connectTimeoutMs: 200})
	channel := f.open()
	<-f.helloCh
	channel.wait(t)
	if got := nativeCode(channel.Err()); got != "NATIVE_CONNECT_TIMEOUT" || channel.Err().Error() != "NATIVE_CONNECT_TIMEOUT: Native connection exceeded 200ms" {
		t.Fatal(channel.Err())
	}
	mustDo(t, channel.WaitForClose())
	if len(f.ops()) != 0 {
		t.Fatal(f.ops())
	}
}

func TestWaitsForTheServerCleanupAcknowledgementAfterHalfClosingTheSocket(t *testing.T) {
	eof := make(chan net.Conn, 1)
	f := newNativeFixture(t, nativeOptions{close: func(conn net.Conn) { eof <- conn }})
	channel := f.open()
	mustDo(t, channel.write("last\n"))
	channel.next(t, 1)
	closed := make(chan error, 1)
	go func() { closed <- channel.WaitForClose() }()
	channel.Close()
	peer := <-eof
	select {
	case <-closed:
		t.Fatal("the connection closed before the helper acknowledged cleanup")
	case <-time.After(50 * time.Millisecond):
	}
	f.end(peer)
	mustDo(t, <-closed)
}

func TestReportsCleanupTimeoutWithoutTerminatingTheSharedProcess(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{close: func(net.Conn) {}, graceMs: 20})
	channel := f.open()
	mustDo(t, channel.write("last\n"))
	channel.next(t, 1)
	channel.Close()
	if err := channel.WaitForClose(); nativeCode(err) != "NATIVE_CLEANUP" {
		t.Fatal(err)
	}
	if err := channel.Err(); nativeCode(err) != "NATIVE_CLEANUP" || err.Error() != "NATIVE_CLEANUP: Native connection did not finish cleanup within 20ms" {
		t.Fatal(err)
	}
	if f.handles[0].terminated.Load() != 0 {
		t.Fatal("the shared process launcher was terminated")
	}
}

func TestRejectsNewWritesWhileAwaitingThePeerCleanupAcknowledgement(t *testing.T) {
	eof := make(chan net.Conn, 1)
	f := newNativeFixture(t, nativeOptions{close: func(conn net.Conn) { eof <- conn }})
	channel := f.open()
	mustDo(t, channel.write("before-close\n"))
	channel.next(t, 1)
	channel.Close()
	peer := <-eof
	if err := channel.write("after-close\n"); nativeCode(err) != "NATIVE_CLOSED" {
		t.Fatal(err)
	}
	f.end(peer)
	mustDo(t, channel.WaitForClose())
	if got := f.ops(); !reflect.DeepEqual(got, []string{"before-close"}) {
		t.Fatal(got)
	}
}

// failingConn fails one armed write before reaching the socket.
type failingConn struct {
	net.Conn
	armed   atomic.Bool
	failure error
}

func (c *failingConn) Write(buffer []byte) (int, error) {
	if c.armed.CompareAndSwap(true, false) {
		return 0, c.failure
	}
	return c.Conn.Write(buffer)
}

func (c *failingConn) CloseWrite() error { return c.Conn.(*net.UnixConn).CloseWrite() }

func TestContainsASynchronousSocketWriteFailureAndReleasesTheConnection(t *testing.T) {
	failure := errors.New("socket rejected write")
	var socket atomic.Pointer[failingConn]
	var dialer net.Dialer
	f := newNativeFixture(t, nativeOptions{dial: func(ctx context.Context, path string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, "unix", path)
		if err != nil {
			return nil, err
		}
		wrapped := &failingConn{Conn: conn, failure: failure}
		socket.Store(wrapped)
		return wrapped, nil
	}})
	channel := f.open()
	mustDo(t, channel.write("before-failure\n"))
	channel.next(t, 1)
	socket.Load().armed.Store(true)
	if err := channel.write("never\n"); err != failure {
		t.Fatal(err)
	}
	mustDo(t, channel.WaitForClose())
	if got := f.ops(); !reflect.DeepEqual(got, []string{"before-failure"}) {
		t.Fatal(got)
	}
}

func TestAllowsTheStdinEndOperationToReleaseTheAgentScope(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{})
	channel := f.open()
	mustDo(t, channel.write("last\n"))
	channel.next(t, 1)
	closer, ok := channel.Stdin().(io.Closer)
	if !ok {
		t.Fatal("stdin cannot be ended")
	}
	mustDo(t, closer.Close())
	mustDo(t, channel.WaitForClose())
	mustDo(t, channel.Err())
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		open := len(f.sockets)
		f.mu.Unlock()
		if open == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper socket stayed open")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReportsWhenACancelledStartupCommandDoesNotReleaseItsManagedRange(t *testing.T) {
	outcome, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { close(release) })
	f := newNativeFixture(t, nativeOptions{graceMs: 50, launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { <-outcome; return subprocess.Outcome{Signal: "SIGTERM"}, nil }
		handle.waitForExit = func() (bool, error) { <-release; return true, nil }
		handle.terminate = func() { once.Do(func() { close(outcome) }) }
		return handle
	}})
	channel := f.open()
	<-f.spawned
	channel.Close()
	channel.wait(t)
	if got := nativeCode(channel.Err()); got != "NATIVE_CLEANUP" {
		t.Fatal(channel.Err())
	}
	if err := channel.WaitForClose(); nativeCode(err) != "NATIVE_CLEANUP" || err.Error() != "NATIVE_CLEANUP: Native startup cleanup exceeded 50ms" {
		t.Fatal(err)
	}
}

func TestBoundsLauncherRetriesWhileTheListenerRemainsAbsent(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{noListen: true, connectTimeoutMs: 100})
	channel := f.open()
	<-f.spawned
	channel.wait(t)
	if got := nativeCode(channel.Err()); got != "NATIVE_CONNECT_TIMEOUT" {
		t.Fatal(channel.Err())
	}
	mustDo(t, channel.WaitForClose())
	if f.spawnCount() == 0 || f.helloCount() != 0 {
		t.Fatal(f.spawnCount(), f.helloCount())
	}
}

func TestCancelsStartupBeforeSpawningWhenClosedImmediately(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{})
	channel := f.open()
	channel.Close()
	mustDo(t, channel.WaitForClose())
	if channel.Err() == nil {
		t.Fatal("a cancelled startup succeeded")
	}
	if f.spawnCount() != 0 {
		t.Fatal("the launcher was spawned after close")
	}
}

func TestTerminatesOnlyTheUnfinishedStartupCommandAndWaitsForItsManagedRangeOnCancellation(t *testing.T) {
	outcome, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	f := newNativeFixture(t, nativeOptions{launch: func() *fakeHandle {
		handle := launcherFixture()
		handle.done = func() (subprocess.Outcome, error) { <-outcome; return subprocess.Outcome{Signal: "SIGTERM"}, nil }
		handle.waitForExit = func() (bool, error) { <-release; return true, nil }
		handle.terminate = func() { once.Do(func() { close(stopped); close(outcome) }) }
		return handle
	}})
	channel := f.open()
	<-f.spawned
	channel.Close()
	<-stopped
	closed := make(chan error, 1)
	go func() { closed <- channel.WaitForClose() }()
	select {
	case <-closed:
		t.Fatal("the connection closed before the managed range was released")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	mustDo(t, <-closed)
}

func TestStartsAReplacementServerWhenThePreviousListenerExitsBetweenEnsureAndConnect(t *testing.T) {
	replaced, outcome := make(chan struct{}), make(chan struct{})
	var launches atomic.Int32
	f := newNativeFixture(t, nativeOptions{noListen: true, launch: func() *fakeHandle {
		handle := launcherFixture()
		if launches.Add(1) == 2 {
			close(replaced)
			handle.done = func() (subprocess.Outcome, error) { <-outcome; return exitOutcome(0), nil }
		}
		return handle
	}})
	channel := f.open()
	pending := make(chan error, 1)
	go func() { pending <- channel.write("replacement\n") }()
	<-replaced
	f.listen()
	close(outcome)
	mustDo(t, <-pending)
	if got := string(channel.next(t, 1)); !strings.Contains(got, "replacement") {
		t.Fatal(got)
	}
	if f.spawnCount() != 2 || !reflect.DeepEqual(f.ops(), []string{"replacement"}) {
		t.Fatal(f.spawnCount(), f.ops())
	}
}

func TestDoesNotRestartOrReplayOperationsAfterAReadyPeerDisconnects(t *testing.T) {
	f := newNativeFixture(t, nativeOptions{})
	channel := f.open()
	mustDo(t, channel.write("once\n"))
	channel.next(t, 1)
	f.mu.Lock()
	sockets := []net.Conn{}
	for conn := range f.sockets {
		sockets = append(sockets, conn)
	}
	f.mu.Unlock()
	for _, conn := range sockets {
		_ = conn.(*net.UnixConn).CloseWrite()
	}
	channel.wait(t)
	mustDo(t, channel.Err())
	mustDo(t, channel.WaitForClose())
	if f.spawnCount() != 1 || !reflect.DeepEqual(f.ops(), []string{"once"}) {
		t.Fatal(f.spawnCount(), f.ops())
	}
}

// resetConn reports ECONNRESET on its first read (Unix kernels differ in
// reporting a peer's close as EOF or reset).
type resetConn struct {
	net.Conn
}

func (c *resetConn) Read([]byte) (int, error) {
	return 0, &net.OpError{Op: "read", Net: "unix", Err: os.NewSyscallError("read", syscall.ECONNRESET)}
}

func TestRetriesAPreReadyEOFOrResetWithoutSendingOrReplayingAnOperation(t *testing.T) {
	for _, kind := range []string{"eof", "reset"} {
		t.Run(kind, func(t *testing.T) {
			var attempts, dials atomic.Int32
			var dialer net.Dialer
			f := newNativeFixture(t, nativeOptions{
				ready: func(conn net.Conn, ready []byte) {
					if attempts.Add(1) == 1 {
						_ = conn.(*net.UnixConn).CloseWrite()
					} else {
						_, _ = conn.Write(ready)
					}
				},
				dial: func(ctx context.Context, path string) (net.Conn, error) {
					conn, err := dialer.DialContext(ctx, "unix", path)
					if err != nil {
						return nil, err
					}
					if kind == "reset" && dials.Add(1) == 1 {
						return &resetConn{Conn: conn}, nil
					}
					return conn, nil
				},
			})
			channel := f.open()
			mustDo(t, channel.write("after-admission\n"))
			if got := decodeReply(t, channel.next(t, 1)); !reflect.DeepEqual(got, map[string]any{"sequence": 1.0, "request": "after-admission"}) {
				t.Fatal(got)
			}
			if f.spawnCount() != 2 || !reflect.DeepEqual(f.ops(), []string{"after-admission"}) {
				t.Fatal(f.spawnCount(), f.ops())
			}
			if kind == "eof" && attempts.Load() != 2 {
				t.Fatal(attempts.Load())
			}
		})
	}
}

// Go-only: the default runtime directory is DSH's literal /tmp location,
// independent of TMPDIR.
func TestUsesTheFixedPerUserRuntimeDirectory(t *testing.T) {
	if got := RuntimeDirectory(501); got != "/tmp/dsh-cua-501" {
		t.Fatal(got)
	}
	channel := newSharedNativeChannel(cordis.Context{}, cua.NativeClientConfig{HelperPath: "/nonexistent/helper", ConnectTimeoutMs: 1000, GraceMs: 10}, "off", channelOptions{})
	defer channel.Close()
	if channel.options.directory != RuntimeDirectory(os.Getuid()) || channel.options.uid != os.Getuid() {
		t.Fatal(channel.options)
	}
	<-channel.Done()
	if !errors.Is(channel.Err(), os.ErrNotExist) {
		t.Fatal(channel.Err())
	}
}
