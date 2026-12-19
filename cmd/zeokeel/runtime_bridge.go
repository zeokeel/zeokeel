package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 沙箱内 zeokeel-call 桥的 cmd 适配（第 20.3.11 节；task-19）。
//
// 组成：
//   - sandbox.Bridge：每任务 unix socket（/run/zeokeel/<task_id>.sock）+ SO_PEERCRED + 常量时间 token + allowedCaps 校验；
//   - runtimeBridgeAdapter：实现 platform.RuntimeBridge：
//       EnsureTask → 生成随机 token、Bridge.AddTask（host_uid/socket 属主/alowedCaps=任务卡集合），返回注入挂载信息；
//       ReleaseTask → Bridge.RemoveTask（停监听、关连接、删 socket）；每次 ExecRuntime 结束即调用，任务终态/stop/reset/expire
//       与后台 Reaper 兜底；
//   - Handler：桥认证通过后读取任务快照（platform.LoadBridgeTask），二次校验「任务非终态 + capability ∈ allowedCaps」，
//     以任务卡 Principal（ClientID=agent:<task_id>、Channel=agent、AllowedCaps=任务 allowedCaps、AgentOrigin=任务 origin）
//     调 registry.Invoke（cmd 注入 lateInvoker{w.registry}），错误保持 *contract.Error 由桥透传业务码。
//
// 安全要点：
//   - 沙箱内只能看到本任务 socket 与 token（每次执行单独 AddTask/RemoveTask；不把其他任务 token 挂进沙箱）；
//   - socket 属主=host_uid、0600、目录 0711；init 以映射 uid 连接（SO_PEERCRED=host_uid）；token 由 init 写 /run/zeokeel/token
//     （0600、宿主属主 host_uid），不进入用户命令环境变量/审计；
//   - Handler 的二次校验防止桥绑定与 DB 状态漂移（例如任务已被取消/删除后仍有旧 socket 存活）。

// bridgeTaskSource 是桥 Handler 读取任务快照的最小接口（*platform.Service 实现 LoadBridgeTask；测试可 fake）。
type bridgeTaskSource interface {
	LoadBridgeTask(ctx context.Context, taskID uuid.UUID) (*platform.BridgeTaskInfo, error)
}

// bridgeGrantSource 是可选扩展：读取任务的 GrantToken（*platform.Service 实现 LoadAgentGrant，ADR-476）。
type bridgeGrantSource interface {
	LoadAgentGrant(ctx context.Context, taskID uuid.UUID) (*platform.AgentGrant, error)
}

// runtimeBridgeAdapter 实现 platform.RuntimeBridge + platform.RuntimeBridgeLister，并作为 sandbox.Bridge 的 Handler。
type runtimeBridgeAdapter struct {
	bridge  *sandbox.Bridge
	tasks   bridgeTaskSource
	invoker contract.Invoker

	mu   sync.Mutex
	held map[uuid.UUID]heldBridgeTask
}

type heldBridgeTask struct {
	token  string
	socket string
	// refs 是当前并发执行持有数（同一任务并发 Exec 共享桥；最后一个 Release 才移除，避免先结束的执行拆掉后结束者的桥）。
	refs int
}

// newRuntimeBridgeAdapter 构造适配器：内部创建 sandbox.Bridge（socket 目录、Handler=handle）。
// tasks 提供任务快照（platform.Service）；invoker 执行能力调用（lateInvoker{w.registry}）。
func newRuntimeBridgeAdapter(socketDir string, tasks bridgeTaskSource, invoker contract.Invoker) *runtimeBridgeAdapter {
	a := &runtimeBridgeAdapter{tasks: tasks, invoker: invoker, held: map[uuid.UUID]heldBridgeTask{}}
	a.bridge = sandbox.NewBridge(sandbox.BridgeOptions{SocketDir: socketDir, Handler: a.handle})
	return a
}

