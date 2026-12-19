package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLRUCacheEvictsLeastRecentlyUsed(t *testing.T) {
	c := newLRUCache[string, int](2)
	c.Put("a", 1)
	c.Put("b", 2)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("a = %v %v", v, ok)
	}
	c.Put("c", 3) // b 最久未用，被淘汰
	if _, ok := c.Get("b"); ok {
		t.Fatal("b 应被淘汰")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a 不应被淘汰")
	}
	if c.Len() != 2 {
		t.Fatalf("len = %d", c.Len())
	}
	c.Put("a", 10)
	if v, _ := c.Get("a"); v != 10 || c.Len() != 2 {
		t.Fatalf("覆盖后 a = %d len = %d", v, c.Len())
	}
	c.Delete("a")
	if _, ok := c.Get("a"); ok || c.Len() != 1 {
		t.Fatal("Delete 后仍存在")
	}
}

func TestAgentFileSummaryFailureNotCached(t *testing.T) {
	dir := t.TempDir()
	f := workspaceFile{Path: "notes.txt", Name: "notes.txt", Bytes: 6, ModifiedAt: time.Unix(1700000000, 0)}
	s := &Service{}
	first := s.agentFileSummary(context.Background(), dir, f) // 文件还不存在：读取失败
	if strings.Contains(first, "行") {
		t.Fatalf("读取失败时不应有行数: %s", first)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("a\nb\nc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := s.agentFileSummary(context.Background(), dir, f)
	if !strings.Contains(second, "行") {
		t.Fatalf("读取失败的结果不应被缓存，第二次应读到行数: %s", second)
	}
}

func TestAgentFileSummaryCacheBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{}
	for i := range agentFileSummaryCacheMax + 10 {
		s.agentFileSummary(context.Background(), dir, workspaceFile{Path: "a.txt", Name: "a.txt", Bytes: 2, ModifiedAt: time.Unix(int64(i), 0)})
	}
	if n := agentFileSummaryCache.Len(); n > agentFileSummaryCacheMax {
		t.Fatalf("缓存 %d 项，超过上限 %d", n, agentFileSummaryCacheMax)
	}
}

func TestRuntimeEgressUserCacheBounded(t *testing.T) {
	s := &Service{}
	for range runtimeEgressUserCacheMax + 10 {
		runtimeEgressUserCache.Put(runtimeEgressUserKey{svc: s, task: uuid.New()}, uuid.New())
	}
	if n := runtimeEgressUserCache.Len(); n > runtimeEgressUserCacheMax {
		t.Fatalf("缓存 %d 项，超过上限 %d", n, runtimeEgressUserCacheMax)
	}
}
