package platform

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

//
// ---- Stop / Reset / Expire（单运行时） ----
//

// StopRuntime 停止运行时（内部 API；能力 platform.runtime.stop 在其外层包 mutate/幂等/审计）：
// 取消在途执行（杀进程组）、删除会话级 upper（保留 workspace）、释放 host_uid、写 stop 事件。
func (s *Service) StopRuntime(ctx context.Context, runtimeID uuid.UUID, actor *uuid.UUID) (*UserRuntime, error) {
	eng, _, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	var out *UserRuntime
	err = s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		out, e = s.stopRuntimeTx(ctx, tx, eng, runtimeID, actor)
		return e
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stopRuntimeTx 在事务内停止运行时。活跃状态：取消在途执行、清理 upper、state → stopped、写 stop 事件；
// 终态（stopped/absent/failed）幂等返回当前状态（不再改状态）。
func (s *Service) stopRuntimeTx(ctx context.Context, tx pgx.Tx, eng RuntimeEngine, runtimeID uuid.UUID, actor *uuid.UUID) (*UserRuntime, error) {
	row, err := getRuntimeRow(ctx, tx, runtimeID, true)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, notFound("运行时")
	}
	if row.State.terminal() {
		return row, nil
	}
	now := s.d.Now()
	// 先取消在途执行（sandbox ctx 取消 → 杀进程组），停止绑定到该运行时的任务出网代理（释放端口并强制 flush），
	// 再删除会话目录（DestroySession 会等待 sandbox 的会话锁）。
	cancelRuntimeExecs(row.ID)
	if err := s.stopRuntimeTaskResourcesTx(ctx, tx, eng, row.ID); err != nil {
		return nil, err
	}
	if err := eng.DestroySession(ctx, row.UserID.String(), row.ID.String()); err != nil {
		return nil, mapRuntimeEngineError(err, "停止运行时：清理会话目录失败")
	}
	if err := runtimeUpdateStateTx(ctx, tx, row.ID, row.State, RuntimeStateStopped, now); err != nil {
		return nil, err
	}
	// stop 也算一次活跃，刷新 last_active_at，避免长期不用的 workspace 在 just-stopped 后被 GC 判为久未活跃。
	if _, err := tx.Exec(ctx, `UPDATE platform.user_runtime SET last_active_at = GREATEST(last_active_at, $2), updated_at = GREATEST(updated_at, $2) WHERE id = $1`, row.ID, now); err != nil {
		return nil, fmt.Errorf("刷新运行时活跃时间: %w", err)
	}
	if err := runtimeInsertEventTx(ctx, tx, row.ID, row.UserID, now, RuntimeEventStop, actor, map[string]any{"prevState": string(row.State)}); err != nil {
		return nil, err
	}
	row.State = RuntimeStateStopped
	row.UpdatedAt = now
	return row, nil
}

