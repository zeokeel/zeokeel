package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

//
// ---- 事件 / 状态迁移 ----
//

func runtimeInsertEventTx(ctx context.Context, tx pgx.Tx, runtimeID, userID uuid.UUID, at time.Time, kind string, actor *uuid.UUID, detail any) error {
	d, err := jsonOrNil(detail)
	if err != nil {
		return fmt.Errorf("编码运行时事件 detail: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.user_runtime_event (runtime_id, user_id, at, kind, actor, detail) VALUES ($1, $2, $3, $4, $5, $6)`,
		runtimeID, userID, at, kind, actor, d); err != nil {
		return fmt.Errorf("写运行时事件 %s: %w", kind, err)
	}
	return nil
}

// runtimeUpdateStateTx 以期望旧状态做乐观迁移（UPDATE ... WHERE id=$1 AND state=$2），保证状态机不被并发越过。
func runtimeUpdateStateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, from, to RuntimeState, now time.Time) error {
	if !runtimeCanTransition(from, to) {
		return contract.Errorf(contract.CodeConflict, "运行时状态迁移非法：%s → %s", from, to)
	}
	// 进入终态时清除待释放标记（ADR-317）：标记只对当前这次运行有效。
	tag, err := tx.Exec(ctx, `UPDATE platform.user_runtime SET state = $3, updated_at = $4,
    release_reason = CASE WHEN $3 IN ('stopped','failed','absent') THEN NULL ELSE release_reason END
WHERE id = $1 AND state = $2`, id, string(from), string(to), now)
	if err != nil {
		return fmt.Errorf("更新运行时状态 %s → %s: %w", from, to, err)
	}
	if tag.RowsAffected() != 1 {
		return contract.Errorf(contract.CodeConflict, "运行时状态已变化（期望 %s），请重试", from)
	}
	return nil
}

// runtimeUpdateResetTx 在已释放旧 uid（active → stopped）后，把新 uid/新路径/新 TTL 写回并置 resetting。
// 期望旧状态 from 为 stopped/failed/absent（或刚由 active 置为 stopped 后的 stopped）。
func runtimeUpdateResetTx(ctx context.Context, tx pgx.Tx, row *UserRuntime, from RuntimeState, to RuntimeState, uid uint32, paths sandbox.SessionPaths,
	baseImage string, limits sandbox.Limits, owner *uuid.UUID, now, expires time.Time) error {
	if !runtimeCanTransition(from, to) {
		return contract.Errorf(contract.CodeConflict, "运行时状态迁移非法：%s → %s", from, to)
	}
	tag, err := tx.Exec(ctx, `UPDATE platform.user_runtime
SET state = $2, rootfs_dir = $3, upper_dir = $4, workspace_dir = $5, host_uid = $6, host_gid = $7, base_image = $8,
    cpu_millis = $9, memory_mb = $10, disk_mb = $11, pids_limit = $12,
    owner_instance = CASE WHEN $13::uuid IS NULL THEN owner_instance ELSE $13 END,
    last_active_at = $14, session_started_at = $14, expires_at = $15, updated_at = $14, release_reason = NULL
WHERE id = $1 AND state = $16`,
		row.ID, string(to), paths.RootfsDir, paths.UpperDir, paths.WorkspaceDir, int(uid), int(uid), baseImage,
		limits.CPUMillis, limits.MemoryMB, limits.DiskMB, limits.PidsLimit, owner, now, expires, string(from))
	if err != nil {
		return fmt.Errorf("更新运行时（重置）: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return contract.Errorf(contract.CodeConflict, "运行时状态已变化（期望 %s），请重试", from)
	}
	return nil
}

// runtimeMarkFailed 把活跃运行时置为 failed 并写 fail 事件（best effort，用于 Prepare/清理失败后的收尾）。
func (s *Service) runtimeMarkFailed(ctx context.Context, id uuid.UUID, actor *uuid.UUID, stage string, cause error) {
	now := s.d.Now()
	_ = s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		row, err := getRuntimeRow(ctx, tx, id, true)
		if err != nil || row == nil || !row.State.active() {
			return err
		}
		if err := runtimeUpdateStateTx(ctx, tx, id, row.State, RuntimeStateFailed, now); err != nil {
			return err
		}
		detail := map[string]any{"stage": stage, "error": truncateRuntimeText(cause.Error(), 512)}
		return runtimeInsertEventTx(ctx, tx, id, row.UserID, now, RuntimeEventFail, actor, detail)
	})
}

//
// ---- EnsureRuntime ----
//

