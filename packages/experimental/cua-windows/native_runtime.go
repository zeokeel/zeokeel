// Port of DSH packages/experimental/cua-windows/src/native-runtime.ts: the
// Host-owned connector and independently disposable Agent connections to a
// shared Windows helper.

package cuawindows

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// readinessLimit bounds one readiness frame, newline included.
const readinessLimit = 8192

// closedFrame is the private cleanup acknowledgement; control frames have
// fixed encoding, operation replies pass through unchanged.
var closedFrame = []byte("{\"type\":\"closed\"}\n")

// closeFrame asks the helper to release this connection's native state.
var closeFrame = []byte("{\"type\":\"close\"}\n")

// WindowsClientConfig is the per-connection configuration: the shared client
// limits plus the optional UIA notification cap.
type WindowsClientConfig struct {
	cua.NativeClientConfig
	MaxDiffNotifications *float64
}

// helloConfig is the pipe handshake configuration in DSH member order.
type helloConfig struct {
	MaxRequestBytes      float64  `json:"maxRequestBytes"`
	MaxResponseBytes     float64  `json:"maxResponseBytes"`
	AxTimeoutMs          float64  `json:"axTimeoutMs"`
	TextEventIntervalMs  float64  `json:"textEventIntervalMs"`
	ScreenshotTimeoutMs  float64  `json:"screenshotTimeoutMs"`
	TimeoutMs            float64  `json:"timeoutMs"`
	GraceMs              float64  `json:"graceMs"`
	PollIntervalMs       float64  `json:"pollIntervalMs"`
	LaunchWaitMs         float64  `json:"launchWaitMs"`
	MaxClickHoldMs       float64  `json:"maxClickHoldMs"`
	MaxDiffNotifications *float64 `json:"maxDiffNotifications,omitempty"`
}

type helloFrame struct {
	Type       string      `json:"type"`
	Protocol   int         `json:"protocol"`
	RuntimeKey string      `json:"runtimeKey"`
	Config     helloConfig `json:"config"`
}

// readyFrame is DSH `Ready` (and `Started` with the endpoint and launcher).
type readyFrame struct {
	RuntimeKey string
	InstanceID string
	Endpoint   string
	LauncherID string
}

// errSchema is a readiness frame that does not match its schema (DSH's zod
// rejection, reported with code NATIVE_IO).
type errSchema struct{ issue string }

func (e *errSchema) Error() string { return "Invalid readiness frame: " + e.issue }

// parseReady validates DSH `Ready` (started adds `endpoint`, `launcherId`).
// Unknown members are ignored, like a non-strict zod object.
func parseReady(value any, started bool) (readyFrame, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return readyFrame{}, &errSchema{"expected object"}
	}
	if object["type"] != "ready" {
		return readyFrame{}, &errSchema{`type must be "ready"`}
	}
	if protocol, ok := object["protocol"].(float64); !ok || protocol != 1 {
		return readyFrame{}, &errSchema{"protocol must be 1"}
	}
	text := func(key string) (string, error) {
		value, ok := object[key].(string)
		if !ok || value == "" {
			return "", &errSchema{key + " must be a non-empty string"}
		}
		return value, nil
	}
	var frame readyFrame
	var err error
	if frame.RuntimeKey, err = text("runtimeKey"); err != nil {
		return frame, err
	}
	if frame.InstanceID, err = text("instanceId"); err != nil {
		return frame, err
	}
	if started {
		if frame.Endpoint, err = text("endpoint"); err != nil {
			return frame, err
		}
		if frame.LauncherID, err = text("launcherId"); err != nil {
			return frame, err
		}
	}
	return frame, nil
}

