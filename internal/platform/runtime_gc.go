package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 运行时回收：TTL 过期清理（ExpireRuntimes）与 GC（RuntimeGC；platform.runtime.gc 与 `zeokeel runtime gc`）。
//
// 回收策略（与 20.2.2、15.2 对齐并在报告中说明）：
//   - 会话级 upper（sessions/<runtime>/）：随 stop/reset/expire 删除；GC 对残留的终态/过期运行时再做一次幂等清理；
//     任何情况下都不触碰用户级 workspace，除非满足下面的保留期条件；
//   - 用户级 workspace（用户长期数据）：默认永不自动删除（runtime.workspace_retention_days 默认 0）。
//     仅当部署显式配置 >0、该用户无活跃运行时且 last_active_at 早于 workspace 保留期 cutoff 时，才由 GC 删除；
//     删除同事务写 platform.audit（capability_id=platform.runtime.workspace_purge）与一条 system 站内通知（审计 B3/ADR-171）。
//   - sandbox_egress：first_at 早于保留期的行由 GC 删除（20.2.6：保留 180 天，分区维护另由 15.10 负责）；
//   - 过期/僵死：活跃运行时 expires_at <= now → stopped + expire 事件（删除 upper、保留 workspace、释放 uid）；
//     creating/resetting 超过 runtimeStaleActive 未完成 → failed + fail 事件（孤儿清理）；
//   - dryRun：不修改 DB 与文件系统，只统计「将删除」的目录/字节数与将清理的出网行数；
//   - 多实例：owner_instance 记录归属；本批 GC 按 TTL/僵死阈值回收（过期行无论归属均可回收），
//     跨实例立即停止/重置由 owner 实例处理（共享文件系统的锁与信号下一批完善）。

// runtimeActiveRowsTx 读取活跃状态运行时（可选 FOR UPDATE）。
func (s *Service) runtimeActiveRowsTx(ctx context.Context, tx pgx.Tx, forUpdate bool) ([]*UserRuntime, error) {
	q := `SELECT ` + runtimeSelectCols + ` FROM platform.user_runtime WHERE state IN ('creating','running','resetting') ORDER BY last_active_at ASC, id ASC`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("读取活跃运行时: %w", err)
	}
	defer rows.Close()
	var out []*UserRuntime
	for rows.Next() {
		rt, e := scanRuntimeRow(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, rt)
	}
	return out, rows.Err()
}

