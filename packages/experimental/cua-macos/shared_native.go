// Port of DSH packages/experimental/cua-macos/src/shared-native.ts: the
// per-Agent byte connection to the per-user shared native helper.

package cuamacos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// handshakeByteLimit bounds the helper's readiness frame, newline included.
const handshakeByteLimit = 8192

// RuntimeDirectory is the per-user owner-only directory holding the shared
// helper's socket (DSH `/tmp/dsh-cua-${uid}`; always under /tmp so the
// launcher and every Host agree on it regardless of TMPDIR).
func RuntimeDirectory(uid int) string { return "/tmp/dsh-cua-" + strconv.Itoa(uid) }

// helloConfig is the handshake configuration in DSH member order.
type helloConfig struct {
	MaxRequestBytes      float64 `json:"maxRequestBytes"`
	MaxResponseBytes     float64 `json:"maxResponseBytes"`
	AxTimeoutMs          float64 `json:"axTimeoutMs"`
	TextEventIntervalMs  float64 `json:"textEventIntervalMs"`
	MaxClickHoldMs       float64 `json:"maxClickHoldMs"`
	ScreenshotTimeoutMs  float64 `json:"screenshotTimeoutMs"`
	TimeoutMs            float64 `json:"timeoutMs"`
	GraceMs              float64 `json:"graceMs"`
	RecentActivityWindow any     `json:"recentActivityWindowMs"`
}

type helloFrame struct {
	Type       string      `json:"type"`
	Protocol   int         `json:"protocol"`
	RuntimeKey string      `json:"runtimeKey"`
	Config     helloConfig `json:"config"`
}

// runtimeLocation is one prepared helper identity.
type runtimeLocation struct {
	helperPath string
	runtimeKey string
	directory  string
}

// launcherExit is the settled pair of a launcher's outcome and managed range
// release (DSH `Promise.allSettled([done, waitForExit()])`).
type launcherExit struct {
	settled  chan struct{}
	outcome  subprocess.Outcome
	doneErr  error
	exited   bool
	rangeErr error
}

// channelOptions are the injectable process, directory and socket seams.
type channelOptions struct {
	// spawn starts the launcher; nil uses the owner's subprocess service.
	spawn func(subprocess.SpawnSpec) (subprocess.Handle, error)
	// directory and uid locate the owner-only runtime directory; an empty
	// directory uses RuntimeDirectory(os.Getuid()).
	directory string
	uid       int
	// dial opens the helper socket; nil dials a unix socket.
	dial func(ctx context.Context, path string) (net.Conn, error)
}

// SharedNativeChannel is one Agent's connection to the shared helper. Writes
// wait for identity-checked readiness; nothing is replayed after a failure.
type SharedNativeChannel struct {
	owner   cordis.Context
	config  cua.NativeClientConfig
	recent  any
	options channelOptions

	stdoutR      *io.PipeReader
	stdoutW      *io.PipeWriter
	ready        chan struct{}
	failed       chan struct{}
	done         chan struct{}
	startup      context.Context
	abort        context.CancelCauseFunc
	startupTimer *time.Timer

	mu               sync.Mutex
	conn             net.Conn
	connected        bool
	closing          bool
	launcher         subprocess.Handle
	launcherFinished bool
	launcherExit     *launcherExit
	cleanupTimer     *time.Timer
	cleanupFailure   error
	startFailure     error
	err              error
	closeErr         error
}

// NewSharedNativeChannel prepares or joins the shared native process for one
// Agent connection. owner provides the subprocess service that runs the
// short-lived launcher; recentActivityWindowMs is the configured lookback
// (milliseconds or "off").
func NewSharedNativeChannel(owner cordis.Context, config cua.NativeClientConfig, recentActivityWindowMs any) *SharedNativeChannel {
	return newSharedNativeChannel(owner, config, recentActivityWindowMs, channelOptions{})
}

func newSharedNativeChannel(owner cordis.Context, config cua.NativeClientConfig, recent any, options channelOptions) *SharedNativeChannel {
	if options.directory == "" {
		options.uid = os.Getuid()
		options.directory = RuntimeDirectory(options.uid)
	}
	stdoutR, stdoutW := io.Pipe()
	startup, abort := context.WithCancelCause(context.Background())
	c := &SharedNativeChannel{
		owner: owner, config: config, recent: recent, options: options,
		stdoutR: stdoutR, stdoutW: stdoutW,
		ready: make(chan struct{}), failed: make(chan struct{}), done: make(chan struct{}),
		startup: startup, abort: abort,
	}
	c.startupTimer = time.AfterFunc(milliseconds(config.ConnectTimeoutMs), func() {
		abort(cua.NewNativeError("NATIVE_CONNECT_TIMEOUT", "Native connection exceeded "+formatMs(config.ConnectTimeoutMs)+"ms", nil))
	})
	go c.run()
	return c
}

