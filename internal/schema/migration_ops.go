package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// PublishOptions 是发布迁移的选项（migration.options，第 6.6.2 节）。
type PublishOptions struct {
	// Maintenance 对应 --maintenance：允许大表的类型变更（持有表锁）。
	Maintenance bool `json:"maintenance,omitempty"`
	// ExternalBackupConfirmed：大表的高风险迁移要求确认已有外部备份（第 6.16 节）。
	ExternalBackupConfirmed bool `json:"externalBackupConfirmed,omitempty"`
	// EnumMappings：字段稳定 ID → {被删除的选项: 映射到的选项（null 表示置空）}。
	EnumMappings map[string]map[string]*string `json:"enumMappings,omitempty"`
	// LossyChoices：字段稳定 ID → abort | null | default（有损类型变更中转换失败的行）。
	LossyChoices map[string]string `json:"lossyChoices,omitempty"`
	// Using：字段稳定 ID → 有损类型变更的 USING 转换表达式（CEL，第 8.6 节 USING 列；self 为迁移前的记录）。
	Using map[string]string `json:"using,omitempty"`
}

// RiskReporter 给出一次调用的实际风险（第 6.15 节：dsl.publish、migration.resume、migration.abort 的风险取计划风险，
// 最低 medium）。返回 0 表示使用能力声明的静态风险。实际风险为 critical 时确认门要求重新认证。
// registry / cmd/zeokeel 在确认门中调用；*Service 实现它。
type RiskReporter interface {
	EffectiveRisk(ctx context.Context, call *contract.Call) (contract.Risk, error)
}

var _ RiskReporter = (*Service)(nil)

// bounded: 只读常量表，初始化后不再写入。
var riskByName = map[string]contract.Risk{"low": contract.RiskLow, "medium": contract.RiskMedium, "high": contract.RiskHigh, "critical": contract.RiskCritical}

func atLeastMedium(r string) contract.Risk {
	if v := riskByName[r]; v > contract.RiskMedium {
		return v
	}
	return contract.RiskMedium
}

// EffectiveRisk 实现 RiskReporter。
func (s *Service) EffectiveRisk(ctx context.Context, call *contract.Call) (contract.Risk, error) {
	key, id, ok := strings.Cut(call.CapabilityID, ".")
	if !ok {
		return 0, nil
	}
	switch id {
	case "dsl.publish":
		p, err := s.Plan(ctx, key)
		if err != nil {
			return contract.RiskMedium, nil // 校验失败等由 handler 报告
		}
		return atLeastMedium(p.Risk), nil
	case "migration.resume", "migration.abort":
		var in struct{ ID string }
		if err := json.Unmarshal(call.Args, &in); err != nil {
			return contract.RiskMedium, nil
		}
		m, err := s.GetMigration(ctx, key, in.ID)
		if err != nil {
			return contract.RiskMedium, nil
		}
		return atLeastMedium(m.Risk), nil
	case "migration.drift_repair":
		return contract.RiskCritical, nil
	case "trash.purge":
		return contract.RiskHigh, nil
	}
	return 0, nil
}

// owner 以应用 owner 角色（经 zeokeel_migrator）执行事务：写 current_state、snapshot 等 rw 无权写的系统表。
func (s *Service) owner(ctx context.Context, key string, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	return store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: n.OwnerRole, LockTimeout: exec.DDLLockTimeout},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, n) })
}

