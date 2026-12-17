package snapshot_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
)

type fnCompiler struct {
	key string
	fn  func(ctx context.Context, b *snapshot.Build) (any, error)
}

func (c fnCompiler) Key() string { return c.key }
func (c fnCompiler) Compile(ctx context.Context, b *snapshot.Build) (any, error) {
	return c.fn(ctx, b)
}

func TestCompileRegistersArtifactsInOrder(t *testing.T) {
	base := snapshot.Base{App: "crm", No: 3, DSLVersion: 2}
	s, err := snapshot.Compile(context.Background(), base,
		fnCompiler{"schema.model", func(_ context.Context, b *snapshot.Build) (any, error) { return "model@" + b.App, nil }},
		fnCompiler{"authz", func(_ context.Context, b *snapshot.Build) (any, error) {
			m, err := snapshot.ArtifactOf[string](b, "schema.model")
			return m + "+authz", err
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if s.App != "crm" || s.No != 3 || s.DSLVersion != 2 {
		t.Fatalf("基础信息 = %+v", s.Base)
	}
	v, err := snapshot.ArtifactOf[string](s, "authz")
	if err != nil || v != "model@crm+authz" {
		t.Fatalf("产物 = %q %v", v, err)
	}
	if _, err := snapshot.ArtifactOf[int](s, "authz"); err == nil {
		t.Fatal("类型不符应报错")
	}
	if _, ok := s.Artifact("nope"); ok {
		t.Fatal("未注册的键")
	}
	if _, err := snapshot.ArtifactOf[string](s, "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("缺少产物: %v", err)
	}
}

func TestCompileErrors(t *testing.T) {
	ok := fnCompiler{"a", func(context.Context, *snapshot.Build) (any, error) { return 1, nil }}
	if _, err := snapshot.Compile(context.Background(), snapshot.Base{App: "crm"}, ok, ok); err == nil {
		t.Fatal("重复的键应报错")
	}
	boom := errors.New("boom")
	_, err := snapshot.Compile(context.Background(), snapshot.Base{App: "crm"},
		fnCompiler{"b", func(context.Context, *snapshot.Build) (any, error) { return nil, boom }})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "b") {
		t.Fatalf("编译失败应带组件键: %v", err)
	}
}

type fakeLoader struct {
	mu   sync.Mutex
	no   map[string]int64
	err  error
	hits atomic.Int32
	// delay 让加载变慢（并发测试：其他请求在加载期间到达）
	delay time.Duration
}

func (l *fakeLoader) Load(_ context.Context, app string) (snapshot.Base, error) {
	l.hits.Add(1)
	time.Sleep(l.delay)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return snapshot.Base{}, l.err
	}
	return snapshot.Base{App: app, No: l.no[app]}, nil
}

func (l *fakeLoader) set(app string, no int64) {
	l.mu.Lock()
	l.no[app] = no
	l.mu.Unlock()
}

func TestManager(t *testing.T) {
	ctx := context.Background()
	l := &fakeLoader{no: map[string]int64{"crm": 1}}
	var builds atomic.Int32
	m := snapshot.NewManager(l, fnCompiler{"n", func(_ context.Context, b *snapshot.Build) (any, error) {
		builds.Add(1)
		return b.No, nil
	}})
	var changed []int64
	m.OnChange(func(app string, s *snapshot.Snapshot) { changed = append(changed, s.No) })

	if m.Current("crm") != nil {
		t.Fatal("未加载时 Current 为 nil")
	}
	s, err := m.Get(ctx, "crm")
	if err != nil || s.No != 1 {
		t.Fatalf("首次获取 = %+v %v", s, err)
	}
	s2, _ := m.Get(ctx, "crm")
	if s2 != s || l.hits.Load() != 1 {
		t.Fatal("已加载时直接返回同一快照")
	}

	// 事件触发重新加载；快照号不增加时不替换。
	if err := m.HandleEvent(ctx, store.Event{Type: store.EventDSLPublished, App: "crm", Snapshot: 1}); err != nil {
		t.Fatal(err)
	}
	if m.Current("crm") != s || builds.Load() != 1 {
		t.Fatal("快照号未变化不应重建")
	}
	l.set("crm", 2)
	if err := m.HandleEvent(ctx, store.Event{Type: store.EventSnapshotChanged, App: "crm", Snapshot: 2}); err != nil {
		t.Fatal(err)
	}
	if m.Current("crm").No != 2 || s.No != 1 {
		t.Fatal("新快照原子替换；旧快照不变（请求持有的引用仍可用）")
	}
	// 回退的快照号不会替换（迟到的重新加载）。
	l.set("crm", 1)
	if _, err := m.Reload(ctx, "crm"); err != nil {
		t.Fatal(err)
	}
	if m.Current("crm").No != 2 {
		t.Fatal("不应回退到旧快照")
	}
	if len(changed) != 2 || changed[0] != 1 || changed[1] != 2 {
		t.Fatalf("变更回调 = %v", changed)
	}
	// 无关事件忽略；未加载应用的事件不触发加载。
	hits := l.hits.Load()
	_ = m.HandleEvent(ctx, store.Event{Type: store.EventRolesChanged, App: "crm"})
	_ = m.HandleEvent(ctx, store.Event{Type: store.EventDSLPublished, App: "hr", Snapshot: 1})
	if l.hits.Load() != hits || m.Current("hr") != nil {
		t.Fatal("无关事件或未加载的应用不应加载")
	}
	// 应用状态变为非 active 时卸载。
	_ = m.HandleEvent(ctx, store.Event{Type: store.EventAppStatus, App: "crm", Status: "archived"})
	if m.Current("crm") != nil {
		t.Fatal("应卸载")
	}
	l.err = errors.New("db down")
	if _, err := m.Get(ctx, "crm"); err == nil {
		t.Fatal("加载失败应返回错误")
	}
}

func TestManagerConcurrentGet(t *testing.T) {
	l := &fakeLoader{no: map[string]int64{"crm": 5}, delay: 50 * time.Millisecond}
	m := snapshot.NewManager(l)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s, err := m.Get(context.Background(), "crm"); err != nil || s.No != 5 {
				t.Errorf("并发获取 = %v %v", s, err)
			}
		}()
	}
	wg.Wait()
	if l.hits.Load() != 1 {
		t.Fatalf("并发首次获取只加载一次，实际 %d 次", l.hits.Load())
	}
}

