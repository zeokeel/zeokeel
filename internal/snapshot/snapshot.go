package snapshot

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Base 是快照的原始输入（由 schema 从 dsl_version 与 schema_snapshot 读取）：
// 已发布的 DSL 内容与源文件、物理模型 JSON。组件编译器从这里取得各自需要的数据。
type Base struct {
	App        string       // 应用 key
	Env        contract.Env // v2：环境（零值为正式版，第 3.9 节）
	No         int64        // schema_snapshot.snapshot_no
	DSLVersion int          // 已发布的 DSL 版本号；0 表示尚未发布
	Content    []byte
	Sources    map[string]string
	Model      []byte
}

// Ref 返回环境限定的应用引用（快照管理器的键："<key>" 或 "<key>@test"）。
func (b Base) Ref() string { return store.AppRef(b.App, b.Env) }

// Compiler 是组件注册到快照的编译器。Compile 返回的产物以 Key() 保存；编译器按注册顺序执行，
// 可通过 Build 读取先执行的编译器的产物。
type Compiler interface {
	Key() string
	Compile(ctx context.Context, b *Build) (any, error)
}

// Artifacts 是按键取产物的来源（Build 或 Snapshot）。
type Artifacts interface {
	Artifact(key string) (any, bool)
}

// Build 是构建中的快照。
type Build struct {
	Base
	arts map[string]any
}

// Artifact 返回已编译的产物。
func (b *Build) Artifact(key string) (any, bool) {
	v, ok := b.arts[key]
	return v, ok
}

// Snapshot 是一个应用的不可变快照（第 3.8 节）。请求开始时取得引用，整个请求使用同一快照。
type Snapshot struct {
	Base
	arts map[string]any
}

// Artifact 返回组件注册的产物。
func (s *Snapshot) Artifact(key string) (any, bool) {
	v, ok := s.arts[key]
	return v, ok
}

// ArtifactOf 按键取产物并断言类型。
func ArtifactOf[T any](a Artifacts, key string) (T, error) {
	var zero T
	v, ok := a.Artifact(key)
	if !ok {
		return zero, fmt.Errorf("快照中没有产物 %q", key)
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("快照产物 %q 的类型为 %T，期望 %T", key, v, zero)
	}
	return t, nil
}

// Compile 依次执行编译器构建快照。
func Compile(ctx context.Context, base Base, compilers ...Compiler) (*Snapshot, error) {
	b := &Build{Base: base, arts: make(map[string]any, len(compilers))}
	for _, c := range compilers {
		k := c.Key()
		if _, dup := b.arts[k]; dup {
			return nil, fmt.Errorf("快照编译器的键重复：%s", k)
		}
		v, err := c.Compile(ctx, b)
		if err != nil {
			return nil, fmt.Errorf("编译快照 %s#%d 的 %s: %w", base.App, base.No, k, err)
		}
		b.arts[k] = v
	}
	return &Snapshot{Base: b.Base, arts: b.arts}, nil
}

// Loader 读取应用当前快照的原始输入（由 schema 实现，cmd/zeokeel 注入）。
type Loader interface {
	Load(ctx context.Context, app string) (Base, error)
}

// Manager 保存每个应用的当前快照（atomic.Pointer），按事件重新加载并原子替换。
type Manager struct {
	loader    Loader
	compilers []Compiler

	mu       sync.Mutex
	apps     map[string]*entry
	onChange []func(app string, s *Snapshot)
}

type entry struct {
	cur atomic.Pointer[Snapshot]
	mu  sync.Mutex // 串行化同一应用的加载
}

// NewManager 创建管理器；compilers 按顺序执行。
func NewManager(loader Loader, compilers ...Compiler) *Manager {
	return &Manager{loader: loader, compilers: compilers, apps: map[string]*entry{}}
}

// OnChange 注册快照替换后的回调（例如通知 MCP 工具列表变化，第 10.10.1 节）。在启动时调用。
func (m *Manager) OnChange(fn func(app string, s *Snapshot)) {
	m.mu.Lock()
	m.onChange = append(m.onChange, fn)
	m.mu.Unlock()
}

func (m *Manager) entry(app string, create bool) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.apps[app]
	if e == nil && create {
		e = &entry{}
		m.apps[app] = e
	}
	return e
}

// Current 返回已加载的快照；未加载时返回 nil。
func (m *Manager) Current(app string) *Snapshot {
	if e := m.entry(app, false); e != nil {
		return e.cur.Load()
	}
	return nil
}

// Get 返回应用的当前快照，未加载时加载。
func (m *Manager) Get(ctx context.Context, app string) (*Snapshot, error) {
	e := m.entry(app, true)
	if s := e.cur.Load(); s != nil {
		return s, nil
	}
	return m.reload(ctx, app, e, true)
}

// Reload 重新读取并在快照号增加时构建、替换快照。返回当前快照。
func (m *Manager) Reload(ctx context.Context, app string) (*Snapshot, error) {
	return m.reload(ctx, app, m.entry(app, true), false)
}

// reload 加载并替换快照。missingOnly（首次获取）时，等锁期间已由其他调用加载完成就直接返回，
// 并发的首次请求只读一次数据库。
func (m *Manager) reload(ctx context.Context, app string, e *entry, missingOnly bool) (*Snapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cur := e.cur.Load()
	if missingOnly && cur != nil {
		return cur, nil
	}
	base, err := m.loader.Load(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("加载应用 %s 的快照: %w", app, err)
	}
	if cur != nil && base.No <= cur.No {
		return cur, nil
	}
	s, err := Compile(ctx, base, m.compilers...)
	if err != nil {
		return nil, err
	}
	e.cur.Store(s)
	m.mu.Lock()
	fns := append([]func(string, *Snapshot){}, m.onChange...)
	m.mu.Unlock()
	for _, fn := range fns {
		fn(app, s)
	}
	return s, nil
}

// Unload 丢弃应用的快照（应用归档或删除）。
func (m *Manager) Unload(app string) {
	m.mu.Lock()
	delete(m.apps, app)
	m.mu.Unlock()
}

// HandleEvent 处理 zeokeel_events（第 4.3 节）：dsl_published / snapshot_changed 重新加载已加载的应用环境
// （事件的 app + env，第 3.9 节），app_status 变为非 active 时卸载（正式版状态变化同时卸载测试环境；
// 测试环境只在 deleting / none 时卸载）。未加载的应用在首次请求时加载。
func (m *Manager) HandleEvent(ctx context.Context, ev store.Event) error {
	ref := ev.Ref()
	switch ev.Type {
	case store.EventDSLPublished, store.EventSnapshotChanged:
		if m.Current(ref) == nil {
			return nil
		}
		_, err := m.Reload(ctx, ref)
		return err
	case store.EventAppStatus:
		if ev.Env == "test" {
			if ev.Status == "deleting" || ev.Status == "none" {
				m.Unload(ref)
			}
			return nil
		}
		if ev.Status != "active" {
			m.Unload(ev.App)
			m.Unload(store.AppRef(ev.App, contract.EnvTest))
		}
	}
	return nil
}

// Notify 在调用方事务中通知其他实例快照已变化（只改快照、不发布 DSL 时，第 6.10 节）。app 可以是应用引用 "<key>@test"。
func Notify(ctx context.Context, q store.DBTX, app string, no int64) error {
	return store.NotifyEvent(ctx, q, store.Event{Type: store.EventSnapshotChanged, App: app, Snapshot: no})
}