// runtimeAllRowsTx 读取全部运行时（GC 计划；真实模式加行锁避免与 ensure/stop 并发交错）。
func (s *Service) runtimeAllRowsTx(ctx context.Context, tx pgx.Tx, forUpdate bool) ([]*UserRuntime, error) {
	q := `SELECT ` + runtimeSelectCols + ` FROM platform.user_runtime ORDER BY user_id, session_started_at, id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("读取运行时列表: %w", err)
	}
	defer rows.Close()
	var out []*UserRuntime
	for rows.Next() {
		rt, e := scanRuntimeRow(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, rt)
	}
	return out, rows.Err()
}

// runtimeExpireReason 返回活跃运行时是否应被回收及原因："ttl"（到期）或 "stale"（creating/resetting 僵死）。
func runtimeExpireReason(row *UserRuntime, now time.Time) (string, bool) {
	stale := (row.State == RuntimeStateCreating || row.State == RuntimeStateResetting) && now.Sub(row.UpdatedAt) >= runtimeStaleActive
	expired := !row.ExpiresAt.After(now)
	switch {
	case expired:
		return "ttl", true
	case stale:
		return "stale", true
	default:
		return "", false
	}
}

// ExpireRuntimes 按 TTL/僵死阈值清理过期运行时（内部维护 API；`zeokeel runtime gc` 的 GC 也内联相同逻辑）：
// 活跃且过期 → stopped + expire 事件；creating/resetting 僵死 → failed + fail 事件；两者都删除会话 upper（保留 workspace）。
// 引擎未注入时返回 unavailable；Enabled=false（显式禁用/自检失败）时仍允许回收遗留运行时（清理不依赖启用状态）。
func (s *Service) ExpireRuntimes(ctx context.Context) (int, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return 0, runtimeUnavailable("用户隔离运行时未启用（未注入运行时引擎）", "设置 runtime.enabled=true 并重启后重试")
	}
	n := 0
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := s.runtimeActiveRowsTx(ctx, tx, true)
		if err != nil {
			return err
		}
		now := s.d.Now()
		for _, row := range rows {
			reason, ok := runtimeExpireReason(row, now)
			if !ok {
				continue
			}
			if err := s.expireRuntimeTx(ctx, tx, eng, row, nil, reason); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// RuntimeGC 回收过期/已停止运行时的会话 upper 与超过保留期的 workspace，并清理过期出网记录（15.2、20.2.6）。
// dryRun=true 只统计不删除、不改 DB。引擎未注入时返回 unavailable。
func (s *Service) RuntimeGC(ctx context.Context, dryRun bool) (*RuntimeGCResult, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, runtimeUnavailable("用户隔离运行时未启用（未注入运行时引擎）", "设置 runtime.enabled=true 并重启后重试")
	}
	settings := eng.Settings().Normalize()
	var res *RuntimeGCResult
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		res, e = s.runtimeGCTx(ctx, tx, eng, settings, dryRun)
		return e
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// runtimeGCTx 在事务内执行 GC 计划（见文件头策略）。真实模式持有运行时行锁与出网删除；dryRun 不写任何数据。
func (s *Service) runtimeGCTx(ctx context.Context, tx pgx.Tx, eng RuntimeEngine, settings RuntimeSettings, dryRun bool) (*RuntimeGCResult, error) {
	now := s.d.Now()
	res := &RuntimeGCResult{Paths: []string{}}
	rows, err := s.runtimeAllRowsTx(ctx, tx, !dryRun)
	if err != nil {
		return nil, err
	}
	retentionDays := settings.EgressRetentionDays
	if retentionDays <= 0 {
		retentionDays = DefaultRuntimeSettings().EgressRetentionDays
	}
	retention := time.Duration(retentionDays) * 24 * time.Hour

	type userState struct {
		active    int
		last      time.Time
		workspace string
	}
	users := map[uuid.UUID]*userState{}
	addPath := func(path string, size int64) {
		res.Paths = append(res.Paths, path)
		res.Deleted++
		res.FreedBytes += size
	}

	for _, row := range rows {
		us := users[row.UserID]
		if us == nil {
			us = &userState{workspace: row.WorkspaceDir}
			users[row.UserID] = us
		}
		if row.State.active() {
			us.active++
		}
		if row.LastActiveAt.After(us.last) {
			us.last = row.LastActiveAt
		}
		if us.workspace == "" {
			us.workspace = row.WorkspaceDir
		}
		sessionDir := runtimeSessionDir(row)
		if row.State.active() {
			reason, needExpire := runtimeExpireReason(row, now)
			if !needExpire {
				continue
			}
			us.active-- // 本次 GC 将停止/失败该运行时，不再计入活跃
			size, exists, uerr := eng.PathUsage(ctx, sessionDir)
			if uerr != nil {
				return nil, mapRuntimeEngineError(uerr, "GC：统计会话目录占用失败")
			}
			if dryRun {
				if exists {
					addPath(sessionDir, size)
				}
				continue
			}
			if err := s.expireRuntimeTx(ctx, tx, eng, row, nil, reason); err != nil {
				return nil, err
			}
			if exists {
				addPath(sessionDir, size)
			}
			continue
		}
		// 终态（stopped/failed/absent）：幂等清理残留的会话级 upper 目录（stop/expire 通常已删除），
		// 并释放该运行时可能遗留的会话网络监听/端口/nft 相关资源（task-20；run 期 stop 通常已释放，此处兜底）。
		if !dryRun {
			s.releaseRuntimeNetwork(ctx, row.ID)
		}
		size, exists, uerr := eng.PathUsage(ctx, sessionDir)
		if uerr != nil {
			return nil, mapRuntimeEngineError(uerr, "GC：统计会话目录占用失败")
		}
		if !exists {
			continue
		}
		if dryRun {
			addPath(sessionDir, size)
			continue
		}
		if err := eng.DestroySession(ctx, row.UserID.String(), row.ID.String()); err != nil {
			return nil, mapRuntimeEngineError(err, "GC：清理会话目录失败")
		}
		addPath(sessionDir, size)
	}

	// 用户级 workspace（用户长期数据）：默认 0 = 永不自动删除；仅显式配置 >0 才按独立保留期回收。
	// 与 egress.retention_days 语义解耦（审计 B3：不得用出网合规保留期去 rm -rf 用户数据）。
	if wsDays := settings.WorkspaceRetentionDays; wsDays > 0 {
		wsCutoff := now.Add(-time.Duration(wsDays) * 24 * time.Hour)
		userIDs := make([]uuid.UUID, 0, len(users))
		for uid := range users {
			userIDs = append(userIDs, uid)
		}
		sort.Slice(userIDs, func(i, j int) bool { return userIDs[i].String() < userIDs[j].String() })
		for _, uid := range userIDs {
			us := users[uid]
			if us.active > 0 || us.workspace == "" || !us.last.Before(wsCutoff) {
				continue
			}
			size, exists, uerr := eng.PathUsage(ctx, us.workspace)
			if uerr != nil {
				return nil, mapRuntimeEngineError(uerr, "GC：统计 workspace 占用失败")
			}
			if !exists {
				continue
			}
			if dryRun {
				addPath(us.workspace, size)
				continue
			}
			if err := eng.DestroyWorkspace(ctx, uid.String()); err != nil {
				return nil, mapRuntimeEngineError(err, "GC：清理 workspace 失败")
			}
			// 删除即不可恢复：同事务写审计与站内通知（用户可事后追溯）；通知失败不阻塞 GC？同事务保证“删了必有记录”。
			args, _ := json.Marshal(map[string]any{
				"userId": uid, "workspace": us.workspace, "retentionDays": wsDays, "lastActiveAt": us.last.UTC().Format(time.RFC3339Nano),
			})
			summary, _ := json.Marshal(map[string]any{"deleted": true, "workspace": us.workspace, "bytes": size, "retentionDays": wsDays})
			sys := contract.SystemUserID
			ch := string(contract.ChannelWorkflow)
			if _, aerr := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
				ID: s.d.NewID(), At: now, UserID: &sys, Channel: &ch, CapabilityID: "platform.runtime.workspace_purge", Outcome: auditOK,
				Args: args, ResultSummary: summary,
			}); aerr != nil {
				return nil, fmt.Errorf("写 workspace 清理审计: %w", aerr)
			}
			if _, nerr := tx.Exec(ctx, `INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, created_at, link)