// runtimeBridgeSocketDir 返回宿主侧桥 socket 目录：默认 <UsersDir>/.bridge（可写卷、可被 host_uid 穿越；容器 /run
// 可能是只读挂载，故不默认 /run/zeokeel）；可用 ZEOKEEL_RUNTIME_BRIDGE_DIR 覆盖（测试/部署）。沙箱内路径固定为
// /run/zeokeel/<task_id>.sock（由 init 注入），与宿主目录无关；宿主路径长度须 ≤100 字节（unix sun_path 108；
// 默认 /var/lib/zeokeel/users/.bridge/<uuid>.sock ≈ 81 字节，满足）。
func runtimeBridgeSocketDir(environ []string, usersDir string) string {
	for _, kv := range environ {
		if k, v, ok := cutKV(kv); ok && k == "ZEOKEEL_RUNTIME_BRIDGE_DIR" && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if strings.TrimSpace(usersDir) != "" {
		return filepath.Join(usersDir, ".bridge")
	}
	return "/run/zeokeel"
}

// EnsureTask 实现 platform.RuntimeBridge：为任务创建桥（幂等：已持有时复用同 token/socket；socket 丢失则重建）。
func (a *runtimeBridgeAdapter) EnsureTask(ctx context.Context, task platform.RuntimeBridgeTask) (*platform.RuntimeBridgeMount, error) {
	if a == nil || a.bridge == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "zeokeel-call 桥未初始化")
	}
	if task.TaskID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "taskId 必填")
	}
	taskID := task.TaskID.String()
	a.mu.Lock()
	defer a.mu.Unlock()
	if h, ok := a.held[task.TaskID]; ok {
		if fi, err := os.Stat(h.socket); err == nil && fi.Mode()&os.ModeSocket != 0 {
			h.refs++
			a.held[task.TaskID] = h
			return &platform.RuntimeBridgeMount{TaskID: taskID, SocketHostPath: h.socket, Token: h.token}, nil
		}
		// 遗留记录但 socket 已不存在：清掉旧监听后重建（轮换 token）。
		_ = a.bridge.RemoveTask(ctx, taskID)
		delete(a.held, task.TaskID)
	}
	token, err := randomBridgeToken()
	if err != nil {
		return nil, fmt.Errorf("生成桥 token 失败: %w", err)
	}
	caps := make(map[string]bool, len(task.AllowedCaps))
	for _, c := range task.AllowedCaps {
		caps[c] = true
	}
	// 崩溃恢复后可能残留同名 socket：AddTask 会清理旧 socket 文件；若旧任务仍在桥表中（本进程内不可能，因为 held 已检查），
	// 先移除再建，保证旧连接被断开、旧 token 失效。
	_ = a.bridge.RemoveTask(ctx, taskID)
	sock, err := a.bridge.AddTask(ctx, sandbox.BridgeTask{TaskID: taskID, HostUID: task.HostUID, Token: token, AllowedCaps: caps})
	if err != nil {
		return nil, err
	}
	a.held[task.TaskID] = heldBridgeTask{token: token, socket: sock, refs: 1}
	return &platform.RuntimeBridgeMount{TaskID: taskID, SocketHostPath: sock, Token: token}, nil
}

// ReleaseTask 实现 platform.RuntimeBridge：移除任务桥（停监听、关连接、删 socket）；幂等。
func (a *runtimeBridgeAdapter) ReleaseTask(ctx context.Context, taskID uuid.UUID) error {
	if a == nil || a.bridge == nil {
		return nil
	}
	a.mu.Lock()
	if h, ok := a.held[taskID]; ok {
		if h.refs > 1 {
			h.refs--
			a.held[taskID] = h
			a.mu.Unlock()
			return nil // 仍有并发执行在使用该桥：不移除
		}
		delete(a.held, taskID)
	}
	a.mu.Unlock()
	return a.bridge.RemoveTask(ctx, taskID.String())
}

// ListTaskIDs 实现 platform.RuntimeBridgeLister：列出当前持有的任务（供 ReapRuntimeBridges 清理终态/已删除任务）。
func (a *runtimeBridgeAdapter) ListTaskIDs() []uuid.UUID {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]uuid.UUID, 0, len(a.held))
	for id := range a.held {
		out = append(out, id)
	}
	return out
}

// Close 关闭全部任务桥（serve 关闭时调用）。
func (a *runtimeBridgeAdapter) Close() error {
	if a == nil || a.bridge == nil {
		return nil
	}
	a.mu.Lock()
	clear(a.held)
	a.mu.Unlock()
	return a.bridge.Close()
}

