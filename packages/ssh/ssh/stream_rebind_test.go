// Port of DSH packages/ssh/ssh/tests/stream-rebind.spec.ts: a workspace-write
// process may replace a prepared stream pathname, but the TLS-PSK key and the
// payload stay private because authentication happens inside the channel, not
// on the path.
//
// Deviation: DSH starts the rebinding listener as a confined child process so
// that it observes the workspace-write permission; the Go test runs the same
// relaying listener in the test process (path replacement, byte capture and
// TLS privacy are identical on the wire) because this port has no
// process-local sandbox backend for the harness to spawn it through.

//go:build linux || darwin

package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// mountLocalProviders mounts the real local filesystem and subprocess runtime
// the remote process owner dispatches through.
func mountLocalProviders(t *testing.T, dir string) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, mount := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{fslocal.Plugin{}, map[string]any{"cwd": dir}},
		{subprocesslocal.Plugin{}, nil},
	} {
		fiber, err := root.Plugin(mount.plugin, mount.config)
		if err == nil {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// acceptedCapture is the replaced listener: it records every byte in both
// directions while relaying to the original pathname.
type acceptedCapture struct {
	mu      sync.Mutex
	capture bytes.Buffer
}

func (c *acceptedCapture) write(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.capture.Write(p)
}

func (c *acceptedCapture) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.capture.Bytes()...)
}

// TestKeepsTheKeyAndPayloadPrivateWhenASocketPathIsRebound pins that replacing
// a prepared stream pathname with a relaying listener still cannot read the
// capability or the authenticated payload.
func TestKeepsTheKeyAndPayloadPrivateWhenASocketPathIsRebound(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dsh-ssh-rebind-")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := filepath.EvalSymlinks(dir)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	ctx := mountLocalProviders(t, root)
	owner := NewRemoteProcesses(ctx, root, 1, 5000)
	t.Cleanup(func() { _ = owner.Close() })

	// The child copies its fd-7 control channel into a file, so the payload can
	// be observed end to end.
	body, err := json.Marshal(map[string]any{
		"argv": []string{"/bin/sh", "-c", "cat <&7 > received"}, "cwd": root, "graceMs": 1000,
		"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe", "control": "pipe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := owner.Prepare(body)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := prepared.Streams["control"]
	saved := endpoint.Path + ".saved"
	if err := os.Rename(endpoint.Path, saved); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	listener, err := net.Listen("unix", endpoint.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	capture := &acceptedCapture{}
	rebound := make(chan struct{})
	go func() {
		defer close(rebound)
		front, err := listener.Accept()
		if err != nil {
			return
		}
		defer front.Close()
		back, err := net.Dial("unix", saved)
		if err != nil {
			return
		}
		defer back.Close()
		var copying sync.WaitGroup
		copying.Add(2)
		go func() {
			defer copying.Done()
			_, _ = io.Copy(io.MultiWriter(back, captureWriter{capture}), front)
			closeWrite(back)
		}()
		go func() {
			defer copying.Done()
			_, _ = io.Copy(io.MultiWriter(front, captureWriter{capture}), back)
			closeWrite(front)
		}()
		copying.Wait()
	}()

	// The legitimate client connects through the replaced pathname.
	control := dialPreparedStream(t, endpoint)
	output := dialPreparedStream(t, prepared.Streams["stdout"])
	stderr := dialPreparedStream(t, prepared.Streams["stderr"])
	go func() { _, _ = io.Copy(io.Discard, output) }()
	go func() { _, _ = io.Copy(io.Discard, stderr) }()

	if _, err := owner.Start(context.Background(), prepared.ID); err != nil {
		t.Fatal(err)
	}
	secret := "private-process-payload-" + hex.EncodeToString(randomBytes(t, 8))
	if _, err := control.Write([]byte(secret)); err != nil {
		t.Fatal(err)
	}
	_ = control.(interface{ CloseWrite() error }).CloseWrite()
	completion, err := owner.Done(prepared.ID)
	if err != nil {
		t.Fatal(err)
	}
	if completion.Outcome.ExitCode == nil || *completion.Outcome.ExitCode != 0 {
		t.Fatal(completion.Outcome)
	}
	received, err := os.ReadFile(filepath.Join(root, "received"))
	if err != nil || string(received) != secret {
		t.Fatalf("the authenticated payload never reached the process: %q %v", received, err)
	}
	<-rebound
	observed := capture.bytes()
	if len(observed) <= len(secret) {
		t.Fatalf("the replaced pathname captured only %d bytes", len(observed))
	}
	if bytes.Contains(observed, []byte(secret)) {
		t.Fatal("the replaced pathname read the authenticated payload")
	}
	key, _ := hex.DecodeString(endpoint.Capability)
	if bytes.Contains(observed, key) || bytes.Contains(observed, []byte(endpoint.Capability)) {
		t.Fatal("the replaced pathname read the stream capability")
	}
}

// captureWriter appends every relayed byte to the capture buffer.
type captureWriter struct{ capture *acceptedCapture }

func (w captureWriter) Write(p []byte) (int, error) {
	w.capture.write(p)
	return len(p), nil
}

func randomBytes(t *testing.T, size int) []byte {
	t.Helper()
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		t.Fatal(err)
	}
	return value
}

// dialPreparedStream dials and authenticates one prepared stream endpoint.
func dialPreparedStream(t *testing.T, endpoint SshStreamEndpoint) net.Conn {
	t.Helper()
	raw, err := net.Dial("unix", endpoint.Path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := AuthenticateStream(context.Background(), raw, endpoint.Capability, 5000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return stream
}