// openMigration 返回 conflict 若已有未结束的迁移。
func openMigration(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
	var open string
	err := tx.QueryRow(ctx, `SELECT id FROM `+pgx.Identifier{n.SysSchema, "migration"}.Sanitize()+
		` WHERE status = ANY ($1) ORDER BY created_at DESC LIMIT 1`, openStatuses).Scan(&open)
	if err == nil {
		e := contract.Errorf(contract.CodeConflict, "已有迁移进行中：%s", open)
		e.Details = map[string]any{"migrationId": open}
		return e
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

// currentModel 读取当前快照的物理模型。
func currentModel(ctx context.Context, tx pgx.Tx, n store.AppNames) (*sysdb.State, *physical.Model, error) {
	st, err := sysdb.GetState(ctx, tx, n)
	if err != nil {
		return nil, nil, err
	}
	snap, err := sysdb.GetSnapshot(ctx, tx, n, st.SnapshotNo)
	if err != nil {
		return nil, nil, err
	}
	m, err := physical.Unmarshal(snap.Model)
	return st, m, err
}

// insertMigration 写入已批准的非发布迁移并入队 migration.run。
func (s *Service) insertMigration(ctx context.Context, tx pgx.Tx, n store.AppNames, key, kind string, st *sysdb.State, p *plan.Plan,
	actor uuid.UUID) (*PublishResult, error) {
	pj, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	text := p.Text()
	m := &sysdb.Migration{ID: p.MigrationID, Kind: kind, Status: "approved", FromVersionNo: st.PublishedVersionNo, FromSnapshotNo: st.SnapshotNo,
		Plan: pj, PlanText: text, Risk: string(p.Risk), CreatedBy: actor, CreatedAt: now, ApprovedBy: &actor, ApprovedAt: &now}
	if err := sysdb.InsertMigration(ctx, tx, n, m); err != nil {
		return nil, err
	}
	if err := exec.Enqueue(ctx, tx, key, m.ID, &actor, now); err != nil {
		return nil, err
	}
	return &PublishResult{MigrationID: m.ID, Status: m.Status, Risk: m.Risk, PlanText: text}, nil
}

// ---------------------------------------------------------------------------
// 续跑与中止（第 6.15 节）

// Resume 续跑迁移：approved、running、paused、failed 的迁移重新入队 migration.run（执行器从未完成的步骤继续）；
// 已完成的迁移原样返回（幂等）；已中止的返回 conflict。
func (s *Service) Resume(ctx context.Context, key string, actor uuid.UUID, id string) (*Migration, error) {
	var out *Migration
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		m, err := sysdb.GetMigration(ctx, tx, n, id)
		if err != nil {
			return mapNotFound(err, "迁移 "+id)
		}
		out = toMigration(m)
		switch m.Status {
		case "completed":
			return nil
		case "aborted", "planned":
			return contract.Errorf(contract.CodeConflict, "迁移 %s 的状态为 %s，不能续跑", id, m.Status)
		}
		return exec.Enqueue(ctx, tx, key, id, &actor, s.d.Now())
	})
	return out, err
}

// Abort 中止尚未发布的迁移（approved、paused、failed）：在同一事务中按序号倒序执行已开始步骤的撤销语句
// （plan.Step.Undo：删除新建的表、列、外键、NOT VALID 约束、索引与过渡触发器，重建 online 中已删除的索引，
// 移回的表放回回收站），使数据库恢复为当前快照的结构；置为 aborted、释放迁移权（fencing_token + 1 使仍在运行的执行器失效）。
// 发布前回填已写入的数据不撤销（高风险迁移有备份表，第 6.16 节）；备份表保留在回收站中按期清理。草稿保持 draft。
// 已执行发布步骤的迁移只能续跑。
func (s *Service) Abort(ctx context.Context, key string, actor uuid.UUID, id string) (*Migration, error) {
	var out *Migration
	err := s.owner(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if _, err := sysdb.LockState(ctx, tx, n); err != nil {
			return err
		}
		m, err := sysdb.LockMigration(ctx, tx, n, id)
		if err != nil {
			return mapNotFound(err, "迁移 "+id)
		}
		switch m.Status {
		case "approved", "paused", "failed":
		case "running":
			return contract.Errorf(contract.CodeConflict, "迁移 %s 正在执行，请等待其暂停或失败后再中止", id)
		default:
			return contract.Errorf(contract.CodeConflict, "迁移 %s 的状态为 %s，不能中止", id, m.Status)
		}
		steps, err := sysdb.ListSteps(ctx, tx, n, id)
		if err != nil {
			return err
		}
		for _, st := range steps {
			if st.Kind == plan.StepPublish && st.Status == "done" {
				return contract.Errorf(contract.CodeConflict, "迁移 %s 已发布新版本，只能续跑", id)
			}
		}
		if err := undoSteps(ctx, tx, m, steps); err != nil {
			return err
		}
		now := s.d.Now()
		msg := fmt.Sprintf("由 %s 中止", actor)
		if _, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{n.SysSchema, "migration"}.Sanitize()+
			` SET status = 'aborted', finished_at = $2, error = coalesce(error || '；', '') || $3 WHERE id = $1`, id, now, msg); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{n.SysSchema, "current_state"}.Sanitize()+
			` SET open_migration_id = NULL, fencing_token = fencing_token + 1, updated_at = $2 WHERE open_migration_id = $1`, id, now); err != nil {
			return err
		}
		m, err = sysdb.GetMigration(ctx, tx, n, id)
		if err != nil {
			return err
		}
		out = toMigration(m)
		return nil
	})
	return out, err
}