VALUES ($1, $2, NULL, 'system', $3, $4, $5, '{"page":"assistant_files"}'::jsonb)`, s.d.NewID(), uid,
				"工作区已按保留策略清理", fmt.Sprintf("你的工作区长期未使用（超过 %d 天），已按平台保留策略清理；如有需要请联系管理员。", wsDays), now); nerr != nil {
				return nil, fmt.Errorf("写 workspace 清理通知: %w", nerr)
			}
			addPath(us.workspace, size)
		}
	}

	// sandbox_egress 保留期清理（20.2.6）。出网记录属于网络日志，至少保留 180 天（ADR-525）：配置更短时按 180 天。
	egressCutoff := now.Add(-max(retention, minEgressRetention))
	if dryRun {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.sandbox_egress WHERE first_at < $1`, egressCutoff).Scan(&res.EgressDeleted); err != nil {
			return nil, fmt.Errorf("GC：统计过期出网记录失败: %w", err)
		}
	} else {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.sandbox_egress WHERE first_at < $1`, egressCutoff)
		if err != nil {
			return nil, fmt.Errorf("GC：清理过期出网记录失败: %w", err)
		}
		res.EgressDeleted = tag.RowsAffected()
	}
	sort.Strings(res.Paths)
	return res, nil
}

// minEgressRetention 是出网记录的最短保留期（《网络安全法》第二十一条：网络日志留存不少于六个月，ADR-525）。
const minEgressRetention = 180 * 24 * time.Hour

// PurgeExpiredEgress 仅清理保留期外的 sandbox_egress 行（维护任务/测试使用；GC 已内联同样逻辑）。
func (s *Service) PurgeExpiredEgress(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, contract.Errorf(contract.CodeInvalidInput, "retentionDays 必须大于 0")
	}
	cutoff := s.d.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	var n int64
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		tag, e := tx.Exec(ctx, `DELETE FROM platform.sandbox_egress WHERE first_at < $1`, cutoff)
		if e != nil {
			return fmt.Errorf("清理过期出网记录: %w", e)
		}
		n = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
