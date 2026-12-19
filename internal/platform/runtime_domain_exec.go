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
	"github.com/zeokeel/zeokeel/internal/store"
)

//
// ---- 执行：ExecRuntime ----
//

// 在途执行取消表：stop/reset/expire 时取消对应运行时的在途 Exec（sandbox 侧 ctx 取消会杀整个进程组，20.3.12）。
// 仅进程内有效（单实例归属由 owner_instance 标识；多实例下跨实例 stop 依赖 TTL/GC，见报告）。
var (
	runtimeExecMu sync.Mutex
	// bounded: 按进行中的沙箱命令一项，命令结束时删除。
	runtimeExecCancels = map[uuid.UUID]map[uint64]context.CancelFunc{}
	runtimeExecSeq     uint64
)

func trackRuntimeExec(runtimeID uuid.UUID, cancel context.CancelFunc) uint64 {
	runtimeExecMu.Lock()
	defer runtimeExecMu.Unlock()
	runtimeExecSeq++
	token := runtimeExecSeq
	m := runtimeExecCancels[runtimeID]
	if m == nil {
		m = map[uint64]context.CancelFunc{}
		runtimeExecCancels[runtimeID] = m
	}
	m[token] = cancel
	return token
}

func untrackRuntimeExec(runtimeID uuid.UUID, token uint64) {
	runtimeExecMu.Lock()
	defer runtimeExecMu.Unlock()
	if m := runtimeExecCancels[runtimeID]; m != nil {
		delete(m, token)
		if len(m) == 0 {
			delete(runtimeExecCancels, runtimeID)
		}
	}
}

// runtimeProcCancels 是长驻进程（命令型连接，ADR-414）的取消表：与 runtimeExecCancels 一同在 stop/reset/expire 时取消，
// 但不计入在途命令。
// bounded: 按进行中的长驻进程一项，进程结束时删除。
var runtimeProcCancels = map[uuid.UUID]map[uint64]context.CancelFunc{}

func trackRuntimeProc(runtimeID uuid.UUID, cancel context.CancelFunc) uint64 {
	runtimeExecMu.Lock()
	defer runtimeExecMu.Unlock()
	runtimeExecSeq++
	token := runtimeExecSeq
	m := runtimeProcCancels[runtimeID]
	if m == nil {
		m = map[uint64]context.CancelFunc{}
		runtimeProcCancels[runtimeID] = m
	}
	m[token] = cancel
	return token
}

func untrackRuntimeProc(runtimeID uuid.UUID, token uint64) {
	runtimeExecMu.Lock()
	defer runtimeExecMu.Unlock()
	if m := runtimeProcCancels[runtimeID]; m != nil {
		delete(m, token)
		if len(m) == 0 {
			delete(runtimeProcCancels, runtimeID)
		}
	}
}

// cancelRuntimeExecs 取消指定运行时的全部在途执行与长驻进程（stop/reset/expire 调用），返回取消数量。
func cancelRuntimeExecs(runtimeID uuid.UUID) int {
	runtimeExecMu.Lock()
	m := runtimeExecCancels[runtimeID]
	delete(runtimeExecCancels, runtimeID)
	cancels := make([]context.CancelFunc, 0, len(m))
	for _, c := range m {
		cancels = append(cancels, c)
	}
	for _, c := range runtimeProcCancels[runtimeID] {
		cancels = append(cancels, c)
	}
	delete(runtimeProcCancels, runtimeID)
	runtimeExecMu.Unlock()
	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// ExecRuntime 在会话级运行时内执行命令并落库（20.2.2 执行链、20.3.12 执行结果、16.7 审计）：
//   - 给出 RuntimeID：必须是 running 且未过期，属于 UserID；给出 SessionID：先 EnsureRuntime（复用/重置）；
//   - 校验（可选）TaskID：任务存在、属于该用户、未终态；
//   - 调用引擎执行（ctx 取消/stop 取消会杀整个进程组）；结果写 sandbox_exec_result、审计 platform.runtime.exec
//     （含 task/user/runtime/命令摘要/退出码/耗时/截断输出；不记录环境变量），并刷新 last_active_at；
//   - 超时（TimedOut）与取消（Canceled）仍落库结果；超时返回 result,nil（结果已记录）；取消返回 result + context.Canceled 错误。
func (s *Service) ExecRuntime(ctx context.Context, in RuntimeExecInput) (*RuntimeExecResult, error) {
	if in.UserID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "userId 必填")
	}
	if len(in.Command) == 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "command 不能为空")
	}
	if in.RuntimeID == nil && in.SessionID == nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "runtimeId 或 sessionId 至少给出一个")
	}
	// 参数错误不计入命令耗时指标；其余（含运行时不可用、命令失败）都计（zeokeel_sandbox_exec_duration_seconds，第 15.7 节）。
	start := time.Now()
	res, err := s.execRuntime(ctx, in)
	d := time.Since(start)
	if res != nil && err == nil && res.DurationMS > 0 {
		d = time.Duration(res.DurationMS) * time.Millisecond
	}
	s.metrics().SandboxExec(sandboxExecOutcome(res, err), d)
	return res, err
}