// milliseconds converts a configured millisecond budget.
func milliseconds(value float64) time.Duration {
	return time.Duration(value * float64(time.Millisecond))
}

// Stdin implements cua.NativeChannel; closing it releases the connection
// (DSH `stdin.end()`).
func (c *SharedNativeChannel) Stdin() io.Writer { return &channelWriter{channel: c} }

// Stdout implements cua.NativeChannel.
func (c *SharedNativeChannel) Stdout() io.Reader { return c.stdoutR }

// Done implements cua.NativeChannel.
func (c *SharedNativeChannel) Done() <-chan struct{} { return c.done }

// Err implements cua.NativeChannel: the cleanup failure, else the connection
// failure (DSH `done` rejection), nil after an orderly end.
func (c *SharedNativeChannel) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// WaitForClose implements cua.NativeChannel: it fails only when cleanup
// failed (DSH `waitForClose`).
func (c *SharedNativeChannel) WaitForClose() error {
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}

// Close stops writes and releases this connection's native state. Before
// readiness it cancels startup and terminates an unfinished launcher; after
// readiness it half-closes the socket and waits graceMs for the helper's
// cleanup acknowledgement.
func (c *SharedNativeChannel) Close() {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return
	}
	c.closing = true
	c.startupTimer.Stop()
	if !c.connected {
		c.abort(cua.NewNativeError("NATIVE_CLOSED", "Native connection closed before it became ready", nil))
		launcher, finished := c.launcher, c.launcherFinished
		c.mu.Unlock()
		if launcher != nil && !finished {
			launcher.Terminate()
		}
		return
	}
	conn := c.conn
	c.cleanupTimer = time.AfterFunc(milliseconds(c.config.GraceMs), func() {
		c.mu.Lock()
		if c.cleanupFailure == nil {
			c.cleanupFailure = cua.NewNativeError("NATIVE_CLEANUP",
				"Native connection did not finish cleanup within "+formatMs(c.config.GraceMs)+"ms", nil)
		}
		c.mu.Unlock()
		_ = conn.Close()
	})
	c.mu.Unlock()
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	} else {
		_ = conn.Close()
	}
}

// channelWriter writes after readiness.
type channelWriter struct{ channel *SharedNativeChannel }

// Write implements io.Writer.
func (w *channelWriter) Write(chunk []byte) (int, error) {
	c := w.channel
	select {
	case <-c.ready:
	case <-c.failed:
		c.mu.Lock()
		failure := c.startFailure
		c.mu.Unlock()
		return 0, failure
	}
	c.mu.Lock()
	conn, closing := c.conn, c.closing
	c.mu.Unlock()
	if closing {
		return 0, cua.NewNativeError("NATIVE_CLOSED", "Native connection is closing", nil)
	}
	n, err := conn.Write(chunk)
	if err != nil {
		// A failed write destroys the writable side, which closes the
		// connection (DSH Writable destroy).
		c.Close()
	}
	return n, err
}

// Close implements io.Closer (DSH `stdin.end()` → `final`).
func (w *channelWriter) Close() error {
	w.channel.Close()
	return nil
}

// run owns the connection lifetime.
func (c *SharedNativeChannel) run() {
	var failure error
	conn, leftover, err := c.establish()
	if err == nil {
		c.mu.Lock()
		if c.startup.Err() != nil {
			err = context.Cause(c.startup)
		} else {
			c.startupTimer.Stop()
			c.connected = true
			c.conn = conn
		}
		c.mu.Unlock()
		if err != nil {
			_ = conn.Close()
		}
	}
	if err != nil {
		if c.startup.Err() != nil {
			err = context.Cause(c.startup)
		}
		failure = err
		c.mu.Lock()
		c.startFailure = failure
		c.mu.Unlock()
		close(c.failed)
	} else {
		close(c.ready)
		failure = c.pump(conn, leftover)
	}
	c.startupTimer.Stop()
	c.mu.Lock()
	wasClosing := c.closing
	if c.cleanupTimer != nil {
		c.cleanupTimer.Stop()
	}
	c.closing = true
	open := c.conn
	c.mu.Unlock()
	if open != nil {
		_ = open.Close()
	}
	cleanupErr := c.cleanup()
	c.mu.Lock()
	if c.cleanupFailure == nil && cleanupErr != nil {
		c.cleanupFailure = cleanupErr
	}
	cleanupFailure := c.cleanupFailure
	switch {
	case cleanupFailure != nil:
		c.err, c.closeErr = cleanupFailure, cleanupFailure
	default:
		c.err = failure
	}
	c.mu.Unlock()
	if cleanupFailure != nil {
		_ = c.stdoutW.CloseWithError(cleanupFailure)
	} else if failure != nil && !wasClosing {
		_ = c.stdoutW.CloseWithError(failure)
	} else {
		_ = c.stdoutW.Close()
	}
	close(c.done)
}

