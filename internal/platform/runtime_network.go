package platform

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 强制出网网络接入（20.2.6；task-20 C 项）——平台侧抽象与运维兜底。
//
// 设计：
//   - 网络接入是引擎的可选能力（RuntimeNetwork）：SandboxEngine 实现；fake/其它引擎不实现时 ExecRuntime 保持
//     纯环回代理模式（不告警），不阻断既有行为；
//   - 每会话运行时（user_runtime）分配一个 NetPlan（/30 子网 + 一对宿主端口：ProxyPort 显式 HTTP 代理、
//     TransparentPort 透明重定向代理），监听以 IP_FREEBIND 绑定在网关地址上（veth 随每次 Exec 建立/销毁，
//     监听在会话生命周期内复用；任务切换时以当前任务标签重启监听以正确归属出网聚合记录）；
//   - ExecRuntime 在引擎报告可用时调用 EnsureRuntimeNetwork：成功 → 请求携带 NetPlan（父进程建 veth/nft，
//     init netlink 配 guest），HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>（优先于全局 proxy_url；调用方显式 Env 仍优先）；
//     不可用/失败 → 回退环回代理模式并在执行结果/审计告警（不阻断命令；不得声称强制重定向）；
//   - 触发生命周期：stop/reset/expire 释放监听与端口（stopRuntimeTaskResourcesTx），GC 终态清理兜底，
//     ReapRuntimeNetworks 周期性清理非 running 运行时的遗留网络（cmd 后台 reaper 调用，与 ReapRuntimeBridges 并行）。

// RuntimeNetworkEndpoint 是一次会话级网络接入端点（由引擎分配/启动监听后返回给平台执行域）。
type RuntimeNetworkEndpoint struct {
	// ProxyURL 是注入沙箱的 HTTP(S)_PROXY 地址：http://<网关>:<ProxyPort>（每会话，优先于全局 proxy_url）。
	ProxyURL string
	// ProxyPort 是显式 HTTP 代理端口（ServeTask；HTTP_PROXY 指向它；nft input 仅放行该端口与 TransparentPort）。
	ProxyPort int
	// TransparentPort 是 nft REDIRECT 目标端口（ServeTaskTransparent；SO_ORIGINAL_DST 恢复原始目标）。
	TransparentPort int
	// Network 是传给 sandbox.ExecRequest.Network 的规划（父进程建 veth/nft；init 用 netlink 配 guest）。
	Network *sandbox.NetPlan
}

// RuntimeNetwork 是引擎可选的会话级网络接入能力（SandboxEngine 实现）。
// EnsureRuntimeNetwork 幂等：同 runtime 复用 NetPlan 与端口；taskLabel 变化时保留规划、以新标签重启监听；
// ReleaseRuntimeNetwork 幂等：停止监听、flush 聚合、释放 NetPlan/端口。失败时平台回退环回代理模式并告警。
type RuntimeNetwork interface {
	// NetworkAvailable 报告当前宿主是否具备网络接入前置（root/CAP_NET_ADMIN/ip/nft 且未显式 off）。
	NetworkAvailable() (ok bool, reason string)
	// EnsureRuntimeNetwork 为会话分配/复用网络规划与双端口监听（taskLabel 用于出网聚合的任务归属；
	// 无 TaskID 的执行传运行时 ID 作为占位，聚合记录因任务不存在而被 EgressFlush 忽略）。
	EnsureRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID, taskLabel string) (*RuntimeNetworkEndpoint, error)
	// ReleaseRuntimeNetwork 停止监听、flush 聚合、释放规划；运行时的 stop/reset/expire 与 Reap 调用。
	ReleaseRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID) error
}

// RuntimeNetworkLister 是可选扩展：列出引擎当前持有的网络运行时 ID（ReapRuntimeNetworks 使用）。
type RuntimeNetworkLister interface {
	ListRuntimeNetworkIDs() []uuid.UUID
}

