package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 沙箱内 zeokeel-call 桥的平台侧接线（第 20.3.11 节；task-19）。
//
// 分层：platform（第 3 层）不能 import registry；桥的 AddTask/RemoveTask、SO_PEERCRED/token/allowedCaps 校验
// 与 registry.Invoke 适配由 cmd/zeokeel 用 sandbox.Bridge + contract.Invoker 实现。本文件定义平台侧的窄接口
// RuntimeBridge（由 cmd 注入）与任务/桥生命周期：
//   - ExecRuntime 在带 TaskID 执行前调用 RuntimeBridge.EnsureTask（AddTask + token），把返回的挂载信息写入
//     sandbox.ExecRequest.Bridge（init 负责 /run/zeokeel/<task_id>.sock bind 挂载 + /run/zeokeel/token 0600）；
//     执行结束（成功/失败/取消）立即 ReleaseTask（RemoveTask + 清理 socket），任务终态/stop/reset/expire 也会清理；
//   - 任务卡 allowedCaps 与 origin 从 platform.agent_task 读取并传给桥：桥的 Handler 以 ChannelAgent Principal
//     （agent:<task_id>、AllowedCaps、AgentOrigin）经 registry.Invoke 走完整能力管道，并二次校验任务非终态与
//     allowedCaps（纵深防御，见 cmd/zeokeel/runtime_bridge.go 与 LoadBridgeTask）；
//   - ReapRuntimeBridges 清理终态/丢失任务的遗留桥（cmd 启动后台周期调用；按需惰性清理）；
//   - B. HTTP_PROXY/HTTPS_PROXY/NO_PROXY 注入：RuntimeSettings.EgressProxyURL 配置后由 ExecRuntime 注入命令环境
//     （不覆盖调用方显式给出的同名变量）；未接通 veth/nftables 前仅注入，不宣称强制代理。

// RuntimeBridgeTask 是平台传给桥适配器的任务信息（来自 agent_task：任务、运行时 host_uid、allowedCaps、origin）。
type RuntimeBridgeTask struct {
	TaskID      uuid.UUID
	HostUID     uint32   // 该任务所属运行时的 host_uid（SO_PEERCRED 期望值；socket 属主）
	AllowedCaps []string // 任务卡 allowedCaps（桥权限=任务卡能力集合，不是用户全部权限）
	Origin      string   // 任务 origin（user_directive / autonomous；空按最保守 autonomous）
}

// RuntimeBridgeMount 是桥适配器返回的注入信息（与 sandbox.BridgeMount 字段一一对应）。
type RuntimeBridgeMount struct {
	TaskID         string
	SocketHostPath string
	Token          string
}

// RuntimeBridge 是平台运行时执行路径使用的 zeokeel-call 桥适配器（生产实现：cmd/zeokeel/runtime_bridge.go，
// 包装 sandbox.Bridge + registry；测试可用 fake）。
type RuntimeBridge interface {
	// EnsureTask 准备任务桥（AddTask + 随机 token 并落盘/建 socket）；幂等：已存在时返回同一绑定（token/socket 不变）。
	EnsureTask(ctx context.Context, task RuntimeBridgeTask) (*RuntimeBridgeMount, error)
	// ReleaseTask 销毁任务桥（RemoveTask：停监听、关连接、删 socket；token 随沙箱 tmpfs 销毁）；幂等。
	ReleaseTask(ctx context.Context, taskID uuid.UUID) error
}

// RuntimeBridgeLister 是 RuntimeBridge 的可选扩展：列出当前桥持有的任务 ID，供 ReapRuntimeBridges 清理
// 终态/已删除任务的遗留桥（cmd 适配器实现）。
type RuntimeBridgeLister interface {
	ListTaskIDs() []uuid.UUID
}

// BridgeTaskInfo 是桥 Handler 二次校验用的任务快照（LoadBridgeTask）：任务归属、状态、allowedCaps、origin。
type BridgeTaskInfo struct {
	TaskID      uuid.UUID
	UserID      uuid.UUID
	State       string
	Origin      string
	AllowedCaps []string
	RuntimeID   *uuid.UUID
	Terminal    bool // 任务处于终态（done/failed/cancelled）：桥必须拒绝
}

