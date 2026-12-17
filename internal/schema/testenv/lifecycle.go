package testenv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// BlockedReason 是测试环境计划不可执行的原因（testenv.get 的 blockedBy）。
type BlockedReason struct {
	Object string `json:"object,omitempty"`
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason"`
}

// SyncResult 是创建、同步、重置任务的结果。
type SyncResult struct {
	Status      string          `json:"status"`
	ContentHash string          `json:"contentHash,omitempty"` // 测试环境当前运行的内容
	Synced      int             `json:"synced"`                // 本次实际应用到测试环境的次数
	Skipped     string          `json:"skipped,omitempty"`     // 草稿有错误等未同步的原因
	BlockedBy   []BlockedReason `json:"blockedBy,omitempty"`
	Suggestion  string          `json:"suggestion,omitempty"`
	Requeued    bool            `json:"requeued,omitempty"`
}

// ResetOptions 是 <app>.testenv.reset 的输入。
type ResetOptions struct {
	Seed        bool `json:"seed"`
	KeepMembers bool `json:"keepMembers"`
}

// ClearResult 是清空任务的结果。
type ClearResult struct {
	Tables    int `json:"tables"`
	Cancelled int `json:"cancelledJobs"`
}

// maxSyncRounds 是一次同步任务中连续应用草稿的上限；之后重新入队（第 6.20.2 节第 5 步）。
const maxSyncRounds = 3

// clearedSysTables 是清空时 TRUNCATE 的系统表（第 6.20.2 节；audit 不清空）。
var clearedSysTables = []string{"record_history", "counter", "comment", "files", "file_link", "search_doc", "record_share",
	"outbox", "idempotency", "flow_instance", "flow_step", "approval_instance", "approval_task", "intercepted_effect", "saved_view", "posting_entry"}

// Provision 创建测试环境（任务 testenv.provision）：以 <sk> = <key>_test 执行第 6.19.1 节第 1–4 步（不建 BI 角色，
// 不写绑定），然后同步一次。每一步先检查目标是否已存在，可从头续跑。
func (m *Manager) Provision(ctx context.Context, key string, actor uuid.UUID) (*SyncResult, error) {
	var out *SyncResult
	err := m.withLock(ctx, key, func(ctx context.Context) error {
		a, err := m.app(ctx, key)
		if err != nil {
			return err
		}
		if a.Status == "deleting" || a.Status == "deleted" || a.TestStatus == StatusDeleting {
			return contract.Errorf(contract.CodeConflict, "应用 %s 正在删除", key)
		}
		if err := m.setStatus(ctx, key, StatusProvisioning, StatusNone, StatusFailed); err != nil {
			return err
		}
		if err := m.ensureStorage(ctx, key); err != nil {
			return m.fail(ctx, key, err)
		}
		out, err = m.syncLocked(ctx, key, actor)
		return err
	})
	return out, err
}

func (m *Manager) fail(ctx context.Context, key string, cause error) error {
	if err := m.setStatus(context.WithoutCancel(ctx), key, StatusFailed); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// ensureStorage 执行第 6.19.1 节第 1–4 步（<sk> 代入）。
func (m *Manager) ensureStorage(ctx context.Context, key string) error {
	r := ref(key)
	n, err := testNames(key)
	if err != nil {
		return err
	}
	if err := store.CreateAppRoles(ctx, m.d.Migrator, r); err != nil {
		return err
	}
	if err := store.CreateAppSchemas(ctx, m.d.Migrator, r); err != nil {
		return err
	}
	if err := store.GrantAppPrivileges(ctx, m.d.Migrator, r); err != nil {
		return err
	}
	err = store.MigratorTx(ctx, m.d.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, r, m.d.Now())
	})
	if err != nil {
		return fmt.Errorf("创建测试环境系统表: %w", err)
	}
	if m.d.AfterSystemTables != nil {
		if err := m.d.AfterSystemTables(ctx, r); err != nil {
			return fmt.Errorf("建系统表之后的步骤: %w", err)
		}
	}
	return nil
}