// readFirstFrame reads one bounded newline-terminated JSON frame from raw
// stream chunks and returns the bytes that followed it in the same chunk.
func readFirstFrame(stream io.Reader) (any, []byte, error) {
	var collected []byte
	buffer := make([]byte, 64*1024)
	for {
		count, err := stream.Read(buffer)
		if count > 0 {
			chunk := buffer[:count]
			newline := bytes.IndexByte(chunk, '\n')
			size := count
			if newline >= 0 {
				size = newline + 1
			}
			if len(collected)+size > readinessLimit {
				return nil, nil, cua.NewNativeError("NATIVE_PROTOCOL", "Native readiness exceeded its byte limit", nil)
			}
			collected = append(collected, chunk[:size]...)
			if newline >= 0 {
				line := collected[:len(collected)-1]
				if !utf8.Valid(line) {
					return nil, nil, cua.NewNativeError("NATIVE_PROTOCOL", "Invalid native readiness frame",
						errors.New("The encoded data was not valid for encoding utf-8"))
				}
				var value any
				if err := json.Unmarshal(line, &value); err != nil {
					return nil, nil, cua.NewNativeError("NATIVE_PROTOCOL", "Invalid native readiness frame", err)
				}
				return value, append([]byte(nil), chunk[size:]...), nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, nil, cua.NewNativeError("NATIVE_EOF", "Helper ended before native readiness", nil)
			}
			return nil, nil, err
		}
	}
}

// logMarker begins the diagnostics withWindowsLog appends.
const logMarker = "\nWindows CUA exception log ("

// withWindowsLog appends the helper's exception log tail to a failure once.
func withWindowsLog(err error, logPath string) error {
	native, ok := cua.AsNativeError(err)
	if !ok {
		native = cua.NewNativeError("NATIVE_IO", err.Error(), err)
	}
	if strings.Contains(native.Error(), logMarker) {
		return native
	}
	diagnostics, readErr := readWindowsLogTail(logPath)
	if readErr != nil {
		diagnostics = "Could not read the exception log: " + readErr.Error()
	}
	detail := strings.TrimPrefix(native.Error(), native.Code+": ")
	return cua.NewNativeError(native.Code, detail+logMarker+logPath+"):\n"+diagnostics, native)
}

// readWindowsLogTail reads the last 64 KiB of the log, skipping a partial
// UTF-8 character at the cut.
func readWindowsLogTail(logPath string) (string, error) {
	file, err := os.Open(logPath)
	if err != nil {
		return "", nodeFSError("open", logPath, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	const limit = 64 * 1024
	start := max(info.Size()-limit, 0)
	raw := make([]byte, info.Size()-start)
	length := 0
	for length < len(raw) {
		count, err := file.ReadAt(raw[length:], start+int64(length))
		length += count
		if count == 0 || err != nil {
			break
		}
	}
	offset := 0
	if start > 0 {
		for offset < length && raw[offset]&0xc0 == 0x80 {
			offset++
		}
	}
	contents := string(raw[offset:length])
	if start > 0 {
		return "[Earlier log content omitted; showing the tail.]\n" + contents, nil
	}
	return contents, nil
}

// waitCause waits for done or the signal, preferring done when both are ready.
func waitCause(done <-chan struct{}, signal context.Context) error {
	select {
	case <-done:
		return nil
	case <-signal.Done():
		select {
		case <-done:
			return nil
		default:
			return context.Cause(signal)
		}
	}
}

// windowsHelper is one Host's service lease: the helper process and the
// readiness frame naming its pipe.
type windowsHelper struct {
	owner  Spawner
	config cua.NativeClientConfig

	startup context.Context
	abort   context.CancelCauseFunc

	mu        sync.Mutex
	logPath   string
	phase     string // starting | ready | closing | closed
	handle    subprocess.Handle
	err       error
	sockets   map[*WindowsStream]struct{}
	stopTimer *time.Timer

	ready    chan struct{}
	readyVal readyFrame
	readyErr error
	settled  bool

	done    chan struct{}
	doneErr error
}

func newWindowsHelper(owner Spawner, config cua.NativeClientConfig) *windowsHelper {
	startup, abort := context.WithCancelCause(context.Background())
	helper := &windowsHelper{
		owner: owner, config: config, startup: startup, abort: abort,
		logPath: filepath.Join(filepath.Dir(config.HelperPath), "dsh-cua-windows.log"),
		phase:   "starting", sockets: map[*WindowsStream]struct{}{},
		ready: make(chan struct{}), done: make(chan struct{}),
	}
	go helper.run()
	return helper
}

// LogPath is the helper's exception log.
func (h *windowsHelper) LogPath() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.logPath
}

// ended reports a closing or closed helper.
func (h *windowsHelper) ended() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.phase == "closing" || h.phase == "closed"
}

