// Port of DSH packages/ssh/ssh/tests/helper-lifecycle.spec.ts and
// helper-cleanup-join.spec.ts (the guarantees that do not depend on Node's
// async listener allocation): preparation reserves capacity, close joins the
// allocated directory and listeners, and an expired preparation releases both.
//
// DSH drives the same owner with vi.mock'd fs/subprocess services; the Go
// owner allocates synchronously, so the equivalent cases assert the same
// observable state (refusal messages, an empty root, closed listeners).

//go:build linux || darwin

package ssh

import (
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func lifecycleSpawnRequest(t *testing.T, root string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"argv": []string{"true"}, "cwd": root, "graceMs": 100,
		"stdio": map[string]any{"stdin": "ignore", "stdout": "pipe", "stderr": "pipe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// newLifecycleOwner creates a short root: a prepared stream is a unix socket
// path, which the platform caps at about a hundred bytes.
func newLifecycleOwner(t *testing.T, limit int, preparationMs float64) (*RemoteProcesses, string) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "dsh-ssh-life-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return NewRemoteProcesses(cordis.Root(), root, limit, preparationMs), root
}

// TestPreparationReservesCapacityBeforeAllocation pins the capacity refusal
// message while one reservation is held, and that it survives a prepare that
// never starts.
func TestPreparationReservesCapacityBeforeAllocation(t *testing.T) {
	owner, root := newLifecycleOwner(t, 1, 5000)
	defer owner.Close()
	request := lifecycleSpawnRequest(t, root)

	prepared, err := owner.Prepare(request)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.Streams) != 2 {
		t.Fatalf("streams %v", prepared.Streams)
	}
	if _, err := owner.Prepare(request); err == nil || !strings.Contains(err.Error(), "capacity unavailable") {
		t.Fatalf("second prepare: %v", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("close left %d entries", len(entries))
	}
	if _, err := owner.Prepare(request); err == nil || !strings.Contains(err.Error(), "capacity unavailable") {
		t.Fatalf("prepare after close: %v", err)
	}
}

// TestPreparationExpiryReleasesTheReservationAndItsDirectory pins the
// preparation deadline: the handle disappears, a new prepare is admitted, and
// the abandoned directory is gone.
func TestPreparationExpiryReleasesTheReservationAndItsDirectory(t *testing.T) {
	owner, root := newLifecycleOwner(t, 1, 20)
	defer owner.Close()
	request := lifecycleSpawnRequest(t, root)

	first, err := owner.Prepare(request)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var second Prepared
	for {
		if second, err = owner.Prepare(request); err == nil {
			break
		}
		if !strings.Contains(err.Error(), "capacity unavailable") {
			t.Fatalf("prepare: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the expired preparation never released its capacity")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if second.ID == first.ID {
		t.Fatal("the expired handle was reused")
	}
	if _, err := owner.Done(first.ID); err == nil || !strings.Contains(err.Error(), "Unknown or expired") {
		t.Fatalf("expired done: %v", err)
	}
}

// TestCloseClosesPreparedStreamListeners pins that a reservation's listeners
// stop accepting before close returns.
func TestCloseClosesPreparedStreamListeners(t *testing.T) {
	owner, root := newLifecycleOwner(t, 2, 5000)
	request := lifecycleSpawnRequest(t, root)
	prepared, err := owner.Prepare(request)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := prepared.Streams["stdout"]
	conn, err := net.Dial("unix", endpoint.Path)
	if err != nil {
		t.Fatalf("dial prepared stream: %v", err)
	}
	_ = conn.Close()

	unauthenticated, err := owner.Prepare(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := net.Dial("unix", endpoint.Path); err == nil {
		t.Fatal("a prepared listener still accepts connections after close")
	}
	if _, err := net.Dial("unix", unauthenticated.Streams["stderr"].Path); err == nil {
		t.Fatal("an unused prepared listener still accepts connections after close")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("close left %d entries", len(entries))
	}
}

// TestCloseIsCancelSafeAndIdempotent pins that a second close reports no new
// error and that the owner is unusable afterwards.
func TestCloseIsCancelSafeAndIdempotent(t *testing.T) {
	owner, root := newLifecycleOwner(t, 1, 5000)
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if _, err := owner.Prepare(lifecycleSpawnRequest(t, root)); err == nil {
		t.Fatal("a closed owner prepared a process")
	}
	if _, err := owner.Prepare(lifecycleSpawnRequest(t, root)); err == nil {
		t.Fatal("a closed owner prepared a second process")
	}
}