// Sync 把当前草稿（无草稿时为发布版本）同步到测试环境（任务 testenv.sync，第 6.20.2 节）。测试环境未创建时什么也不做。
func (m *Manager) Sync(ctx context.Context, key string, actor uuid.UUID) (*SyncResult, error) {
	var out *SyncResult
	err := m.withLock(ctx, key, func(ctx context.Context) error {
		a, err := m.app(ctx, key)
		if err != nil {
			return err
		}
		ok, err := m.exists(ctx, key)
		if err != nil {
			return err
		}
		if !ok || a.TestStatus == StatusNone || a.TestStatus == StatusDeleting {
			out = &SyncResult{Status: a.TestStatus, Skipped: "测试环境尚未创建"}
			return nil
		}
		out, err = m.syncLocked(ctx, key, actor)
		return err
	})
	return out, err
}

// source 读取正式版的当前草稿；没有草稿时取当前发布版本。
func (m *Manager) source(ctx context.Context, key string) (src, hash string, err error) {
	v, err := m.d.Schema.GetDraft(ctx, key)
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
		v, err = m.d.Schema.GetDSL(ctx, key, 0)
	}
	if err != nil {
		return "", "", fmt.Errorf("读取正式版 DSL: %w", err)
	}
	return v.Source, v.ContentHash, nil
}

// current 返回测试环境当前发布版本（没有时为 nil）。
func (m *Manager) current(ctx context.Context, key string) (*schema.Version, error) {
	v, err := m.d.Schema.GetDSL(ctx, ref(key), 0)
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
		return nil, nil
	}
	return v, err
}

func (m *Manager) syncLocked(ctx context.Context, key string, actor uuid.UUID) (*SyncResult, error) {
	actor = systemActor(actor)
	res := &SyncResult{}
	for round := 0; ; round++ {
		src, h, err := m.source(ctx, key)
		if err != nil {
			return nil, m.fail(ctx, key, err)
		}
		cur, err := m.current(ctx, key)
		if err != nil {
			return nil, m.fail(ctx, key, err)
		}
		if cur != nil && cur.ContentHash == h {
			res.Status, res.ContentHash = StatusReady, h
			return res, m.setStatus(ctx, key, StatusReady)
		}
		if round == maxSyncRounds { // 同步期间草稿持续变化：重新入队，避免被去重键吞掉
			res.Requeued = true
			res.Status = StatusReady
			if cur != nil {
				res.ContentHash = cur.ContentHash
			}
			err := m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
				_, err := schema.EnqueueTestEnvSync(ctx, tx, key, 0, actor)
				return err
			})
			return res, err
		}
		if err := m.setStatus(ctx, key, StatusSyncing); err != nil {
			return nil, err
		}
		blocked, skipped, err := m.apply(ctx, key, src, actor)
		if err != nil {
			return nil, m.fail(ctx, key, err)
		}
		if skipped != "" || len(blocked) > 0 {
			res.Skipped, res.BlockedBy = skipped, blocked
			if cur != nil {
				res.ContentHash = cur.ContentHash
			}
			res.Status = StatusBlocked
			if len(blocked) > 0 {
				res.Suggestion = "重置测试环境"
			} else if cur != nil {
				res.Status = StatusReady // 草稿有错误：测试环境保持原版本
			} else {
				res.Status = StatusFailed
			}
			return res, m.setStatus(ctx, key, res.Status)
		}
		res.Synced++
	}
}

// apply 把 src 作为测试环境的草稿写入、生成计划并以测试策略执行。计划不可执行时返回原因（不执行）。
func (m *Manager) apply(ctx context.Context, key, src string, actor uuid.UUID) (blocked []BlockedReason, skipped string, err error) {
	r := ref(key)
	// 上一次失败或暂停的迁移：测试数据可丢弃，直接中止（撤销已执行的步骤）后重新生成计划。
	ms, err := m.d.Schema.ListMigrations(ctx, r, 5)
	if err != nil {
		return nil, "", err
	}
	for _, mg := range ms {
		if slices.Contains([]string{"approved", "running", "paused", "failed"}, mg.Status) {
			if _, err := m.d.Schema.Abort(ctx, r, actor, mg.ID); err != nil {
				return nil, "", fmt.Errorf("中止测试环境未结束的迁移 %s: %w", mg.ID, err)
			}
		}
	}
	saved, err := m.d.Schema.SaveDraft(ctx, r, actor, []byte(src))
	if err != nil {
		return nil, "", fmt.Errorf("写入测试环境草稿: %w", err)
	}
	if !saved.Valid {
		return nil, "草稿有错误，测试版未更新", nil
	}
	pr, err := m.d.Schema.Plan(ctx, r)
	if err != nil {
		return nil, "", fmt.Errorf("生成测试环境迁移计划: %w", err)
	}
	if !pr.Executable {
		return blockedReasons(pr), "", nil
	}
	pub, err := m.d.Schema.Publish(ctx, r, actor, saved.ContentHash)
	if err != nil {
		return nil, "", fmt.Errorf("测试环境发布: %w", err)
	}
	if err := m.d.Schema.RunMigration(ctx, r, pub.MigrationID); err != nil {
		return nil, "", fmt.Errorf("测试环境迁移: %w", err)
	}
	// 测试策略：回收站立即到期，迁移后立即清理（第 6.20.2 节）。
	if err := m.d.Schema.PurgeExpired(ctx, r); err != nil {
		return nil, "", fmt.Errorf("清理测试环境回收站: %w", err)
	}
	return nil, "", nil
}

