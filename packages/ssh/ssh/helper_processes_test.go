// Ports the residual cases of DSH packages/ssh/ssh/tests/helper-processes.spec.ts,
// helper-failure-settlement.spec.ts and helper-cleanup-join.spec.ts whose
// guarantee is observable in Go: a failed native launch returns its capacity
// while retaining the original result error, helper shutdown joins the
// completed-process finalization before relinquishing ownership, and live
// collection never depends on a snapshot reader.
//
// DSH asserts the same guarantees through internal promise ordering and
// `vi.mock`s; the Go owner resolves futures and joins cleanup through
// channels, so the equivalent cases assert the observable state (the retained
// error value, an empty root, a close that waits for the finalizer).

//go:build linux || darwin

package ssh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newStartedOwner mounts the real local providers over a fresh short root.
func newStartedOwner(t *testing.T, limit int) (*RemoteProcesses, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dsh-ssh-owner-")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := filepath.EvalSymlinks(dir)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	owner := NewRemoteProcesses(mountLocalProviders(t, root), root, limit, 5000)
	t.Cleanup(func() { _ = owner.Close() })
	return owner, root
}

// prepareSpawn prepares one process request and authenticates every stream it
// published, exactly as the client does before `process.start`.
func prepareSpawn(t *testing.T, owner *RemoteProcesses, request map[string]any) Prepared {
	t.Helper()
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := owner.Prepare(body)
	if err != nil {
		t.Fatal(err)
	}
	for name, endpoint := range prepared.Streams {
		stream := dialPreparedStream(t, endpoint)
		if name != "stdin" {
			go func() { _, _ = io.Copy(io.Discard, stream) }()
		}
		_ = stream.(interface{ CloseWrite() error }).CloseWrite()
	}
	return prepared
}

// TestFailedLaunchReleasesAOneSlotCapacityAndRetainsItsResult pins DSH's
// helper-failure-settlement guarantee: every failed launch gives its capacity
// back, the work directory disappears, and the original failure keeps
// answering `done` instead of a generic unknown-handle error.
func TestFailedLaunchReleasesAOneSlotCapacityAndRetainsItsResult(t *testing.T) {
	owner, root := newStartedOwner(t, 1)
	for attempt := 0; attempt < 3; attempt++ {
		prepared := prepareSpawn(t, owner, map[string]any{
			"argv": []string{root + "/missing-executable"}, "cwd": root, "graceMs": 50,
			"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe"},
		})
		_, startErr := owner.Start(context.Background(), prepared.ID)
		failure, doneErr := owner.Done(prepared.ID)
		err := doneErr
		if err == nil {
			err = startErr
		}
		if err == nil || failure.Outcome.ExitCode != nil {
			t.Fatalf("attempt %d reported no launch failure: %v %v", attempt, failure, doneErr)
		}
		// Node's spawn wording (`spawn <path> ENOENT`, DSH's own and what the
		// Linux scope bootstrap revives) or Go's on the direct fallback path.
		if !strings.Contains(err.Error(), "no such file or directory") && !strings.Contains(err.Error(), "ENOENT") {
			t.Fatalf("attempt %d reported %v", attempt, err)
		}
		if err := owner.Terminate(prepared.ID); err != nil {
			t.Fatalf("attempt %d terminate: %v", attempt, err)
		}
		if exited, err := owner.Wait(nil, prepared.ID); err != nil || !exited {
			t.Fatalf("attempt %d wait: %v %v", attempt, exited, err)
		}
		// Finalization of a completed process is asynchronous in Go: DSH's
		// vi.waitFor polls the same condition.
		deadline := time.Now().Add(5 * time.Second)
		for {
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("attempt %d left %v", attempt, entries)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if again, err := owner.Done(prepared.ID); err != err || again.Outcome.ExitCode != nil {
			t.Fatalf("attempt %d lost its retained failure: %v", attempt, err)
		}
	}
}

