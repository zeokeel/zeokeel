// Package exec 是迁移执行器（规格第 6.7、6.8、6.10 节）：迁移权（current_state 租约 + fencing token、
// migrator-lock 连接上的会话级 advisory lock）、按阶段执行步骤、每步的幂等检查与续跑、锁超时退避与暂停、
// 发布（写快照、发布 DSL、NOTIFY）。任务入口为 migration.run。
package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 任务队列中的迁移任务（第 6.6.1 节第 7 步）。
const (
	JobKind  = "migration.run"
	JobQueue = "maintenance"
)

// Payload 是 migration.run 任务的 payload。
type Payload struct {
	App         string `json:"app"`
	MigrationID string `json:"migration_id"`
}

// ParsePayload 解码任务 payload。
func ParsePayload(b []byte) (Payload, error) {
	var p Payload
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("解码 %s 任务参数: %w", JobKind, err)
	}
	if p.App == "" || p.MigrationID == "" {
		return p, fmt.Errorf("%s 任务参数缺少 app 或 migration_id", JobKind)
	}
	return p, nil
}

// Enqueue 在调用方事务中入队 migration.run（unique_key = migration.run:<迁移 ID>，重复入队被忽略），
// 并通知 zeokeel_jobs。调用方以 zeokeel_app_<key>_rw 执行（与写入 migration 行同一事务）。
func Enqueue(ctx context.Context, q store.DBTX, key, migrationID string, createdBy *uuid.UUID, now time.Time) error {
	payload, err := json.Marshal(Payload{App: key, MigrationID: migrationID})
	if err != nil {
		return err
	}
	app, env, unique := jobFields(key, migrationID)
	_, err = q.Exec(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, env, payload, run_at, status, unique_key, created_by, created_at)
VALUES ($1, $2, $3, $4, $9, $5, $6, 'queued', $7, $8, $6)
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued', 'running') DO NOTHING`,
		uuid.Must(uuid.NewV7()), JobQueue, JobKind, app, payload, now, unique, createdBy, env)
	if err != nil {
		return fmt.Errorf("入队迁移任务: %w", err)
	}
	return store.Notify(ctx, q, store.ChannelJobs, JobQueue)
}

// jobFields 返回迁移任务的 app_key、env 与去重键：key 可以是测试环境的应用引用 "<key>@test"，
// 此时 env = test，去重键带 "test:" 前缀（第 4.5.7 节）。payload 中保留应用引用。
func jobFields(key, migrationID string) (app, env, unique string) {
	app, e := store.SplitAppRef(key)
	unique = JobKind + ":" + migrationID
	if e.IsTest() {
		unique = "test:" + unique
	}
	return app, e.String(), unique
}

// 锁与超时（第 6.8.1 节）。
const (
	DDLLockTimeout      = 200 * time.Millisecond
	DDLStatementTimeout = 30 * time.Second
	DefaultLockRetries  = 20
	DefaultLockBackoff  = 200 * time.Millisecond
	MaxLockBackoff      = 5 * time.Second
)

// Executor 执行迁移。Pool 是 migrator 连接池（zeokeel_migrator）；LockConn 建立 migrator-lock 独立连接（不来自连接池）。
type Executor struct {
	Pool     *pgxpool.Pool
	LockConn func(ctx context.Context) (*pgx.Conn, error)
	Now      func() time.Time
	// LockRetries 是获取锁失败的重试次数（默认 20）；LockBackoff 是首次退避（默认 200ms，按 2^n 增长，上限 5 秒）。
	LockRetries int
	LockBackoff time.Duration
	// Calc 回填计算字段（发布后回填，第 6.11.1 节）；计划含 backfill_calc 步骤时必须配置。
	Calc Calculator
	// BlindIndexer 由密文重算加密字段的盲索引（从回收站恢复字段，第 5.5.10 节）；计划含 backfill_bidx 步骤时必须配置。
	BlindIndexer BlindIndexer
	// BackfillBatch、BackfillSleep：回填批大小（默认 500）与批间休眠（默认 50ms）。
	BackfillBatch int
	BackfillSleep time.Duration
	// InstancesLoaded 报告所有存活实例是否已加载应用的快照 snapshot；nil 时查询 platform.instance。
	InstancesLoaded func(ctx context.Context, app string, snapshot int64) (bool, error)
	// InstanceWait 是实例尚未加载新快照时的等待时间（默认 10 秒）。
	InstanceWait time.Duration

	// failpoint 只在测试中设置：在步骤 "before"（开始前）、"in"（已执行、提交或标记完成前）、"after"（完成后）、
	// "batch"（回填的每批提交后）返回错误以模拟中断。
	failpoint func(point string, seq int) error
	// skipPreflight 只在测试中设置：跳过预检以模拟预检之后数据发生变化。
	skipPreflight bool
}