var (
	runtimeBridgeMu sync.RWMutex
	// bounded: 按 *Service 实例一项（进程内只有一个 Service），设置为 nil 时删除。
	runtimeBridges = map[*Service]RuntimeBridge{}
)

// SetRuntimeBridge 为平台服务注入运行时桥适配器；传 nil 表示取消注入（ExecRuntime 不注入桥）。
func (s *Service) SetRuntimeBridge(b RuntimeBridge) {
	if s == nil {
		return
	}
	runtimeBridgeMu.Lock()
	defer runtimeBridgeMu.Unlock()
	if b == nil {
		delete(runtimeBridges, s)
		return
	}
	runtimeBridges[s] = b
}

// runtimeBridge 返回当前注入的桥适配器（未注入为 nil）。
func (s *Service) runtimeBridge() RuntimeBridge {
	runtimeBridgeMu.RLock()
	defer runtimeBridgeMu.RUnlock()
	return runtimeBridges[s]
}

// LoadBridgeTask 读取桥调用所需的任务快照（供 cmd 的桥 Handler 做「任务非终态 + allowedCaps」二次校验与
// 构造 ChannelAgent Principal）。任务不存在返回 not_found。
func (s *Service) LoadBridgeTask(ctx context.Context, taskID uuid.UUID) (*BridgeTaskInfo, error) {
	if taskID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "taskId 必填")
	}
	info := &BridgeTaskInfo{TaskID: taskID}
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var capsRaw []byte
		e := tx.QueryRow(ctx, `SELECT user_id, state, origin, allowed_caps, user_runtime_id FROM platform.agent_task WHERE id = $1`, taskID).
			Scan(&info.UserID, &info.State, &info.Origin, &capsRaw, &info.RuntimeID)
		if errors.Is(e, pgx.ErrNoRows) {
			return notFound("任务")
		}
		if e != nil {
			return e
		}
		if len(capsRaw) > 0 {
			if uerr := json.Unmarshal(capsRaw, &info.AllowedCaps); uerr != nil {
				return fmt.Errorf("解析任务 allowedCaps: %w", uerr)
			}
		}
		if info.AllowedCaps == nil {
			info.AllowedCaps = []string{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	info.Terminal = runtimeTerminalTaskStates[info.State]
	return info, nil
}

// releaseRuntimeBridge 尽最大努力释放单个任务的桥（用于任务终态/失去归属时）；错误不向上传播（由 GC/Reaper 兜底）。
func (s *Service) releaseRuntimeBridge(ctx context.Context, taskID uuid.UUID) {
	br := s.runtimeBridge()
	if br == nil || taskID == uuid.Nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = br.ReleaseTask(rctx, taskID)
}

// ReapRuntimeBridges 清理终态/已删除/已解绑任务的遗留桥：
// 仅当注入的桥实现 RuntimeBridgeLister 时生效（列出其持有的任务）；逐个查询 agent_task 状态，
// 任务不存在或处于终态 → ReleaseTask。返回清理数量。cmd 在 serve 启动后周期性调用（并可在启动时调用一次）。
func (s *Service) ReapRuntimeBridges(ctx context.Context) (int, error) {
	br := s.runtimeBridge()
	if br == nil {
		return 0, nil
	}
	lister, ok := br.(RuntimeBridgeLister)
	if !ok {
		return 0, nil
	}
	ids := lister.ListTaskIDs()
	reaped := 0
	var firstErr error
	for _, id := range ids {
		if id == uuid.Nil {
			continue
		}
		var state string
		err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
			e := tx.QueryRow(ctx, `SELECT state FROM platform.agent_task WHERE id = $1`, id).Scan(&state)
			if errors.Is(e, pgx.ErrNoRows) {
				return errBridgeTaskGone
			}
			return e
		})
		gone := errors.Is(err, errBridgeTaskGone)
		if err != nil && !gone {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !gone && !runtimeTerminalTaskStates[state] {
			continue
		}
		if rerr := br.ReleaseTask(ctx, id); rerr != nil {
			if firstErr == nil {
				firstErr = rerr
			}
			continue
		}
		reaped++
	}
	return reaped, firstErr
}