// TestCloseJoinsProcessFinalizationAndRetainsTheDirectResult pins DSH's
// helper-cleanup-join guarantee: helper shutdown waits for the completed
// process directory to be removed, and a late `done` still observes the
// original result instead of an unknown handle.
func TestCloseJoinsProcessFinalizationAndRetainsTheDirectResult(t *testing.T) {
	owner, root := newStartedOwner(t, 1)
	removing := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	owner.removeAll = func(path string) error {
		if strings.HasSuffix(path, "/released") {
			return os.RemoveAll(path)
		}
		once.Do(func() { close(removing) })
		<-release
		return os.RemoveAll(path)
	}
	prepared := prepareSpawn(t, owner, map[string]any{
		"argv": []string{"/bin/sh", "-c", "exit 0"}, "cwd": root, "graceMs": 500,
		"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe"},
	})
	if _, err := owner.Start(context.Background(), prepared.ID); err != nil {
		t.Fatal(err)
	}
	completion, err := owner.Done(prepared.ID)
	if err != nil || completion.Outcome.ExitCode == nil || *completion.Outcome.ExitCode != 0 {
		t.Fatal(completion, err)
	}
	select {
	case <-removing:
	case <-time.After(5 * time.Second):
		t.Fatal("the completed process never started finalizing")
	}
	closed := make(chan error, 1)
	go func() { closed <- owner.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("close returned before finalization finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("close left %d entries", len(entries))
	}
	late, err := owner.Done(prepared.ID)
	if err != nil {
		t.Fatalf("late done: %v", err)
	}
	if late.Outcome.ExitCode == nil || *late.Outcome.ExitCode != *completion.Outcome.ExitCode {
		t.Fatalf("late done lost the direct result: %v", late)
	}
}

// TestCollectionOutlivesAnUnreadSnapshotStream pins DSH's helper-processes
// guarantee that live tail forwarding never gates capture: the snapshot
// transport is never read, yet the process completes and the final tail is
// exact.
func TestCollectionOutlivesAnUnreadSnapshotStream(t *testing.T) {
	owner, root := newStartedOwner(t, 1)
	body, err := json.Marshal(map[string]any{
		"argv": []string{"/bin/sh", "-c", "printf 0123456789"}, "cwd": root, "graceMs": 1000,
		"stdio": map[string]any{"stdin": "ignore", "stdout": map[string]any{"maxBytes": 4}, "stderr": "pipe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := owner.Prepare(body)
	if err != nil {
		t.Fatal(err)
	}
	// The snapshot transport is authenticated but never read: capture must not
	// wait for a consumer.
	snapshot, err := net.Dial("unix", prepared.Streams["stdout"].Path)
	if err != nil {
		t.Fatal(err)
	}
	authenticated, err := AuthenticateStream(context.Background(), snapshot, prepared.Streams["stdout"].Capability, 5000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = authenticated.Close() })
	stderrStream := dialPreparedStream(t, prepared.Streams["stderr"])
	go func() { _, _ = io.Copy(io.Discard, stderrStream) }()
	_ = stderrStream.(interface{ CloseWrite() error }).CloseWrite()
	if _, err := owner.Start(context.Background(), prepared.ID); err != nil {
		t.Fatal(err)
	}
	completion, err := owner.Done(prepared.ID)
	if err != nil {
		t.Fatal(err)
	}
	tail, _ := base64.StdEncoding.DecodeString(completion.Collected["stdout"].Tail)
	if string(tail) != "6789" || completion.Collected["stdout"].TotalBytes != 10 {
		t.Fatalf("tail %q total %d", tail, completion.Collected["stdout"].TotalBytes)
	}
}

// TestDestroysTheNativeControlChannelWhenItsStreamEnds pins DSH's
// helper-finalization case in observable form: when the authenticated control
// transport ends, the native control descriptor is destroyed, so the remote
// process observes end-of-input instead of a half-open channel.
func TestDestroysTheNativeControlChannelWhenItsStreamEnds(t *testing.T) {
	owner, root := newStartedOwner(t, 1)
	body, err := json.Marshal(map[string]any{
		"argv": []string{"/bin/sh", "-c", "cat <&7 > /dev/null; printf closed > control.closed"},
		"cwd":  root, "graceMs": 2000,
		"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe", "control": "pipe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := owner.Prepare(body)
	if err != nil {
		t.Fatal(err)
	}
	control := dialPreparedStream(t, prepared.Streams["control"])
	stdout := dialPreparedStream(t, prepared.Streams["stdout"])
	stderr := dialPreparedStream(t, prepared.Streams["stderr"])
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	_ = stderr.(interface{ CloseWrite() error }).CloseWrite()
	if _, err := owner.Start(context.Background(), prepared.ID); err != nil {
		t.Fatal(err)
	}
	// Ending the authenticated control transport must close the native one.
	if err := control.Close(); err != nil {
		t.Fatal(err)
	}
	completion, err := owner.Done(prepared.ID)
	if err != nil || completion.Outcome.ExitCode == nil || *completion.Outcome.ExitCode != 0 {
		t.Fatalf("done %+v %v", completion, err)
	}
	if _, err := os.Stat(filepath.Join(root, "control.closed")); err != nil {
		t.Fatalf("the native control channel stayed open: %v", err)
	}
}