// pump forwards the admitted socket to Stdout until the socket closes; an
// orderly helper end returns nil.
func (c *SharedNativeChannel) pump(conn net.Conn, leftover []byte) error {
	if len(leftover) > 0 {
		if _, err := c.stdoutW.Write(leftover); err != nil {
			return err
		}
	}
	_, err := io.Copy(c.stdoutW, conn)
	if err == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cleanupFailure != nil {
		return c.cleanupFailure
	}
	return err
}

// establish prepares the helper identity, ensures the shared process and
// joins its identity-checked socket, retrying while a server exits with its
// last client before admitting this one.
func (c *SharedNativeChannel) establish() (net.Conn, []byte, error) {
	location, err := c.prepare()
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(location.directory, location.runtimeKey+".sock")
	for {
		if err := c.ensureShared(location); err != nil {
			return nil, nil, err
		}
		conn, leftover, retry, err := c.connectOnce(path, location.runtimeKey)
		if err != nil {
			return nil, nil, err
		}
		if !retry {
			return conn, leftover, nil
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-timer.C:
		case <-c.startup.Done():
			timer.Stop()
			return nil, nil, context.Cause(c.startup)
		}
	}
}

// prepare resolves the helper identity and the owner-only runtime directory.
func (c *SharedNativeChannel) prepare() (runtimeLocation, error) {
	helperPath, err := filepath.Abs(c.config.HelperPath)
	if err != nil {
		return runtimeLocation{}, err
	}
	if helperPath, err = filepath.EvalSymlinks(helperPath); err != nil {
		return runtimeLocation{}, err
	}
	digest, err := sha256File(helperPath)
	if err != nil {
		return runtimeLocation{}, err
	}
	if c.startup.Err() != nil {
		return runtimeLocation{}, context.Cause(c.startup)
	}
	directory := c.options.directory
	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return runtimeLocation{}, err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return runtimeLocation{}, err
	}
	owner, ok := statOwner(info)
	if !ok || !info.IsDir() || owner.uid != c.options.uid || info.Mode().Perm() != 0o700 {
		return runtimeLocation{}, cua.NewNativeError("NATIVE_RUNTIME_DIRECTORY",
			"Native runtime directory must be a real, owner-only directory owned by the current user", nil)
	}
	return runtimeLocation{helperPath: helperPath, runtimeKey: digest, directory: directory}, nil
}

// spawnLauncher starts one launcher through the seam or the owner's
// subprocess service.
func (c *SharedNativeChannel) spawnLauncher(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	if c.options.spawn != nil {
		return c.options.spawn(spec)
	}
	service, ok := cordis.Get(c.owner, subprocess.Key)
	if !ok || service == nil {
		return nil, cua.NewNativeError("NATIVE_CONNECT", "Native connection failed", errors.New("the subprocess service is unavailable"))
	}
	return service.Spawn(spec)
}