var errBridgeTaskGone = errors.New("任务已不存在")

// injectRuntimeProxyEnv 按 runtime.egress 代理地址为命令注入 HTTP(S)_PROXY / NO_PROXY（B 项）。
//   - 仅当 RuntimeSettings.EgressProxyURL 非空时注入；调用方在 in.Env 中显式给出的同名变量优先（不覆盖）；
//   - 同时写入大小写两种键名（curl/wget/python/Go 等各自习惯），值来自可配置代理地址（cmd 从
//     ZEOKEEL_RUNTIME_EGRESS_PROXY_URL 读取，待配置层加入 runtime.egress.proxy_url 后迁移）；
//   - 未接通 veth/nftables 前这只是"告知代理地址"的环境注入：沙箱 netns 尚无路由可达网关，不构成强制代理。
//
// injectRuntimeProxyEnv 注入 HTTP(S)_PROXY/NO_PROXY：proxyURL 为空时不注入（返回原 env）；调用方显式同名变量优先。
// proxyURL 由 ExecRuntime 决定：会话级强制出网网关地址（http://<网关>:<ProxyPort>，网络接入可用时）优先，
// 否则回退全局 runtime.egress.proxy_url / env；noProxy 为空时用默认 127.0.0.1,localhost,::1。
func injectRuntimeProxyEnv(extra []string, proxyURL, noProxy string) []string {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return extra
	}
	noProxy = strings.TrimSpace(noProxy)
	if noProxy == "" {
		noProxy = defaultEgressNoProxy
	}
	have := make(map[string]bool, len(extra))
	for _, kv := range extra {
		if k, _, ok := strings.Cut(kv, "="); ok {
			have[k] = true
		}
	}
	out := append([]string(nil), extra...)
	add := func(k, v string) {
		if have[k] {
			return
		}
		out = append(out, k+"="+v)
	}
	add("HTTP_PROXY", proxyURL)
	add("HTTPS_PROXY", proxyURL)
	add("http_proxy", proxyURL)
	add("https_proxy", proxyURL)
	add("NO_PROXY", noProxy)
	add("no_proxy", noProxy)
	// Node 自带 fetch（corepack 下载 pnpm/yarn、用 fetch 的 MCP 服务）默认不读上面的代理变量，沙箱又没有 DNS：
	// Node 24 起 NODE_USE_ENV_PROXY=1 让它走同一代理（ADR-417）。
	add("NODE_USE_ENV_PROXY", "1")
	return out
}

// defaultEgressNoProxy 是注入代理环境时的默认 NO_PROXY（本机/环回不走代理）。
const defaultEgressNoProxy = "127.0.0.1,localhost,::1"

// ValidateEgressProxyURL 是 cmd/环境变量覆盖路径可用的导出校验（规则统一在 contract.ValidateEgressProxyURL）。
func ValidateEgressProxyURL(raw string) error { return contract.ValidateEgressProxyURL(raw) }

// bridgeMountOf 把 RuntimeBridgeMount 转为 sandbox.BridgeMount（nil 安全；字段为空时由 validateBridgeMount 拒绝）。
func bridgeMountOf(m *RuntimeBridgeMount, fallbackTaskID string) *sandbox.BridgeMount {
	if m == nil {
		return nil
	}
	taskID := m.TaskID
	if taskID == "" {
		taskID = fallbackTaskID
	}
	return &sandbox.BridgeMount{TaskID: taskID, SocketHostPath: m.SocketHostPath, Token: m.Token}
}

// mapRuntimeBridgeError 把桥准备错误映射为对外错误：已是 *contract.Error 则透传；其它按 unavailable
// （桥准备失败时命令尚未执行、无副作用；按已知错误回灌，不进入未决副作用阻断）。
func mapRuntimeBridgeError(err error) error {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	return runtimeUnavailable(fmt.Sprintf("准备任务调用桥失败（zeokeel-call 不可用）：%v", err),
		"检查 /run/zeokeel 目录权限与桥服务状态；桥不可用时不执行沙箱命令（避免脚本缺少能力桥）")
}
