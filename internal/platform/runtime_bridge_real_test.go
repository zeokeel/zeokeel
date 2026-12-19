package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// realSandboxBridge 是平台测试用的真实桥适配器：包装 sandbox.Bridge（AddTask/RemoveTask + token），Handler 为测试桩。
// 生产实现在 cmd/zeokeel/runtime_bridge.go（额外接 registry.Invoke 与 LoadBridgeTask 二次校验）。
type realSandboxBridge struct {
	bridge *sandbox.Bridge
	mu     sync.Mutex
	tokens map[string]string
}

func (b *realSandboxBridge) EnsureTask(ctx context.Context, task RuntimeBridgeTask) (*RuntimeBridgeMount, error) {
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return nil, err
	}
	tok := hex.EncodeToString(token)
	caps := make(map[string]bool, len(task.AllowedCaps))
	for _, c := range task.AllowedCaps {
		caps[c] = true
	}
	taskID := task.TaskID.String()
	// 崩溃恢复/异常路径可能遗留同名桥：先移除旧监听再重建（幂等 + 轮换 token）。
	_ = b.bridge.RemoveTask(ctx, taskID)
	sock, err := b.bridge.AddTask(ctx, sandbox.BridgeTask{TaskID: taskID, HostUID: task.HostUID, Token: tok, AllowedCaps: caps})
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.tokens == nil {
		b.tokens = map[string]string{}
	}
	b.tokens[taskID] = tok
	b.mu.Unlock()
	return &RuntimeBridgeMount{TaskID: taskID, SocketHostPath: sock, Token: tok}, nil
}

func (b *realSandboxBridge) ReleaseTask(ctx context.Context, taskID uuid.UUID) error {
	b.mu.Lock()
	delete(b.tokens, taskID.String())
	b.mu.Unlock()
	return b.bridge.RemoveTask(ctx, taskID.String())
}