// EnsureRuntime 按会话 ensure 会话级运行时（20.2.2/20.2.4）：
//   - 无行：分配 uid、插入 creating、准备目录、置 running（事件 create + start）；
//   - 已有 running 且未过期：复用，刷新 last_active_at，不重排 uid/目录；
//   - 已有终态或已过期：复用同一行重置（先释放旧 uid、分配新 uid、清理旧 upper、保留 workspace；事件 reset + start）；
//   - 并发 uid/session 唯一约束冲突自动重试（最多 8 次）；uid 区间耗尽返回 unavailable（retryable）。
func (s *Service) EnsureRuntime(ctx context.Context, in EnsureRuntimeInput) (*UserRuntime, error) {
	eng, settings, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	if in.UserID == uuid.Nil || in.SessionID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "userId 与 sessionId 必填")
	}
	if err := s.ensureRuntimeUserActive(ctx, in.UserID); err != nil {
		return nil, err
	}
	baseImage, err := resolveRuntimeBaseImage(settings, in.BaseImage)
	if err != nil {
		return nil, err
	}
	// 资源限额（ADR-462）：调用方未显式给出时按员工单独设置 ?? 全局默认 ?? 代码默认。
	limits, lerr := s.RuntimeLimitsFor(ctx, in.UserID)
	if lerr != nil {
		s.d.Logger.WarnContext(ctx, "读取资源限额失败，按默认值创建运行时", "err", lerr)
	}
	if in.Limits != nil {
		limits = in.Limits.Normalize(limits)
	}
	if err := limits.Validate(); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "资源限额非法：%v", err)
	}
	ttl := settings.SessionTTL
	if ttl <= 0 {
		ttl = RuntimeSessionTTL
	}
	for attempt := 0; attempt < 8; attempt++ {
		var rt *UserRuntime
		var needPrepare, needCleanup bool
		err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
			var e error
			rt, needPrepare, needCleanup, e = s.ensureRuntimeTx(ctx, tx, in, settings, baseImage, limits, ttl)
			return e
		})
		if err != nil {
			if runtimeIsRetryableUnique(err) {
				if attempt == 7 {
					return nil, contract.Errorf(contract.CodeConflict, "运行时创建并发冲突（uid/session 唯一约束），请重试")
				}
				continue
			}
			return nil, err
		}
		if !needPrepare {
			return rt, nil
		}
		// 文件系统准备：先清理旧会话目录（重置/复用终态行时可能残留 upper），再 Prepare（新建 upper、workspace 属主切到新 uid）。
		sess := sandbox.Session{
			UserID: rt.UserID.String(), RuntimeID: rt.ID.String(), BaseImage: rt.BaseImage,
			HostUID: uint32(rt.HostUID), HostGID: uint32(rt.HostGID), Limits: runtimeLimitsFromRow(rt),
		}
		sess.Limits.ScratchMB = limits.ScratchMB // 会话临时空间在创建时确定（ADR-462）
		if needCleanup {
			// 复用终态/过期行时先清理残留的旧会话 upper（workspace 保留）；新建行无需清理。
			if derr := eng.DestroySession(ctx, rt.UserID.String(), rt.ID.String()); derr != nil {
				s.runtimeMarkFailed(ctx, rt.ID, in.Actor, "cleanup", derr)
				return nil, mapRuntimeEngineError(derr, "清理旧会话目录失败")
			}
		}
		if _, perr := eng.Prepare(ctx, sess); perr != nil {
			s.runtimeMarkFailed(ctx, rt.ID, in.Actor, "prepare", perr)
			return nil, mapRuntimeEngineError(perr, "准备会话运行时目录失败")
		}
		now := s.d.Now()
		from := rt.State
		if uerr := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
			if err := runtimeUpdateStateTx(ctx, tx, rt.ID, from, RuntimeStateRunning, now); err != nil {
				return err
			}
			return runtimeInsertEventTx(ctx, tx, rt.ID, rt.UserID, now, RuntimeEventStart, in.Actor, map[string]any{"hostUid": rt.HostUID, "sessionId": rt.SessionID.String()})
		}); uerr != nil {
			return nil, uerr
		}
		rt.State = RuntimeStateRunning
		rt.UpdatedAt = now
		return rt, nil
	}
	return nil, contract.Errorf(contract.CodeConflict, "运行时创建失败：并发冲突")
}