// undoSteps 按序号倒序执行已开始（非 pending、非 skipped；CIC 总是）步骤的撤销语句（第 6.15 节中止）。
func undoSteps(ctx context.Context, tx pgx.Tx, m *sysdb.Migration, steps []sysdb.Step) error {
	var p plan.Plan
	if err := json.Unmarshal(m.Plan, &p); err != nil {
		return fmt.Errorf("解码迁移计划: %w", err)
	}
	undo := map[int][]string{}
	for _, s := range p.Steps {
		undo[s.Seq] = s.Undo
	}
	for i := len(steps) - 1; i >= 0; i-- {
		st := steps[i]
		// CIC 中断（进程退出）时步骤仍为 pending，但可能留下 INVALID 索引：总是执行其撤销（DROP INDEX IF EXISTS）。
		if (st.Status == "pending" || st.Status == "skipped") && st.Kind != plan.StepCIC {
			continue
		}
		for _, stmt := range undo[st.Seq] {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("撤销步骤 #%d %s: %w", st.Seq, st.Kind, err)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// 漂移（第 6.14 节）

// DriftResult 是漂移检测的结果。
type DriftResult struct {
	SnapshotNo  int64                   `json:"snapshotNo"`
	Differences []introspect.Difference `json:"differences"`
	Blocking    bool                    `json:"blocking"`
	Text        string                  `json:"text"`
}

func drift(ctx context.Context, tx pgx.Tx, n store.AppNames, key string) (*DriftResult, *physical.Model, *physical.Model, *sysdb.State, error) {
	st, exp, err := currentModel(ctx, tx, n)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	act, err := introspect.Read(ctx, tx, key)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// 策略谓词按 PostgreSQL 规范化后比较（生成文本与 pg_get_expr 反解析文本不同）
	canon, err := introspect.CanonicalizePolicies(ctx, tx, exp, n.Schema)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	ds := introspect.Differences(introspect.Compare(canon, act))
	if ds == nil {
		ds = introspect.Differences{}
	}
	return &DriftResult{SnapshotNo: st.SnapshotNo, Differences: ds, Blocking: ds.Blocking(), Text: ds.String()}, exp, act, st, nil
}

// DriftCheck 比较当前快照的物理模型与数据库实际结构。
func (s *Service) DriftCheck(ctx context.Context, key string) (*DriftResult, error) {
	var out *DriftResult
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) (err error) {
		out, _, _, _, err = drift(ctx, tx, n, key)
		return err
	})
	return out, err
}

// checkDrift 在发布前检查：有阻止性的漂移时返回 conflict。
func (s *Service) checkDrift(ctx context.Context, tx pgx.Tx, n store.AppNames, key string) error {
	r, _, _, _, err := drift(ctx, tx, n, key)
	if err != nil {
		return err
	}
	if r.Blocking {
		e := contract.Errorf(contract.CodeConflict, "数据库结构漂移，请先用 migration.drift_repair 修复或 migration.drift_accept 接受：\n%s", r.Text)
		e.Details = map[string]any{"differences": r.Differences}
		return e
	}
	return nil
}

// DriftAcceptResult 是 drift_accept 的结果。
type DriftAcceptResult struct {
	SnapshotNo int64 `json:"snapshotNo"`
	Accepted   int   `json:"accepted"`
}

// DriftAccept 以实际结构为准写入新快照（reason = drift_accept）。只接受托管索引定义不同；缺失、外键、策略、列等
// 其他阻止性差异返回 conflict（应使用 drift_repair）。没有阻止性差异时不写快照。
func (s *Service) DriftAccept(ctx context.Context, key string, actor uuid.UUID) (*DriftAcceptResult, error) {
	var out *DriftAcceptResult
	err := s.owner(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if _, err := sysdb.LockState(ctx, tx, n); err != nil {
			return err
		}
		if err := openMigration(ctx, tx, n); err != nil {
			return err
		}
		r, exp, act, st, err := drift(ctx, tx, n, key)
		if err != nil {
			return err
		}
		out = &DriftAcceptResult{SnapshotNo: st.SnapshotNo}
		var bad []string
		for _, d := range r.Differences {
			if d.Blocking && !(d.Object == "索引" && d.Kind == "different") {
				bad = append(bad, d.String())
			}
			if d.Blocking {
				out.Accepted++
			}
		}
		if len(bad) > 0 {
			return contract.Errorf(contract.CodeConflict, "以下差异不能接受，请使用 migration.drift_repair：\n%s", strings.Join(bad, "\n"))
		}
		if out.Accepted == 0 {
			return nil
		}
		actual := map[string]*physical.Table{}
		for _, t := range act.Tables {
			actual[t.Name] = t
		}
		for _, t := range allTables(exp) {
			at := actual[t.Name]
			if at == nil {
				continue
			}
			for _, ei := range t.Indexes {
				for _, ai := range at.Indexes {
					if ai.Name == ei.Name {
						ei.Columns, ei.Unique, ei.Method, ei.Where = ai.Columns, ai.Unique, ai.Method, ai.Where
					}
				}
			}
		}
		if err := exec.WriteSnapshot(ctx, tx, n, key, st, exp, "drift_accept", nil, s.d.Now()); err != nil {
			return err
		}
		out.SnapshotNo = st.SnapshotNo + 1
		return nil
	})
	return out, err
}