// ensureShared runs the short-lived launcher that starts or confirms the
// shared helper, waiting for both its outcome and its managed range release.
func (c *SharedNativeChannel) ensureShared(location runtimeLocation) error {
	if c.startup.Err() != nil {
		return context.Cause(c.startup)
	}
	c.mu.Lock()
	c.launcherFinished = false
	c.mu.Unlock()
	handle, err := c.spawnLauncher(subprocess.SpawnSpec{
		Argv: []string{location.helperPath, "--ensure-shared", "--runtime-key", location.runtimeKey,
			"--runtime-directory", location.directory,
			"--startup-timeout-ms", formatMs(c.config.ConnectTimeoutMs)},
		Cwd: c.config.Cwd, GraceMs: c.config.GraceMs, Signal: c.startup,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 8192}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 8192}),
		},
	})
	if err != nil {
		return err
	}
	exit := &launcherExit{settled: make(chan struct{})}
	c.mu.Lock()
	c.launcher, c.launcherExit = handle, exit
	c.mu.Unlock()
	go func() {
		var wait sync.WaitGroup
		wait.Add(2)
		go func() {
			defer wait.Done()
			exit.outcome, exit.doneErr = handle.Done()
		}()
		go func() {
			defer wait.Done()
			exit.exited, exit.rangeErr = handle.WaitForExit(nil)
		}()
		wait.Wait()
		close(exit.settled)
	}()
	select {
	case <-exit.settled:
	case <-c.startup.Done():
		return context.Cause(c.startup)
	}
	c.mu.Lock()
	c.launcherFinished = true
	c.mu.Unlock()
	if exit.rangeErr != nil {
		return exit.rangeErr
	}
	if !exit.exited {
		return cua.NewNativeError("NATIVE_CLEANUP", "Native launcher process range did not close", nil)
	}
	if exit.doneErr != nil {
		return exit.doneErr
	}
	if exit.outcome.ExitCode == nil || *exit.outcome.ExitCode != 0 || exit.outcome.Signal != "" {
		collected := handle.Collected()
		var response any
		if json.Unmarshal([]byte(collectedText(collected.Stdout)), &response) == nil {
			if code, message, ok := parseRefusal(response); ok {
				return cua.NewNativeError(code, message, nil)
			}
		}
		stderr := collectedText(collected.Stderr)
		message := fmt.Sprintf("Native launcher failed (exit %s, signal %s)", formatExit(exit.outcome.ExitCode), formatSignal(exit.outcome.Signal))
		if stderr != "" {
			message += ": " + stderr
		}
		return cua.NewNativeError("NATIVE_STARTUP", message, nil)
	}
	return nil
}

// dial opens the helper socket.
func (c *SharedNativeChannel) dial(path string) (net.Conn, error) {
	if c.options.dial != nil {
		return c.options.dial(c.startup, path)
	}
	var dialer net.Dialer
	return dialer.DialContext(c.startup, "unix", path)
}

// connectOnce joins the socket and performs the identity handshake. retry
// reports a socket that closed before admission (the server exited with its
// last client), which DSH answers by ensuring the shared process again.
func (c *SharedNativeChannel) connectOnce(path, runtimeKey string) (net.Conn, []byte, bool, error) {
	if c.startup.Err() != nil {
		return nil, nil, false, context.Cause(c.startup)
	}
	conn, err := c.dial(path)
	if err != nil {
		if c.startup.Err() != nil {
			return nil, nil, false, context.Cause(c.startup)
		}
		return nil, nil, retryableSocketError(err), unlessRetryable(err)
	}
	stop := context.AfterFunc(c.startup, func() { _ = conn.Close() })
	accepted := false
	defer func() {
		if !accepted {
			stop()
			_ = conn.Close()
		}
	}()
	hello, err := json.Marshal(helloFrame{
		Type: "hello", Protocol: 1, RuntimeKey: runtimeKey,
		Config: helloConfig{
			MaxRequestBytes: c.config.MaxRequestBytes, MaxResponseBytes: c.config.MaxResponseBytes,
			AxTimeoutMs: c.config.AxTimeoutMs, TextEventIntervalMs: c.config.TextEventIntervalMs,
			MaxClickHoldMs: c.config.MaxClickHoldMs, ScreenshotTimeoutMs: c.config.ScreenshotTimeoutMs,
			TimeoutMs: c.config.TimeoutMs, GraceMs: c.config.GraceMs, RecentActivityWindow: c.recent,
		},
	})
	if err != nil {
		return nil, nil, false, err
	}
	if _, err := conn.Write(append(hello, '\n')); err != nil {
		if c.startup.Err() != nil {
			return nil, nil, false, context.Cause(c.startup)
		}
		return nil, nil, retryableSocketError(err), unlessRetryable(err)
	}
	var frame []byte
	buffer := make([]byte, 4096)
	for {
		n, readErr := conn.Read(buffer)
		if n > 0 {
			chunk := buffer[:n]
			newline := bytes.IndexByte(chunk, '\n')
			length := n
			if newline >= 0 {
				length = newline + 1
			}
			if len(frame)+length > handshakeByteLimit {
				return nil, nil, false, cua.NewNativeError("NATIVE_PROTOCOL", "Native handshake exceeded its byte limit", nil)
			}
			frame = append(frame, chunk[:length]...)
			if newline >= 0 {
				if err := admit(frame[:len(frame)-1], runtimeKey); err != nil {
					return nil, nil, false, err
				}
				if !stop() {
					return nil, nil, false, context.Cause(c.startup)
				}
				accepted = true
				return conn, append([]byte(nil), chunk[length:]...), false, nil
			}
		}
		if readErr != nil {
			if c.startup.Err() != nil {
				return nil, nil, false, context.Cause(c.startup)
			}
			if errors.Is(readErr, io.EOF) || retryableSocketError(readErr) {
				return nil, nil, true, nil
			}
			return nil, nil, false, readErr
		}
	}
}