func (e *Executor) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Executor) fp(point string, seq int) error {
	if e.failpoint == nil {
		return nil
	}
	return e.failpoint(point, seq)
}

// HandleJob 是 migration.run 任务的处理器。
func (e *Executor) HandleJob(ctx context.Context, payload []byte) error {
	p, err := ParsePayload(payload)
	if err != nil {
		return err
	}
	return e.Run(ctx, p.App, p.MigrationID)
}

var (
	errFenced     = errors.New("迁移权已被其他执行器接管（open_migration_id 或 fencing_token 已变化），停止执行")
	errLockFailed = errors.New("获取锁失败")
)

// Run 执行（或续跑）迁移 id。已完成或已中止的迁移直接返回 nil；重复运行的结果与一次运行相同。
func (e *Executor) Run(ctx context.Context, key, id string) error {
	names, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	conn, err := e.LockConn(ctx)
	if err != nil {
		return fmt.Errorf("建立 migrator-lock 连接: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('zeokeel:migrate:' || $1, 0))`, key); err != nil {
		return fmt.Errorf("获取迁移 advisory lock: %w", err)
	}
	r := &run{e: e, key: key, id: id, names: names}
	if err := r.do(ctx); err != nil {
		return err
	}
	return r.markLaunched(ctx)
}

// markLaunched：发布迁移完成后，若应用尚未上线（launched_at 为空）且不在创建中，置 launched_at = now()（幂等，第 6.20.7 节）。
// 创建任务的首次发布（没有前一个版本，FromVersionNo 为空）不算上线：stage = published 由创建任务第 7 步设置，
// stage = draft 保持构建中。该迁移的 migration.run 任务可能在应用变为 active 之后才执行（迁移已完成，重放），因此不能只看状态。
func (r *run) markLaunched(ctx context.Context) error {
	if r.mig == nil || r.mig.Kind != "publish" || r.mig.FromVersionNo == nil || r.names.Env.IsTest() {
		return nil // 只对正式版、且发布前已有版本的发布迁移生效（测试环境的同步不是上线）
	}
	return store.MigratorTx(ctx, r.e.Pool, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.app SET launched_at = now()
 WHERE key = $1 AND launched_at IS NULL AND status NOT IN ('provisioning', 'deleting', 'deleted')`, r.names.Key)
		if err != nil {
			return fmt.Errorf("设置上线时间: %w", err)
		}
		return nil
	})
}

type run struct {
	e     *Executor
	key   string
	id    string
	names store.AppNames
	token int64
	mig   *sysdb.Migration
	plan  *plan.Plan
	cur   int // 当前步骤序号（失败时记录）
}

func (r *run) ownerTx(ctx context.Context, lockTimeout, stmtTimeout time.Duration, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.MigratorTx(ctx, r.e.Pool, store.MigratorTxOptions{Role: r.names.OwnerRole, LockTimeout: lockTimeout, StatementTimeout: stmtTimeout}, fn)
}

func (r *run) do(ctx context.Context) error {
	done, err := r.claim(ctx)
	if err != nil || done {
		return err
	}
	if len(r.plan.Blocked) > 0 {
		return r.failed(ctx, fmt.Errorf("计划被阻止：%s", strings.Join(r.plan.Blocked, "；")))
	}
	if !r.plan.Supported() {
		var kinds []string
		for _, s := range r.plan.UnsupportedSteps() {
			kinds = append(kinds, fmt.Sprintf("#%d %s", s.Seq, s.Kind))
		}
		r.cur = r.plan.UnsupportedSteps()[0].Seq
		return r.failed(ctx, fmt.Errorf("计划包含当前版本尚未支持执行的步骤：%s", strings.Join(kinds, "、")))
	}
	var steps []sysdb.Step
	err = r.ownerTx(ctx, 0, 0, func(ctx context.Context, tx pgx.Tx) (err error) {
		steps, err = sysdb.ListSteps(ctx, tx, r.names, r.id)
		return err
	})
	if err != nil {
		return err
	}
	units := group(steps)
	for i, u := range units {
		if u.done() {
			continue
		}
		last := i == len(units)-1
		var err error
		if u.txn {
			err = r.txnUnit(ctx, u, last)
		} else {
			err = r.onlineUnit(ctx, u.steps[0], last)
		}
		if err != nil {
			return r.failed(ctx, err)
		}
	}
	return nil
}

// unit 是一个执行单元：同一事务组的连续步骤，或一个非事务步骤。
type unit struct {
	txn   bool
	steps []sysdb.Step
}

func (u unit) done() bool {
	for _, s := range u.steps {
		if s.Status != "done" && s.Status != "skipped" {
			return false
		}
	}
	return true
}

func group(steps []sysdb.Step) []unit {
	var out []unit
	for _, s := range steps {
		if s.TxnGroup != nil && len(out) > 0 && out[len(out)-1].txn && *out[len(out)-1].steps[0].TxnGroup == *s.TxnGroup {
			out[len(out)-1].steps = append(out[len(out)-1].steps, s)
			continue
		}
		out = append(out, unit{txn: s.TxnGroup != nil, steps: []sysdb.Step{s}})
	}
	return out
}

// claim 抢占（或续跑时重新取得）迁移权（第 6.7 节），并在首次执行时写入步骤。返回 done = true 表示迁移已结束。
func (r *run) claim(ctx context.Context) (done bool, err error) {
	var abort error
	err = r.ownerTx(ctx, DDLLockTimeout, DDLStatementTimeout, func(ctx context.Context, tx pgx.Tx) error {
		m, err := sysdb.LockMigration(ctx, tx, r.names, r.id)
		if err != nil {
			return err
		}
		r.mig = m
		if m.Status == "completed" || m.Status == "aborted" {
			done = true
			return nil
		}
		var p plan.Plan
		if err := json.Unmarshal(m.Plan, &p); err != nil {
			return fmt.Errorf("解码迁移计划: %w", err)
		}
		r.plan = &p
		st, err := sysdb.LockState(ctx, tx, r.names)
		if err != nil {
			return err
		}
		now := r.e.now()
		switch {
		case st.OpenMigrationID == nil:
			if reason, err := r.baseChanged(ctx, tx, st); err != nil {
				return err
			} else if reason != "" {
				abort = fmt.Errorf("%s，请重新生成计划", reason)
				_, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET status = 'aborted', error = $2, finished_at = $3 WHERE id = $1`,
					r.id, abort.Error(), now)
				return err
			}
			err = tx.QueryRow(ctx, `UPDATE `+r.tbl("current_state")+` SET open_migration_id = $1, fencing_token = fencing_token + 1, updated_at = $2
 WHERE open_migration_id IS NULL RETURNING fencing_token`, r.id, now).Scan(&r.token)
		case *st.OpenMigrationID == r.id:
			err = tx.QueryRow(ctx, `UPDATE `+r.tbl("current_state")+` SET fencing_token = fencing_token + 1, updated_at = $2
 WHERE open_migration_id = $1 RETURNING fencing_token`, r.id, now).Scan(&r.token)
		default:
			status := "未知"
			if other, err := sysdb.GetMigration(ctx, tx, r.names, *st.OpenMigrationID); err == nil {
				status = other.Status
			}
			e := contract.Errorf(contract.CodeConflict, "已有迁移进行中：%s（状态 %s）", *st.OpenMigrationID, status)
			e.Details = map[string]any{"migrationId": *st.OpenMigrationID, "status": status}
			abort = e
			return nil
		}
		if err != nil {
			return fmt.Errorf("抢占迁移权: %w", err)
		}
		_, err = tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET status = 'running', fencing_token = $2, started_at = coalesce(started_at, $3),
       error = NULL, blocked_by = NULL WHERE id = $1`, r.id, r.token, now)
		if err != nil {
			return err
		}
		existing, err := sysdb.ListSteps(ctx, tx, r.names, r.id)
		if err != nil || len(existing) > 0 {
			return err
		}
		return sysdb.InsertSteps(ctx, tx, r.names, materialize(r.id, &p))
	})
	if err != nil {
		return false, err
	}
	if abort != nil {
		return false, abort
	}
	return done, nil
}

// baseChanged 检查草稿仍然基于当前发布版本（第 6.7 节最后一条）；返回非空原因表示应中止。
func (r *run) baseChanged(ctx context.Context, tx pgx.Tx, st *sysdb.State) (string, error) {
	if r.mig.FromSnapshotNo != st.SnapshotNo {
		return fmt.Sprintf("生成计划后快照已变化（%d → %d）", r.mig.FromSnapshotNo, st.SnapshotNo), nil
	}
	if r.mig.Kind != "publish" || r.mig.DraftID == nil {
		return "", nil
	}
	d, err := sysdb.GetVersionByID(ctx, tx, r.names, *r.mig.DraftID)
	if err != nil {
		return "", err
	}
	if d.Status != "draft" {
		return "草稿已不是 draft 状态", nil
	}
	if !sameInt(d.ParentNo, st.PublishedVersionNo) {
		return "草稿不再基于当前发布版本", nil
	}
	if r.plan.ContentHash != "" && d.ContentHash != r.plan.ContentHash {
		return "生成计划后草稿已被修改", nil
	}
	return "", nil
}

func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func materialize(id string, p *plan.Plan) []sysdb.Step {
	out := make([]sysdb.Step, len(p.Steps))
	for i, s := range p.Steps {
		dc, _ := json.Marshal(s.DoneCheck)
		out[i] = sysdb.Step{MigrationID: id, Seq: s.Seq, Phase: string(s.Phase), TxnGroup: s.TxnGroup, Kind: s.Kind,
			Statements: s.Statements, DoneCheck: dc, Status: "pending"}
	}
	return out
}

// planStep 返回序号为 seq 的计划步骤（携带预检说明、回填参数等不写入 migration_step 的信息）。
func (r *run) planStep(seq int) plan.Step {
	for _, s := range r.plan.Steps {
		if s.Seq == seq {
			return s
		}
	}
	return plan.Step{Seq: seq}
}

func (r *run) tbl(t string) string { return pgx.Identifier{r.names.SysSchema, t}.Sanitize() }

// checkFence 确认迁移权仍属于本执行器（第 6.7 节：每一步开始前检查）。
func (r *run) checkFence(ctx context.Context, tx pgx.Tx) error {
	st, err := sysdb.LockState(ctx, tx, r.names)
	if err != nil {
		return err
	}
	if st.OpenMigrationID == nil || *st.OpenMigrationID != r.id || st.FencingToken != r.token {
		return errFenced
	}
	return nil
}

// txnUnit 在一个事务中执行同一事务组的步骤；步骤状态与 DDL 同一事务写入（第 6.8.2 节）。获取锁失败时退避重试（第 6.8.1 节）。
func (r *run) txnUnit(ctx context.Context, u unit, last bool) error {
	for _, s := range u.steps {
		if s.Status != "done" {
			r.cur = s.Seq
			if err := r.e.fp("before", s.Seq); err != nil {
				return err
			}
		}
	}
	retries := r.e.LockRetries
	if retries == 0 {
		retries = DefaultLockRetries
	}
	backoff := r.e.LockBackoff
	if backoff == 0 {
		backoff = DefaultLockBackoff
	}
	timeout := DDLStatementTimeout
	for _, s := range u.steps {
		if t := time.Duration(r.planStep(s.Seq).TimeoutSec) * time.Second; t > timeout {
			timeout = t
		}
	}
	var err error
	for attempt := 0; ; attempt++ {
		err = r.ownerTx(ctx, DDLLockTimeout, timeout, func(ctx context.Context, tx pgx.Tx) error {
			return r.txnBody(ctx, tx, u, last)
		})
		if !isLockTimeout(err) || attempt >= retries {
			break
		}
		d := min(backoff<<attempt, MaxLockBackoff)
		d += time.Duration(rand.Int64N(int64(d)/2 + 1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
	if isLockTimeout(err) {
		return fmt.Errorf("%w：%w", errLockFailed, err)
	}
	if err != nil {
		return err
	}
	r.cur = 0 // 已提交：之后的中断不改变步骤状态
	for _, s := range u.steps {
		if s.Status != "done" {
			if err := r.e.fp("after", s.Seq); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *run) txnBody(ctx context.Context, tx pgx.Tx, u unit, last bool) error {
	if err := r.checkFence(ctx, tx); err != nil {
		return err
	}
	now := r.e.now()
	if u.steps[0].Phase == string(plan.PhaseSwitch) {
		if err := r.lockTables(ctx, tx, u); err != nil {
			return err
		}
	}
	for _, s := range u.steps {
		if s.Status == "done" {
			continue
		}
		r.cur = s.Seq
		if s.Kind == plan.StepPublish {
			if err := r.publish(ctx, tx, now); err != nil {
				return err
			}
		} else if s.Kind == plan.StepBIEnable {
			if err := r.enableBI(ctx, tx); err != nil {
				return fmt.Errorf("步骤 #%d %s: %w", s.Seq, s.Kind, err)
			}
		} else {
			for _, stmt := range s.Statements {
				if _, err := tx.Exec(ctx, stmt); err != nil {
					return fmt.Errorf("步骤 #%d %s: %w", s.Seq, s.Kind, err)
				}
			}
		}
		if err := sysdb.SetStepStatus(ctx, tx, r.names, r.id, s.Seq, "done", "", now); err != nil {
			return err
		}
		if err := r.e.fp("in", s.Seq); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET phase = $2 WHERE id = $1`, r.id, u.steps[0].Phase); err != nil {
		return err
	}
	if last {
		return r.complete(ctx, tx, now)
	}
	return nil
}