type member struct {
	RoleID, SubjectType string
	SubjectID           uuid.UUID
	IncludeSub          bool
	CreatedBy           uuid.UUID
	CreatedAt           time.Time
	ScopeDept           *uuid.UUID // 按部门授予（ADR-071）
	ScopeChildren       bool
}

// Reset 重置测试环境（任务 testenv.reset，第 6.20.2 节）：保存成员 → 删除 → 重新创建并同步当前草稿 → 恢复成员 → 可选示例数据。
func (m *Manager) Reset(ctx context.Context, key string, actor uuid.UUID, o ResetOptions) (*SyncResult, error) {
	var out *SyncResult
	err := m.withLock(ctx, key, func(ctx context.Context) error {
		ok, err := m.exists(ctx, key)
		if err != nil {
			return err
		}
		if !ok {
			return errNotCreated()
		}
		var members []member
		if o.KeepMembers {
			if members, err = m.members(ctx, key); err != nil {
				return err
			}
		}
		if err := m.dropLocked(ctx, key, true); err != nil {
			return m.fail(ctx, key, err)
		}
		if err := m.setStatus(ctx, key, StatusProvisioning); err != nil {
			return err
		}
		if err := m.ensureStorage(ctx, key); err != nil {
			return m.fail(ctx, key, err)
		}
		if err := m.restoreMembers(ctx, key, members); err != nil {
			return m.fail(ctx, key, err)
		}
		if out, err = m.syncLocked(ctx, key, actor); err != nil {
			return err
		}
		if o.Seed && m.d.Seed != nil && out.Status == StatusReady {
			return m.d.Seed(ctx, key, systemActor(actor))
		}
		return nil
	})
	return out, err
}

func (m *Manager) members(ctx context.Context, key string) ([]member, error) {
	var out []member
	err := m.testTx(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		rows, err := tx.Query(ctx, `SELECT role_id, subject_type, subject_id, include_sub_departments, created_by, created_at, scope_dept_id, scope_include_children FROM `+
			pgx.Identifier{n.SysSchema, "role_binding"}.Sanitize())
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (member, error) {
			var b member
			err := r.Scan(&b.RoleID, &b.SubjectType, &b.SubjectID, &b.IncludeSub, &b.CreatedBy, &b.CreatedAt, &b.ScopeDept, &b.ScopeChildren)
			return b, err
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取测试环境成员: %w", err)
	}
	return out, nil
}

func (m *Manager) restoreMembers(ctx context.Context, key string, ms []member) error {
	if len(ms) == 0 {
		return nil
	}
	return m.testTx(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		for _, b := range ms {
			if _, err := tx.Exec(ctx, `INSERT INTO `+pgx.Identifier{n.SysSchema, "role_binding"}.Sanitize()+`
  (role_id, subject_type, subject_id, include_sub_departments, created_by, created_at, scope_dept_id, scope_include_children)
  VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`,
				b.RoleID, b.SubjectType, b.SubjectID, b.IncludeSub, b.CreatedBy, b.CreatedAt, b.ScopeDept, b.ScopeChildren); err != nil {
				return fmt.Errorf("恢复测试环境成员: %w", err)
			}
		}
		return nil
	})
}