// RuntimeNetworkOrphanCleaner 是可选扩展：清理宿主上本实例命名空间的孤儿网络对象（崩溃残留的 veth/nft 表；
// 由 sandbox.CleanupOrphanNetworks 按引擎 NameTag 锚定前缀扫描，自动跳过引擎当前持有的活动规划对象；
// ReapRuntimeNetworks 与启动流程调用；无权限/缺工具时返回错误但不影响主流程）。
type RuntimeNetworkOrphanCleaner interface {
	CleanupOrphanNetworks(ctx context.Context) (sandbox.OrphanNetworks, error)
}

// runtimeNetwork 是 SandboxEngine 持有的单会话网络状态：规划 + 双端口监听（HTTP 显式代理 + 透明重定向代理）。
// 监听以 IP_FREEBIND 绑定网关地址（veth 随每次 Exec 建立/销毁；会话内复用）；taskLabel 为当前出网聚合归属任务。
type runtimeNetwork struct {
	plan      *sandbox.NetPlan
	taskLabel string
	cancel    context.CancelFunc
	httpLn    net.Listener
	transLn   net.Listener
}

// endpoint 构造给执行域/引擎调用方的端点快照（NetPlan 为副本，避免外部修改内部状态）。
func (n *runtimeNetwork) endpoint() *RuntimeNetworkEndpoint {
	if n == nil || n.plan == nil {
		return nil
	}
	cp := *n.plan
	return &RuntimeNetworkEndpoint{
		ProxyURL: cp.ProxyURL, ProxyPort: cp.ProxyPort, TransparentPort: cp.TransparentPort, Network: &cp,
	}
}

// runtimeNetworkUnavailable 构造"网络接入不可用"错误（Retryable + 处置提示）；平台据此回退环回代理模式。
func runtimeNetworkUnavailable(msg, hint string) *contract.Error {
	e := contract.Errorf(contract.CodeUnavailable, "%s", msg)
	e.Retryable = true
	e.Hint = hint
	return e
}