// ResetRuntime 重置运行时（内部 API；能力 platform.runtime.reset 在其外层包 mutate/幂等/审计）：
// 复用同一行：先 stopped 释放旧 uid → 分配新 uid（尽量不等于旧 uid）→ 清理旧 upper → 准备新目录（workspace 保留并改属主）
// → running；事件 reset + start。若失败可能回滚 DB（文件系统部分清理由重试/GC 收敛）。
func (s *Service) ResetRuntime(ctx context.Context, runtimeID uuid.UUID, actor *uuid.UUID) (*UserRuntime, error) {
	eng, settings, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	var out *UserRuntime
	err = s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		out, e = s.resetRuntimeTx(ctx, tx, eng, settings, runtimeID, actor)
		return e
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// resetRuntimeTx 在事务内重置运行时（见 ResetRuntime 注释）。workspace 保留：DestroySession 只删 sessions/<runtime>；
// 新会话 host_uid 由 sandbox.Prepare 把 workspace 属主切到新 uid（20.2.2 workspace 属主策略）。
func (s *Service) resetRuntimeTx(ctx context.Context, tx pgx.Tx, eng RuntimeEngine, settings RuntimeSettings, runtimeID uuid.UUID, actor *uuid.UUID) (*UserRuntime, error) {
	row, err := getRuntimeRow(ctx, tx, runtimeID, true)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, notFound("运行时")
	}
	now := s.d.Now()
	ttl := settings.SessionTTL
	if ttl <= 0 {
		ttl = RuntimeSessionTTL
	}
	expires := now.Add(ttl)
	prevState := row.State
	oldUID := uint32(row.HostUID)
	// 1) 先释放旧 uid：active 行先置 stopped（20.2.4：重置复用同一行前必须先把旧状态改为 stopped/failed 再占用新 uid）。
	from := prevState
	if row.State.active() {
		if err := runtimeUpdateStateTx(ctx, tx, row.ID, row.State, RuntimeStateStopped, now); err != nil {
			return nil, err
		}
		from = RuntimeStateStopped
	}
	// 2) uid 用本人固定 uid（ADR-315；重置只换改动层，不换身份）。
	uid, err := runtimeUserUIDTx(ctx, tx, settings, row.UserID, now)
	if err != nil {
		return nil, err
	}
	// 3) 新路径：runtime_id 不变（upper 目录路径不变，先删后建）；基础镜像取当前设置/自动发现（缺失时沿用旧值）。
	base := settings.BaseImage
	if base == "" {
		if b, berr := resolveRuntimeBaseImage(settings, ""); berr == nil {
			base = b
		} else {
			base = row.BaseImage
		}
	}
	paths, err := runtimePaths(settings, row.UserID.String(), row.ID.String(), base)
	if err != nil {
		return nil, err
	}
	limits := runtimeLimitsFromRow(row)
	// 资源限额（ADR-462）：重置即新会话，按当前生效值（含会话临时空间）重建；读取失败沿用运行时行上的值。
	if eff, lerr := s.RuntimeLimitsFor(ctx, row.UserID); lerr == nil {
		eff.PidsLimit = limits.PidsLimit
		limits = eff
	} else {
		s.logRuntimeWarn("读取资源限额失败，重置沿用原限额", "runtime_id", row.ID.String(), "err", lerr)
	}
	var owner *uuid.UUID
	if settings.OwnerInstance != uuid.Nil {
		o := settings.OwnerInstance
		owner = &o
	}
	// 4) 取消在途执行、停止绑定到该运行时的任务出网代理（释放端口并强制 flush），并清理旧会话目录（workspace 保留）。
	cancelRuntimeExecs(row.ID)
	if err := s.stopRuntimeTaskResourcesTx(ctx, tx, eng, row.ID); err != nil {
		return nil, err
	}
	if err := eng.DestroySession(ctx, row.UserID.String(), row.ID.String()); err != nil {
		return nil, mapRuntimeEngineError(err, "重置运行时：清理旧会话目录失败")
	}
	// 5) 写回新 uid/路径/时间并置 resetting，写 reset 事件。
	if err := runtimeUpdateResetTx(ctx, tx, row, from, RuntimeStateResetting, uid, paths, base, limits, owner, now, expires); err != nil {
		return nil, err
	}
	detail := map[string]any{"prevState": string(prevState), "oldHostUid": oldUID, "newHostUid": uid, "baseImage": base}
	if err := runtimeInsertEventTx(ctx, tx, row.ID, row.UserID, now, RuntimeEventReset, actor, detail); err != nil {
		return nil, err
	}
	// 6) 准备新目录（upper 重建；workspace 保留并切属主到新 uid）。
	sess := sandbox.Session{
		UserID: row.UserID.String(), RuntimeID: row.ID.String(), BaseImage: base,
		HostUID: uid, HostGID: uid, Limits: limits,
	}
	if _, err := eng.Prepare(ctx, sess); err != nil {
		return nil, mapRuntimeEngineError(err, "重置运行时：准备新会话目录失败")
	}
	// 7) 置 running 并写 start 事件。
	if err := runtimeUpdateStateTx(ctx, tx, row.ID, RuntimeStateResetting, RuntimeStateRunning, now); err != nil {
		return nil, err
	}
	if err := runtimeInsertEventTx(ctx, tx, row.ID, row.UserID, now, RuntimeEventStart, actor, map[string]any{"hostUid": uid, "reset": true}); err != nil {
		return nil, err
	}
	row.State = RuntimeStateRunning
	row.RootfsDir, row.UpperDir, row.WorkspaceDir = paths.RootfsDir, paths.UpperDir, paths.WorkspaceDir
	row.HostUID, row.HostGID, row.BaseImage = int(uid), int(uid), base
	row.LastActiveAt, row.SessionStartedAt, row.ExpiresAt, row.UpdatedAt = now, now, expires, now
	if owner != nil {
		row.OwnerInstance = owner
	}
	return row, nil
}