func (s *Service) execRuntime(ctx context.Context, in RuntimeExecInput) (*RuntimeExecResult, error) {
	eng, settings, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	var rt *UserRuntime
	if in.RuntimeID != nil {
		if err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
			var e error
			rt, e = getRuntimeRow(ctx, tx, *in.RuntimeID, false)
			return e
		}); err != nil {
			return nil, err
		}
		if rt == nil {
			return nil, notFound("运行时")
		}
		if rt.UserID != in.UserID {
			return nil, contract.Errorf(contract.CodeForbidden, "运行时不属于该用户")
		}
		if rt.State == RuntimeStateRunning && !rt.ExpiresAt.After(now) {
			// 过期：按 TTL 清理（停止并删除 upper，保留 workspace），再报冲突要求重建。
			_ = s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
				row, e := getRuntimeRow(ctx, tx, rt.ID, true)
				if e != nil || row == nil {
					return e
				}
				if !row.State.active() {
					return nil
				}
				return s.expireRuntimeTx(ctx, tx, eng, row, nil, "ttl")
			})
			return nil, contract.Errorf(contract.CodeConflict, "运行时已过期（TTL %s），已回收；请重置或重建会话运行时", settings.SessionTTL)
		}
		if rt.State == RuntimeStateRunning {
			// 升级前按会话分配 uid 的存量运行时：先迁移到本人固定 uid（ADR-318），避免工作区属主来回切换。
			fixed, uerr := s.runtimeUserUIDRead(ctx, rt.UserID)
			if uerr != nil {
				return nil, uerr
			}
			if fixed != rt.HostUID {
				rt, err = s.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: in.UserID, SessionID: rt.SessionID, Actor: in.Actor})
				if err != nil {
					return nil, err
				}
			}
		}
	} else {
		rt, err = s.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: in.UserID, SessionID: *in.SessionID, Actor: in.Actor})
		if err != nil {
			return nil, err
		}
	}
	if rt.State != RuntimeStateRunning {
		return nil, contract.Errorf(contract.CodeConflict, "运行时状态为 %s，不能执行命令（请先 ensure/reset）", rt.State)
	}
	// 资源限额（ADR-462）：每次执行前重新计算生效值，管理员调整后已在运行的会话下一条命令即用新值；变化时回写运行时行。
	limits, err := s.applyRuntimeLimits(ctx, rt)
	if err != nil {
		return nil, err
	}
	// 可选任务绑定校验：任务存在、属于该用户、未终态；若已绑定其它运行时则拒绝（一个任务只在一个会话运行时内执行）。
	// 同时读取 allowedCaps/origin 供 zeokeel-call 桥使用（桥权限=任务卡 allowedCaps；Handler 侧还会二次校验）。
	var taskAllowedCaps []string
	var taskOrigin string
	if in.TaskID != nil {
		var taskUser uuid.UUID
		var taskState string
		var taskRuntime *uuid.UUID
		var capsRaw []byte
		err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
			e := tx.QueryRow(ctx, `SELECT user_id, state, user_runtime_id, allowed_caps, origin FROM platform.agent_task WHERE id = $1`, *in.TaskID).Scan(&taskUser, &taskState, &taskRuntime, &capsRaw, &taskOrigin)
			if errors.Is(e, pgx.ErrNoRows) {
				return notFound("任务")
			}
			return e
		})
		if err != nil {
			return nil, err
		}
		if taskUser != in.UserID {
			return nil, contract.Errorf(contract.CodeForbidden, "任务不属于该用户")
		}
		if runtimeTerminalTaskStates[taskState] {
			// 终态：若该任务仍有遗留桥（如进程崩溃/异常路径），顺手清理（幂等）。
			s.releaseRuntimeBridge(ctx, *in.TaskID)
			return nil, contract.Errorf(contract.CodeConflict, "任务已处于终态 %s，不能再在沙箱内执行命令", taskState)
		}
		if taskRuntime != nil && *taskRuntime != rt.ID {
			return nil, contract.Errorf(contract.CodeConflict, "任务已绑定到其它运行时（%s），不能在本运行时执行", taskRuntime.String())
		}
		if len(capsRaw) > 0 {
			if uerr := json.Unmarshal(capsRaw, &taskAllowedCaps); uerr != nil {
				return nil, contract.Errorf(contract.CodeInternal, "解析任务 allowedCaps 失败：%v", uerr)
			}
		}
	}
	// 每运行时执行锁（评审 #4）：网络接入/桥准备/执行在同一把锁内，同会话并发任务排队而不是互拆网络与串账。
	// 长驻进程（命令型 MCP，ADR-414）不取这把锁：它用自己的一套网络接入，与同运行时的其它进程、普通命令并发。
	netKey := rt.ID
	if in.Process != nil {
		netKey = s.d.NewID()
		releaseNet := holdRuntimeProcNetwork(netKey)
		defer func() {
			s.releaseRuntimeNetwork(ctx, netKey)
			releaseNet()
		}()
	} else {
		unlockExec, lerr := sharedRuntimeExecLocks.lock(ctx, rt.ID)
		if lerr != nil {
			return nil, fmt.Errorf("等待同会话的上一条命令结束时被取消: %w", lerr)
		}
		defer unlockExec()
	}
	// 磁盘配额（ADR-188）：upper + workspace 已达 disk_mb 时拒绝新的执行（业务化提示：工作区已满，请清理文件）。
	if derr := s.checkRuntimeDiskBeforeExec(ctx, eng, rt); derr != nil {
		return nil, derr
	}
	// zeokeel-call 桥准备（20.3.11）：任务带 TaskID 且已注入 RuntimeBridge 时，执行前 AddTask + token；
	// 桥准备失败则不执行命令（不能在缺少能力桥的沙箱里跑脚本），错误按已知失败（unavailable）回灌。
	var bridge RuntimeBridge
	var bridgeMount *RuntimeBridgeMount
	if in.TaskID != nil {
		if br := s.runtimeBridge(); br != nil {
			bridge = br
			m, berr := br.EnsureTask(ctx, RuntimeBridgeTask{
				TaskID: *in.TaskID, HostUID: uint32(rt.HostUID), AllowedCaps: taskAllowedCaps, Origin: taskOrigin,
			})
			if berr != nil {
				return nil, mapRuntimeBridgeError(berr)
			}
			if m == nil {
				return nil, mapRuntimeBridgeError(errors.New("桥适配器未返回挂载信息"))
			}
			bridgeMount = m
		}
	}
	// 强制出网网络接入（C 项，task-20）：引擎支持 RuntimeNetwork 时，为会话分配/复用 NetPlan + 双端口监听；
	// 成功则请求携带 NetPlan（父进程建 veth/nft、init netlink 配 guest）且 HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>
	// （优先于全局 runtime.egress.proxy_url；调用方显式 Env 仍优先）；不可用/失败则回退环回代理模式（不阻断命令），
	// 回退原因写入执行结果与审计告警——此时不得声称强制重定向。
	var netEndpoint *RuntimeNetworkEndpoint
	var netWarn string
	if rn, ok := eng.(RuntimeNetwork); ok {
		if avail, reason := rn.NetworkAvailable(); avail {
			label := rt.ID.String() // 无 TaskID：以运行时 ID 作为聚合占位（EgressFlush 因任务不存在而忽略）
			if in.TaskID != nil {
				label = in.TaskID.String()
			}
			ep, nerr := rn.EnsureRuntimeNetwork(ctx, netKey, label)
			if nerr != nil {
				netWarn = "强制出网网络重定向不可用，已回退环回代理模式（未强制重定向）：" + truncateRuntimeText(nerr.Error(), 200)
			} else {
				netEndpoint = ep
			}
		} else {
			netWarn = "强制出网网络重定向不可用，已回退环回代理模式（未强制重定向）：" + truncateRuntimeText(reason, 200)
		}
	}
	// 出网访问计数（ADR-241）：同一运行时执行锁内于命令前后各读一次，差值即本次命令的出网次数。
	egressLabel := rt.ID.String()
	if in.TaskID != nil {
		egressLabel = in.TaskID.String()
	}
	egressCounter, _ := eng.(RuntimeEgressActivity)
	var egressBefore int64
	if egressCounter != nil {
		egressBefore = egressCounter.EgressActivity(egressLabel)
	}
	execID := s.d.NewID()
	execCtx, cancel := context.WithCancel(ctx)
	var token uint64
	if in.Process != nil {
		// 长驻进程：stop / reset / 回收时照样取消（杀进程组），但不计入在途命令（ADR-415）。
		token = trackRuntimeProc(rt.ID, cancel)
	} else {
		token = trackRuntimeExec(rt.ID, cancel)
	}
	proxyURL, proxyNoProxy := settings.EgressProxyURL, settings.EgressNoProxy
	if netEndpoint != nil && strings.TrimSpace(netEndpoint.ProxyURL) != "" {
		proxyURL = netEndpoint.ProxyURL
	}
	// 软件源（ADR-418）：按平台设置注入 npm / PyPI 源，覆盖镜像内默认值；读取失败记日志并用默认国内源，不阻断命令。
	mirrors, merr := s.RuntimeMirrors(ctx)
	if merr != nil {
		s.d.Logger.Warn("读取沙箱软件源设置失败，使用默认源", "err", merr)
	}
	env := injectRuntimeMirrorEnv(injectRuntimeProxyEnv(in.Env, proxyURL, proxyNoProxy), mirrors)
	req := sandbox.ExecRequest{
		Session: sandbox.Session{
			UserID: rt.UserID.String(), RuntimeID: rt.ID.String(), BaseImage: rt.BaseImage,
			HostUID: uint32(rt.HostUID), HostGID: uint32(rt.HostGID), Limits: limits,
		},
		Command: in.Command, Env: env, WorkDir: in.WorkDir, Timeout: in.Timeout, Hostname: in.Hostname,
	}
	if netEndpoint != nil && netEndpoint.Network != nil {
		nw := *netEndpoint.Network
		req.Network = &nw
	}
	if in.Process != nil {
		req.Stdin, req.StdoutTee, req.StderrTee = in.Process.Stdin, in.Process.Stdout, in.Process.Stderr
		req.Concurrent = true
	}
	if bridgeMount != nil && in.TaskID != nil {
		req.Bridge = bridgeMountOf(bridgeMount, in.TaskID.String())
	}
	// 连接器目录只读挂载（ADR-385）：只挂开放给本人的；读取失败不阻断命令（记日志，本次看不到连接器目录）。
	if in.Connectors {
		if mounts, merr := s.connectorMounts(ctx, rt.UserID); merr != nil {
			s.d.Logger.Warn("计算连接器挂载失败", "user", rt.UserID, "err", merr)
		} else {
			req.ReadOnlyMounts = mounts
		}
	}
	// 任务命令的完整输出落盘到工作区之外的暂存目录，结束后超过摘要的部分复制到工作区（ADR-297，runtime_full_output.go）。
	if in.TaskID != nil {
		req.OutputDir = runtimeExecOutputDir(settings, execID)
	}
	// 执行期间周期测量用量：超限立即终止本次命令（防止一次写入拖垮平台数据卷）。
	var diskFull *RuntimeDiskUsage
	var diskMu sync.Mutex
	stopWatch := s.watchRuntimeDisk(execCtx, eng, rt, runtimeDiskWatchInterval, func(u RuntimeDiskUsage) {
		diskMu.Lock()
		diskFull = &u
		diskMu.Unlock()
		cancel()
	})
	res, xerr := eng.Exec(execCtx, req)
	stopWatch()
	if in.Process != nil {
		untrackRuntimeProc(rt.ID, token)
	} else {
		untrackRuntimeExec(rt.ID, token)
	}
	cancel()
	sharedRuntimeDisk.drop(rt.ID) // 执行可能改变用量：下一次执行前重新测量
	diskMu.Lock()
	killedByDisk := diskFull
	diskMu.Unlock()
	// 桥生命周期：每次沙箱执行结束（成功/失败/取消/超时）立即 RemoveTask + 清理 socket；任务跨多次 bash 时
	// 下次执行再 AddTask（同一任务 token 可复用；终态由 Handler/Reap 兜底拒绝并清理）。
	var bridgeWarn string
	if bridge != nil && in.TaskID != nil {
		rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
		if rerr := bridge.ReleaseTask(rctx, *in.TaskID); rerr != nil {
			bridgeWarn = "任务调用桥清理失败（后台回收将重试）：" + truncateRuntimeText(rerr.Error(), 160)
		}
		rcancel()
	}
	var outTask uuid.UUID
	if in.TaskID != nil {
		outTask = *in.TaskID
	}
	stdoutFile, stderrFile, outWarn := s.collectRuntimeFullOutput(ctx, in.UserID, outTask, req.OutputDir, execID, res)
	if res == nil {
		if xerr == nil {
			return nil, contract.Errorf(contract.CodeInternal, "沙箱未返回执行结果")
		}
		return nil, mapRuntimeEngineError(xerr, "沙箱执行失败")
	}
	if bridgeWarn != "" {
		res.Warnings = append(res.Warnings, bridgeWarn)
	}
	if netWarn != "" {
		res.Warnings = append(res.Warnings, netWarn)
	}
	if killedByDisk != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("工作区已满（已用 %d MB / 上限 %d MB），本次命令已被终止；请清理文件后重试", killedByDisk.UsedMB(), killedByDisk.LimitMB))
	}
	if w := s.runtimeDiskENOSPCWarning(ctx, eng, rt, res); w != "" {
		res.Warnings = append(res.Warnings, w)
	}
	if outWarn != "" {
		res.Warnings = append(res.Warnings, outWarn)
	}
	out, perr := s.persistRuntimeExec(ctx, in, rt, execID, res)
	if perr != nil {
		return nil, perr
	}
	out.StdoutFile, out.StderrFile = stdoutFile, stderrFile
	if egressCounter != nil {
		if d := egressCounter.EgressActivity(egressLabel) - egressBefore; d > 0 {
			out.EgressRequests = d
		}
	}
	if killedByDisk != nil {
		return out, runtimeDiskFullError(*killedByDisk)
	}
	if res.Canceled || errors.Is(xerr, sandbox.ErrCanceled) {
		return out, fmt.Errorf("沙箱执行被取消: %w", context.Canceled)
	}
	if xerr != nil && !errors.Is(xerr, sandbox.ErrTimeout) {
		if errors.Is(xerr, sandbox.ErrUnsupported) {
			return out, runtimeUnavailable(fmt.Sprintf("沙箱运行时当前不可用：%v", xerr), "运行 `zeokeel runtime doctor` 检查环境前置")
		}
		return out, fmt.Errorf("沙箱执行异常（结果已记录）: %w", xerr)
	}
	return out, nil
}

