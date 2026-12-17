package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// fakeBridgeTaskSource 是 bridgeTaskSource 的内存 fake（生产为 *platform.Service.LoadBridgeTask）。
type fakeBridgeTaskSource struct {
	mu    sync.Mutex
	tasks map[uuid.UUID]*platform.BridgeTaskInfo
	err   error
}

func newFakeBridgeTaskSource() *fakeBridgeTaskSource {
	return &fakeBridgeTaskSource{tasks: map[uuid.UUID]*platform.BridgeTaskInfo{}}
}

func (f *fakeBridgeTaskSource) put(info *platform.BridgeTaskInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *info
	f.tasks[info.TaskID] = &cp
}

func (f *fakeBridgeTaskSource) LoadBridgeTask(ctx context.Context, taskID uuid.UUID) (*platform.BridgeTaskInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	info, ok := f.tasks[taskID]
	if !ok {
		return nil, contract.Errorf(contract.CodeNotFound, "任务不存在")
	}
	cp := *info
	cp.AllowedCaps = append([]string(nil), info.AllowedCaps...)
	return &cp, nil
}

// fakeBridgeInvoker 记录 Handler 传入的 Principal 与参数，返回固定结果或错误。
type fakeBridgeInvoker struct {
	mu       sync.Mutex
	calls    []fakeInvokeCall
	result   any
	err      error
	panicked bool
}

type fakeInvokeCall struct {
	Principal    *contract.Principal
	CapabilityID string
	Args         json.RawMessage
}

func (f *fakeBridgeInvoker) Invoke(ctx context.Context, p *contract.Principal, capabilityID string, raw json.RawMessage) (*contract.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *p
	cp.AllowedCaps = append([]string(nil), p.AllowedCaps...)
	f.calls = append(f.calls, fakeInvokeCall{Principal: &cp, CapabilityID: capabilityID, Args: append(json.RawMessage(nil), raw...)})
	if f.err != nil {
		return nil, f.err
	}
	v := f.result
	if v == nil {
		v = map[string]any{"id": "c-1", "name": "张三"}
	}
	return &contract.Result{Value: v}, nil
}

func (f *fakeBridgeInvoker) snapshot() []fakeInvokeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeInvokeCall(nil), f.calls...)
}

type bridgeCallResp struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// callBridgeSocket 作为客户端直接向桥 socket 发一次调用（单行 JSON 协议，与 zeokeel-call 一致）。
func callBridgeSocket(t *testing.T, sock, token, capability, input string) bridgeCallResp {
	t.Helper()
	conn, err := net.DialTimeout("unix", sock, 3*time.Second)
	require.NoError(t, err, "连接桥 socket 失败")
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	req, err := json.Marshal(map[string]any{"token": token, "capability": capability, "input": json.RawMessage(input)})
	require.NoError(t, err)
	_, err = conn.Write(append(req, '\n'))
	require.NoError(t, err)
	var resp bridgeCallResp
	require.NoError(t, json.NewDecoder(conn).Decode(&resp), "读取桥响应失败")
	return resp
}

func shortBridgeDir(t *testing.T) string {
	t.Helper()
	dir := runtimeTraversableDir(t) // 短路径（unix sun_path ≤108；Bridge 限制 ≤100），不受 TMPDIR 深度影响
	require.NoError(t, os.Chmod(dir, 0o711))
	return dir
}