// fail records the first helper failure.
func (h *windowsHelper) fail(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err == nil {
		h.err = err
	}
}

// settle resolves or rejects readiness once.
func (h *windowsHelper) settle(frame readyFrame, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.settled {
		return
	}
	h.settled = true
	h.readyVal, h.readyErr = frame, err
	close(h.ready)
}

// waitReady waits for readiness, interruptible by signal.
func (h *windowsHelper) waitReady(signal context.Context) (readyFrame, error) {
	if err := waitCause(h.ready, signal); err != nil {
		return readyFrame{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.readyVal, h.readyErr
}

// addSocket and removeSocket track connections destroyed on helper loss.
func (h *windowsHelper) addSocket(socket *WindowsStream) {
	h.mu.Lock()
	h.sockets[socket] = struct{}{}
	h.mu.Unlock()
}

func (h *windowsHelper) removeSocket(socket *WindowsStream) {
	h.mu.Lock()
	delete(h.sockets, socket)
	h.mu.Unlock()
}

// stop ends the helper and joins its process range.
func (h *windowsHelper) stop() error {
	h.mu.Lock()
	if h.phase != "closing" && h.phase != "closed" {
		h.phase = "closing"
		handle := h.handle
		h.stopTimer = time.AfterFunc(msDuration(h.config.GraceMs), func() {
			h.mu.Lock()
			handle := h.handle
			h.mu.Unlock()
			if handle != nil {
				handle.Terminate()
			}
		})
		h.mu.Unlock()
		h.abort(cua.NewNativeError("NATIVE_CLOSED", "Computer Use is shutting down", nil))
		if handle != nil && handle.Stdin() != nil {
			_ = handle.Stdin().Close()
		}
	} else {
		h.mu.Unlock()
	}
	<-h.done
	return h.doneErr
}

// run owns the helper process lifetime.
func (h *windowsHelper) run() {
	defer close(h.done)
	timer := time.AfterFunc(msDuration(h.config.ConnectTimeoutMs), func() {
		h.abort(cua.NewNativeError("NATIVE_CONNECT_TIMEOUT",
			"Windows helper did not become ready before connectTimeoutMs; check helper diagnostics and Windows application-control policy", nil))
	})
	if err := h.serve(timer); err != nil {
		h.fail(err)
	}
	timer.Stop()
	h.mu.Lock()
	h.phase = "closing"
	failure, logPath, handle := h.err, h.logPath, h.handle
	sockets := make([]*WindowsStream, 0, len(h.sockets))
	for socket := range h.sockets {
		sockets = append(sockets, socket)
	}
	h.mu.Unlock()
	var final error
	if failure != nil {
		final = withWindowsLog(failure, logPath)
	} else {
		final = cua.NewNativeError("NATIVE_CLOSED", "Windows helper closed; select applications again", nil)
	}
	for _, socket := range sockets {
		socket.Destroy(final)
	}
	var cleanup error
	if handle != nil {
		if stdin := handle.Stdin(); stdin != nil {
			_ = stdin.Close()
		}
		terminate := time.AfterFunc(msDuration(h.config.GraceMs), handle.Terminate)
		if _, err := handle.Done(); err != nil {
			cleanup = err
		} else if exited, err := handle.WaitForExit(context.Background()); err != nil {
			cleanup = err
		} else if !exited {
			cleanup = cua.NewNativeError("NATIVE_CLEANUP", "Windows helper process range did not exit", nil)
		}
		terminate.Stop()
		if cleanup != nil {
			cleanup = withWindowsLog(cleanup, h.LogPath())
		}
	}
	h.mu.Lock()
	if h.stopTimer != nil {
		h.stopTimer.Stop()
	}
	h.phase = "closed"
	h.doneErr = cleanup
	h.mu.Unlock()
	h.settle(readyFrame{}, final)
}

// frameResult is the first frame read from the helper's standard output.
type frameResult struct {
	value any
	rest  []byte
	err   error
}

// serve starts the helper, admits its readiness and waits for its exit.
func (h *windowsHelper) serve(timer *time.Timer) error {
	helperPath, err := filepath.EvalSymlinks(h.config.HelperPath)
	if err != nil {
		return nodeFSError("realpath", h.config.HelperPath, err)
	}
	if helperPath, err = filepath.Abs(helperPath); err != nil {
		return err
	}
	h.mu.Lock()
	h.logPath = filepath.Join(filepath.Dir(helperPath), "dsh-cua-windows.log")
	h.mu.Unlock()
	runtimeKey, err := digestFile(h.startup, helperPath)
	if err != nil {
		return err
	}
	instanceID, err := randomHex(16)
	if err != nil {
		return err
	}
	if h.startup.Err() != nil {
		return context.Cause(h.startup)
	}
	handle, err := h.owner.Spawn(subprocess.SpawnSpec{
		Argv: []string{helperPath, "--serve", "--instance-id", instanceID, "--runtime-key", runtimeKey,
			"--connect-timeout-ms", formatMs(h.config.ConnectTimeoutMs), "--grace-ms", formatMs(h.config.GraceMs)},
		Cwd: h.config.Cwd, GraceMs: h.config.GraceMs,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 65536}),
		},
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.handle = handle
	h.mu.Unlock()
	stdout := handle.Stdout()
	if handle.Stdin() == nil || stdout == nil {
		return errors.New("The helper requested piped control and readiness streams")
	}
	frames := make(chan frameResult, 1)
	// proceed tells the reader whether readiness was admitted; after
	// admission any further output is unsolicited.
	proceed := make(chan bool, 1)
	admitted := false
	defer func() {
		if !admitted {
			proceed <- false
		}
	}()
	go func() {
		value, rest, err := readFirstFrame(stdout)
		frames <- frameResult{value, rest, err}
		if err != nil || !<-proceed {
			return
		}
		buffer := make([]byte, 512)
		for {
			count, err := stdout.Read(buffer)
			if count > 0 {
				h.fail(cua.NewNativeError("NATIVE_PROTOCOL", "Windows helper wrote unsolicited readiness data", nil))
				go func() { _ = h.stop() }()
				return
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					h.fail(err)
				}
				return
			}
		}
	}()
	exited := func() error {
		outcome, err := handle.Done()
		if err != nil {
			return err
		}
		diagnostic := ""
		if stderr := handle.Collected().Stderr; stderr != nil {
			diagnostic = strings.TrimSpace(stderr.ReadFromByte(0).Text)
		}
		if diagnostic == "" {
			diagnostic = "no diagnostic output"
		}
		return cua.NewNativeError("NATIVE_EXITED", "Windows helper exited before readiness ("+formatExit(outcome.ExitCode)+"): "+
			diagnostic+". Check Windows application-control policy and helper signing.", nil)
	}
	var frame frameResult
	select {
	case frame = <-frames:
	case <-handle.Settled():
		select {
		case frame = <-frames:
		default:
			return exited()
		}
	case <-h.startup.Done():
		return context.Cause(h.startup)
	}
	if frame.err != nil {
		// EOF can precede process settlement and its final collected stderr.
		if native, ok := cua.AsNativeError(frame.err); ok && native.Code == "NATIVE_EOF" {
			if err := waitCause(handle.Settled(), h.startup); err != nil {
				return err
			}
			return exited()
		}
		return frame.err
	}
	ready, err := parseReady(frame.value, true)
	if err != nil {
		return err
	}
	if ready.RuntimeKey != runtimeKey || ready.LauncherID != instanceID || len(frame.rest) != 0 {
		return cua.NewNativeError("NATIVE_PROTOCOL", "Windows helper readiness has another identity or unexpected output", nil)
	}
	if h.startup.Err() != nil {
		return context.Cause(h.startup)
	}
	admitted = true
	proceed <- true
	timer.Stop()
	h.mu.Lock()
	h.phase = "ready"
	h.mu.Unlock()
	h.settle(ready, nil)
	outcome, err := handle.Done()
	if err != nil {
		return err
	}
	if !h.ended() {
		h.fail(cua.NewNativeError("NATIVE_EXITED", "Windows helper stopped ("+formatExit(outcome.ExitCode)+", "+
			formatSignal(outcome.Signal)+"); select applications again", nil))
	}
	return nil
}

