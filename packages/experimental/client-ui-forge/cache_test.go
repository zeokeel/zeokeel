// Port of DSH packages/experimental/client-ui-forge/tests/patch-cache.host.spec.ts
// and tests/review-cache.host.spec.ts.

package clientuiforge

import (
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

func key(name string) forge.ChangeRequestKey {
	return forge.ChangeRequestKey(name)
}

func TestPatchCacheKeepsOneVersion(t *testing.T) {
	cache := NewPatchCache(100)
	cache.Set(key("a"), "v1", CachedPatch{Patch: "p", Attributes: "x"})
	if value, ok := cache.Get(key("a"), "v1"); !ok || value.Patch != "p" {
		t.Fatalf("kept = %+v", value)
	}
	if _, ok := cache.Get(key("a"), "v2"); ok {
		t.Fatal("another version is not kept")
	}
	cache.Set(key("a"), "v2", CachedPatch{Patch: "longer"})
	if _, ok := cache.Get(key("a"), "v1"); ok {
		t.Fatal("a new version replaces the earlier one")
	}
	large := make([]byte, 101)
	cache.Set(key("b"), "v1", CachedPatch{Patch: string(large)})
	if _, ok := cache.Get(key("b"), "v1"); ok {
		t.Fatal("a patch larger than the limit is not kept")
	}
	if _, ok := cache.Get(key("a"), "v2"); !ok {
		t.Fatal("an oversized patch must not evict the others")
	}
}

func TestPatchCacheEvictsLeastRecentlyRead(t *testing.T) {
	cache := NewPatchCache(10)
	cache.Set(key("a"), "v", CachedPatch{Patch: "12345"})
	cache.Set(key("b"), "v", CachedPatch{Patch: "12345"})
	if _, ok := cache.Get(key("a"), "v"); !ok {
		t.Fatal("a is kept")
	}
	cache.Set(key("c"), "v", CachedPatch{Patch: "12345"})
	if _, ok := cache.Get(key("b"), "v"); ok {
		t.Fatal("b was least recently read and must be evicted")
	}
	if _, ok := cache.Get(key("a"), "v"); !ok {
		t.Fatal("a was read after b and stays")
	}
}

func TestReviewCacheAgeAndToken(t *testing.T) {
	cache := NewReviewCache[string](1000, 100)
	token := cache.Token()
	cache.Set(key("a"), "v", "read", 1_000, token)
	if value, ok := cache.Get(key("a"), "v", 1_050); !ok || value != "read" {
		t.Fatalf("kept = %q", value)
	}
	if _, ok := cache.Get(key("a"), "v", 1_100); ok {
		t.Fatal("a read at the age limit is no longer returned")
	}
	if _, ok := cache.Get(key("a"), "other", 1_050); ok {
		t.Fatal("another version is not returned")
	}
	staleToken := cache.Token()
	cache.Drop(key("a"))
	cache.Set(key("a"), "v", "late", 1_000, staleToken)
	if _, ok := cache.Get(key("a"), "v", 1_050); ok {
		t.Fatal("a read that started before a drop is not kept")
	}
}

func TestReviewCacheAmend(t *testing.T) {
	cache := NewReviewCache[map[string]string](1000, 100_000)
	token := cache.Token()
	cache.Set(key("a"), "v", map[string]string{"x": "unviewed"}, 1_000, token)
	cache.Amend(key("a"), "v", func(read map[string]string) map[string]string {
		return map[string]string{"x": "viewed"}
	})
	if value, ok := cache.Get(key("a"), "v", 1_000); !ok || value["x"] != "viewed" {
		t.Fatalf("amended = %+v", value)
	}
	cache.Amend(key("a"), "other", func(read map[string]string) map[string]string { return read })
	if _, ok := cache.Get(key("a"), "v", 1_000); ok {
		t.Fatal("an amendment at another version forgets the read")
	}
}