// persistRuntimeExec 把一次执行结果写入 sandbox_exec_result、审计 platform.runtime.exec 并刷新 last_active_at。
func (s *Service) persistRuntimeExec(ctx context.Context, in RuntimeExecInput, rt *UserRuntime, execID uuid.UUID, res *sandbox.ExecResult) (*RuntimeExecResult, error) {
	now := s.d.Now()
	startedAt, endedAt := res.StartedAt, res.EndedAt
	if startedAt.IsZero() {
		startedAt = now
	}
	if endedAt.IsZero() {
		endedAt = now
	}
	var exitPtr *int
	if res.ExitCode >= 0 {
		ec := res.ExitCode
		exitPtr = &ec
	}
	cmdSummary := summarizeRuntimeCommand(in.Command)
	stdoutHead := string(res.StdoutHead)
	stdoutTail := string(res.StdoutTail)
	stderrHead := string(res.StderrHead)
	stderrTail := string(res.StderrTail)
	actor := in.Actor
	auditUser := in.UserID
	if actor != nil {
		auditUser = *actor
	}
	durationMS := res.Duration.Milliseconds()
	if res.Duration <= 0 && !endedAt.Before(startedAt) {
		durationMS = endedAt.Sub(startedAt).Milliseconds()
	}
	outcome := "ok"
	if res.TimedOut || res.Canceled {
		outcome = "error"
	}
	// 审计参数：命令摘要、退出码、耗时、截断输出（stdoutHead/stderrHead 各截断到 1024 字节）；绝不记录 Env。
	args := map[string]any{
		"runtimeId":   rt.ID.String(),
		"sessionId":   rt.SessionID.String(),
		"command":     cmdSummary,
		"exitCode":    res.ExitCode,
		"timedOut":    res.TimedOut,
		"canceled":    res.Canceled,
		"durationMs":  durationMS,
		"stdoutBytes": res.StdoutBytes,
		"stderrBytes": res.StderrBytes,
		"stdoutHead":  truncateRuntimeText(stdoutHead, runtimeAuditOutputMax),
		"stderrHead":  truncateRuntimeText(stderrHead, runtimeAuditOutputMax),
	}
	if in.TaskID != nil {
		args["taskId"] = in.TaskID.String()
	}
	if len(res.Warnings) > 0 {
		// 非致命告警（如强制出网网络接入回退环回模式、桥清理失败）随审计留存，供运维/审计追溯"是否真正强制重定向"。
		ws := make([]string, 0, len(res.Warnings))
		for _, w := range res.Warnings {
			ws = append(ws, truncateRuntimeText(w, 300))
		}
		args["warnings"] = ws
	}
	summary := map[string]any{"execId": execID.String(), "exitCode": res.ExitCode, "timedOut": res.TimedOut, "canceled": res.Canceled, "durationMs": durationMS}
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.sandbox_exec_result
(id, user_id, task_id, runtime_id, actor, command, exit_code, stdout_head, stdout_tail, app_key, stdout_file, stderr_head, started_at, ended_at, timed_out)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NULL,NULL,$10,$11,$12,$13)`,
			execID, in.UserID, in.TaskID, rt.ID, in.Actor, cmdSummary, exitPtr, stdoutHead, stdoutTail, stderrHead, startedAt, endedAt, res.TimedOut); err != nil {
			return fmt.Errorf("写 sandbox_exec_result: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.user_runtime SET last_active_at = GREATEST(last_active_at, $2), updated_at = $2 WHERE id = $1 AND state = 'running'`, rt.ID, now); err != nil {
			return fmt.Errorf("刷新运行时活跃时间: %w", err)
		}
		if in.TaskID != nil {
			// 任务 → 运行时绑定（20.3.4 user_runtime_id）；stop/reset/expire 据此停止该任务的出网代理端口。
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET user_runtime_id = $2, updated_at = $3 WHERE id = $1`, *in.TaskID, rt.ID, now); err != nil {
				return fmt.Errorf("绑定任务到运行时: %w", err)
			}
		}
		if err := s.appendRuntimeAuditTx(ctx, tx, auditUser, RuntimeExecCapability, outcome, args, summary, int(durationMS), nil); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &RuntimeExecResult{
		ExecID: execID, RuntimeID: rt.ID, ExitCode: res.ExitCode, TimedOut: res.TimedOut, Canceled: res.Canceled,
		DurationMS: durationMS, StdoutHead: stdoutHead, StdoutTail: stdoutTail, StderrHead: stderrHead, StderrTail: stderrTail,
		StdoutBytes: res.StdoutBytes, StderrBytes: res.StderrBytes, StartedAt: startedAt, EndedAt: endedAt,
		Warnings: append([]string(nil), res.Warnings...),
	}, nil
}

// appendRuntimeAuditTx 把运行时相关的平台审计（执行/测试）写入 platform.audit 哈希链（10.8.1）。
func (s *Service) appendRuntimeAuditTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, capabilityID, outcome string, args, summary any, durationMS int, trace *string) error {
	argsB, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("编码运行时审计参数: %w", err)
	}
	sumB, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("编码运行时审计摘要: %w", err)
	}
	clientID := runtimeAuditClientID
	channel := runtimeAuditChannel
	uid := userID
	d := durationMS
	if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
		ID: s.d.NewID(), At: s.d.Now(), UserID: &uid, ClientID: &clientID, Channel: &channel,
		CapabilityID: capabilityID, Outcome: outcome, Args: argsB, ResultSummary: sumB, TraceID: trace, DurationMS: &d,
	}); err != nil {
		return fmt.Errorf("写运行时审计: %w", err)
	}
	return nil
}