// digestFile hashes the helper, interruptible between reads.
func digestFile(signal context.Context, path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", nodeFSError("open", path, err)
	}
	defer file.Close()
	digest := sha256.New()
	buffer := make([]byte, 64*1024)
	for {
		if signal.Err() != nil {
			return "", context.Cause(signal)
		}
		count, err := file.Read(buffer)
		digest.Write(buffer[:count])
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(digest.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// randomHex is a random identity (DSH `randomUUID()` without dashes).
func randomHex(size int) (string, error) {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

// windowsChannel is one Agent connection; it owns only that Agent's
// application and snapshot state in the helper.
type windowsChannel struct {
	owner          Spawner
	config         WindowsClientConfig
	pollIntervalMs float64
	launchWaitMs   float64
	transport      WindowsTransport

	stdout  *bufferPipe
	startup context.Context
	abort   context.CancelCauseFunc

	mu         sync.Mutex
	logPath    string
	socket     *WindowsStream
	closing    bool
	ack        bool
	prefix     []byte
	closeTimer *time.Timer

	ready    chan struct{}
	readyErr error
	settled  bool

	closed    chan struct{}
	closedErr error
	done      chan struct{}
	err       error
}

// Stdin implements cua.NativeChannel; closing it closes the connection.
func (c *windowsChannel) Stdin() io.Writer { return channelWriter{c} }

// Stdout implements cua.NativeChannel.
func (c *windowsChannel) Stdout() io.Reader { return c.stdout }

// Done implements cua.NativeChannel.
func (c *windowsChannel) Done() <-chan struct{} { return c.done }

// Err implements cua.NativeChannel: the connection failure (nil for an
// orderly close).
func (c *windowsChannel) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close implements cua.NativeChannel: it stops startup, or asks an admitted
// helper connection to release its native state.
func (c *windowsChannel) Close() {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return
	}
	c.closing = true
	socket := c.socket
	c.mu.Unlock()
	c.abort(cua.NewNativeError("NATIVE_CLOSED", "Native connection closed before readiness", nil))
	if socket != nil && !socket.Destroyed() {
		_, _ = socket.Write(closeFrame)
	}
}

// WaitForClose implements cua.NativeChannel: it reports a missing cleanup
// acknowledgement or a failed bridge cleanup.
func (c *windowsChannel) WaitForClose() error {
	<-c.closed
	return c.closedErr
}

// channelWriter writes once the pipe is admitted.
type channelWriter struct{ channel *windowsChannel }

// Write implements io.Writer.
func (w channelWriter) Write(chunk []byte) (int, error) {
	c := w.channel
	<-c.ready
	c.mu.Lock()
	readyErr, closing, socket, logPath := c.readyErr, c.closing, c.socket, c.logPath
	c.mu.Unlock()
	if readyErr != nil {
		return 0, readyErr
	}
	if closing {
		return 0, cua.NewNativeError("NATIVE_CLOSED", "Native connection is closing", nil)
	}
	count, err := socket.Write(chunk)
	if err != nil {
		return count, withWindowsLog(err, logPath)
	}
	return count, nil
}

// Close is the writable stream's end (DSH `final`).
func (w channelWriter) Close() error {
	w.channel.Close()
	return nil
}

// settle resolves or rejects readiness once.
func (c *windowsChannel) settle(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.settled {
		return
	}
	c.settled = true
	c.readyErr = err
	close(c.ready)
}

// isClosing reads the closing flag.
func (c *windowsChannel) isClosing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closing
}

// setLogPath adopts the helper's log path.
func (c *windowsChannel) setLogPath(helper *windowsHelper) {
	if helper == nil {
		return
	}
	path := helper.LogPath()
	c.mu.Lock()
	c.logPath = path
	c.mu.Unlock()
}

// currentLogPath reads the log path.
func (c *windowsChannel) currentLogPath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logPath
}

