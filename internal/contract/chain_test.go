package contract

import (
	"context"
	"testing"
)

func TestChainDepthDefaultsToZeroAndRoundTrips(t *testing.T) {
	ctx := context.Background()
	if ChainDepth(ctx) != 0 {
		t.Fatal("default depth must be 0")
	}
	ctx = WithChainDepth(ctx, 3)
	if ChainDepth(ctx) != 3 {
		t.Fatal("depth not stored")
	}
	if MaxChainDepth != 5 {
		t.Fatal("spec 11.4: chain depth limit is 5")
	}
}