// ensureRuntimeTx 在事务内完成 EnsureRuntime 的 DB 部分；needPrepare=true 表示调用方需执行文件系统准备后置 running；
// needCleanup=true 表示复用了已存在的行（需先清理旧会话 upper 再 Prepare）；新建行两者均为 true/false 组合（new: true,false）。
func (s *Service) ensureRuntimeTx(ctx context.Context, tx pgx.Tx, in EnsureRuntimeInput, settings RuntimeSettings,
	baseImage string, limits sandbox.Limits, ttl time.Duration) (*UserRuntime, bool, bool, error) {
	now := s.d.Now()
	row, err := getRuntimeForSession(ctx, tx, in.SessionID, true)
	if err != nil {
		return nil, false, false, err
	}
	var owner *uuid.UUID
	if settings.OwnerInstance != uuid.Nil {
		o := settings.OwnerInstance
		owner = &o
	}
	expires := now.Add(ttl)
	if row != nil && row.UserID != in.UserID {
		return nil, false, false, contract.Errorf(contract.CodeInvalidInput, "sessionId 已被其他用户的运行时占用")
	}
	// 每用户固定 uid（ADR-315）：新建、重建、重置都用本人 uid，工作区属主不再随会话切换。
	uid, err := runtimeUserUIDTx(ctx, tx, settings, in.UserID, now)
	if err != nil {
		return nil, false, false, err
	}
	if row == nil {
		id := s.d.NewID()
		paths, err := runtimePaths(settings, in.UserID.String(), id.String(), baseImage)
		if err != nil {
			return nil, false, false, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image,
 cpu_millis, memory_mb, disk_mb, pids_limit, owner_instance, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$16,$17,$16,$16)`,
			id, in.UserID, in.SessionID, string(RuntimeStateCreating), paths.RootfsDir, paths.UpperDir, paths.WorkspaceDir,
			int(uid), int(uid), baseImage, limits.CPUMillis, limits.MemoryMB, limits.DiskMB, limits.PidsLimit,
			owner, now, expires); err != nil {
			return nil, false, false, err
		}
		if err := runtimeInsertEventTx(ctx, tx, id, in.UserID, now, RuntimeEventCreate, in.Actor,
			map[string]any{"baseImage": baseImage, "hostUid": uid, "sessionId": in.SessionID.String()}); err != nil {
			return nil, false, false, err
		}
		rt := &UserRuntime{
			ID: id, UserID: in.UserID, SessionID: in.SessionID, State: RuntimeStateCreating,
			RootfsDir: paths.RootfsDir, UpperDir: paths.UpperDir, WorkspaceDir: paths.WorkspaceDir,
			HostUID: int(uid), HostGID: int(uid), BaseImage: baseImage,
			CPUMillis: limits.CPUMillis, MemoryMB: limits.MemoryMB, DiskMB: limits.DiskMB, PidsLimit: limits.PidsLimit,
			OwnerInstance: owner, LastActiveAt: now, SessionStartedAt: now, ExpiresAt: expires, CreatedAt: now, UpdatedAt: now,
		}
		return rt, true, false, nil
	}
	if row.State == RuntimeStateRunning && row.ExpiresAt.After(now) && row.HostUID == int(uid) {
		if _, err := tx.Exec(ctx, `UPDATE platform.user_runtime SET last_active_at = GREATEST(last_active_at, $2), updated_at = $2 WHERE id = $1`, row.ID, now); err != nil {
			return nil, false, false, fmt.Errorf("刷新运行时活跃时间: %w", err)
		}
		if now.After(row.LastActiveAt) {
			row.LastActiveAt = now
		}
		row.UpdatedAt = now
		return row, false, false, nil
	}
	if row.State == RuntimeStateCreating || row.State == RuntimeStateResetting {
		e := contract.Errorf(contract.CodeConflict, "运行时正在%s中，请稍后重试", map[RuntimeState]string{RuntimeStateCreating: "创建", RuntimeStateResetting: "重置"}[row.State])
		e.Retryable = true
		return nil, false, false, e
	}
	// 复用同一行重置（终态 / 过期 / 存量行 uid 与本人固定 uid 不一致）：清理旧 upper、保留 workspace，uid 用本人 uid。
	prevState := row.State
	oldUID := uint32(row.HostUID)
	reason := "reuse-terminal"
	switch {
	case prevState.active() && !row.ExpiresAt.After(now):
		reason = "expired"
	case prevState.active():
		reason = "uid-migrate" // 升级前按会话分配的 uid（ADR-318）
	}
	from := prevState
	if row.State.active() {
		if err := runtimeUpdateStateTx(ctx, tx, row.ID, row.State, RuntimeStateStopped, now); err != nil {
			return nil, false, false, err
		}
		from = RuntimeStateStopped
	}
	base := baseImage
	if base == "" {
		base = row.BaseImage
	}
	if base == "" {
		base = settings.BaseImage
	}
	if base == "" {
		return nil, false, false, runtimeUnavailable("运行时缺少基础镜像摘要", "在 runtime.base_image 指定基础镜像 sha256")
	}
	paths, err := runtimePaths(settings, row.UserID.String(), row.ID.String(), base)
	if err != nil {
		return nil, false, false, err
	}
	if err := runtimeUpdateResetTx(ctx, tx, row, from, RuntimeStateResetting, uid, paths, base, limits, owner, now, expires); err != nil {
		return nil, false, false, err
	}
	detail := map[string]any{"prevState": string(prevState), "oldHostUid": oldUID, "newHostUid": uid, "baseImage": base, "reason": reason}
	if err := runtimeInsertEventTx(ctx, tx, row.ID, row.UserID, now, RuntimeEventReset, in.Actor, detail); err != nil {
		return nil, false, false, err
	}
	row.State = RuntimeStateResetting
	row.RootfsDir, row.UpperDir, row.WorkspaceDir = paths.RootfsDir, paths.UpperDir, paths.WorkspaceDir
	row.HostUID, row.HostGID, row.BaseImage = int(uid), int(uid), base
	row.CPUMillis, row.MemoryMB, row.DiskMB, row.PidsLimit = limits.CPUMillis, limits.MemoryMB, limits.DiskMB, limits.PidsLimit
	if owner != nil {
		row.OwnerInstance = owner
	}
	row.LastActiveAt, row.SessionStartedAt, row.ExpiresAt, row.UpdatedAt = now, now, expires, now
	return row, true, true, nil
}

// ensureRuntimeUserActive 校验用户存在且为 active（停用用户不能创建/重置运行时）。
func (s *Service) ensureRuntimeUserActive(ctx context.Context, userID uuid.UUID) error {
	var status string
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT status FROM platform.users WHERE id = $1`, userID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("用户")
		}
		return err
	})
	if err != nil {
		return err
	}
	if status != "active" {
		return contract.Errorf(contract.CodeForbidden, "用户已停用，不能创建或使用运行时")
	}
	return nil
}