// DriftRepair 生成并入队修复迁移（kind = drift_repair，风险 critical）：把实际结构按名字对齐到模型的稳定 ID，
// 用 diff 计算 "实际 → 模型" 的操作（创建缺失的对象、删除多出的托管索引与外键、恢复不同的定义），不发布 DSL。
// 多出的列、表与非托管索引只报告，不删除。没有阻止性差异时返回 status = nothing。
func (s *Service) DriftRepair(ctx context.Context, key string, actor uuid.UUID) (*PublishResult, error) {
	var out *PublishResult
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if err := openMigration(ctx, tx, n); err != nil {
			return err
		}
		r, exp, act, st, err := drift(ctx, tx, n, key)
		if err != nil {
			return err
		}
		if !r.Blocking {
			out = &PublishResult{Status: "nothing", Risk: "low", PlanText: "没有需要修复的差异"}
			return nil
		}
		var app *dsl.App
		tz := ""
		if st.PublishedVersionNo != nil {
			v, err := sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo)
			if err != nil {
				return err
			}
			app = dsl.ValidateSource([]byte(JoinSources(v.Content, v.Sources)), s.options(key)).App
			if app != nil {
				tz = app.Application.Spec.Timezone
			}
		}
		stats, err := tableStats(ctx, tx, n)
		if err != nil {
			return err
		}
		ops := diff.Diff(diff.Input{Cur: introspect.Align(exp, act), Target: exp, CurApp: app, TargetApp: app})
		p, err := plan.Build(ops, exp, plan.Options{Key: key, Timezone: tz, Stats: stats, MigrationID: s.d.NewMigrationID(), NoPublish: true})
		if err != nil {
			return err
		}
		p.Risk = plan.RiskCritical
		p.Notes = append(p.Notes, "漂移修复：\n"+r.Text)
		if len(p.Blocked) > 0 {
			return contract.Errorf(contract.CodeConflict, "修复计划被阻止：%s", strings.Join(p.Blocked, "；"))
		}
		out, err = s.insertMigration(ctx, tx, n, key, "drift_repair", st, p, actor)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------------------
// 回收站（第 6.12 节）

