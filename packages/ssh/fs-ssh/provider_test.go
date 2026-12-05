// Ports DSH packages/ssh/fs-ssh/tests/provider.spec.ts: the provider over a
// scripted `ssh` connection (DSH's WireConnection service) and a fixed
// read-only deployment policy.

package fsssh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

var target = dshfs.FsTarget{TargetKey: "/remote/work/file.txt", DisplayPath: "file.txt"}

const streamID = "00000000-0000-4000-8000-000000000001"

type wireCall struct {
	method string
	params map[string]any
	ctx    context.Context
}

type response struct {
	value any
	err   error
	run   func(ctx context.Context) error
}

type wire struct {
	mu        sync.Mutex
	calls     []wireCall
	responses []response
	fallback  *response
}

func (w *wire) queue(values ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, v := range values {
		w.responses = append(w.responses, response{value: v})
	}
}

func (w *wire) reject(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.responses = append(w.responses, response{err: err})
}

func (w *wire) Request(ctx context.Context, method string, params any, _ bool) (json.RawMessage, error) {
	encoded, _ := json.Marshal(params)
	var decoded map[string]any
	_ = json.Unmarshal(encoded, &decoded)
	w.mu.Lock()
	w.calls = append(w.calls, wireCall{method, decoded, ctx})
	var next response
	switch {
	case len(w.responses) > 0:
		next, w.responses = w.responses[0], w.responses[1:]
	case w.fallback != nil:
		next = *w.fallback
	}
	w.mu.Unlock()
	if next.run != nil {
		if err := next.run(ctx); err != nil {
			return nil, err
		}
	}
	if next.err != nil {
		return nil, next.err
	}
	return json.Marshal(next.value)
}

func (w *wire) snapshot() []wireCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]wireCall{}, w.calls...)
}

func (w *wire) last() wireCall {
	calls := w.snapshot()
	return calls[len(calls)-1]
}

type fixedPolicy struct{}

func (fixedPolicy) DefaultMode() sandbox.SandboxMode { return sandbox.ModeReadOnly }
func (fixedPolicy) Resolve() (sandbox.SandboxExecutionPolicy, error) {
	return sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: "/remote/work"}, nil
}

func setup() (*SshFileSystem, *wire) {
	w := &wire{}
	return NewSshFileSystem(w, fixedPolicy{}), w
}

func jsonValue(value any) any {
	encoded, _ := json.Marshal(value)
	var decoded any
	_ = json.Unmarshal(encoded, &decoded)
	return decoded
}

func expectCall(t *testing.T, got wireCall, method string, params any) {
	t.Helper()
	if got.method != method || !reflect.DeepEqual(any(got.params), jsonValue(params)) {
		t.Fatalf("call = %s %v, want %s %v", got.method, got.params, method, jsonValue(params))
	}
}

func codeOf(err error) string {
	var harness *dsherror.HarnessError
	if errors.As(err, &harness) {
		return harness.Code
	}
	return ""
}

func TestDeclaresWatchingUnsupportedWithoutRemoteRequest(t *testing.T) {
	fs, w := setup()
	if _, err := fs.Watch(context.Background(), target, func(error) {}); codeOf(err) != "FS_IO_ERROR" {
		t.Fatal(err)
	}
	if len(w.snapshot()) != 0 {
		t.Fatal("watch sent a request")
	}
}

func TestPreservesPosixFilenamesInFileURLs(t *testing.T) {
	fs, _ := setup()
	for _, c := range [][2]string{
		{"literal%20name.ts", "literal%2520name.ts"},
		{`back\slash.ts`, "back%5Cslash.ts"},
		{"line\nfeed.ts", "line%0Afeed.ts"},
	} {
		path := "/remote/work/" + c[0]
		if got := fs.FileURL(dshfs.FsTarget{TargetKey: dshfs.FsTargetKey(path), DisplayPath: path}); got != "file:///remote/work/"+c[1] {
			t.Fatalf("%q -> %s", c[0], got)
		}
	}
}