//
// ---- Get / List ----
//

// GetRuntime 读取单个运行时及其事件（按 at 升序、id 升序）；不存在返回 not_found。
func (s *Service) GetRuntime(ctx context.Context, runtimeID uuid.UUID) (*UserRuntime, []RuntimeEvent, error) {
	var rt *UserRuntime
	events := []RuntimeEvent{}
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		rt, e = getRuntimeRow(ctx, tx, runtimeID, false)
		if e != nil || rt == nil {
			return e
		}
		rows, e := tx.Query(ctx, `SELECT at, kind, actor, detail FROM platform.user_runtime_event WHERE runtime_id = $1 ORDER BY at ASC, id ASC`, runtimeID)
		if e != nil {
			return fmt.Errorf("读取运行时事件: %w", e)
		}
		defer rows.Close()
		for rows.Next() {
			var ev RuntimeEvent
			var detail []byte
			if e := rows.Scan(&ev.At, &ev.Kind, &ev.Actor, &detail); e != nil {
				return e
			}
			if len(detail) > 0 {
				ev.Detail = json.RawMessage(detail)
			}
			events = append(events, ev)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	if rt == nil {
		return nil, nil, notFound("运行时")
	}
	return rt, events, nil
}

// ListRuntimes 列出运行时（platform.runtime.list）：按 last_active_at 降序、id 降序；游标分页。
func (s *Service) ListRuntimes(ctx context.Context, f RuntimeListFilter) ([]UserRuntime, string, error) {
	if f.State != "" && !f.State.Valid() {
		return nil, "", contract.Errorf(contract.CodeInvalidInput, "state 非法：%q", f.State)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var curAt *time.Time
	var curID *uuid.UUID
	if f.Cursor != "" {
		at, id, err := decodeRuntimeCursor(f.Cursor)
		if err != nil {
			return nil, "", contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
		}
		curAt, curID = &at, &id
	}
	var items []UserRuntime
	var next string
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		args := []any{f.UserID, string(f.State), curAt, curID, limit + 1}
		rows, err := tx.Query(ctx, `SELECT `+runtimeSelectCols+` FROM platform.user_runtime
WHERE ($1::uuid IS NULL OR user_id = $1) AND ($2 = '' OR state = $2)
  AND ($3::timestamptz IS NULL OR (last_active_at, id) < ($3, $4::uuid))
ORDER BY last_active_at DESC, id DESC LIMIT $5`, args...)
		if err != nil {
			return fmt.Errorf("列出运行时: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			rt, e := scanRuntimeRow(rows)
			if e != nil {
				return e
			}
			items = append(items, *rt)
		}
		if e := rows.Err(); e != nil {
			return e
		}
		if len(items) > limit {
			items = items[:limit]
			last := items[len(items)-1]
			next = encodeRuntimeCursor(last.LastActiveAt, last.ID)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if items == nil {
		items = []UserRuntime{}
	}
	return items, next, nil
}

func encodeRuntimeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(struct {
		At time.Time `json:"at"`
		ID uuid.UUID `json:"id"`
	}{At: at, ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeRuntimeCursor(cursor string) (time.Time, uuid.UUID, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	var v struct {
		At time.Time `json:"at"`
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.At.IsZero() || v.ID == uuid.Nil {
		return time.Time{}, uuid.Nil, errors.New("cursor 非法")
	}
	return v.At, v.ID, nil
}
