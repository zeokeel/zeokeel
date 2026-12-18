package platform

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// runtimeFakeBaseImage 是测试使用的合法基础镜像摘要（64 位小写十六进制）。
const runtimeFakeBaseImage = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeRuntimeEngine 是 RuntimeEngine + RuntimeEgress 的内存 fake：用于 DB/uid/状态机/能力/审计/GC 测试，
// 不依赖 root、userns、overlay 与真实 rootfs。真实执行链路由 SandboxEngine + TestRuntimeRealSandboxExec 覆盖。
//
// 由 newRuntimeFakeEngine() 构造；lead 的 newTestEnv 可调用它注入（svc.SetRuntimeEngine(newRuntimeFakeEngine())），
// 使 TestContractAllSpecs 能覆盖 platform.runtime.* 示例。
type fakeRuntimeEngine struct {
	mu       sync.Mutex
	settings RuntimeSettings

	prepares   []sandbox.Session
	execs      []sandbox.ExecRequest
	destroyed  []string         // "userID/runtimeID"
	workspaces []string         // userID
	paths      map[string]int64 // 存在的目录 → 字节数（PathUsage）

	execFn func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error)

	// 出网（RuntimeEgress）记录
	proxyStarted  []uuid.UUID
	proxyStopped  []uuid.UUID
	proxyFlushed  []uuid.UUID
	proxyPorts    map[uuid.UUID]int
	proxyNextPort int

	activity map[string]int64 // 按任务标签的出网访问计数（fakeEgressActivityMu 保护）

	diskImages map[string]sandbox.DiskUsage // 用户 → 磁盘镜像 statfs 用量（RuntimeDiskImages，ADR-269）
	sessDisks  map[string]sandbox.DiskUsage // 运行时 → 会话临时镜像 statfs 用量（RuntimeSessionDisks，ADR-462）

	mounts   map[string]int // 用户 → EnsureUserDisk 调用次数（RuntimeWorkspaceMounter，ADR-299）
	mountErr error
}

// EnsureUserDisk 实现 RuntimeWorkspaceMounter：记录调用，返回预设错误。
func (f *fakeRuntimeEngine) EnsureUserDisk(ctx context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mounts == nil {
		f.mounts = map[string]int{}
	}
	f.mounts[userID]++
	return f.mountErr
}

func (f *fakeRuntimeEngine) mountCount(userID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mounts[userID]
}

func (f *fakeRuntimeEngine) setMountErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mountErr = err
}

// setDiskImage 声明用户使用磁盘镜像（硬限制）及其 statfs 用量。
func (f *fakeRuntimeEngine) setDiskImage(userID string, u sandbox.DiskUsage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.diskImages == nil {
		f.diskImages = map[string]sandbox.DiskUsage{}
	}
	f.diskImages[userID] = u
}

// setSessionDisk 声明运行时使用会话临时镜像及其 statfs 用量。
func (f *fakeRuntimeEngine) setSessionDisk(runtimeID string, u sandbox.DiskUsage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessDisks == nil {
		f.sessDisks = map[string]sandbox.DiskUsage{}
	}
	f.sessDisks[runtimeID] = u
}

// SessionDiskUsage 实现 RuntimeSessionDisks。
func (f *fakeRuntimeEngine) SessionDiskUsage(userID, runtimeID string) (sandbox.DiskUsage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.sessDisks[runtimeID]
	return u, ok
}

// DiskMode 实现 RuntimeDiskImages：声明过任一用户镜像即为 image。
func (f *fakeRuntimeEngine) DiskMode() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.diskImages) > 0 {
		return sandbox.DiskModeImage, "硬限制"
	}
	return sandbox.DiskModeMeasure, "磁盘配额为软限制（测试）"
}

// DiskUsage 实现 RuntimeDiskImages。
func (f *fakeRuntimeEngine) DiskUsage(userID string) (sandbox.DiskUsage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.diskImages[userID]
	return u, ok
}

// runtimeUIDSeq 为每个 fake 引擎分配互不重叠的 uid 区间：集成测试共用同一 PG 部署（storetest 进程级共享），
// 各测试的活跃运行时不能互相占满/冲突对方的固定 uid 区间。
var runtimeUIDSeq atomic.Int64

// nextRuntimeUIDBase 返回下一个测试专用 uid 区间起点（200100 起，每测试 100 个；远低于 uid 上限）。
func nextRuntimeUIDBase() int { return 200100 + int(runtimeUIDSeq.Add(1))*100 }

// newRuntimeFakeEngine 返回默认配置的 fake 引擎（Enabled=true；uid 区间为测试专用不重叠区间；BaseImage 固定）。
func newRuntimeFakeEngine() *fakeRuntimeEngine {
	st := DefaultRuntimeSettings()
	st.Enabled = true
	base := nextRuntimeUIDBase()
	st.UIDBounds = sandbox.UIDBounds{Min: uint32(base), Max: uint32(base + 9)}
	st.RootfsDir = "/rootfs"
	st.UsersDir = "/users"
	st.CgroupRoot = "/sys/fs/cgroup/zeokeel"
	st.BaseImage = runtimeFakeBaseImage
	st.OwnerInstance = uuid.MustParse("0193a5c0-0000-7000-8000-0000000000aa")
	return &fakeRuntimeEngine{settings: st, paths: map[string]int64{}, proxyPorts: map[uuid.UUID]int{}, proxyNextPort: 21000}
}

