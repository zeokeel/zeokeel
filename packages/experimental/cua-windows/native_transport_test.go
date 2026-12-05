// Port of DSH packages/experimental/cua-windows/tests/native-transport.spec.ts:
// WSL bridge exit is part of native connection cleanup, independently of
// protocol EOF.

package cuawindows

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

var transportConfig = cua.NativeClientConfig{HelperPath: "/fixture.exe", Cwd: "/", TimeoutMs: 30000, ConnectTimeoutMs: 5000,
	ScreenshotTimeoutMs: 5000, AxTimeoutMs: 3000, MaxRequestBytes: 1048576, MaxResponseBytes: 1048576,
	GraceMs: 3000, TextEventIntervalMs: 0, MaxClickHoldMs: 10000}

// endedWriter records whether the bridge's standard input was ended.
type endedWriter struct {
	io.WriteCloser
	ended chan struct{}
}

func (w *endedWriter) Close() error {
	select {
	case <-w.ended:
	default:
		close(w.ended)
	}
	return w.WriteCloser.Close()
}

type bridgeFixture struct {
	connection *WindowsConnection
	handle     *fakeHandle
	stdin      *endedWriter
}

func newBridge(t *testing.T, joined bool, graceMs float64) *bridgeFixture {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	stdin := &endedWriter{WriteCloser: inWriter, ended: make(chan struct{})}
	handle := newFakeHandle()
	handle.stdin, handle.stdout = stdin, outReader
	handle.onTerminate = func() { handle.resolve(nil, "SIGTERM") }
	handle.waitForExit = func() (bool, error) { return joined, nil }
	config := transportConfig
	config.GraceMs = graceMs
	connection, err := ConnectWindowsPipe(context.Background(), spawnFunc(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		return handle, nil
	}), config, "pipe", "digest", TransportStdio)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		connection.Stream.Destroy(nil)
		_ = inReader.Close()
		_ = outWriter.Close()
	})
	return &bridgeFixture{connection: connection, handle: handle, stdin: stdin}
}

func ended(w *endedWriter) bool {
	select {
	case <-w.ended:
		return true
	default:
		return false
	}
}

func TestJoinsBridgeExitWithProcessCleanup(t *testing.T) {
	for _, row := range []struct {
		name     string
		exitCode int
		joined   bool
		error    string
	}{
		{"exit 0 joined", 0, true, ""},
		{"exit 1 joined", 1, true, "exited unsuccessfully"},
		{"exit 0 unjoined", 0, false, "did not exit"},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := newBridge(t, row.joined, transportConfig.GraceMs)
			closing := async(f.connection.Dispose)
			eventually(t, "stdin end", func() bool { return ended(f.stdin) })
			f.handle.resolve(exit(row.exitCode), "")
			err := await(t, "dispose", closing)
			if row.error == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), row.error) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestReportsAMissingNativePipeBeforeAConnectionIsAdmitted(t *testing.T) {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	// A short absent path: Unix-domain socket paths are limited to ~100 bytes.
	endpoint := filepath.Join("/tmp", hex.EncodeToString(id))
	if HostPlatform() == "win32" {
		endpoint = `\\.\pipe\` + hex.EncodeToString(id)
	}
	_, err := ConnectWindowsPipe(context.Background(), spawnFunc(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		t.Fatal("unexpected bridge")
		return nil, nil
	}), transportConfig, endpoint, "digest", TransportPipe)
	if NodeErrorCode(err) != "ENOENT" {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "connect ENOENT "+endpoint {
		t.Fatalf("text = %q", err.Error())
	}
}

func TestReportsARejectedBridgeProcessOnTheStream(t *testing.T) {
	f := newBridge(t, true, transportConfig.GraceMs)
	reason := errors.New("bridge stopped")
	f.handle.reject(reason)
	buffer := make([]byte, 16)
	if _, err := f.connection.Stream.Read(buffer); err == nil {
		t.Fatal("the stream stayed open")
	}
	eventually(t, "stream error", func() bool { return f.connection.Stream.Err() != nil })
	if got := f.connection.Stream.Err(); got.Error() != "bridge stopped" {
		t.Fatalf("stream error = %v", got)
	}
	if err := f.connection.Dispose(); err != reason {
		t.Fatalf("dispose = %v", err)
	}
}

func TestReportsAFailedBridgeExitOnTheStream(t *testing.T) {
	f := newBridge(t, true, transportConfig.GraceMs)
	f.handle.collected = subprocess.CollectedOutputs{Stderr: collectedText("runtime key mismatch")}
	f.handle.resolve(exit(3), "")
	eventually(t, "stream error", func() bool { return f.connection.Stream.Err() != nil })
	if got := f.connection.Stream.Err().Error(); got != "NATIVE_EXITED: Windows bridge failed: runtime key mismatch" {
		t.Fatalf("stream error = %q", got)
	}
}

func TestTerminatesABridgeThatStaysAliveAfterStdinCloses(t *testing.T) {
	f := newBridge(t, true, 5)
	err := f.connection.Dispose()
	if !ended(f.stdin) {
		t.Fatal("stdin was not ended")
	}
	if err == nil || !strings.Contains(err.Error(), "SIGTERM") {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "NATIVE_CLEANUP: Windows bridge exited unsuccessfully (null, SIGTERM)" {
		t.Fatalf("text = %q", err.Error())
	}
}