// receive forwards one pipe chunk, recognising the cleanup acknowledgement
// across chunk boundaries without buffering operation payloads.
func (c *windowsChannel) receive(socket *WindowsStream, chunk []byte) {
	c.mu.Lock()
	closing := c.closing
	offset := 0
	for offset < len(chunk) {
		newline := bytes.IndexByte(chunk[offset:], '\n')
		end := len(chunk)
		if newline >= 0 {
			end = offset + newline + 1
		}
		piece := chunk[offset:end]
		if c.prefix != nil {
			if len(c.prefix)+len(piece) <= len(closedFrame) {
				c.prefix = append(c.prefix, piece...)
			} else {
				c.prefix = nil
			}
		}
		if newline >= 0 {
			if c.prefix != nil && bytes.Equal(c.prefix, closedFrame) {
				if !closing {
					c.mu.Unlock()
					socket.Destroy(cua.NewNativeError("NATIVE_PROTOCOL", "Unexpected Windows cleanup acknowledgement", nil))
					return
				}
				c.ack = true
			}
			c.prefix = []byte{}
		}
		offset = end
	}
	c.mu.Unlock()
	if !closing {
		_, _ = c.stdout.Write(chunk)
	}
}

// run owns the connection lifetime.
func (c *windowsChannel) run(acquire func() (*windowsHelper, error)) {
	timer := time.AfterFunc(msDuration(c.config.ConnectTimeoutMs), func() {
		c.abort(cua.NewNativeError("NATIVE_CONNECT_TIMEOUT",
			"Windows native connection exceeded connectTimeoutMs; check helper diagnostics and Windows application-control policy", nil))
	})
	var (
		helper     *windowsHelper
		connection *WindowsConnection
		caught     error
		admitted   bool
	)
	err := func() error {
		type acquisition struct {
			helper *windowsHelper
			err    error
		}
		acquired := make(chan acquisition, 1)
		go func() {
			helper, err := acquire()
			acquired <- acquisition{helper, err}
		}()
		var result acquisition
		select {
		case result = <-acquired:
		case <-c.startup.Done():
			select {
			case result = <-acquired:
			default:
				return context.Cause(c.startup)
			}
		}
		if result.err != nil {
			return result.err
		}
		helper = result.helper
		ready, err := helper.waitReady(c.startup)
		if err != nil {
			return err
		}
		c.setLogPath(helper)
		if c.startup.Err() != nil {
			return context.Cause(c.startup)
		}
		connection, err = ConnectWindowsPipe(c.startup, c.owner, c.config.NativeClientConfig, ready.Endpoint, ready.RuntimeKey, c.transport)
		if err != nil {
			if c.startup.Err() != nil {
				return context.Cause(c.startup)
			}
			return err
		}
		socket := connection.Stream
		c.mu.Lock()
		c.socket = socket
		c.mu.Unlock()
		helper.addSocket(socket)
		stopAbort := context.AfterFunc(c.startup, func() { socket.Destroy(context.Cause(c.startup)) })
		defer stopAbort()
		config := c.config
		hello, err := json.Marshal(helloFrame{Type: "hello", Protocol: 1, RuntimeKey: ready.RuntimeKey, Config: helloConfig{
			MaxRequestBytes: config.MaxRequestBytes, MaxResponseBytes: config.MaxResponseBytes,
			AxTimeoutMs: config.AxTimeoutMs, TextEventIntervalMs: config.TextEventIntervalMs,
			ScreenshotTimeoutMs: config.ScreenshotTimeoutMs, TimeoutMs: config.TimeoutMs, GraceMs: config.GraceMs,
			PollIntervalMs: c.pollIntervalMs, LaunchWaitMs: c.launchWaitMs, MaxClickHoldMs: config.MaxClickHoldMs,
			MaxDiffNotifications: config.MaxDiffNotifications,
		}})
		if err != nil {
			return err
		}
		failed := func(err error) error {
			if c.startup.Err() != nil {
				return context.Cause(c.startup)
			}
			if socketErr := socket.Err(); socketErr != nil {
				return socketErr
			}
			return err
		}
		if _, err := socket.Write(append(hello, '\n')); err != nil {
			return failed(err)
		}
		value, rest, err := readFirstFrame(socket)
		if err != nil {
			return failed(err)
		}
		accepted, err := parseReady(value, false)
		if err != nil {
			return err
		}
		if accepted.RuntimeKey != ready.RuntimeKey || accepted.InstanceID != ready.InstanceID {
			return cua.NewNativeError("NATIVE_PROTOCOL", "Windows pipe belongs to another helper instance", nil)
		}
		if c.startup.Err() != nil {
			return context.Cause(c.startup)
		}
		admitted = true
		stopAbort()
		timer.Stop()
		stopClose := context.AfterFunc(c.startup, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.closeTimer == nil {
				c.closeTimer = time.AfterFunc(msDuration(config.GraceMs), func() {
					socket.Destroy(cua.NewNativeError("NATIVE_CLEANUP", "Windows pipe did not acknowledge cleanup", nil))
				})
			}
		})
		defer stopClose()
		c.mu.Lock()
		c.prefix = []byte{}
		c.mu.Unlock()
		if len(rest) != 0 {
			c.receive(socket, rest)
		}
		c.settle(nil)
		buffer := make([]byte, 64*1024)
		var readErr error
		for {
			count, err := socket.Read(buffer)
			if count > 0 {
				c.receive(socket, buffer[:count])
			}
			if err != nil {
				readErr = err
				break
			}
		}
		// The stream's close: its error, or a close without acknowledgement.
		if socketErr := socket.Err(); socketErr != nil {
			return socketErr
		}
		if !errors.Is(readErr, io.EOF) && !socket.Destroyed() {
			return readErr
		}
		c.mu.Lock()
		acknowledged := c.ack
		c.mu.Unlock()
		if !acknowledged {
			return cua.NewNativeError("NATIVE_EOF", "Windows pipe closed without cleanup acknowledgement", nil)
		}
		return nil
	}()
	c.setLogPath(helper)
	if err != nil {
		if !c.isClosing() || admitted {
			caught = withWindowsLog(err, c.currentLogPath())
			c.settle(caught)
		} else {
			c.settle(err)
		}
	}
	timer.Stop()
	c.mu.Lock()
	if c.closeTimer != nil {
		c.closeTimer.Stop()
	}
	c.closing = true
	socket := c.socket
	acknowledged := c.ack
	c.mu.Unlock()
	if socket != nil {
		socket.Destroy(nil)
		if helper != nil {
			helper.removeSocket(socket)
		}
	}
	var cleanupErr error
	if connection != nil {
		if err := connection.Dispose(); err != nil {
			cleanupErr = withWindowsLog(err, c.currentLogPath())
			if caught == nil {
				caught = cleanupErr
			}
		}
	}
	if admitted && !acknowledged {
		cleanupErr = withWindowsLog(cua.NewNativeError("NATIVE_CLEANUP", "Windows pipe ended without native cleanup acknowledgement", nil),
			c.currentLogPath())
	}
	c.settle(cua.NewNativeError("NATIVE_CLOSED", "Native connection is closing", nil))
	c.stdout.CloseWithError(caught)
	c.mu.Lock()
	c.err = caught
	c.closedErr = cleanupErr
	c.mu.Unlock()
	close(c.closed)
	close(c.done)
}