// Clear 清空测试环境数据（任务 testenv.clear，第 6.20.2 节）：保留结构与成员，以测试 owner 在一个事务中 TRUNCATE
// 全部业务表、中间表与列出的系统表；取消 env = test 的 queued 任务；删除测试附件。
func (m *Manager) Clear(ctx context.Context, key string, actor uuid.UUID) (*ClearResult, error) {
	out := &ClearResult{}
	err := m.withLock(ctx, key, func(ctx context.Context) error {
		ok, err := m.exists(ctx, key)
		if err != nil {
			return err
		}
		if !ok {
			return errNotCreated()
		}
		n, err := testNames(key)
		if err != nil {
			return err
		}
		err = store.MigratorTx(ctx, m.d.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
 WHERE s.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY 1`, n.Schema)
			if err != nil {
				return err
			}
			biz, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			var tables []string
			for _, t := range biz {
				tables = append(tables, pgx.Identifier{n.Schema, t}.Sanitize())
			}
			for _, t := range clearedSysTables {
				tables = append(tables, pgx.Identifier{n.SysSchema, t}.Sanitize())
			}
			out.Tables = len(tables)
			_, err = tx.Exec(ctx, "TRUNCATE "+strings.Join(tables, ", "))
			return err
		})
		if err != nil {
			return fmt.Errorf("清空测试环境: %w", err)
		}
		err = m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'cancelled', finished_at = now(), locked_by = NULL, locked_until = NULL
 WHERE app_key = $1 AND env = 'test' AND status = 'queued'`, key)
			out.Cancelled = int(tag.RowsAffected())
			return err
		})
		if err != nil {
			return fmt.Errorf("取消测试环境任务: %w", err)
		}
		if m.d.Files != nil {
			return m.d.Files.DeleteTestFiles(ctx, key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Drop 删除测试环境（应用删除 / 丢弃时，第 6.19.2 节第 4–7 步以 <sk> 代入）：撤销成员关系、DROP 三个 schema 与三个角色、
// 删除测试附件，test_env_status 回到 none。可重复执行。调用方负责第 2 步的等待（应用删除任务已等待全部环境卸载）。
func (m *Manager) Drop(ctx context.Context, key string) error {
	return m.withLock(ctx, key, func(ctx context.Context) error {
		if err := m.dropLocked(ctx, key, false); err != nil {
			return err
		}
		return m.setStatus(ctx, key, StatusNone)
	})
}

// dropLocked 删除测试环境的存储；wait 为 true 时先等待各实例卸载测试环境（重置）。
func (m *Manager) dropLocked(ctx context.Context, key string, wait bool) error {
	if err := m.setStatus(ctx, key, StatusDeleting); err != nil {
		return err
	}
	r := ref(key)
	if wait {
		if err := m.waitUnloaded(ctx, r); err != nil {
			return err
		}
	}
	if err := m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'cancelled', finished_at = now(), locked_by = NULL, locked_until = NULL
 WHERE app_key = $1 AND env = 'test' AND status = 'queued'`, key)
		return err
	}); err != nil {
		return fmt.Errorf("取消测试环境任务: %w", err)
	}
	if err := store.RevokeAppRuntime(ctx, m.d.Migrator, r); err != nil {
		return err
	}
	if err := store.DropAppSchemas(ctx, m.d.Migrator, r); err != nil {
		return err
	}
	if err := store.DropAppRoles(ctx, m.d.Migrator, r); err != nil {
		return err
	}
	if m.d.Files != nil {
		if err := m.d.Files.DeleteTestFiles(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// waitUnloaded 等待所有存活实例卸载测试环境（loaded."<key>@test" = -1），最多 UnloadTimeout。
func (m *Manager) waitUnloaded(ctx context.Context, r string) error {
	if m.d.WaitUnloaded != nil {
		return m.d.WaitUnloaded(ctx, r)
	}
	deadline := m.d.Now().Add(m.d.UnloadTimeout)
	for {
		var pending int
		err := m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.instance
 WHERE last_seen > now() - interval '30 seconds' AND loaded ? $1 AND (loaded ->> $1)::bigint <> -1`, r).Scan(&pending)
		})
		if err != nil {
			return err
		}
		if pending == 0 || m.d.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// blockedReasons 把不可执行计划的原因转换为 blockedBy。
func blockedReasons(pr *schema.PlanResult) []BlockedReason {
	out := []BlockedReason{}
	for _, b := range pr.Plan.Blocked {
		out = append(out, BlockedReason{Reason: b})
	}
	for _, s := range pr.Plan.UnsupportedSteps() {
		out = append(out, BlockedReason{Reason: fmt.Sprintf("步骤 #%d %s 当前版本尚不支持执行", s.Seq, s.Kind)})
	}
	return out
}