// withSettings 修改 fake 设置（测试构造小 uid 区间/禁用/自定义保留期等）。
func (f *fakeRuntimeEngine) withSettings(mut func(*RuntimeSettings)) *fakeRuntimeEngine {
	f.mu.Lock()
	defer f.mu.Unlock()
	mut(&f.settings)
	return f
}

func (f *fakeRuntimeEngine) setEnabled(enabled bool, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings.Enabled = enabled
	f.settings.DisabledReason = reason
}

// setPath 声明某路径存在且占用 bytes 字节（供 GC/PathUsage 测试）。
func (f *fakeRuntimeEngine) setPath(path string, bytes int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths[path] = bytes
}

// fakeEgressActivity 模拟出网代理的按任务访问计数（RuntimeEgressActivity，ADR-241）；独立锁，可在 execFn 内调用。
var fakeEgressActivityMu sync.Mutex

func (f *fakeRuntimeEngine) addEgressActivity(label string, n int64) {
	fakeEgressActivityMu.Lock()
	defer fakeEgressActivityMu.Unlock()
	if f.activity == nil {
		f.activity = map[string]int64{}
	}
	f.activity[label] += n
}

// EgressActivity 实现 RuntimeEgressActivity。
func (f *fakeRuntimeEngine) EgressActivity(label string) int64 {
	fakeEgressActivityMu.Lock()
	defer fakeEgressActivityMu.Unlock()
	return f.activity[label]
}

func (f *fakeRuntimeEngine) setExec(fn func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execFn = fn
}

func (f *fakeRuntimeEngine) Settings() RuntimeSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings
}

func (f *fakeRuntimeEngine) Prepare(ctx context.Context, sess sandbox.Session) (sandbox.SessionPaths, error) {
	f.mu.Lock()
	f.prepares = append(f.prepares, sess)
	f.mu.Unlock()
	return sandbox.Layout{RootfsDir: f.settings.RootfsDir, UsersDir: f.settings.UsersDir}.SessionPaths(sess)
}

func (f *fakeRuntimeEngine) Exec(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	f.mu.Lock()
	f.execs = append(f.execs, req)
	fn := f.execFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	now := time.Now()
	res := &sandbox.ExecResult{
		ExitCode: 0, StartedAt: now, EndedAt: now.Add(10 * time.Millisecond), Duration: 10 * time.Millisecond,
		StdoutHead: []byte("ok\n"), StdoutTail: []byte("ok\n"), StdoutBytes: 3,
	}
	return res, nil
}

// removeUnder 删除 path 前缀下的已声明路径（模拟删除目录）。
func (f *fakeRuntimeEngine) removeUnder(path string) {
	for p := range f.paths {
		if p == path || len(p) > len(path) && p[:len(path)+1] == path+"/" {
			delete(f.paths, p)
		}
	}
}

func (f *fakeRuntimeEngine) DestroySession(ctx context.Context, userID, runtimeID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyed = append(f.destroyed, userID+"/"+runtimeID)
	f.removeUnder("/users/" + userID + "/sessions/" + runtimeID)
	return nil
}

func (f *fakeRuntimeEngine) DestroyWorkspace(ctx context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaces = append(f.workspaces, userID)
	f.removeUnder("/users/" + userID + "/workspace")
	return nil
}

func (f *fakeRuntimeEngine) PathUsage(ctx context.Context, path string) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.paths[path]
	return b, ok, nil
}