// TrashItem 是回收站登记（app_<key>_sys.trash 的一行）。
type TrashItem struct {
	ID           uuid.UUID  `json:"id"`
	Kind         string     `json:"kind"`
	ObjectID     string     `json:"objectId"`
	FieldID      *string    `json:"fieldId"`
	Table        string     `json:"table"` // 所在表的当前表名（kind = column）或原表名
	OriginalName string     `json:"originalName"`
	TrashName    string     `json:"trashName"`
	MigrationID  string     `json:"migrationId"`
	DeletedBy    uuid.UUID  `json:"deletedBy"`
	DeletedAt    time.Time  `json:"deletedAt"`
	PurgeAfter   time.Time  `json:"purgeAfter"`
	Status       string     `json:"status"`
	PurgedAt     *time.Time `json:"purgedAt"`
}

const trashCols = `id, kind, object_id, field_id, original_name, trash_name, migration_id, deleted_by, deleted_at, purge_after, status, purged_at`

func listTrash(ctx context.Context, tx pgx.Tx, n store.AppNames, where string, args ...any) ([]TrashItem, error) {
	_, model, err := currentModel(ctx, tx, n)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT `+trashCols+` FROM `+pgx.Identifier{n.SysSchema, "trash"}.Sanitize()+` WHERE `+where+
		` ORDER BY deleted_at DESC, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrashItem{}
	for rows.Next() {
		var it TrashItem
		if err := rows.Scan(&it.ID, &it.Kind, &it.ObjectID, &it.FieldID, &it.OriginalName, &it.TrashName, &it.MigrationID, &it.DeletedBy,
			&it.DeletedAt, &it.PurgeAfter, &it.Status, &it.PurgedAt); err != nil {
			return nil, err
		}
		it.Table = it.OriginalName
		if it.Kind == "column" {
			it.Table = ""
			if t := model.Tables[it.ObjectID]; t != nil {
				it.Table = t.Name
			}
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListTrash 列出回收站登记；status 为空时为 trashed。
func (s *Service) ListTrash(ctx context.Context, key, status string) ([]TrashItem, error) {
	if status == "" {
		status = "trashed"
	}
	var out []TrashItem
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) (err error) {
		out, err = listTrash(ctx, tx, n, `status = $1`, status)
		return err
	})
	return out, err
}

func purgeItems(items []TrashItem) []plan.PurgeItem {
	out := make([]plan.PurgeItem, len(items))
	for i, it := range items {
		out[i] = plan.PurgeItem{ID: it.ID.String(), Kind: it.Kind, Table: it.Table, TrashName: it.TrashName, OriginalName: it.OriginalName}
	}
	return out
}

func (s *Service) purgeMigration(ctx context.Context, tx pgx.Tx, n store.AppNames, key string, items []TrashItem, risk plan.Risk,
	actor uuid.UUID) (*PublishResult, error) {
	st, model, err := currentModel(ctx, tx, n)
	if err != nil {
		return nil, err
	}
	p, err := plan.Purge(purgeItems(items), model, plan.Options{Key: key, MigrationID: s.d.NewMigrationID()}, risk)
	if err != nil {
		return nil, err
	}
	return s.insertMigration(ctx, tx, n, key, "trash_purge", st, p, actor)
}

// PurgeTrash 手动清理回收站（风险 high）：ids 为空时清理全部已到期的登记。生成 trash_purge 迁移并入队；
// 没有可清理的登记时返回 status = nothing。
func (s *Service) PurgeTrash(ctx context.Context, key string, actor uuid.UUID, ids []uuid.UUID) (*PublishResult, error) {
	var out *PublishResult
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if err := openMigration(ctx, tx, n); err != nil {
			return err
		}
		var items []TrashItem
		var err error
		if len(ids) == 0 {
			items, err = listTrash(ctx, tx, n, `status = 'trashed' AND purge_after <= $1`, s.d.Now())
		} else {
			items, err = listTrash(ctx, tx, n, `status = 'trashed' AND id = ANY ($1)`, ids)
			if err == nil && len(items) != len(ids) {
				return contract.Errorf(contract.CodeNotFound, "部分回收站登记不存在或已不在回收站中")
			}
		}
		if err != nil {
			return err
		}
		if len(items) == 0 {
			out = &PublishResult{Status: "nothing", Risk: "low", PlanText: "没有可清理的登记"}
			return nil
		}
		out, err = s.purgeMigration(ctx, tx, n, key, items, plan.RiskHigh, actor)
		return err
	})
	return out, err
}