// enableBI 以 zeokeel_migrator 建 BI schema 与登录角色（幂等，第 6.18 节），然后恢复为属主角色。
func (r *run) enableBI(ctx context.Context, tx pgx.Tx) error {
	if err := store.EnableAppBI(ctx, tx, r.names.Key); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{r.names.OwnerRole}.Sanitize())
	return err
}

// lockTables 在 switch 事务中按表 OID 升序显式加锁（第 6.8.1 节）。
func (r *run) lockTables(ctx context.Context, tx pgx.Tx, u unit) error {
	var tables []string
	for _, s := range u.steps {
		if s.Status != "done" && len(s.Statements) > 0 {
			tables = append(tables, tableOf(s))
		}
	}
	if len(tables) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relname = ANY ($2) AND c.relkind IN ('r', 'p') ORDER BY c.oid`, r.names.Schema, tables)
	if err != nil {
		return err
	}
	ordered, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, t := range ordered {
		if _, err := tx.Exec(ctx, "LOCK TABLE "+pgx.Identifier{r.names.Schema, t}.Sanitize()+" IN ACCESS EXCLUSIVE MODE"); err != nil {
			return err
		}
	}
	return nil
}

// tableOf 返回步骤涉及的表：取自 done_check 或计划。
func tableOf(s sysdb.Step) string {
	var dc plan.DoneCheck
	_ = json.Unmarshal(s.DoneCheck, &dc)
	if dc.Table != "" {
		return dc.Table
	}
	return stepTable(s)
}

// stepTable 从语句中取出 "app_<key>"."<表>" 的表名（步骤行本身不存表名）。
func stepTable(s sysdb.Step) string {
	for _, stmt := range s.Statements {
		if i := strings.Index(stmt, `"."`); i >= 0 {
			rest := stmt[i+3:]
			if j := strings.IndexByte(rest, '"'); j >= 0 {
				return rest[:j]
			}
		}
	}
	return ""
}

// publish 写入新快照、发布 DSL 版本、更新 current_state 并 NOTIFY（第 6.10 节第 1 步，随提交送达）。
func (r *run) publish(ctx context.Context, tx pgx.Tx, now time.Time) error {
	st, err := sysdb.LockState(ctx, tx, r.names)
	if err != nil {
		return err
	}
	snapNo := st.SnapshotNo + 1
	ver := 1
	if st.PublishedVersionNo != nil {
		ver = *st.PublishedVersionNo + 1
	}
	model, err := json.Marshal(r.plan.Target)
	if err != nil {
		return err
	}
	if err := sysdb.InsertSnapshot(ctx, tx, r.names, &sysdb.Snapshot{No: snapNo, DSLVersionNo: &ver, MigrationID: &r.id, Reason: "publish",
		Model: model, CreatedAt: now}); err != nil {
		return err
	}
	if pc := r.plan.Publish; pc != nil {
		if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("dsl_version")+` SET status = 'superseded' WHERE status = 'published'`); err != nil {
			return err
		}
		vid := uuid.Must(uuid.NewV7())
		_, err := tx.Exec(ctx, `INSERT INTO `+r.tbl("dsl_version")+` (id, version_no, parent_no, status, content, sources, content_hash, migration_id,
       created_by, created_at, updated_by, updated_at, published_by, published_at)
VALUES ($1, $2, $3, 'published', $4, $5, $6, $7, $8, $9, $8, $9, $8, $9)`, vid, ver, st.PublishedVersionNo, pc.Content, pc.Sources,
			pc.ContentHash, r.id, r.mig.CreatedBy, now)
		if err != nil {
			return fmt.Errorf("写入 DSL 版本: %w", err)
		}
		if err := sysdb.SyncResources(ctx, tx, r.names, vid); err != nil {
			return err
		}
	} else if r.mig.DraftID != nil {
		publisher := r.mig.CreatedBy
		if r.mig.ApprovedBy != nil {
			publisher = *r.mig.ApprovedBy
		}
		if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("dsl_version")+` SET status = 'superseded' WHERE status = 'published'`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE `+r.tbl("dsl_version")+` SET status = 'published', version_no = $2, migration_id = $3,
       published_by = $4, published_at = $5 WHERE id = $1 AND status = 'draft'`, *r.mig.DraftID, ver, r.id, publisher, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("发布失败：草稿已不存在或已不是 draft 状态")
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("current_state")+` SET snapshot_no = $1, published_version_no = $2, updated_at = $3`,
		snapNo, ver, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET to_version_no = $2, to_snapshot_no = $3 WHERE id = $1`, r.id, ver, snapNo); err != nil {
		return err
	}
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventDSLPublished, App: r.key, Snapshot: snapNo})
}

// complete 结束迁移并释放迁移权。
func (r *run) complete(ctx context.Context, tx pgx.Tx, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET status = 'completed', finished_at = $2, error = NULL WHERE id = $1`, r.id, now); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE `+r.tbl("current_state")+` SET open_migration_id = NULL, updated_at = $2 WHERE open_migration_id = $1`, r.id, now)
	return err
}

// onlineUnit 执行一个非事务步骤（预检、CIC、DROP INDEX CONCURRENTLY、VALIDATE），先按 done_check 判断是否已完成（第 6.8.2 节）。
func (r *run) onlineUnit(ctx context.Context, s sysdb.Step, last bool) error {
	r.cur = s.Seq
	if err := r.e.fp("before", s.Seq); err != nil {
		return err
	}
	if err := r.ownerTx(ctx, 0, 0, r.checkFence); err != nil {
		return err
	}
	var dc plan.DoneCheck
	if err := json.Unmarshal(s.DoneCheck, &dc); err != nil {
		return fmt.Errorf("步骤 #%d 的 done_check: %w", s.Seq, err)
	}
	if err := r.online(ctx, s, dc); err != nil {
		return fmt.Errorf("步骤 #%d %s: %w", s.Seq, s.Kind, err)
	}
	if err := r.e.fp("in", s.Seq); err != nil {
		return err
	}
	err := r.ownerTx(ctx, DDLLockTimeout, DDLStatementTimeout, func(ctx context.Context, tx pgx.Tx) error {
		if err := r.checkFence(ctx, tx); err != nil {
			return err
		}
		if err := sysdb.SetStepStatus(ctx, tx, r.names, r.id, s.Seq, "done", "", r.e.now()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET phase = $2 WHERE id = $1`, r.id, s.Phase); err != nil {
			return err
		}
		if last {
			return r.complete(ctx, tx, r.e.now())
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.cur = 0
	return r.e.fp("after", s.Seq)
}