func (f *fakeRuntimeEngine) StartTaskProxy(ctx context.Context, taskID uuid.UUID) (RuntimeEgressEndpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if port, ok := f.proxyPorts[taskID]; ok {
		return RuntimeEgressEndpoint{TaskID: taskID, Port: port, ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", port)}, nil // 幂等：同一任务返回同一端口
	}
	f.proxyStarted = append(f.proxyStarted, taskID)
	f.proxyNextPort++
	f.proxyPorts[taskID] = f.proxyNextPort
	return RuntimeEgressEndpoint{TaskID: taskID, Port: f.proxyNextPort, ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", f.proxyNextPort)}, nil
}

func (f *fakeRuntimeEngine) StopTaskProxy(ctx context.Context, taskID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proxyStopped = append(f.proxyStopped, taskID)
	delete(f.proxyPorts, taskID)
	return nil
}

func (f *fakeRuntimeEngine) FlushTaskProxy(ctx context.Context, taskID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proxyFlushed = append(f.proxyFlushed, taskID)
	return nil
}

// fakeNoEgressEngine 只实现 RuntimeEngine（不实现 RuntimeEgress），用于验证「出网代理未接入」的 unavailable 分支。
type fakeNoEgressEngine struct {
	eng *fakeRuntimeEngine
}

func (f *fakeNoEgressEngine) Settings() RuntimeSettings { return f.eng.Settings() }
func (f *fakeNoEgressEngine) Prepare(ctx context.Context, s sandbox.Session) (sandbox.SessionPaths, error) {
	return f.eng.Prepare(ctx, s)
}
func (f *fakeNoEgressEngine) Exec(ctx context.Context, r sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	return f.eng.Exec(ctx, r)
}
func (f *fakeNoEgressEngine) DestroySession(ctx context.Context, u, r string) error {
	return f.eng.DestroySession(ctx, u, r)
}
func (f *fakeNoEgressEngine) DestroyWorkspace(ctx context.Context, u string) error {
	return f.eng.DestroyWorkspace(ctx, u)
}
func (f *fakeNoEgressEngine) PathUsage(ctx context.Context, p string) (int64, bool, error) {
	return f.eng.PathUsage(ctx, p)
}

// newRuntimeTestEnv 返回带 fake 运行时引擎 + fake 调用桥的测试环境（已通过 SetRuntimeEngine / SetRuntimeBridge 注入）。
func newRuntimeTestEnv(t *testing.T, mut func(*RuntimeSettings)) (*testEnv, *fakeRuntimeEngine) {
	t.Helper()
	e := newTestEnv(t)
	eng := newRuntimeFakeEngine()
	if mut != nil {
		eng.withSettings(mut)
	}
	e.svc.SetRuntimeEngine(eng)
	e.svc.SetRuntimeBridge(newRuntimeFakeBridge())
	return e, eng
}

// fakeRuntimeBridge 是 RuntimeBridge + RuntimeBridgeLister 的内存 fake：记录 EnsureTask/ReleaseTask 调用，
// 供平台运行时测试验证桥注入/生命周期/回收；真实 sandbox.Bridge 与 registry 适配由 cmd 测试与真实沙箱测试覆盖。
type fakeRuntimeBridge struct {
	mu         sync.Mutex
	ensured    []RuntimeBridgeTask
	released   []uuid.UUID
	tasks      map[uuid.UUID]RuntimeBridgeMount
	ensureErr  error
	releaseErr error
}

func newRuntimeFakeBridge() *fakeRuntimeBridge {
	return &fakeRuntimeBridge{tasks: map[uuid.UUID]RuntimeBridgeMount{}}
}

func (f *fakeRuntimeBridge) ensureError(err error) *fakeRuntimeBridge {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureErr = err
	return f
}

func (f *fakeRuntimeBridge) releaseError(err error) *fakeRuntimeBridge {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseErr = err
	return f
}

// seedTask 直接登记一个已存在的桥任务（用于 ReapRuntimeBridges 测试，不记 ensured）。
func (f *fakeRuntimeBridge) seedTask(taskID uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks[taskID] = fakeBridgeMount(taskID)
}

func fakeBridgeMount(taskID uuid.UUID) RuntimeBridgeMount {
	tok := "tok-" + strings.ReplaceAll(taskID.String(), "-", "")
	if len(tok) > 40 {
		tok = tok[:40]
	}
	return RuntimeBridgeMount{
		TaskID:         taskID.String(),
		SocketHostPath: "/tmp/zeokeel-fake-bridge/" + taskID.String() + ".sock",
		Token:          tok,
	}
}

func (f *fakeRuntimeBridge) EnsureTask(ctx context.Context, task RuntimeBridgeTask) (*RuntimeBridgeMount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensured = append(f.ensured, task)
	if f.ensureErr != nil {
		return nil, f.ensureErr
	}
	if m, ok := f.tasks[task.TaskID]; ok {
		cp := m
		return &cp, nil
	}
	m := fakeBridgeMount(task.TaskID)
	f.tasks[task.TaskID] = m
	cp := m
	return &cp, nil
}

func (f *fakeRuntimeBridge) ReleaseTask(ctx context.Context, taskID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, taskID)
	delete(f.tasks, taskID)
	return f.releaseErr
}

func (f *fakeRuntimeBridge) ListTaskIDs() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]uuid.UUID, 0, len(f.tasks))
	for id := range f.tasks {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// snapshot 返回当前 ensured/released/tasks 快照（测试断言）。
func (f *fakeRuntimeBridge) snapshot() (ensured []RuntimeBridgeTask, released []uuid.UUID, taskIDs []uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]uuid.UUID, 0, len(f.tasks))
	for id := range f.tasks {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return append([]RuntimeBridgeTask(nil), f.ensured...), append([]uuid.UUID(nil), f.released...), ids
}

// seedRuntimeTask 插入一个最小的 Agent 任务（含 personal 会话），用于 ExecRuntime 的任务绑定/出网 user 映射测试。
func (e *testEnv) seedRuntimeTask(t *testing.T, user uuid.UUID, state string) uuid.UUID {
	t.Helper()
	conv := uuid.Must(uuid.NewV7())
	task := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, $3, 0, now(), now(), 'personal')`, conv, user, "运行时测试会话 "+uniq("conv"))
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, budget, state, session_id, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'user_directive', '["console_input"]'::jsonb, '[]'::jsonb, '{}'::jsonb, $5, $6, now(), now())`,
		task, conv, user, "运行时测试任务 "+uniq("task"), state, uuid.Must(uuid.NewV7()))
	return task
}
