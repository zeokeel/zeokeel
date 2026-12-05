//go:build linux || darwin

// Ports DSH packages/ssh/ssh/tests/fixtures/helper.ts and the
// helper-boundaries / helper-runtime / collection specs (subset): the real
// Go helper served over in-memory administrative pipes, with real
// TLS-PSK unix-socket streams and real local processes.

package ssh

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

type helperHarness struct {
	root    string
	entry   string
	client  *SshRpcPeer
	serving chan error
	cancel  context.CancelCauseFunc
	hello   Hello
}

func newHelperHarness(t *testing.T, handshake bool, leaseMs int, kind string) *helperHarness {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dsh-ssh-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := filepath.EvalSymlinks(dir)
	entry := filepath.Join(root, "helper-entry")
	if err := os.WriteFile(entry, []byte("helper entry identity\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancelCause(context.Background())
	h := &helperHarness{root: root, entry: entry, serving: make(chan error, 1), cancel: cancel}
	go func() {
		h.serving <- RunSshHelper(HelperTransport{Input: inR, Output: outW, EntryPath: entry, Kind: kind, Signal: ctx})
	}()
	h.client = NewSshRpcPeer(outR, inW, 64*1024*1024, 128, nil)
	t.Cleanup(func() {
		h.client.Close(nil)
		cancel(errors.New("test finished"))
		select {
		case <-h.serving:
		case <-time.After(10 * time.Second):
			t.Error("helper did not stop")
		}
		_ = os.RemoveAll(root)
	})
	if handshake {
		if h.hello, err = Call(context.Background(), h.client, "hello", map[string]any{"protocol": 3, "workspace": root, "leaseMs": leaseMs}, ParseHello); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *helperHarness) call(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	raw, err := h.client.Request(context.Background(), method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return raw
}

func (h *helperHarness) connect(t *testing.T, endpoint SshStreamEndpoint) net.Conn {
	t.Helper()
	raw, err := net.Dial("unix", endpoint.Path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := AuthenticateStream(context.Background(), raw, endpoint.Capability, 5000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestHelperRejectsUnsupportedHostsAndCancellationBeforeStartup(t *testing.T) {
	inR, inW := io.Pipe()
	defer inW.Close()
	if err := RunSshHelper(HelperTransport{Input: inR, Output: io.Discard, Kind: "node-script", Platform: "win32"}); err == nil || !strings.Contains(err.Error(), "POSIX host") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("startup cancelled"))
	if err := RunSshHelper(HelperTransport{Input: inR, Output: io.Discard, Kind: "node-script", Signal: ctx}); err == nil || err.Error() != "startup cancelled" {
		t.Fatal(err)
	}
}

func TestHelperReturnsTheNegotiatedBootstrapDigestAndRejectsInvalidHandshakeFields(t *testing.T) {
	h := newHelperHarness(t, false, 30_000, "node-script")
	for _, params := range []map[string]any{
		{"protocol": 2, "workspace": h.root, "leaseMs": 3000},
		{"protocol": 3, "workspace": "relative", "leaseMs": 3000},
		{"protocol": 3, "workspace": h.root, "leaseMs": 2999},
	} {
		if _, err := Call(context.Background(), h.client, "hello", params, ParseHello); err == nil {
			t.Fatal(params)
		}
	}
	if _, err := h.client.Request(context.Background(), "heartbeat", map[string]any{}); err == nil || !strings.Contains(err.Error(), "not accepting operations") {
		t.Fatal(err)
	}
	bootstrap := filepath.Join(h.root, "bootstrap.js")
	_ = os.WriteFile(bootstrap, []byte("export const identity = \"test\"\n"), 0o600)
	hello, err := Call(context.Background(), h.client, "hello", map[string]any{"protocol": 3, "workspace": h.root, "leaseMs": 3000, "bootstrapPath": bootstrap}, ParseHello)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(bootstrap)
	sum := sha256.Sum256(data)
	entry, _ := os.ReadFile(h.entry)
	entrySum := sha256.Sum256(entry)
	if hello.BootstrapHash != hex.EncodeToString(sum[:]) || hello.Hash != hex.EncodeToString(entrySum[:]) || hello.Workspace != h.root || hello.Kind != "node-script" {
		t.Fatal(hello)
	}
	if !strings.HasPrefix(hello.Root, "/tmp/dsh-ssh-") {
		t.Fatal(hello.Root)
	}
	if _, err := h.client.Request(context.Background(), "hello", map[string]any{"protocol": 3, "workspace": h.root, "leaseMs": 3000}); err == nil || !strings.Contains(err.Error(), "already completed") {
		t.Fatal(err)
	}
}

func TestHelperRefusesAnExternalBootstrapForAnExecutableHelper(t *testing.T) {
	h := newHelperHarness(t, false, 30_000, "executable")
	if _, err := h.client.Request(context.Background(), "hello", map[string]any{"protocol": 3, "workspace": h.root, "leaseMs": 3000, "bootstrapPath": "/external/process.js"}); err == nil || !strings.Contains(err.Error(), "embedded PTC bootstrap") {
		t.Fatal(err)
	}
	hello, err := Call(context.Background(), h.client, "hello", map[string]any{"protocol": 3, "workspace": h.root, "leaseMs": 3000}, ParseHello)
	if err != nil || hello.Kind != "executable" {
		t.Fatal(hello, err)
	}
}

func TestHelperFilesystemOperationsAndBoundedTransfers(t *testing.T) {
	h := newHelperHarness(t, true, 30_000, "node-script")
	target, err := ParseTarget(h.call(t, "fs.resolve", map[string]any{"path": "note.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	policy := map[string]any{"mode": "workspace-write", "workspaceRoot": h.root}
	write := h.call(t, "fs.write", map[string]any{"target": target, "content": "hello", "expected": map[string]any{"kind": "createIfAbsent"}, "policy": policy})
	var outcome dshfs.FsWriteOutcome
	_ = json.Unmarshal(write, &outcome)
	if outcome.Operation != "create" || outcome.After != "hello" {
		t.Fatal(string(write))
	}
	if text, _ := String(h.call(t, "fs.readText", map[string]any{"target": target})); text != "hello" {
		t.Fatal(text)
	}
	denied := map[string]any{"mode": "read-only", "workspaceRoot": h.root}
	if _, err := h.client.Request(context.Background(), "fs.write", map[string]any{"target": target, "content": "x", "policy": denied}); err == nil || err.(*RemoteOperationError).Code != "FS_SANDBOX_DENIED" {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "fs.readBytes", map[string]any{"target": target, "maxBytes": 3}); err == nil || !strings.Contains(err.Error(), "exceeds the 3-byte limit") {
		t.Fatal(err)
	}
	if bytes, _ := String(h.call(t, "fs.readBytes", map[string]any{"target": target, "maxBytes": 16})); bytes != base64.StdEncoding.EncodeToString([]byte("hello")) {
		t.Fatal(bytes)
	}

	if err := os.WriteFile(filepath.Join(h.root, "large"), []byte(strings.Repeat("a", 8*1024*1024+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	large, _ := ParseTarget(h.call(t, "fs.resolve", map[string]any{"path": "large"}))
	if _, err := h.client.Request(context.Background(), "fs.readText", map[string]any{"target": large}); err == nil || err.(*RemoteOperationError).Code != "FS_TOO_LARGE" {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "fs.readRange", map[string]any{"target": large, "offset": 0, "length": 8*1024*1024 + 1}); err == nil {
		t.Fatal("unbounded range accepted")
	}
	stream, _ := String(h.call(t, "fs.stream", map[string]any{"target": large}))
	var next struct {
		Done  bool   `json:"done"`
		Value string `json:"value"`
	}
	_ = json.Unmarshal(h.call(t, "fs.next", map[string]any{"id": stream}), &next)
	if next.Done || next.Value == "" {
		t.Fatal(next)
	}
	h.call(t, "fs.streamClose", map[string]any{"id": stream})
	if _, err := h.client.Request(context.Background(), "fs.next", map[string]any{"id": stream}); err == nil || !strings.Contains(err.Error(), "Unknown SSH text stream") {
		t.Fatal(err)
	}
}

func TestHelperResolvesExecutablesWithTypedNotFound(t *testing.T) {
	h := newHelperHarness(t, true, 30_000, "node-script")
	if path, _ := String(h.call(t, "executable", map[string]any{"command": "sh"})); !strings.HasPrefix(path, "/") {
		t.Fatal(path)
	}
	_, err := h.client.Request(context.Background(), "executable", map[string]any{"command": "dsh-definitely-missing-command"})
	var remote *RemoteOperationError
	if !errors.As(err, &remote) || remote.Code != "SUBPROCESS_EXECUTABLE_NOT_FOUND" {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "sandbox", map[string]any{"argv": []string{"true"}, "policy": map[string]any{"mode": "danger-full-access", "workspaceRoot": h.root}}); err == nil || !strings.Contains(err.Error(), "does not need a sandbox wrapper") {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "nope", map[string]any{}); err == nil || err.Error() != "Unknown SSH helper operation: nope" {
		t.Fatal(err)
	}
}

func TestHelperRunsAnOrdinaryProcessOverAuthenticatedStreams(t *testing.T) {
	h := newHelperHarness(t, true, 30_000, "node-script")
	prepared, err := ParsePrepared(h.call(t, "process.prepare", map[string]any{
		"argv": []string{"sh", "-c", "cat; printf out; printf err >&2; exit 3"}, "cwd": h.root, "graceMs": 1000,
		"stdio": map[string]any{"stdin": "pipe", "stdout": "pipe", "stderr": "pipe"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stdin", "stdout", "stderr"} {
		if !strings.HasPrefix(prepared.Streams[name].Path, h.hello.Root+"/") {
			t.Fatal(prepared.Streams)
		}
		info, err := os.Stat(prepared.Streams[name].Path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatal(info, err)
		}
	}
	stdin := h.connect(t, prepared.Streams["stdin"])
	stdout := h.connect(t, prepared.Streams["stdout"])
	stderr := h.connect(t, prepared.Streams["stderr"])
	if _, err := Call(context.Background(), h.client, "process.start", map[string]any{"id": prepared.ID}, Unknown); err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "process.start", map[string]any{"id": prepared.ID}); err == nil || !strings.Contains(err.Error(), "already requested") {
		t.Fatal(err)
	}
	_, _ = stdin.Write([]byte("in-"))
	_ = stdin.(interface{ CloseWrite() error }).CloseWrite()
	out, _ := io.ReadAll(stdout)
	errOut, _ := io.ReadAll(stderr)
	if string(out) != "in-out" || string(errOut) != "err" {
		t.Fatal(string(out), string(errOut))
	}
	done, err := ParseCompletion(h.call(t, "process.done", map[string]any{"id": prepared.ID}))
	if err != nil || done.Outcome.ExitCode == nil || *done.Outcome.ExitCode != 3 {
		t.Fatal(done, err)
	}
	if exited, _ := Bool(h.call(t, "process.wait", map[string]any{"id": prepared.ID})); !exited {
		t.Fatal("not exited")
	}
}

func TestHelperForwardsCollectedSnapshotsAndRetainsTheFinalTail(t *testing.T) {
	h := newHelperHarness(t, true, 30_000, "node-script")
	prepared, err := ParsePrepared(h.call(t, "process.prepare", map[string]any{
		"argv": []string{"sh", "-c", "printf 0123456789"}, "cwd": h.root, "graceMs": 1000,
		"stdio": map[string]any{"stdin": "ignore", "stdout": map[string]any{"maxBytes": 4}, "stderr": "pipe"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	stdout := h.connect(t, prepared.Streams["stdout"])
	stderr := h.connect(t, prepared.Streams["stderr"])
	snapshots := make(chan OutputSnapshot, 16)
	NewSshRpcPeer(stdout, stdout, OutputSnapshotFrameLimit(4), 1, func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		snapshot, err := ParseOutputSnapshot(raw)
		if err == nil && method == "snapshot" {
			snapshots <- snapshot
		}
		return nil, err
	})
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	h.call(t, "process.start", map[string]any{"id": prepared.ID})
	done, err := ParseCompletion(h.call(t, "process.done", map[string]any{"id": prepared.ID}))
	if err != nil {
		t.Fatal(err)
	}
	tail, _ := base64.StdEncoding.DecodeString(done.Collected["stdout"].Tail)
	if string(tail) != "6789" || done.Collected["stdout"].TotalBytes != 10 {
		t.Fatal(done)
	}
	select {
	case snapshot := <-snapshots:
		if snapshot.TotalBytes == 0 {
			t.Fatal(snapshot)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no live snapshot was forwarded")
	}
}

func TestHelperRunsATerminalProcess(t *testing.T) {
	h := newHelperHarness(t, true, 30_000, "node-script")
	prepared, err := ParsePrepared(h.call(t, "process.prepare", map[string]any{
		"argv": []string{"sh", "-c", "echo term-ok"}, "cwd": h.root, "graceMs": 1000,
		"env":      map[string]any{"PRESENT": "value", "REMOVED": nil},
		"terminal": map[string]any{"terminalType": "dumb", "rows": 24, "cols": 80},
	}))
	if err != nil {
		t.Fatal(err)
	}
	terminal := h.connect(t, prepared.Streams["terminal"])
	var started StartResult
	_ = json.Unmarshal(h.call(t, "process.start", map[string]any{"id": prepared.ID}), &started)
	if started.Pid == nil || *started.Pid <= 0 {
		t.Fatal(started)
	}
	out, _ := io.ReadAll(terminal)
	if !strings.Contains(string(out), "term-ok") {
		t.Fatal(string(out))
	}
	done, err := ParseCompletion(h.call(t, "process.done", map[string]any{"id": prepared.ID}))
	if err != nil || *done.Outcome.ExitCode != 0 {
		t.Fatal(done, err)
	}
}

func TestHelperRejectsUnauthenticatedStreamsAndExpiresUnstartedReservations(t *testing.T) {
	h := newHelperHarness(t, true, 30_000, "node-script")
	prepared, err := ParsePrepared(h.call(t, "process.prepare", map[string]any{
		"argv": []string{"true"}, "cwd": h.root, "graceMs": 100,
		"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Dial("unix", prepared.Streams["stdout"].Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AuthenticateStream(context.Background(), raw, strings.Repeat("0", 64), 5000); err == nil {
		t.Fatal("a wrong capability authenticated")
	}
	h.call(t, "process.terminate", map[string]any{"id": prepared.ID})
	if _, err := os.Stat(prepared.Streams["stdout"].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "process.done", map[string]any{"id": prepared.ID}); err == nil || !strings.Contains(err.Error(), "Unknown or expired") {
		t.Fatal(err)
	}
}

func TestHelperExpiresTheClientLeaseAndJoinsOpenStreamsAndSockets(t *testing.T) {
	h := newHelperHarness(t, true, 3000, "node-script")
	_ = os.WriteFile(filepath.Join(h.root, "text"), []byte("pending stream"), 0o600)
	target, _ := ParseTarget(h.call(t, "fs.resolve", map[string]any{"path": "text"}))
	h.call(t, "fs.stream", map[string]any{"target": target})
	prepared, err := ParsePrepared(h.call(t, "process.prepare", map[string]any{
		"argv": []string{"true"}, "cwd": h.root, "graceMs": 100,
		"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	h.call(t, "heartbeat", map[string]any{})
	select {
	case <-h.serving:
	case <-time.After(10 * time.Second):
		t.Fatal("lease did not expire")
	}
	h.serving <- nil
	if _, err := os.Stat(h.hello.Root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(prepared.Streams["stdout"].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := h.client.Request(context.Background(), "heartbeat", map[string]any{}); err == nil { // the transport is gone; the exact error depends on which pipe end noticed first
		t.Fatal(err)
	}
}
