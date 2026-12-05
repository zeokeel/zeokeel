// Go-only: manual DSH lease interop cross-check. With
// ZEOKEEL_JSONL_HELD_ROOT pointing at a root where
// `node tools/dshgolden/session-persistence-jsonl.mjs hold <root> none golden-basic <ms>`
// currently holds the write lease, a Go write open must be refused.

package sessionpersistencejsonl

import (
	"context"
	"errors"
	"os"
	"testing"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

func TestLeaseInteropWithHeldDSHLease(t *testing.T) {
	root := os.Getenv("ZEOKEEL_JSONL_HELD_ROOT")
	if root == "" {
		t.Skip("ZEOKEEL_JSONL_HELD_ROOT not set")
	}
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	_, err := backend.Persistence.Open(context.Background(), "golden-basic", sessionpersistence.AccessWrite)
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if !errors.As(err, &owned) {
		t.Fatalf("expected SessionAlreadyOwnedError while DSH holds the lease, got %v", err)
	}
}