func TestKeepsRemoteCanonicalPathsAndSendsRelativeSpelling(t *testing.T) {
	fs, w := setup()
	w.fallback = &response{value: map[string]any{"targetKey": "/remote/physical/file #?.txt", "displayPath": "link/../file #?.txt"}}
	ctx := context.Background()
	resolved, err := fs.Resolve(ctx, "link/../file #?.txt", dshfs.ResolveOptions{Cwd: "/remote/work"})
	if err != nil {
		t.Fatal(err)
	}
	expectCall(t, w.last(), "fs.resolve", map[string]any{"path": "link/../file #?.txt", "cwd": "/remote/work"})
	if w.last().ctx != ctx {
		t.Fatal("signal not forwarded")
	}
	if fs.ProcessPath(resolved) != "/remote/physical/file #?.txt" || fs.FileURL(resolved) != "file:///remote/physical/file%20%23%3F.txt" {
		t.Fatal(resolved)
	}
	if _, ok := fs.ProcessPathFromHostPath("/host/private/bootstrap.js"); ok {
		t.Fatal("host path mapped")
	}
	if _, err := fs.Resolve(nil, "file.txt", dshfs.ResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, w.last(), "fs.resolve", map[string]any{"path": "file.txt"})
	if fs.SandboxMode() != "read-only" {
		t.Fatal(fs.SandboxMode())
	}
}

func TestComparesPosixCanonicalIdentitiesWithoutSiblingPrefix(t *testing.T) {
	fs, _ := setup()
	make := func(path string) dshfs.FsTarget {
		return dshfs.FsTarget{TargetKey: dshfs.FsTargetKey(path), DisplayPath: path}
	}
	root := make("/remote/work")
	if !fs.Contains(root, root) || !fs.Contains(root, target) {
		t.Fatal("containment")
	}
	for _, outside := range []string{"/remote/work-other/file", "/remote", "/outside/file"} {
		if fs.Contains(root, make(outside)) {
			t.Fatal(outside)
		}
	}
}

func TestPreservesMetadataSymlinksEntriesAndMissingObservations(t *testing.T) {
	fs, w := setup()
	info := map[string]any{"version": "v1", "type": "file", "size": 7}
	link := map[string]any{"version": "link-v1", "type": "symlink", "size": 8}
	entries := []any{map[string]any{"name": "file.txt", "type": "file", "target": target, "version": "v1", "size": 7}}
	w.queue(info, nil, link, nil, entries)
	if got, err := fs.Stat(nil, target); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(info)) {
		t.Fatal(got, err)
	}
	if got, err := fs.Stat(nil, target); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if got, err := fs.Lstat(nil, "link", dshfs.ResolveOptions{Cwd: "/remote/work"}); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(link)) {
		t.Fatal(got, err)
	}
	if got, err := fs.Lstat(nil, "missing", dshfs.ResolveOptions{}); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if got, err := fs.ListDir(nil, target); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(entries)) {
		t.Fatal(got, err)
	}
	expectCall(t, w.snapshot()[2], "fs.lstat", map[string]any{"path": "link", "cwd": "/remote/work"})
}

func TestDecodesBinaryResponsesAndRetainsReadLimits(t *testing.T) {
	fs, w := setup()
	data := []byte{0, 255, 128, 10}
	w.queue("remote text", base64.StdEncoding.EncodeToString(data), base64.StdEncoding.EncodeToString(data[1:3]))
	if text, err := fs.ReadText(nil, target); err != nil || text != "remote text" {
		t.Fatal(text, err)
	}
	if got, err := fs.ReadBytes(nil, target, 64); err != nil || !reflect.DeepEqual(got, data) {
		t.Fatal(got, err)
	}
	if got, err := fs.ReadByteRange(nil, target, dshfs.ByteRange{Offset: 1, Length: 2}); err != nil || !reflect.DeepEqual(got, data[1:3]) {
		t.Fatal(got, err)
	}
	calls := w.snapshot()
	expectCall(t, calls[1], "fs.readBytes", map[string]any{"target": target, "maxBytes": 64})
	expectCall(t, calls[2], "fs.readRange", map[string]any{"target": target, "offset": 1, "length": 2})
}