// v2：快照按 (应用 key, env) 分区（第 3.9 节）：测试环境的键为 "<key>@test"，事件按 app + env 定位。
func TestManagerTestEnv(t *testing.T) {
	ctx := context.Background()
	l := &fakeLoader{no: map[string]int64{"crm": 1, "crm@test": 7}}
	m := snapshot.NewManager(l)
	prod, err := m.Get(ctx, "crm")
	if err != nil {
		t.Fatal(err)
	}
	test, err := m.Get(ctx, "crm@test")
	if err != nil || test.No != 7 || prod.No != 1 {
		t.Fatalf("两环境的快照互不影响：%v %v %v", prod, test, err)
	}
	l.set("crm@test", 8)
	if err := m.HandleEvent(ctx, store.Event{Type: store.EventSnapshotChanged, App: "crm", Env: "test", Snapshot: 8}); err != nil {
		t.Fatal(err)
	}
	if m.Current("crm@test").No != 8 || m.Current("crm") != prod {
		t.Fatal("测试环境事件只重新加载测试环境")
	}
	// 测试环境状态 ready / syncing 等不卸载；deleting 只卸载测试环境
	_ = m.HandleEvent(ctx, store.Event{Type: store.EventAppStatus, App: "crm", Env: "test", Status: "ready"})
	if m.Current("crm@test") == nil {
		t.Fatal("测试环境 ready 不应卸载")
	}
	_ = m.HandleEvent(ctx, store.Event{Type: store.EventAppStatus, App: "crm", Env: "test", Status: "deleting"})
	if m.Current("crm@test") != nil || m.Current("crm") == nil {
		t.Fatal("测试环境删除只卸载测试环境")
	}
	// 应用停用 / 删除：两个环境都卸载
	_, _ = m.Get(ctx, "crm@test")
	_ = m.HandleEvent(ctx, store.Event{Type: store.EventAppStatus, App: "crm", Status: "deleting"})
	if m.Current("crm@test") != nil || m.Current("crm") != nil {
		t.Fatal("应用删除时两个环境都应卸载")
	}
	if got := (snapshot.Base{App: "crm", Env: "test"}).Ref(); got != "crm@test" {
		t.Fatalf("Base.Ref = %s", got)
	}
}