// TestRuntimeRealSandboxBridgeAndProxyEnv 端到端验证：平台 ExecRuntime（TaskID）→ RuntimeBridge.EnsureTask →
// ExecRequest.Bridge → init 注入 /run/zeokeel（socket/token）→ 沙箱内真实 /usr/local/bin/zeokeel-call → sandbox.Bridge →
// Handler（任务 allowedCaps 由平台读取并传给桥），以及 B 项 HTTP_PROXY/HTTPS_PROXY/NO_PROXY 注入在沙箱内可见。
//
// 需要 root+userns/overlay/pivot_root 与 go 工具链；不满足自动 Skip。使用最小 rootfs + 静态 helper/client（不依赖 Debian）。
func TestRuntimeRealSandboxBridgeAndProxyEnv(t *testing.T) {
	lockHostNetwork(t) // 宿主测试网段跨进程串行（ADR-463 拆分后）
	if testing.Short() {
		t.Skip("short 模式跳过真实沙箱桥集成测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root 才能创建 user namespace/overlay 并执行真实沙箱")
	}
	ctx := context.Background()
	binDir := t.TempDir()
	helperBin := filepath.Join(binDir, "helper")
	callBin := filepath.Join(binDir, "zeokeel-call")
	build := func(out, pkg string) error {
		cmd := exec.Command("go", "build", "-trimpath", "-o", out, pkg)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		outB, err := cmd.CombinedOutput()
		if err != nil {
			return errors.New(string(outB))
		}
		return nil
	}
	if err := build(helperBin, "../sandbox/testdata/helper"); err != nil {
		t.Skipf("构建沙箱 helper 失败（需要 go 工具链与可写 GOCACHE），跳过：%v", err)
	}
	if err := build(callBin, "../sandbox/zeokeel-call"); err != nil {
		t.Skipf("构建 zeokeel-call 客户端失败（需要 go 工具链与可写 GOCACHE），跳过：%v", err)
	}
	base := runtimeTraversableDir(t)
	shaBytes := sha256.Sum256([]byte("zeokeel-platform-bridge-real-rootfs-v1"))
	sha := hex.EncodeToString(shaBytes[:])
	lower := filepath.Join(base, "rootfs", sha)
	for _, d := range []string{filepath.Join(lower, "bin"), filepath.Join(lower, "usr", "local", "bin"), filepath.Join(lower, "etc")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	realCopyFile(t, helperBin, filepath.Join(lower, "bin", "helper"))
	realCopyFile(t, callBin, filepath.Join(lower, "usr", "local", "bin", "zeokeel-call"))
	realWriteFile(t, filepath.Join(lower, "lower.txt"), "lower-v1")
	realWriteFile(t, filepath.Join(lower, "etc", "hostname"), "lower-host")

	uidBase := nextRuntimeUIDBase()
	settings := DefaultRuntimeSettings()
	settings.Enabled = true
	settings.UIDBounds = sandbox.UIDBounds{Min: uint32(uidBase), Max: uint32(uidBase + 9)}
	settings.RootfsDir = filepath.Join(base, "rootfs")
	settings.UsersDir = filepath.Join(base, "users")
	settings.CgroupRoot = filepath.Join(base, "cgroup")
	settings.BaseImage = sha
	settings.OwnerInstance = uuid.Must(uuid.NewV7())
	settings.EgressProxyURL = "http://10.200.0.1:3128" // B 项：HTTP(S)_PROXY 注入（仅注入，未接 veth 不构成强制代理）
	useTestRuntimeNetwork(&settings)                   // 独立网段与端口池（ADR-249）

	eng, err := NewSandboxEngine(settings, nil, SandboxEngineOptions{DisableCgroup: true, NetworkNameTag: "pt"}) // 仅测试夹具降级 cgroup；pt 标签隔离测试网络命名
	require.NoError(t, err)
	t.Cleanup(func() { _ = eng.Close(context.Background()) })
	if rep := eng.Probe(ctx); !rep.Supported {
		t.Skipf("当前环境不支持真实沙箱（userns/overlay/pivot_root/staging 挂载），跳过：%v", rep.Failed())
	}

	// 桥 socket 目录用短路径（unix sun_path 上限 108；生产默认 /run/zeokeel 足够短）。
	sockDir := runtimeTraversableDir(t)
	require.NoError(t, os.Chmod(sockDir, 0o711))

	var mu sync.Mutex
	type callRecord struct{ task, capability, input string }
	var calls []callRecord
	bridge := sandbox.NewBridge(sandbox.BridgeOptions{
		SocketDir: sockDir,
		Handler: func(ctx context.Context, task, capability string, input json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			calls = append(calls, callRecord{task: task, capability: capability, input: string(input)})
			mu.Unlock()
			switch capability {
			case "crm.customer.notfound":
				return nil, contract.Errorf(contract.CodeNotFound, "客户不存在")
			case "crm.customer.create":
				return json.RawMessage(`{"id":"c-1","name":"张三"}`), nil
			default:
				return nil, contract.Errorf(contract.CodeForbidden, "未预期能力")
			}
		},
	})
	t.Cleanup(func() { _ = bridge.Close() })
	adapter := &realSandboxBridge{bridge: bridge}

	e := newTestEnv(t)
	e.svc.SetRuntimeEngine(eng)
	e.svc.SetRuntimeBridge(adapter)
	user := e.seedUser(t, uniq("rt-real-bridge"))
	task := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create", "crm.customer.notfound"}, string(contract.AgentOriginUserDirective))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	if err != nil {
		if ce, ok := err.(*contract.Error); ok && ce.Code == contract.CodeUnavailable {
			t.Skipf("沙箱执行链当前不可用，跳过：%v", err)
		}
		t.Fatalf("EnsureRuntime 失败: %v", err)
	}
	run := func(command []string, env []string) (*RuntimeExecResult, error) {
		return e.svc.ExecRuntime(ctx, RuntimeExecInput{
			UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: command, Env: env, Timeout: 30 * time.Second,
		})
	}
	runOK := func(command []string, env []string) *RuntimeExecResult {
		t.Helper()
		res, err := run(command, env)
		if err != nil {
			if ce, ok := err.(*contract.Error); ok && ce.Code == contract.CodeUnavailable {
				t.Skipf("沙箱执行链当前不可用，跳过：%v", err)
			}
			t.Fatalf("ExecRuntime(%v) 失败: %v", command, err)
		}
		require.NotNil(t, res)
		return res
	}
	assertHostSockets := func(want int) {
		t.Helper()
		ents, rerr := os.ReadDir(sockDir)
		require.NoError(t, rerr)
		n := 0
		for _, ent := range ents {
			if strings.HasSuffix(ent.Name(), ".sock") {
				n++
			}
		}
		assert.Equal(t, want, n, "每次执行结束应 RemoveTask 清理宿主桥 socket")
	}

	// 1) 平台 → 桥 → 沙箱内真实 zeokeel-call → Handler：使用任务 allowedCaps 成功调用。
	res := runOK([]string{"/usr/local/bin/zeokeel-call", "crm.customer.create", `{"name":"张三"}`}, nil)
	require.Equal(t, 0, res.ExitCode, "zeokeel-call 应成功: stderr=%q", res.StderrHead)
	assert.Contains(t, string(res.StdoutHead), `"id":"c-1"`)
	mu.Lock()
	require.Len(t, calls, 1)
	assert.Equal(t, task.String(), calls[0].task)
	assert.Equal(t, "crm.customer.create", calls[0].capability)
	assert.Equal(t, `{"name":"张三"}`, calls[0].input)
	mu.Unlock()
	// 执行结束即 RemoveTask：宿主 socket 已删除；sandbox_exec_result/审计已落库；任务绑定到运行时。
	assertHostSockets(0)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND task_id = $2 AND runtime_id = $3 AND exit_code = 0 AND timed_out = false`, res.ExecID, task, rt.ID), "执行结果应落 sandbox_exec_result")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.agent_task WHERE id = $1 AND user_runtime_id = $2`, task, rt.ID), "任务应绑定到运行时")
	// 审计 platform.runtime.exec：记录命令摘要/退出码；不记录 token/代理地址/Env。
	var argsB []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.runtime.exec' AND result_summary->>'execId' = $1`, res.ExecID.String()).Scan(&argsB)
	})
	assert.Contains(t, string(argsB), "/usr/local/bin/zeokeel-call crm.customer.create")
	assert.NotContains(t, string(argsB), "10.200.0.1", "审计不得记录代理地址")
	assert.NotContains(t, string(argsB), `"token"`, "审计不得记录桥 token/凭据")

	// 2) 能力不在任务卡 allowedCaps：桥拒绝（forbidden，退出码 3）；Handler 不被调用；socket 已清理。
	res = runOK([]string{"/usr/local/bin/zeokeel-call", "billing.account.read", `{}`}, nil)
	assert.Equal(t, 3, res.ExitCode, "越权能力退出码应为 3: stderr=%q", res.StderrHead)
	assert.Contains(t, string(res.StderrHead), "forbidden")
	assert.Contains(t, string(res.StderrHead), "allowedCaps")
	assert.Empty(t, strings.TrimSpace(string(res.StdoutHead)))
	mu.Lock()
	assert.Len(t, calls, 1, "越权能力不应进入 Handler")
	mu.Unlock()
	assertHostSockets(0)

	// 3) Handler 业务错误（not_found）透传到客户端（退出码 4）。
	res = runOK([]string{"/usr/local/bin/zeokeel-call", "crm.customer.notfound", `{}`}, nil)
	assert.Equal(t, 4, res.ExitCode, "not_found 退出码应为 4: stderr=%q", res.StderrHead)
	assert.Contains(t, string(res.StderrHead), "客户不存在")
	assertHostSockets(0)

	// 4) B 项 + C 项：HTTP_PROXY/HTTPS_PROXY/NO_PROXY 注入在沙箱内可见（调用方显式同名变量优先）。
	//    - 网络接入可用（默认 auto + 本机 CAP_NET_ADMIN/ip/nft）：HTTP(S)_PROXY 指向每会话网关:ProxyPort
	//      （http://10.200.x.1:2000x），优先于全局 runtime.egress.proxy_url（http://10.200.0.1:3128）；
	//    - 不可用回退环回模式：使用全局 proxy_url。两种模式都必须注入，调用方显式覆盖优先。
	netOK, netReason := eng.NetworkAvailable()
	if netOK {
		t.Logf("网络接入可用：%s（HTTP_PROXY 期望指向每会话网关:ProxyPort）", netReason)
	} else {
		t.Logf("网络接入不可用（回退环回模式）：%s（HTTP_PROXY 期望使用全局 proxy_url）", netReason)
	}
	checkProxy := func(out, key string) {
		t.Helper()
		if netOK {
			assert.Contains(t, out, key+"=http://10.204.", "网络接入可用时 %s 应指向每会话网关:ProxyPort", key)
			assert.NotContains(t, out, ":3128", "网络接入可用时不应使用全局 proxy_url（每会话网关地址优先）")
		} else {
			assert.Contains(t, out, key+"=http://10.200.0.1:3128", "回退环回模式时 %s 应使用全局 proxy_url", key)
		}
	}
	res = runOK([]string{"/bin/helper", "env", "HTTP_PROXY"}, nil)
	assert.Equal(t, 0, res.ExitCode)
	checkProxy(string(res.StdoutHead), "HTTP_PROXY")
	res = runOK([]string{"/bin/helper", "env", "HTTPS_PROXY"}, nil)
	checkProxy(string(res.StdoutHead), "HTTPS_PROXY")
	res = runOK([]string{"/bin/helper", "env", "NO_PROXY"}, nil)
	assert.Contains(t, string(res.StdoutHead), "NO_PROXY=127.0.0.1,localhost,::1")
	res = runOK([]string{"/bin/helper", "env", "http_proxy"}, nil)
	checkProxy(string(res.StdoutHead), "http_proxy")
	// 调用方显式覆盖优先。
	res = runOK([]string{"/bin/helper", "env", "HTTP_PROXY"}, []string{"HTTP_PROXY=http://caller-proxy:8888"})
	assert.Contains(t, string(res.StdoutHead), "HTTP_PROXY=http://caller-proxy:8888")
	res = runOK([]string{"/bin/helper", "env", "HTTPS_PROXY"}, []string{"HTTP_PROXY=http://caller-proxy:8888"})
	checkProxy(string(res.StdoutHead), "HTTPS_PROXY")
	assertHostSockets(0)

	// 5) 未注入桥（SetRuntimeBridge(nil)）：zeokeel-call 报桥未接入（退出码 6）；代理 env 仍注入。
	e.svc.SetRuntimeBridge(nil)
	res = runOK([]string{"/usr/local/bin/zeokeel-call", "crm.customer.create", `{}`}, nil)
	assert.Equal(t, 6, res.ExitCode, "未注入桥时客户端应 unavailable(6): stderr=%q", res.StderrHead)
	assert.Contains(t, string(res.StderrHead), "桥未注入")
	res = runOK([]string{"/bin/helper", "env", "HTTP_PROXY"}, nil)
	checkProxy(string(res.StdoutHead), "HTTP_PROXY")
}