// 定时清理任务（第 6.12 节）。
const (
	PurgeJobKind  = "trash.purge"
	PurgeJobQueue = "maintenance"
)

// PurgePayload 是 trash.purge 任务的 payload。
type PurgePayload struct {
	App string `json:"app"`
}

// HandlePurgeJob 是定时清理任务的处理器（cmd/zeokeel 按应用定时入队）。
func (s *Service) HandlePurgeJob(ctx context.Context, payload []byte) error {
	var p PurgePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("解码 %s 任务参数: %w", PurgeJobKind, err)
	}
	return s.PurgeExpired(ctx, p.App)
}

// PurgeExpired 清理已到期的登记（风险 low，系统发起）：生成 trash_purge 迁移并直接执行。已有迁移进行中时跳过（下次再试）。
func (s *Service) PurgeExpired(ctx context.Context, key string) error {
	var res *PublishResult
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if openMigration(ctx, tx, n) != nil {
			return nil
		}
		items, err := listTrash(ctx, tx, n, `status = 'trashed' AND purge_after <= $1`, s.d.Now())
		if err != nil || len(items) == 0 {
			return err
		}
		res, err = s.purgeMigration(ctx, tx, n, key, items, plan.RiskLow, uuid.Nil)
		return err
	})
	if err != nil || res == nil {
		return err
	}
	return s.ex.Run(ctx, key, res.MigrationID)
}

// nameHolds 收集仍被占用的物理名（第 6.5 节第 3 条）：回收站中未到期的列与表、当前快照中未过期的别名、
// 当前模型中的全部表名与列名（同一次迁移中被释放的名字不能被其他稳定 ID 使用）。
func nameHolds(ctx context.Context, tx pgx.Tx, n store.AppNames, now time.Time) ([]naming.NameHold, error) {
	_, model, err := currentModel(ctx, tx, n)
	if err != nil {
		return nil, err
	}
	var out []naming.NameHold
	items, err := listTrash(ctx, tx, n, `status = 'trashed'`)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		h := naming.NameHold{Table: it.OriginalName, OwnerID: it.ObjectID, Until: it.PurgeAfter, Reason: naming.HoldTrash}
		if it.Kind == "backup" {
			continue
		}
		if it.Kind == "column" {
			if it.Table == "" || it.FieldID == nil {
				continue
			}
			h.Table, h.Column, h.OwnerID = it.Table, it.OriginalName, *it.FieldID
		}
		out = append(out, h)
	}
	for _, t := range model.Tables {
		out = append(out, naming.NameHold{Table: t.Name, OwnerID: t.ObjectID, Reason: naming.HoldReleasedInMigration})
		for _, a := range t.ActiveAliases(now) {
			out = append(out, naming.NameHold{Table: a.Name, OwnerID: t.ObjectID, Until: a.Until, Reason: naming.HoldAlias})
		}
		for _, c := range t.Columns {
			if !strings.HasPrefix(c.FieldID, naming.PrefixField) {
				continue
			}
			out = append(out, naming.NameHold{Table: t.Name, Column: c.Name, OwnerID: c.FieldID, Reason: naming.HoldReleasedInMigration})
			for _, a := range c.ActiveAliases(now) {
				out = append(out, naming.NameHold{Table: t.Name, Column: a.Name, OwnerID: c.FieldID, Until: a.Until, Reason: naming.HoldAlias})
			}
		}
	}
	return out, nil
}

func allTables(m *physical.Model) []*physical.Table {
	out := make([]*physical.Table, 0, len(m.Tables)+len(m.M2M))
	for _, t := range m.Tables {
		out = append(out, t)
	}
	for _, t := range m.M2M {
		out = append(out, t)
	}
	return out
}