func TestForwardsMutationGuardsAndExplicitPolicy(t *testing.T) {
	fs, w := setup()
	written := map[string]any{"operation": "update", "version": "v2", "before": "old", "after": "new"}
	edited := map[string]any{"version": "v3", "before": "new", "after": "next"}
	w.queue(written, edited)
	ctx := context.Background()
	policy := &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: "/remote/link/.."}
	expected := &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: "v1"}
	edit := dshfs.FsEditRequest{OldString: "new", NewString: "next"}
	if got, err := fs.WriteText(ctx, target, "new", expected, policy); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(written)) {
		t.Fatal(got, err)
	}
	expectCall(t, w.last(), "fs.write", map[string]any{"target": target, "content": "new", "expected": expected, "policy": policy})
	version := dshfs.FsVersion("v2")
	if got, err := fs.EditText(ctx, target, edit, &version, policy); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(edited)) {
		t.Fatal(got, err)
	}
	expectCall(t, w.last(), "fs.edit", map[string]any{"target": target, "edit": edit, "expected": map[string]any{"version": "v2"}, "policy": policy})
}

var readOnly = map[string]any{"mode": "read-only", "workspaceRoot": "/remote/work"}

func TestSendsByteWriteAsBase64UnderResolvedPolicy(t *testing.T) {
	fs, w := setup()
	outcome := map[string]any{"operation": "create", "version": "v1"}
	w.queue(outcome)
	data := []byte{0, 255, 128}
	if got, err := fs.WriteBytes(nil, target, data, nil, nil); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(outcome)) {
		t.Fatal(got, err)
	}
	expectCall(t, w.last(), "fs.writeBytes", map[string]any{"target": target, "data": base64.StdEncoding.EncodeToString(data), "policy": readOnly})
}

func TestRefusesByteWriteAboveLimitBeforeSending(t *testing.T) {
	fs, w := setup()
	for _, size := range []int{48 * 1024 * 1024, 8*1024*1024 + 1} {
		if _, err := fs.WriteBytes(nil, target, make([]byte, size), nil, nil); codeOf(err) != "FS_TOO_LARGE" {
			t.Fatal(err)
		}
	}
	if len(w.snapshot()) != 0 {
		t.Fatal("oversized write was sent")
	}
	w.queue(map[string]any{"operation": "create", "version": "v1"})
	if got, err := fs.WriteBytes(nil, target, make([]byte, 8*1024*1024), nil, nil); err != nil || got.Version != "v1" {
		t.Fatal(got, err)
	}
}

func TestResolvesDeploymentPolicyForMutationsWithoutExplicitPolicy(t *testing.T) {
	fs, w := setup()
	w.queue(map[string]any{"operation": "create", "version": "v1", "before": nil, "after": "new"},
		map[string]any{"version": "v2", "before": "new", "after": "next"})
	if _, err := fs.WriteText(nil, target, "new", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.EditText(nil, target, dshfs.FsEditRequest{OldString: "new", NewString: "next", ReplaceAll: true}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.snapshot() {
		if !reflect.DeepEqual(c.params["policy"], jsonValue(readOnly)) {
			t.Fatal(c.params)
		}
	}
}

func methods(calls []wireCall) []string {
	out := make([]string, len(calls))
	for i, c := range calls {
		out[i] = c.method
	}
	return out
}

func TestPullsTextThroughCompletionWithoutCloseRequest(t *testing.T) {
	fs, w := setup()
	w.queue(streamID, map[string]any{"done": false, "value": ""}, map[string]any{"done": false, "value": "first"}, map[string]any{"done": true, "value": "last"})
	stream, err := fs.StreamText(nil, target)
	if err != nil {
		t.Fatal(err)
	}
	var chunks []string
	for chunk, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, chunk)
	}
	if !reflect.DeepEqual(chunks, []string{"first", "last"}) || !reflect.DeepEqual(methods(w.snapshot()), []string{"fs.stream", "fs.next", "fs.next", "fs.next"}) {
		t.Fatal(chunks, methods(w.snapshot()))
	}
}

func TestClosesRemoteIteratorAfterEarlyConsumerStop(t *testing.T) {
	for _, closeFails := range []bool{false, true} {
		fs, w := setup()
		w.queue(streamID, map[string]any{"done": false, "value": "first"})
		if closeFails {
			w.reject(errors.New("connection lost"))
		} else {
			w.queue(nil)
		}
		stream, _ := fs.StreamText(nil, target)
		for chunk, err := range stream {
			if err != nil || chunk != "first" {
				t.Fatal(chunk, err)
			}
			break
		}
		last := w.last()
		expectCall(t, last, "fs.streamClose", map[string]any{"id": streamID})
		if last.ctx != nil {
			t.Fatal("close carried the caller signal")
		}
	}
}