// TestRuntimeBridgeAdapterHandler 覆盖 cmd 桥适配器：AddTask/token/socket 属主、SO_PEERCRED、allowedCaps（桥 + Handler 二次校验）、
// 终态拒绝、任务归属/错误透传、Handler 以任务卡 ChannelAgent Principal 调 registry.Invoke、ReleaseTask 清理。
func TestRuntimeBridgeAdapterHandler(t *testing.T) {
	ctx := context.Background()
	dir := shortBridgeDir(t)
	tasks := newFakeBridgeTaskSource()
	inv := &fakeBridgeInvoker{}
	adapter := newRuntimeBridgeAdapter(dir, tasks, inv)
	defer adapter.Close()

	userID := uuid.Must(uuid.NewV7())
	taskID := uuid.Must(uuid.NewV7())
	uid := uint32(os.Geteuid())
	tasks.put(&platform.BridgeTaskInfo{
		TaskID: taskID, UserID: userID, State: "running", Origin: string(contract.AgentOriginUserDirective),
		AllowedCaps: []string{"crm.customer.create", "platform.user.me"},
	})
	mount, err := adapter.EnsureTask(ctx, platform.RuntimeBridgeTask{
		TaskID: taskID, HostUID: uid, AllowedCaps: []string{"crm.customer.create", "platform.user.me"}, Origin: string(contract.AgentOriginUserDirective),
	})
	require.NoError(t, err)
	require.NotNil(t, mount)
	assert.Equal(t, taskID.String(), mount.TaskID)
	assert.Equal(t, filepath.Join(dir, taskID.String()+".sock"), mount.SocketHostPath)
	assert.Len(t, mount.Token, 64, "token 应为 32 字节随机 hex")
	assert.Equal(t, []uuid.UUID{taskID}, adapter.ListTaskIDs())
	if fi, err := os.Stat(mount.SocketHostPath); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("桥 socket 未创建或类型异常: %v", err)
	}

	// 1) 正常调用：Handler 以任务卡 ChannelAgent Principal 调 Invoker（registry.Invoke 适配）；结果透传。
	callerInput := `{"name":"张三"}`
	resp := callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", callerInput)
	require.True(t, resp.OK, "合法调用应成功: %+v", resp.Error)
	assert.JSONEq(t, `{"id":"c-1","name":"张三"}`, string(resp.Result))
	calls := inv.snapshot()
	require.Len(t, calls, 1)
	c := calls[0]
	require.NotNil(t, c.Principal)
	assert.Equal(t, userID, c.Principal.UserID, "Principal.UserID = 任务所有者")
	assert.Equal(t, "agent:"+taskID.String(), c.Principal.ClientID, "ClientID=agent:<task_id>")
	assert.Equal(t, contract.ChannelAgent, c.Principal.Channel, "Channel=agent")
	assert.Equal(t, []string{"crm.customer.create", "platform.user.me"}, c.Principal.AllowedCaps, "AllowedCaps=任务卡 allowedCaps")
	assert.Equal(t, string(contract.AgentOriginUserDirective), c.Principal.AgentOrigin, "AgentOrigin=任务 origin")
	assert.Equal(t, contract.EnvProd, c.Principal.Env)
	assert.Equal(t, "crm.customer.create", c.CapabilityID)
	assert.JSONEq(t, callerInput, string(c.Args))

	// 2) Handler 二次校验 allowedCaps：桥绑定允许 platform.user.me，但 DB 快照已收窄 → 拒绝（forbidden），不调 Invoker。
	tasks.put(&platform.BridgeTaskInfo{
		TaskID: taskID, UserID: userID, State: "running", Origin: string(contract.AgentOriginUserDirective),
		AllowedCaps: []string{"crm.customer.create"},
	})
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "platform.user.me", `{}`)
	assert.False(t, resp.OK)
	require.NotNil(t, resp.Error)
	assert.Equal(t, string(contract.CodeForbidden), resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "allowedCaps")
	assert.Len(t, inv.snapshot(), 1, "Handler 二次校验拒绝时不得调用 Invoker")

	// 3) 桥级 allowedCaps：不在 AddTask 绑定集合内的能力在桥层即拒绝（Handler 不被调用）。
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "billing.account.read", `{}`)
	assert.False(t, resp.OK)
	assert.Equal(t, string(contract.CodeForbidden), resp.Error.Code)
	assert.Len(t, inv.snapshot(), 1)

	// 4) token 不匹配：桥拒绝（forbidden），不进入 Handler。
	resp = callBridgeSocket(t, mount.SocketHostPath, "wrong-token", "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	assert.Equal(t, string(contract.CodeForbidden), resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "token")
	assert.Len(t, inv.snapshot(), 1)

	// 5) 终态拒绝（Handler 二次校验）：DB 快照 done → conflict；Invoker 不调用；错误业务化透传。
	tasks.put(&platform.BridgeTaskInfo{
		TaskID: taskID, UserID: userID, State: "done", Origin: string(contract.AgentOriginUserDirective), Terminal: true,
		AllowedCaps: []string{"crm.customer.create"},
	})
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	require.NotNil(t, resp.Error)
	assert.Equal(t, string(contract.CodeConflict), resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "终态")
	assert.Len(t, inv.snapshot(), 1)

	// 6) 任务被删除（DB 快照不存在）：not_found 透传；Invoker 不调用。
	tasks.mu.Lock()
	delete(tasks.tasks, taskID)
	tasks.mu.Unlock()
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	assert.Equal(t, string(contract.CodeNotFound), resp.Error.Code)
	assert.Len(t, inv.snapshot(), 1)

	// 7) autonomous 来源与未知来源（按最保守 autonomous）：Principal.AgentOrigin 正确。
	tasks.put(&platform.BridgeTaskInfo{
		TaskID: taskID, UserID: userID, State: "running", Origin: string(contract.AgentOriginAutonomous),
		AllowedCaps: []string{"crm.customer.create"},
	})
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	require.True(t, resp.OK)
	calls = inv.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, string(contract.AgentOriginAutonomous), calls[1].Principal.AgentOrigin)
	tasks.put(&platform.BridgeTaskInfo{
		TaskID: taskID, UserID: userID, State: "running", Origin: "unexpected-origin",
		AllowedCaps: []string{"crm.customer.create"},
	})
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	require.True(t, resp.OK)
	calls = inv.snapshot()
	require.Len(t, calls, 3)
	assert.Equal(t, string(contract.AgentOriginAutonomous), calls[2].Principal.AgentOrigin, "未知 origin 按最保守 autonomous")

	// 8) Invoker 返回 contract.Error：错误码/消息透传给客户端（桥不吞业务错误）。
	inv.err = contract.Errorf(contract.CodeConflict, "参数冲突")
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	assert.Equal(t, string(contract.CodeConflict), resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "参数冲突")
	inv.err = nil

	// 9) Handler 不泄露内部错误：Invoker 返回普通 error → internal + 固定文案（bridgeErrCode 统一处理）。
	inv.err = errors.New("数据库连接失败（内部细节）")
	resp = callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	assert.Equal(t, string(contract.CodeInternal), resp.Error.Code)
	assert.NotContains(t, resp.Error.Message, "数据库")
	inv.err = nil

	// 10) EnsureTask 幂等：再次调用返回同一 socket/token（不重建、不轮换）；ReleaseTask 后 socket 删除、列表清空、幂等。
	mount2, err := adapter.EnsureTask(ctx, platform.RuntimeBridgeTask{TaskID: taskID, HostUID: uid, AllowedCaps: []string{"crm.customer.create"}})
	require.NoError(t, err)
	assert.Equal(t, mount.Token, mount2.Token)
	assert.Equal(t, mount.SocketHostPath, mount2.SocketHostPath)
	require.NoError(t, adapter.ReleaseTask(ctx, taskID))
	require.NoError(t, adapter.ReleaseTask(ctx, taskID), "ReleaseTask 应幂等")
	_, statErr := os.Stat(mount.SocketHostPath)
	assert.True(t, os.IsNotExist(statErr), "ReleaseTask 应删除宿主 socket")
	assert.Empty(t, adapter.ListTaskIDs())
	if conn, derr := net.DialTimeout("unix", mount.SocketHostPath, time.Second); derr == nil {
		_ = conn.Close()
		t.Error("ReleaseTask 后不应还能连接桥 socket")
	}

	// 11) 关闭适配器：清理全部桥任务，列表为空。
	require.NoError(t, adapter.Close())
	assert.Empty(t, adapter.ListTaskIDs())
}