// WindowsNativeRuntime is one provider's connector: it owns a service lease,
// and Agent connections own only their application and snapshot state.
type WindowsNativeRuntime struct {
	owner          Spawner
	pollIntervalMs float64
	launchWaitMs   float64
	transport      WindowsTransport

	mu       sync.Mutex
	helper   *windowsHelper
	disposal *disposal
	channels map[*windowsChannel]struct{}
}

// disposal is the memoized Dispose result.
type disposal struct {
	done chan struct{}
	err  error
}

// NewWindowsNativeRuntime creates one provider runtime. pollIntervalMs is the
// clipboard and application-readiness polling interval; launchWaitMs bounds
// the observation wait after a Shell launch (expiry is not a launch
// failure); transport is the resolved native Windows or WSL method.
func NewWindowsNativeRuntime(owner Spawner, pollIntervalMs, launchWaitMs float64, transport WindowsTransport) *WindowsNativeRuntime {
	if transport == "" {
		transport = TransportPipe
	}
	return &WindowsNativeRuntime{owner: owner, pollIntervalMs: pollIntervalMs, launchWaitMs: launchWaitMs,
		transport: transport, channels: map[*windowsChannel]struct{}{}}
}

// Connect connects one Agent without transferring process ownership to it.
func (r *WindowsNativeRuntime) Connect(config cua.NativeClientConfig) (cua.NativeChannel, error) {
	return r.ConnectWindows(WindowsClientConfig{NativeClientConfig: config})
}