func TestClosesRemoteIteratorWhenSignalAbortsBetweenPulls(t *testing.T) {
	fs, w := setup()
	w.queue(streamID, map[string]any{"done": false, "value": "first"}, nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stream, _ := fs.StreamText(ctx, target)
	var failure error
	for chunk, err := range stream {
		if err != nil {
			failure = err
			break
		}
		if chunk != "first" {
			t.Fatal(chunk)
		}
		cancel(errors.New("cancel text stream"))
	}
	if failure == nil || failure.Error() != "cancel text stream" {
		t.Fatal(failure)
	}
	expectCall(t, w.last(), "fs.streamClose", map[string]any{"id": streamID})
}

func TestClosesRemoteIteratorAfterMalformedPull(t *testing.T) {
	fs, w := setup()
	w.queue(streamID, map[string]any{"done": false, "value": 1}, nil)
	stream, _ := fs.StreamText(nil, target)
	for _, err := range stream {
		if codeOf(err) != "FS_IO_ERROR" {
			t.Fatal(err)
		}
	}
	expectCall(t, w.last(), "fs.streamClose", map[string]any{"id": streamID})
}

func TestPreservesRemoteFilesystemFailures(t *testing.T) {
	for _, code := range []string{"FS_STALE_VERSION", "FS_SANDBOX_DENIED", "FS_NOT_OBSERVED"} {
		fs, w := setup()
		cause := ssh.NewRemoteOperationError("remote mutation rejected", code)
		w.reject(cause)
		_, err := fs.WriteText(nil, target, "new", nil, nil)
		if codeOf(err) != code || err.Error() != cause.Message || !errors.Is(err, cause) {
			t.Fatal(err)
		}
		if len(w.snapshot()) != 1 {
			t.Fatal("retried")
		}
	}
}

func TestMapsUnrecognizedRemoteCodesToIOFailure(t *testing.T) {
	for _, code := range []string{"", "OTHER_ERROR", "FS_UNKNOWN_REMOTE_CODE"} {
		fs, w := setup()
		w.reject(ssh.NewRemoteOperationError("unrecognized failure", code))
		if _, err := fs.ReadText(nil, target); codeOf(err) != "FS_IO_ERROR" {
			t.Fatal(code, err)
		}
	}
}

func TestReportsCancelledRemoteRequestWithoutRetryingMutation(t *testing.T) {
	fs, w := setup()
	ctx, cancel := context.WithCancel(context.Background())
	w.responses = append(w.responses, response{run: func(context.Context) error { cancel(); return errors.New("request cancelled") }})
	if _, err := fs.WriteText(ctx, target, "new", nil, nil); codeOf(err) != "FS_ABORTED" {
		t.Fatal(err)
	}
	if len(w.snapshot()) != 1 {
		t.Fatal("retried")
	}
}

func TestPreservesCallerCancellationReasonAsFilesystemCancellation(t *testing.T) {
	fs, w := setup()
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller cancelled"))
	w.responses = append(w.responses, response{run: func(ctx context.Context) error { return context.Cause(ctx) }})
	_, err := fs.ReadText(ctx, target)
	if codeOf(err) != "FS_ABORTED" || err.Error() != "caller cancelled" {
		t.Fatal(err)
	}
	if len(w.snapshot()) != 1 {
		t.Fatal(w.snapshot())
	}
}

func TestRejectsMalformedTargetObservations(t *testing.T) {
	for _, raw := range []any{nil, map[string]any{"targetKey": "relative", "displayPath": "file"}, map[string]any{"targetKey": "/remote/file", "displayPath": 1}} {
		fs, w := setup()
		w.queue(raw)
		_, err := fs.Resolve(nil, "file", dshfs.ResolveOptions{})
		var fsErr *dshfs.FsError
		if !errors.As(err, &fsErr) {
			t.Fatal(raw, err)
		}
	}
}

func TestForwardsPatchDeleteMoveAndPreservesPartialResults(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		fs, w := setup()
		policy := &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: "/remote/work"}
		var selected *sandbox.SandboxExecutionPolicy
		var resolved any = readOnly
		if explicit {
			selected, resolved = policy, policy
		}
		version := dshfs.FsVersion("v1")
		anchor := "anchor"
		hunks := []fspatch.PatchHunk{{LineNumber: 3, Context: &anchor, OldLines: []string{"old"}, NewLines: []string{"new"}}}
		edited := map[string]any{"version": "v2", "before": "old", "after": "new"}
		deleted := map[string]any{"before": "old"}
		destination := dshfs.FsTarget{TargetKey: "/remote/work/new.txt", DisplayPath: "new.txt"}
		moved := map[string]any{"sourceBefore": "source before patch\n", "destination": map[string]any{"version": "v2", "before": "old", "after": "new", "operation": "create"},
			"sourceDeleted": false, "sourceFailure": map[string]any{"code": "FS_PERMISSION_DENIED", "message": "cannot delete source"}}
		w.queue(edited, deleted, moved)
		ctx := context.Background()
		if got, err := fs.PatchText(ctx, target, hunks, &version, selected); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(edited)) {
			t.Fatal(got, err)
		}
		expectCall(t, w.last(), "fs.patch", map[string]any{"target": target, "hunks": hunks, "expected": map[string]any{"version": "v1"}, "policy": resolved})
		if got, err := fs.DeleteFile(ctx, target, &version, selected); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(deleted)) {
			t.Fatal(got, err)
		}
		expectCall(t, w.last(), "fs.delete", map[string]any{"target": target, "expected": map[string]any{"version": "v1"}, "policy": resolved})
		options := dshfs.MoveOptions{Hunks: hunks, ExpectedSource: &version, ExpectedDestination: &dshfs.FsWriteIntent{Kind: "createIfAbsent"}}
		if got, err := fs.MoveFile(ctx, target, destination, options, selected); err != nil || !reflect.DeepEqual(jsonValue(got), jsonValue(moved)) {
			t.Fatal(got, err)
		}
		expectCall(t, w.last(), "fs.move", map[string]any{"source": target, "destination": destination,
			"options": map[string]any{"hunks": hunks, "expectedSource": map[string]any{"version": "v1"}, "expectedDestination": map[string]any{"kind": "createIfAbsent"}}, "policy": resolved})
	}
}