// TestRuntimeBridgeAdapterPeerCredAndMissingSource 覆盖 SO_PEERCRED 拒绝（任务 host_uid 与对端不符）与任务数据源错误透传。
func TestRuntimeBridgeAdapterPeerCredAndMissingSource(t *testing.T) {
	ctx := context.Background()
	dir := shortBridgeDir(t)
	tasks := newFakeBridgeTaskSource()
	inv := &fakeBridgeInvoker{}
	adapter := newRuntimeBridgeAdapter(dir, tasks, inv)
	defer adapter.Close()
	if os.Geteuid() != 0 {
		t.Skip("SO_PEERCRED 不匹配用例需 root（把 socket 属主 chown 到其它 uid 后以当前 uid 连接）")
	}
	taskID := uuid.Must(uuid.NewV7())
	tasks.put(&platform.BridgeTaskInfo{TaskID: taskID, UserID: uuid.Must(uuid.NewV7()), State: "running", Origin: "user_directive", AllowedCaps: []string{"crm.customer.create"}})
	// socket 属主=host_uid=1（非当前 root uid 0）；root 仍可连接（CAP_DAC_OVERRIDE），SO_PEERCRED 读到对端 uid=0 ≠ 1 → forbidden。
	mount, err := adapter.EnsureTask(ctx, platform.RuntimeBridgeTask{TaskID: taskID, HostUID: uint32(os.Geteuid()) + 1, AllowedCaps: []string{"crm.customer.create"}})
	require.NoError(t, err)
	resp := callBridgeSocket(t, mount.SocketHostPath, mount.Token, "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	require.NotNil(t, resp.Error)
	assert.Equal(t, string(contract.CodeForbidden), resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "SO_PEERCRED")
	assert.Empty(t, inv.snapshot(), "SO_PEERCRED 不匹配不得进入 Handler")
	require.NoError(t, adapter.ReleaseTask(ctx, taskID))

	// 数据源错误（非 not_found 的普通错误）→ 桥映射为 internal（不泄露细节）。
	task2 := uuid.Must(uuid.NewV7())
	tasks.put(&platform.BridgeTaskInfo{TaskID: task2, UserID: uuid.Must(uuid.NewV7()), State: "running", Origin: "user_directive", AllowedCaps: []string{"crm.customer.create"}})
	mount2, err := adapter.EnsureTask(ctx, platform.RuntimeBridgeTask{TaskID: task2, HostUID: uint32(os.Geteuid()), AllowedCaps: []string{"crm.customer.create"}})
	require.NoError(t, err)
	tasks.err = errors.New("数据库不可用")
	resp = callBridgeSocket(t, mount2.SocketHostPath, mount2.Token, "crm.customer.create", `{}`)
	assert.False(t, resp.OK)
	assert.Equal(t, string(contract.CodeInternal), resp.Error.Code)
	assert.NotContains(t, resp.Error.Message, "数据库")
	tasks.err = nil
}

func TestRuntimeBridgeEnvOverridesAndSocketDir(t *testing.T) {
	// 配置优先、环境变量兜底：配置为空时采用 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL/NO_PROXY（dev/测试覆盖）。
	st := platform.DefaultRuntimeSettings()
	require.NoError(t, applyRuntimeEnvOverrides(&st, []string{
		"ZEOKEEL_RUNTIME_EGRESS_PROXY_URL=http://10.200.0.1:3128",
		"ZEOKEEL_RUNTIME_EGRESS_NO_PROXY=localhost,10.0.0.0/8",
	}))
	assert.Equal(t, "http://10.200.0.1:3128", st.EgressProxyURL)
	assert.Equal(t, "localhost,10.0.0.0/8", st.EgressNoProxy)
	// 配置已给出（runtime.egress.proxy_url/no_proxy）→ 优先，忽略环境变量（含非法遗留 env 不阻断启动）。
	stCfg := platform.DefaultRuntimeSettings()
	stCfg.EgressProxyURL = "http://10.200.0.2:3128"
	stCfg.EgressNoProxy = "localhost"
	require.NoError(t, applyRuntimeEnvOverrides(&stCfg, []string{
		"ZEOKEEL_RUNTIME_EGRESS_PROXY_URL=socks5://bad:1080",
		"ZEOKEEL_RUNTIME_EGRESS_NO_PROXY=10.0.0.0/8",
	}))
	assert.Equal(t, "http://10.200.0.2:3128", stCfg.EgressProxyURL, "配置 runtime.egress.proxy_url 优先")
	assert.Equal(t, "localhost", stCfg.EgressNoProxy, "配置 runtime.egress.no_proxy 优先")
	// 配置只给了 proxy_url、no_proxy 为空 → no_proxy 可由 env 兜底；非法 proxy env 在配置为空时才报错。
	stPartial := platform.DefaultRuntimeSettings()
	stPartial.EgressProxyURL = "http://10.200.0.3:3128"
	require.NoError(t, applyRuntimeEnvOverrides(&stPartial, []string{"ZEOKEEL_RUNTIME_EGRESS_NO_PROXY=internal.example.com"}))
	assert.Equal(t, "http://10.200.0.3:3128", stPartial.EgressProxyURL)
	assert.Equal(t, "internal.example.com", stPartial.EgressNoProxy)
	// 未设置：保持零值（不注入）。
	st2 := platform.DefaultRuntimeSettings()
	require.NoError(t, applyRuntimeEnvOverrides(&st2, []string{"PATH=/usr/bin"}))
	assert.Empty(t, st2.EgressProxyURL)
	assert.Empty(t, st2.EgressNoProxy)
	// 非法环境变量（且配置为空）：非 http/https、带凭据、带路径 → 报错（启动失败而非注入畸形值）。
	for _, bad := range []string{"socks5://127.0.0.1:1080", "http://user:pass@proxy:3128", "http://10.0.0.1:3128/path", "::bad"} {
		st3 := platform.DefaultRuntimeSettings()
		err := applyRuntimeEnvOverrides(&st3, []string{"ZEOKEEL_RUNTIME_EGRESS_PROXY_URL=" + bad})
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "ZEOKEEL_RUNTIME_EGRESS_PROXY_URL")
	}
	// doctor 读取同一环境变量（合法/非法/空）。
	u, err := runtimeEgressProxyURLFromEnv([]string{"ZEOKEEL_RUNTIME_EGRESS_PROXY_URL=http://10.200.0.1:3128"})
	require.NoError(t, err)
	assert.Equal(t, "http://10.200.0.1:3128", u)
	u, err = runtimeEgressProxyURLFromEnv([]string{"ZEOKEEL_RUNTIME_EGRESS_PROXY_URL="})
	require.NoError(t, err)
	assert.Empty(t, u)
	_, err = runtimeEgressProxyURLFromEnv([]string{"ZEOKEEL_RUNTIME_EGRESS_PROXY_URL=ftp://x"})
	require.Error(t, err)

	// 宿主桥 socket 目录：默认 <UsersDir>/.bridge（容器 /run 可能只读）；ZEOKEEL_RUNTIME_BRIDGE_DIR 可覆盖；
	// 沙箱内路径固定 /run/zeokeel/<task_id>.sock（与宿主目录无关）。
	assert.Equal(t, "/var/lib/zeokeel/users/.bridge", runtimeBridgeSocketDir(nil, "/var/lib/zeokeel/users"))
	assert.Equal(t, "/tmp/x", runtimeBridgeSocketDir([]string{"ZEOKEEL_RUNTIME_BRIDGE_DIR=/tmp/x"}, "/var/lib/zeokeel/users"))
	assert.Equal(t, "/var/lib/zeokeel/users/.bridge", runtimeBridgeSocketDir([]string{"ZEOKEEL_RUNTIME_BRIDGE_DIR=  "}, "/var/lib/zeokeel/users"))
	assert.Equal(t, "/run/zeokeel", runtimeBridgeSocketDir(nil, ""))
}