// expireRuntimeTx 回收单个活跃运行时：取消在途执行、释放网络/代理/桥、删除会话 upper（保留 workspace）、state → stopped、
// 写 expire 事件（detail.reason）。reason：ttl（到期）、idle（空闲）、superseded（同用户有更近的空闲运行时）、
// conversation_deleted（对话已删除）；stale（creating/resetting 僵死）→ failed + fail 事件。
func (s *Service) expireRuntimeTx(ctx context.Context, tx pgx.Tx, eng RuntimeEngine, row *UserRuntime, actor *uuid.UUID, reason string) error {
	now := s.d.Now()
	cancelRuntimeExecs(row.ID)
	if err := s.stopRuntimeTaskResourcesTx(ctx, tx, eng, row.ID); err != nil {
		return err
	}
	if err := eng.DestroySession(ctx, row.UserID.String(), row.ID.String()); err != nil {
		return mapRuntimeEngineError(err, "过期回收运行时：清理会话目录失败")
	}
	if reason == "stale" {
		if err := runtimeUpdateStateTx(ctx, tx, row.ID, row.State, RuntimeStateFailed, now); err != nil {
			return err
		}
		return runtimeInsertEventTx(ctx, tx, row.ID, row.UserID, now, RuntimeEventFail, actor,
			map[string]any{"prevState": string(row.State), "reason": "stale", "staleAfter": runtimeStaleActive.String()})
	}
	if err := runtimeUpdateStateTx(ctx, tx, row.ID, row.State, RuntimeStateStopped, now); err != nil {
		return err
	}
	detail := map[string]any{"prevState": string(row.State), "reason": reason}
	if reason == RuntimeReleaseTTL {
		detail["expiredAt"] = row.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return runtimeInsertEventTx(ctx, tx, row.ID, row.UserID, now, RuntimeEventExpire, actor, detail)
}

// stopRuntimeTaskResourcesTx 停止/清理绑定到该运行时的任务资源（stop/reset/expire 时调用）：
//   - 会话网络接入：ReleaseRuntimeNetwork（停止双端口监听/flush/释放 /30+端口，task-20）；引擎未实现 RuntimeNetwork 时跳过；
//   - 出网代理：StopTaskProxy（释放监听端口并强制 flush，20.2.6）；引擎未实现 RuntimeEgress 时跳过；
//   - zeokeel-call 桥：ReleaseTask（RemoveTask + 删 socket，20.3.11）；未注入 RuntimeBridge 时跳过；
//   - 任务通过 ExecRuntime 的 TaskID 绑定（agent_task.user_runtime_id）。
//
// 运行时停止/重建/过期后其任务不应继续经旧代理出网，也不应保留可调能力的桥。清理为 best effort：
// 出网 flush 失败/桥清理失败只记录日志并继续（端口已释放、socket 由 ReapRuntimeBridges 兜底），
// 避免「出网 DB 暂态失败 = 运行时停不下来」。
func (s *Service) stopRuntimeTaskResourcesTx(ctx context.Context, tx pgx.Tx, eng RuntimeEngine, runtimeID uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT id FROM platform.agent_task WHERE user_runtime_id = $1 ORDER BY id`, runtimeID)
	if err != nil {
		return fmt.Errorf("读取运行时绑定的任务: %w", err)
	}
	var taskIDs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		taskIDs = append(taskIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// 会话级网络接入（task-20）：停止双端口监听、flush 聚合并释放 /30 与端口（在任务出网代理停止前执行；
	// 释放失败只记日志，由 ReapRuntimeNetworks/GC 兜底，避免"网络清理失败 = 运行时停不下来"）。
	if rn, ok := eng.(RuntimeNetwork); ok {
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if err := rn.ReleaseRuntimeNetwork(rctx, runtimeID); err != nil && s.d.Logger != nil {
			s.d.Logger.Error("释放会话网络接入（监听/端口/规划）失败（后台回收将重试）", "runtime_id", runtimeID, "error", err)
		}
		rcancel()
	}
	eg, hasEgress := eng.(RuntimeEgress)
	bridge := s.runtimeBridge()
	for _, id := range taskIDs {
		if hasEgress {
			if err := eg.StopTaskProxy(ctx, id); err != nil {
				if s.d.Logger != nil {
					s.d.Logger.Error("停止任务出网代理并 flush 失败", "task_id", id, "runtime_id", runtimeID, "error", err)
				}
			}
		}
		if bridge != nil {
			if err := bridge.ReleaseTask(ctx, id); err != nil && s.d.Logger != nil {
				s.d.Logger.Error("释放任务调用桥失败（后台回收将重试）", "task_id", id, "runtime_id", runtimeID, "error", err)
			}
		}
	}
	return nil
}

// mapRuntimeEngineError 把引擎/沙箱错误映射为对外错误（不暴露内部细节）：不支持/不满足前置 → unavailable；
// 其余 → internal（cause 不对外暴露，仅保留中文说明）。
func mapRuntimeEngineError(err error, msg string) *contract.Error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sandbox.ErrUnsupported) {
		e := runtimeUnavailable(fmt.Sprintf("%s：%v", msg, err), "运行 `zeokeel runtime doctor` 检查环境前置（userns/overlay/pivot_root/cgroup/rootfs）")
		return e
	}
	return contract.Wrap(contract.CodeInternal, err, msg)
}