// ConnectWindows connects one Agent with the Windows per-connection options.
func (r *WindowsNativeRuntime) ConnectWindows(config WindowsClientConfig) (cua.NativeChannel, error) {
	r.mu.Lock()
	if r.disposal != nil {
		r.mu.Unlock()
		return nil, cua.NewNativeError("NATIVE_CLOSED", "Windows Computer Use is disposed", nil)
	}
	r.mu.Unlock()
	// One observation decides whether the lease is replaced (DSH checks it
	// without yielding): a helper that was still serving is reused, an ended
	// one is joined first and replaced only if no other connection did so.
	acquire := func() (*windowsHelper, error) {
		r.mu.Lock()
		current := r.helper
		ended := current != nil && current.ended()
		if ended {
			r.mu.Unlock()
			<-current.done
			if current.doneErr != nil {
				return nil, current.doneErr
			}
			r.mu.Lock()
		}
		defer r.mu.Unlock()
		if r.disposal != nil {
			return nil, cua.NewNativeError("NATIVE_CLOSED", "Windows Computer Use is disposed", nil)
		}
		if r.helper == nil || (ended && r.helper == current) {
			r.helper = newWindowsHelper(r.owner, config.NativeClientConfig)
		}
		return r.helper, nil
	}
	startup, abort := context.WithCancelCause(context.Background())
	channel := &windowsChannel{
		owner: r.owner, config: config, pollIntervalMs: r.pollIntervalMs, launchWaitMs: r.launchWaitMs,
		transport: r.transport, stdout: newBufferPipe(), startup: startup, abort: abort,
		logPath: filepath.Join(filepath.Dir(config.HelperPath), "dsh-cua-windows.log"),
		ready:   make(chan struct{}), closed: make(chan struct{}), done: make(chan struct{}),
	}
	r.mu.Lock()
	r.channels[channel] = struct{}{}
	r.mu.Unlock()
	go func() {
		channel.run(acquire)
		r.mu.Lock()
		delete(r.channels, channel)
		r.mu.Unlock()
	}()
	return channel, nil
}

// Dispose closes Agent pipes and joins this Host's connector; other Hosts
// retain their service leases. Every call joins the same disposal.
func (r *WindowsNativeRuntime) Dispose() error {
	r.mu.Lock()
	if r.disposal != nil {
		current := r.disposal
		r.mu.Unlock()
		<-current.done
		return current.err
	}
	current := &disposal{done: make(chan struct{})}
	r.disposal = current
	channels := make([]*windowsChannel, 0, len(r.channels))
	for channel := range r.channels {
		channels = append(channels, channel)
	}
	r.mu.Unlock()
	for _, channel := range channels {
		channel.Close()
	}
	var errs []error
	for _, channel := range channels {
		if err := channel.WaitForClose(); err != nil {
			errs = append(errs, err)
		}
	}
	r.mu.Lock()
	helper := r.helper
	r.mu.Unlock()
	if helper != nil {
		if err := helper.stop(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		current.err = &cua.AggregateError{Message: "Windows Computer Use cleanup failed", Errors: errs}
	}
	close(current.done)
	return current.err
}