// 编译期断言：适配器实现平台接口；sandbox 包被本测试文件引用。
var _ platform.RuntimeBridge = (*runtimeBridgeAdapter)(nil)
var _ platform.RuntimeBridgeLister = (*runtimeBridgeAdapter)(nil)
var _ = sandbox.BridgeMount{}

// 审计第七轮中风险：同一任务并发 Exec 共享桥时，先结束的执行 ReleaseTask 不得拆掉后结束者的桥；
// 引用计数归零后才 RemoveTask。
func TestRuntimeBridgeAdapterConcurrentRefs(t *testing.T) {
	dir := shortBridgeDir(t) // t.TempDir() 的长路径会让 socket 超过 100 字节上限（评审 #8）
	uid := uint32(100000)
	taskID := uuid.Must(uuid.NewV7())
	src := newFakeBridgeTaskSource()
	info := &platform.BridgeTaskInfo{
		TaskID: taskID, UserID: uuid.Must(uuid.NewV7()), AllowedCaps: []string{"crm.customer.get"},
		Origin: "user_directive", Terminal: false,
	}
	src.put(info)
	a := newRuntimeBridgeAdapter(dir, src, &fakeBridgeInvoker{})
	t.Cleanup(func() { _ = a.Close() })
	task := platform.RuntimeBridgeTask{TaskID: taskID, AllowedCaps: info.AllowedCaps, Origin: "user_directive", HostUID: uid}
	m1, err := a.EnsureTask(context.Background(), task)
	if err != nil {
		t.Fatalf("EnsureTask 1: %v", err)
	}
	m2, err := a.EnsureTask(context.Background(), task)
	if err != nil {
		t.Fatalf("EnsureTask 2: %v", err)
	}
	if m1.SocketHostPath != m2.SocketHostPath || m1.Token != m2.Token {
		t.Fatalf("并发持有应复用同 socket/token: %+v vs %+v", m1, m2)
	}
	if err := a.ReleaseTask(context.Background(), info.TaskID); err != nil {
		t.Fatalf("Release 1: %v", err)
	}
	// 还有 1 个引用：socket 必须仍在，且新 Ensure（如另一执行）继续可用。
	if fi, err := os.Stat(m1.SocketHostPath); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("首个 Release 后桥应保留（仍有并发执行）: %v", err)
	}
	if err := a.ReleaseTask(context.Background(), info.TaskID); err != nil {
		t.Fatalf("Release 2: %v", err)
	}
	if _, err := os.Stat(m1.SocketHostPath); !os.IsNotExist(err) {
		t.Fatalf("引用归零后 socket 应删除: %v", err)
	}
	// 归零后再次 Ensure 应生成新 token（轮换），不复用已撤销桥。
	m3, err := a.EnsureTask(context.Background(), task)
	if err != nil {
		t.Fatalf("EnsureTask 3: %v", err)
	}
	if m3.Token == m1.Token {
		t.Fatal("归零重建后应轮换 token")
	}
}