func TestPreservesNewRemoteErrors(t *testing.T) {
	for _, code := range []string{"FS_PATCH_MISMATCH", "FS_SAME_TARGET"} {
		fs, w := setup()
		w.fallback = &response{err: ssh.NewRemoteOperationError("rejected", code)}
		if _, err := fs.PatchText(nil, target, nil, nil, nil); codeOf(err) != code || err.Error() != "rejected" {
			t.Fatal(err)
		}
		if params := w.last().params; !reflect.DeepEqual(params["hunks"], []any{}) {
			t.Fatal(params)
		}
	}
}

func TestRejectsMalformedMoveOutcomes(t *testing.T) {
	for _, outcome := range []map[string]any{
		{"destination": map[string]any{"operation": "create", "version": "v", "before": nil, "after": ""}, "sourceDeleted": false},
		{"destination": map[string]any{"operation": "create", "version": "v", "before": nil, "after": ""}, "sourceDeleted": false, "sourceBefore": "", "sourceFailure": map[string]any{"code": "INVALID", "message": "bad"}},
	} {
		fs, w := setup()
		w.fallback = &response{value: outcome}
		if _, err := fs.MoveFile(nil, target, target, dshfs.MoveOptions{}, nil); codeOf(err) != "FS_IO_ERROR" {
			t.Fatal(err)
		}
	}
}

func TestPosixRelative(t *testing.T) {
	for _, c := range [][3]string{{"/a/b", "/a/b/c", "c"}, {"/a/b", "/a", ".."}, {"/", "/x", "x"}, {"/a", "/b/c", "../b/c"}} {
		if got := posixRelative(c[0], c[1]); got != c[2] {
			t.Fatal(c, got)
		}
	}
	if !strings.HasPrefix(posixFileURL("/a/"), "file:///a/") {
		t.Fatal(posixFileURL("/a/"))
	}
}