func (r *run) online(ctx context.Context, s sysdb.Step, dc plan.DoneCheck) error {
	switch s.Kind {
	case plan.StepCheckDuplicates, plan.StepCheckDangling, plan.StepCheckNulls, plan.StepCheckEnum, plan.StepCheckConversion, plan.StepCheckValues:
		if r.e.skipPreflight {
			return nil
		}
		return r.preflight(ctx, s)
	case plan.StepBackfill:
		return r.backfill(ctx, s)
	case plan.StepBackup:
		return r.backup(ctx, s)
	case plan.StepBackfillCalc:
		return r.backfillCalc(ctx, s, r.planStep(s.Seq))
	case plan.StepBackfillBlindIndex:
		return r.backfillBlindIndex(ctx, s, r.planStep(s.Seq))
	case plan.StepCIC:
		exists, valid, err := introspect.IndexState(ctx, r.e.Pool, dc.Schema, dc.Index)
		if err != nil {
			return err
		}
		if exists && valid {
			return nil
		}
		drop := "DROP INDEX CONCURRENTLY IF EXISTS " + pgx.Identifier{dc.Schema, dc.Index}.Sanitize()
		if exists {
			if err := r.exclusive(ctx, drop); err != nil {
				return err
			}
		}
		if err := r.exclusive(ctx, s.Statements...); err != nil {
			// 失败的 CIC 留下的 INVALID 索引（唯一索引仍会对新写入强制唯一）必须立即删除（第 6.8.1 节）。
			if derr := r.exclusive(context.WithoutCancel(ctx), drop); derr != nil {
				return fmt.Errorf("%w；删除无效索引也失败: %v", err, derr)
			}
			return err
		}
		return nil
	case plan.StepDropIndex:
		return r.exclusive(ctx, s.Statements...)
	case plan.StepSwapIndex:
		// 换上重建的索引（ADR-535）。可重入：临时索引已不存在、原名索引有效，说明已经换上（崩溃发生在写入状态之前），
		// 不能再执行 DROP（那会删掉刚换上的新索引）。
		tmpExists, _, err := introspect.IndexState(ctx, r.e.Pool, dc.Schema, plan.RebuildTempName(dc.Index))
		if err != nil {
			return err
		}
		if !tmpExists {
			exists, valid, err := introspect.IndexState(ctx, r.e.Pool, dc.Schema, dc.Index)
			if err != nil {
				return err
			}
			if exists && valid {
				return nil
			}
			return fmt.Errorf("重建索引 %s：临时索引 %s 不存在", dc.Index, plan.RebuildTempName(dc.Index))
		}
		return r.exclusive(ctx, s.Statements...)
	case plan.StepValidate:
		exists, validated, err := introspect.ConstraintState(ctx, r.e.Pool, dc.Schema, dc.Table, dc.Constraint)
		if err != nil {
			return err
		}
		if exists && validated {
			return nil
		}
		return r.ownerTx(ctx, 0, 0, func(ctx context.Context, tx pgx.Tx) error {
			for _, stmt := range s.Statements {
				if _, err := tx.Exec(ctx, stmt); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return fmt.Errorf("当前版本尚未支持执行步骤 %s", s.Kind)
}

// exclusive 在从 migrator 池独占取出的连接上以应用 owner 执行不能在事务块中执行的语句（第 4.2.3 节例外、第 6.8.1 节）。
func (r *run) exclusive(ctx context.Context, stmts ...string) error {
	return store.WithExclusiveConn(ctx, r.e.Pool, store.ExclusiveConnOptions{Role: r.names.OwnerRole}, func(ctx context.Context, conn *pgx.Conn) error {
		for _, s := range stmts {
			if _, err := conn.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
}

// preflight 以应用 migrator 在只读事务中执行预检查询；有结果行时失败并列出样例（第 6.6.4 节）。
func (r *run) preflight(ctx context.Context, s sysdb.Step) error {
	var samples []string
	var total int64
	err := store.MigratorTx(ctx, r.e.Pool, store.MigratorTxOptions{Role: r.names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET TRANSACTION READ ONLY"); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, s.Statements[0])
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				return err
			}
			if s.Kind == plan.StepCheckConversion && len(vals) == 2 {
				// 第二列是 count(*) OVER ()：转换失败的总行数。
				total, _ = vals[1].(int64)
				vals = vals[:1]
			}
			samples = append(samples, fmt.Sprint(vals...))
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if len(samples) == 0 {
		return nil
	}
	what := r.planStep(s.Seq).Message
	if what == "" {
		what = "预检查询返回了结果"
	}
	n := len(samples)
	if s.Kind == plan.StepCheckConversion && total > 0 {
		n = int(total)
	}
	return fmt.Errorf("预检失败：%s（%d 行），样例：%s", what, n, strings.Join(samples, "；"))
}

// failed 记录失败：获取锁失败时暂停并记录阻塞会话，迁移权被接管时不写任何状态，其余情况把步骤与迁移标记为 failed。
func (r *run) failed(ctx context.Context, cause error) error {
	if errors.Is(cause, errFenced) {
		return cause
	}
	ctx = context.WithoutCancel(ctx)
	now := r.e.now()
	if errors.Is(cause, errLockFailed) {
		blocked := r.blockers(ctx)
		err := r.ownerTx(ctx, 0, 0, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET status = 'paused', blocked_by = $2, error = $3 WHERE id = $1`,
				r.id, blocked, cause.Error())
			return err
		})
		if err != nil {
			return errors.Join(cause, err)
		}
		return fmt.Errorf("迁移已暂停：%w", cause)
	}
	err := r.ownerTx(ctx, 0, 0, func(ctx context.Context, tx pgx.Tx) error {
		if r.cur > 0 {
			if err := sysdb.SetStepStatus(ctx, tx, r.names, r.id, r.cur, "failed", cause.Error(), now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration")+` SET status = 'failed', error = $2 WHERE id = $1 AND status <> 'completed'`,
			r.id, cause.Error())
		return err
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// blockers 读取持有应用业务表锁的其他会话（以 zeokeel_migrator 本身执行，依赖 pg_read_all_stats，第 6.8.1 节）。
func (r *run) blockers(ctx context.Context) json.RawMessage {
	var out json.RawMessage
	err := r.e.Pool.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('pid', a.pid, 'query', a.query, 'xact_start', a.xact_start)), '[]')
  FROM pg_stat_activity a
 WHERE a.pid <> pg_backend_pid() AND a.pid IN (
       SELECT l.pid FROM pg_locks l JOIN pg_class c ON c.oid = l.relation JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = $1 AND l.granted)`, r.names.Schema).Scan(&out)
	if err != nil {
		return json.RawMessage(`[]`)
	}
	return out
}

func isLockTimeout(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "55P03"
}