// releaseRuntimeNetwork 尽力释放运行时的网络监听/端口（stop/reset/expire/GC 清理用；不影响主流程）。
func (s *Service) releaseRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID) {
	if s == nil || runtimeID == uuid.Nil {
		return
	}
	eng := s.runtimeEngine()
	rn, ok := eng.(RuntimeNetwork)
	if !ok {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := rn.ReleaseRuntimeNetwork(rctx, runtimeID); err != nil && s.d.Logger != nil {
		s.d.Logger.Error("释放会话网络接入（监听/端口/规划）失败（后台回收将重试）", "runtime_id", runtimeID, "error", err)
	}
}

// runtimeProcNetworks 是长驻进程（命令型 MCP，ADR-414）各自持有的网络接入键（不是运行时 ID，user_runtime 里查不到）；
// ReapRuntimeNetworks 跳过它们，由进程结束时自己释放。进程级（与 runtimeExecCancels 同理）。
var (
	runtimeProcNetMu sync.Mutex
	// bounded: 按进行中的长驻进程一项，进程结束时撤销登记。
	runtimeProcNetworks = map[uuid.UUID]bool{}
)

// holdRuntimeProcNetwork 登记一个长驻进程的网络键；返回的函数撤销登记。
func holdRuntimeProcNetwork(key uuid.UUID) func() {
	runtimeProcNetMu.Lock()
	runtimeProcNetworks[key] = true
	runtimeProcNetMu.Unlock()
	return func() {
		runtimeProcNetMu.Lock()
		delete(runtimeProcNetworks, key)
		runtimeProcNetMu.Unlock()
	}
}

func runtimeProcNetworkHeld(key uuid.UUID) bool {
	runtimeProcNetMu.Lock()
	defer runtimeProcNetMu.Unlock()
	return runtimeProcNetworks[key]
}

// ReapRuntimeNetworks 清理非 running 运行时（终态/已删除/已过期）遗留的网络监听与端口，并清理宿主孤儿网络对象
// （崩溃残留 veth/nft；best effort 兜底）：
//   - 仅当引擎实现 RuntimeNetwork 时生效；逐个查询 user_runtime 状态，缺失或非 running → ReleaseRuntimeNetwork
//     （释放时对已知规划 best-effort teardown 宿主 veth/nft）；
//   - 引擎实现 RuntimeNetworkOrphanCleaner 时，再按本实例 NameTag 锚定前缀扫描并删除孤儿 veth/nft（保留活动规划）；
//   - 返回释放的会话网络数量；失败不阻塞其它并记录日志（孤儿清理失败合并到 error 供 cmd 告警/重试）。
//
// cmd 后台 reaper（20s）与 ReapRuntimeBridges 一起周期调用；启动时也会直接调用引擎的 CleanupOrphanNetworks。
func (s *Service) ReapRuntimeNetworks(ctx context.Context) (int, error) {
	if s == nil {
		return 0, nil
	}
	eng := s.runtimeEngine()
	rn, ok := eng.(RuntimeNetwork)
	if !ok {
		return 0, nil
	}
	lister, ok := eng.(RuntimeNetworkLister)
	if !ok {
		return 0, nil
	}
	ids := lister.ListRuntimeNetworkIDs()
	released := 0
	var firstErr error
	for _, id := range ids {
		if id == uuid.Nil || runtimeProcNetworkHeld(id) {
			continue
		}
		var state RuntimeState
		var found bool
		err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
			row, e := getRuntimeRow(ctx, tx, id, false)
			if e != nil {
				return e
			}
			if row != nil {
				state = row.State
				found = true
			}
			return nil
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// 仅 running 保留会话网络；缺失/终态/resetting/creating 等一律释放（下一执行会按需重建）。
		if found && state == RuntimeStateRunning {
			continue
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		rerr := rn.ReleaseRuntimeNetwork(rctx, id)
		cancel()
		if rerr != nil {
			if firstErr == nil {
				firstErr = rerr
			}
			if s.d.Logger != nil {
				s.d.Logger.Error("Reap 会话网络接入失败（下次重试）", "runtime_id", id, "error", rerr)
			}
			continue
		}
		released++
		if s.d.Logger != nil {
			s.d.Logger.Info("Reap 已释放遗留会话网络接入", "runtime_id", id, "state", string(state))
		}
	}
	// 孤儿网络对象清理（崩溃残留的宿主 veth / nft 表；task-20 安全复核）：即使当前没有持有网络也要扫描，
	// 例如进程在 SetupHostNetwork 后、teardown 前崩溃留下的 zeokeel-hXXXX / inet zeokeel_XXXX。
	// 仅清理本实例 NameTag 锚定前缀；引擎自动排除仍持有的活动规划对象，避免误删执行中的沙箱网络。
	// 无权限/缺工具（ip/nft）时错误记入返回（cmd Reaper 告警并下轮重试），不阻断释放流程。
	if cleaner, ok := eng.(RuntimeNetworkOrphanCleaner); ok {
		octx, ocancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		orch, oerr := cleaner.CleanupOrphanNetworks(octx)
		ocancel()
		if oerr != nil {
			if firstErr == nil {
				firstErr = oerr
			}
			if s.d.Logger != nil {
				s.d.Logger.Warn("Reap 清理孤儿网络对象失败（下轮重试；不影响会话释放）", "error", oerr)
			}
		}
		if !orch.Empty() {
			if s.d.Logger != nil {
				s.d.Logger.Info("Reap 已清理孤儿网络对象（崩溃残留 veth/nft）", "veths", orch.Veths, "nftTables", orch.NFTTables)
			}
		}
	}
	return released, firstErr
}

// 编译期断言：RuntimeNetworkEndpoint 持有 sandbox.NetPlan（保持平台/沙箱两侧对规划字段的一致理解）。
var _ = sandbox.NetPlan{}