// handle 是 sandbox.Bridge 的 Handler：桥已校验 SO_PEERCRED/token/allowedCaps；这里做「任务非终态 + allowedCaps」
// 二次校验（数据源为 DB，而非桥绑定时快照），再以任务卡 ChannelAgent Principal 调 registry.Invoke。
func (a *runtimeBridgeAdapter) handle(ctx context.Context, taskIDStr, capability string, input json.RawMessage) (json.RawMessage, error) {
	taskID, err := uuid.Parse(taskIDStr)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "任务 ID 非法")
	}
	if a == nil || a.tasks == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "桥未接入任务数据源")
	}
	info, err := a.tasks.LoadBridgeTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	// 二次校验①：任务非终态（终态后桥必须失效，即使旧 socket 仍存活）。
	if info.Terminal {
		return nil, contract.Errorf(contract.CodeConflict, "任务已进入终态（%s），桥已失效", info.State)
	}
	// 二次校验②：capability ∈ 任务卡 allowedCaps（不信任桥绑定时快照）。
	if !contract.AgentCapAllowed(info.AllowedCaps, capability) {
		return nil, contract.Errorf(contract.CodeForbidden, "能力 %q 不在任务卡 allowedCaps 内", capability)
	}
	if a.invoker == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "能力调用器尚未就绪")
	}
	origin := info.Origin
	if origin != contract.AgentOriginUserDirective && origin != contract.AgentOriginAutonomous {
		origin = contract.AgentOriginAutonomous // 未知/空来源按最保守处理（20.4.5）
	}
	p := &contract.Principal{
		UserID:      info.UserID,
		ClientID:    "agent:" + taskID.String(),
		Channel:     contract.ChannelAgent,
		AuthTime:    time.Now(),
		AllowedCaps: append([]string(nil), info.AllowedCaps...),
		AgentOrigin: origin,
		Env:         contract.EnvProd,
	}
	// 二次校验③：员工指令任务的 GrantToken（ADR-476）。已撤销 / 过期 / 不覆盖时写操作改为确认（registry 只对写操作生效）；
	// 读取失败落在安全侧。
	if gs, ok := a.tasks.(bridgeGrantSource); ok && origin == contract.AgentOriginUserDirective {
		g, gerr := gs.LoadAgentGrant(ctx, taskID)
		p.AgentGrantExcluded = gerr != nil || !g.Covers(capability, time.Now())
	}
	res, err := a.invoker.Invoke(ctx, p, capability, input)
	if err != nil {
		if ce := contract.AsError(err); ce != nil {
			return nil, ce
		}
		return nil, err
	}
	if res == nil || res.Value == nil {
		return json.RawMessage(`null`), nil
	}
	b, err := json.Marshal(res.Value)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "编码能力结果失败")
	}
	return b, nil
}

// randomBridgeToken 生成 32 字节随机 token（hex，64 字符；满足 sandbox bridgeTokenRe 与 SO_PEERCRED 之外的 token 要素）。
func randomBridgeToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ---- 运行时环境变量覆盖（B 项代理地址 / 桥 socket 目录）----

const (
	// runtimeEgressProxyURLEnv 是沙箱出网代理地址的 dev/测试/部署临时覆盖（B 项；如 http://10.200.0.1:3128）。
	// 规范配置键为 runtime.egress.proxy_url（internal/config）；配置非空优先，本环境变量仅在配置为空时兜底。
	// 未接通 veth/nftables 前，该地址只会被注入 HTTP(S)_PROXY 环境变量，不构成强制代理。
	runtimeEgressProxyURLEnv = "ZEOKEEL_RUNTIME_EGRESS_PROXY_URL"
	// runtimeEgressNoProxyEnv 兜底覆盖注入的 NO_PROXY（规范配置键 runtime.egress.no_proxy；默认 127.0.0.1,localhost,::1）。
	runtimeEgressNoProxyEnv = "ZEOKEEL_RUNTIME_EGRESS_NO_PROXY"
)

// applyRuntimeEnvOverrides 用环境变量为 RuntimeSettings 做兜底覆盖（B 项 dev/测试/部署临时旋钮）：
//   - 配置键 runtime.egress.proxy_url / no_proxy（已由 runtimeSettingsFromConfig 写入）优先；
//     配置为空时才采用 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL / ZEOKEEL_RUNTIME_EGRESS_NO_PROXY（逐字段兜底）；
//   - 仅当实际采用环境变量时校验代理地址；配置已给出代理地址时忽略（不校验）环境变量里的旧值，
//     避免配置与遗留 env 冲突导致启动失败；非法兜底值启动即失败（不把畸形值注入沙箱）。
func applyRuntimeEnvOverrides(st *platform.RuntimeSettings, environ []string) error {
	if st == nil {
		return nil
	}
	var proxyURL, noProxy string
	for _, kv := range environ {
		k, v, ok := cutKV(kv)
		if !ok {
			continue
		}
		switch k {
		case runtimeEgressProxyURLEnv:
			proxyURL = strings.TrimSpace(v)
		case runtimeEgressNoProxyEnv:
			noProxy = strings.TrimSpace(v)
		}
	}
	if proxyURL != "" && strings.TrimSpace(st.EgressProxyURL) == "" {
		if err := platform.ValidateEgressProxyURL(proxyURL); err != nil {
			return fmt.Errorf("环境变量 %s 非法（且未配置 runtime.egress.proxy_url）: %w", runtimeEgressProxyURLEnv, err)
		}
		st.EgressProxyURL = proxyURL
	}
	if noProxy != "" && strings.TrimSpace(st.EgressNoProxy) == "" {
		st.EgressNoProxy = noProxy
	}
	return nil
}