// admit validates the readiness frame: an explicit refusal keeps its code;
// anything else that is not the expected strict ready record is a protocol
// failure.
func admit(frame []byte, runtimeKey string) error {
	invalid := func(cause error) error {
		return cua.NewNativeError("NATIVE_PROTOCOL", "Native helper refused or returned an invalid handshake", cause)
	}
	if !utf8.Valid(frame) {
		return invalid(errors.New("The encoded data was not valid for encoding utf-8"))
	}
	var value any
	if err := json.Unmarshal(frame, &value); err != nil {
		return invalid(err)
	}
	if code, message, ok := parseRefusal(value); ok {
		return cua.NewNativeError(code, message, nil)
	}
	key, ok := parseReady(value)
	if !ok {
		return invalid(errors.New("invalid ready frame"))
	}
	if key != runtimeKey {
		return invalid(cua.NewNativeError("NATIVE_PROTOCOL", "Native handshake returned a different runtime identity", nil))
	}
	return nil
}

// exactKeys reports an object with exactly the given members (zod strict).
func exactKeys(value any, keys ...string) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	if !ok || len(object) != len(keys) {
		return nil, false
	}
	for _, key := range keys {
		if _, present := object[key]; !present {
			return nil, false
		}
	}
	return object, true
}

// parseRefusal matches DSH's strict `{ type: 'error', code, message }`.
func parseRefusal(value any) (string, string, bool) {
	object, ok := exactKeys(value, "type", "code", "message")
	if !ok || object["type"] != "error" {
		return "", "", false
	}
	code, codeOK := object["code"].(string)
	message, messageOK := object["message"].(string)
	if !codeOK || code == "" || !messageOK {
		return "", "", false
	}
	return code, message, true
}

// parseReady matches DSH's strict ready record and returns its runtime key.
func parseReady(value any) (string, bool) {
	object, ok := exactKeys(value, "type", "protocol", "runtimeKey", "pid", "instanceId")
	if !ok || object["type"] != "ready" || object["protocol"] != float64(1) {
		return "", false
	}
	key, keyOK := object["runtimeKey"].(string)
	instance, instanceOK := object["instanceId"].(string)
	pid, pidOK := object["pid"].(float64)
	if !keyOK || !instanceOK || instance == "" || !pidOK || pid <= 0 || pid != math.Trunc(pid) || pid > 1<<53-1 {
		return "", false
	}
	return key, true
}

// retryableSocketError is a socket that vanished before admission.
func retryableSocketError(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET)
}

// unlessRetryable keeps only non-retryable failures.
func unlessRetryable(err error) error {
	if retryableSocketError(err) {
		return nil
	}
	return err
}

// cleanup terminates an unfinished launcher and waits graceMs for its
// managed range.
func (c *SharedNativeChannel) cleanup() error {
	c.mu.Lock()
	launcher, finished, exit := c.launcher, c.launcherFinished, c.launcherExit
	c.mu.Unlock()
	if launcher != nil && !finished {
		launcher.Terminate()
	}
	if exit == nil {
		return nil
	}
	timer := time.NewTimer(milliseconds(c.config.GraceMs))
	defer timer.Stop()
	select {
	case <-exit.settled:
	case <-timer.C:
		return cua.NewNativeError("NATIVE_CLEANUP", "Native startup cleanup exceeded "+formatMs(c.config.GraceMs)+"ms", nil)
	}
	if exit.rangeErr != nil {
		return exit.rangeErr
	}
	if !exit.exited {
		return cua.NewNativeError("NATIVE_CLEANUP", "Native launcher process range did not close", nil)
	}
	return nil
}

// sha256File digests one file.
func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// collectedText reads the retained collected output.
func collectedText(reader subprocess.OutputReader) string {
	if reader == nil {
		return ""
	}
	return reader.ReadFromByte(0).Text
}

// formatExit renders an exit code the way JavaScript prints it.
func formatExit(code *int) string {
	if code == nil {
		return "null"
	}
	return strconv.Itoa(*code)
}

// formatSignal renders a signal the way JavaScript prints it.
func formatSignal(signal string) string {
	if signal == "" {
		return "null"
	}
	return signal
}
