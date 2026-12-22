// Package sysdb 创建应用系统表（规格第 4.6 节、第 6.17 节、第 6.19.1 节第 4 步），
// 并提供迁移引擎使用的系统表读写（dsl_version、schema_snapshot、current_state、migration、migration_step）。
package sysdb

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed sys.sql
var sysSQL string

// Tables 是第 4.6 节 "应用系统表索引" 中的全部表。
var Tables = []string{"dsl_version", "schema_snapshot", "current_state", "migration", "migration_step", "trash", "role_binding",
	"record_share", "files", "file_link", "search_doc", "record_history", "counter", "comment", "idempotency", "outbox",
	"flow_instance", "flow_step", "approval_instance", "approval_task", "saved_view", "webhook_state", "audit", "intercepted_effect", "secret", "posting_entry", "inbound_log", "sla_clock", "dsl_resource"}

// 预建分区的月数（当前月与未来 3 个月，第 6.19.1 节第 4 步）。
const partitionMonthsAhead = 3

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

func tbl(n store.AppNames, t string) string { return ident(n.SysSchema) + "." + t }

// Provisioned 报告系统表是否已创建（以 current_state 为准）。
func Provisioned(ctx context.Context, q store.DBTX, key string) (bool, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, n.SysSchema+".current_state").Scan(&ok); err != nil {
		return false, fmt.Errorf("检查系统表: %w", err)
	}
	return ok, nil
}

// CreateSystemTables 在 tx 中以应用 owner 创建全部系统表（rw 权限逐表授予）、分区表的当前与未来 3 个月分区、
// round_half_even，并插入快照号 0（空模型，reason = provision）与 current_state 初始行。
// 系统表已存在时跳过建表（任务可从头续跑），执行可重复的升级语句并补建分区。
func CreateSystemTables(ctx context.Context, tx pgx.Tx, key string, now time.Time) error {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ident(n.OwnerRole)); err != nil {
		return fmt.Errorf("切换到 %s: %w", n.OwnerRole, err)
	}
	done, err := Provisioned(ctx, tx, key)
	if err != nil {
		return err
	}
	if !done {
		sql := strings.NewReplacer("{{sys}}", ident(n.SysSchema), "{{rw}}", ident(n.RWRole)).Replace(sysSQL)
		if _, err := tx.Exec(ctx, sql); err != nil {
			return fmt.Errorf("创建系统表: %w", err)
		}
	} else {
		// 已存在的系统表（续跑、测试环境重建）补齐到当前结构：旧版本建的测试环境由此自愈（ADR-102）。
		sql := strings.NewReplacer("{{sys}}", ident(n.SysSchema), "{{rw}}", ident(n.RWRole)).Replace(upgradeSQL)
		if _, err := tx.Exec(ctx, sql); err != nil {
			return fmt.Errorf("升级已存在的系统表: %w", err)
		}
	}
	if err := execChainDDL(ctx, tx, key); err != nil {
		return err
	}
	for _, t := range []string{"audit", "record_history"} {
		if err := store.EnsureMonthlyPartitions(ctx, tx, n.SysSchema, t, now, partitionMonthsAhead); err != nil {
			return err
		}
	}
	if err := store.CreateRoundHalfEven(ctx, tx, key); err != nil {
		return err
	}
	if done {
		return nil
	}
	model, err := json.Marshal(physical.Empty(key))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+tbl(n, "schema_snapshot")+` (snapshot_no, reason, model, created_at) VALUES (0, 'provision', $1, $2)`,
		model, now); err != nil {
		return fmt.Errorf("写入快照 0: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+tbl(n, "current_state")+` (snapshot_no, updated_at) VALUES (0, $1)`, now); err != nil {
		return fmt.Errorf("写入 current_state: %w", err)
	}
	return nil
}

// EnsureAuditChain 以应用 owner 为应用审计启用哈希链（第 10.8.1 节；store.AppAuditChain(key).DDL()，可重复执行）。
// CreateSystemTables 已包含这一步；本函数供 zeokeel upgrade 为启用哈希链之前创建的应用补建。tx 为迁移器事务，结束时角色为应用 owner。
func EnsureAuditChain(ctx context.Context, tx pgx.Tx, key string) error {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ident(n.OwnerRole)); err != nil {
		return fmt.Errorf("切换到 %s: %w", n.OwnerRole, err)
	}
	return execChainDDL(ctx, tx, key)
}

func execChainDDL(ctx context.Context, tx pgx.Tx, key string) error {
	c, err := store.AppAuditChain(key)
	if err != nil {
		return err
	}
	for _, s := range c.DDL() {
		if _, err := tx.Exec(ctx, s); err != nil {
			return fmt.Errorf("启用审计哈希链: %w", err)
		}
	}
	return nil
}

// State 是 current_state 的唯一一行。
type State struct {
	SnapshotNo         int64
	PublishedVersionNo *int
	OpenMigrationID    *string
	FencingToken       int64
	UpdatedAt          time.Time
}

// GetState 读取 current_state；forUpdate 为 true 时加行锁。
func GetState(ctx context.Context, q store.DBTX, n store.AppNames) (*State, error) {
	return getState(ctx, q, n, "")
}

// LockState 读取 current_state 并加 FOR UPDATE 锁（迁移权检查、发布）。
func LockState(ctx context.Context, q store.DBTX, n store.AppNames) (*State, error) {
	return getState(ctx, q, n, " FOR UPDATE")
}

func getState(ctx context.Context, q store.DBTX, n store.AppNames, lock string) (*State, error) {
	var s State
	err := q.QueryRow(ctx, `SELECT snapshot_no, published_version_no, open_migration_id, fencing_token, updated_at FROM `+
		tbl(n, "current_state")+lock).Scan(&s.SnapshotNo, &s.PublishedVersionNo, &s.OpenMigrationID, &s.FencingToken, &s.UpdatedAt)
	if err != nil {
		return nil, notFound(err, "读取 current_state")
	}
	return &s, nil
}

func notFound(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// Snapshot 是 schema_snapshot 的一行。
type Snapshot struct {
	No           int64
	DSLVersionNo *int
	MigrationID  *string
	Reason       string
	Model        json.RawMessage
	CreatedAt    time.Time
}

// GetSnapshot 读取快照。
func GetSnapshot(ctx context.Context, q store.DBTX, n store.AppNames, no int64) (*Snapshot, error) {
	s := Snapshot{No: no}
	err := q.QueryRow(ctx, `SELECT dsl_version_no, migration_id, reason, model, created_at FROM `+tbl(n, "schema_snapshot")+
		` WHERE snapshot_no = $1`, no).Scan(&s.DSLVersionNo, &s.MigrationID, &s.Reason, &s.Model, &s.CreatedAt)
	if err != nil {
		return nil, notFound(err, "读取快照")
	}
	return &s, nil
}

// InsertSnapshot 写入快照。
func InsertSnapshot(ctx context.Context, q store.DBTX, n store.AppNames, s *Snapshot) error {
	_, err := q.Exec(ctx, `INSERT INTO `+tbl(n, "schema_snapshot")+` (snapshot_no, dsl_version_no, migration_id, reason, model, created_at)
VALUES ($1, $2, $3, $4, $5, $6)`, s.No, s.DSLVersionNo, s.MigrationID, s.Reason, s.Model, s.CreatedAt)
	if err != nil {
		return fmt.Errorf("写入快照 %d: %w", s.No, err)
	}
	return nil
}

// Version 是 dsl_version 的一行。
type Version struct {
	ID          uuid.UUID
	VersionNo   *int
	ParentNo    *int
	Status      string // draft | published | superseded | discarded
	Content     json.RawMessage
	Sources     map[string]string
	ContentHash string
	MigrationID *string
	CreatedBy   uuid.UUID
	CreatedAt   time.Time
	UpdatedBy   uuid.UUID
	UpdatedAt   time.Time
	PublishedBy *uuid.UUID
	PublishedAt *time.Time
}

const versionCols = `id, version_no, parent_no, status, content, sources, content_hash, migration_id, created_by, created_at,
       updated_by, updated_at, published_by, published_at, ` + resourcesFresh

// resourcesFresh 判断 dsl_resource 的行与整份 sources 是否一致（ADR-511）：写行时记下 sources 的 md5；
// 旧版本程序（回退后）只改 sources、不动这一列，于是不一致，读取回到整份 sources。
const resourcesFresh = `coalesce(resources_hash = md5(sources::text), false)`

func scanVersion(row pgx.Row) (*Version, bool, error) {
	var v Version
	var fresh bool
	err := row.Scan(&v.ID, &v.VersionNo, &v.ParentNo, &v.Status, &v.Content, &v.Sources, &v.ContentHash, &v.MigrationID,
		&v.CreatedBy, &v.CreatedAt, &v.UpdatedBy, &v.UpdatedAt, &v.PublishedBy, &v.PublishedAt, &fresh)
	if err != nil {
		return nil, false, err
	}
	return &v, fresh, nil
}

// readVersion 读一个版本；逐资源行与 sources 一致时以逐资源行为准（ADR-511）。
func readVersion(ctx context.Context, q store.DBTX, n store.AppNames, what, where string, args ...any) (*Version, error) {
	v, fresh, err := scanVersion(q.QueryRow(ctx, `SELECT `+versionCols+` FROM `+tbl(n, "dsl_version")+` WHERE `+where, args...))
	if err != nil {
		return nil, notFound(err, what)
	}
	if !fresh {
		return v, nil
	}
	rows, err := q.Query(ctx, `SELECT resource_id, source FROM `+tbl(n, "dsl_resource")+` WHERE version_id = $1`, v.ID)
	if err != nil {
		return nil, fmt.Errorf("%s: 读取逐资源文本: %w", what, err)
	}
	defer rows.Close()
	src := map[string]string{}
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, fmt.Errorf("%s: 读取逐资源文本: %w", what, err)
		}
		src[id] = text
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: 读取逐资源文本: %w", what, err)
	}
	v.Sources = src
	return v, nil
}

// GetDraftResource 读取草稿中一个资源的原始文本（ADR-511）；没有草稿或草稿中没有这个资源时返回 store.ErrNotFound。
func GetDraftResource(ctx context.Context, q store.DBTX, n store.AppNames, resourceID string) (string, error) {
	var src *string
	err := q.QueryRow(ctx, `SELECT CASE WHEN `+resourcesFresh+` THEN r.source ELSE v.sources ->> $1 END
  FROM `+tbl(n, "dsl_version")+` v LEFT JOIN `+tbl(n, "dsl_resource")+` r ON r.version_id = v.id AND r.resource_id = $1
 WHERE v.status = 'draft'`, resourceID).Scan(&src)
	if err != nil {
		return "", notFound(err, "读取草稿资源")
	}
	if src == nil {
		return "", fmt.Errorf("草稿中没有资源 %s: %w", resourceID, store.ErrNotFound)
	}
	return *src, nil
}

// SyncResources 把版本 id 的整份 sources 同步到 dsl_resource（ADR-511）：删去已不存在的资源，只重写文本变了的资源，
// 并记下 sources 的 md5 表示两者一致。直接写 dsl_version 的地方（发布、存储转换）写完后调用它。
func SyncResources(ctx context.Context, q store.DBTX, n store.AppNames, id uuid.UUID) error {
	t := tbl(n, "dsl_resource")
	_, err := q.Exec(ctx, `WITH v AS (SELECT sources FROM `+tbl(n, "dsl_version")+` WHERE id = $1),
src AS (SELECT key AS resource_id, value AS source, encode(sha256(convert_to(value, 'UTF8')), 'hex') AS source_hash FROM v, jsonb_each_text(v.sources)),
del AS (DELETE FROM `+t+` r WHERE r.version_id = $1 AND NOT EXISTS (SELECT 1 FROM src WHERE src.resource_id = r.resource_id)),
up AS (INSERT INTO `+t+` AS r (version_id, resource_id, source, source_hash) SELECT $1, resource_id, source, source_hash FROM src
  ON CONFLICT (version_id, resource_id) DO UPDATE SET source = EXCLUDED.source, source_hash = EXCLUDED.source_hash
  WHERE r.source_hash <> EXCLUDED.source_hash)
UPDATE `+tbl(n, "dsl_version")+` SET resources_hash = md5(sources::text) WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("同步逐资源文本: %w", err)
	}
	return nil
}

// GetDraft 读取当前草稿；没有时返回 store.ErrNotFound。
func GetDraft(ctx context.Context, q store.DBTX, n store.AppNames) (*Version, error) {
	return readVersion(ctx, q, n, "读取草稿", "status = 'draft'")
}

// GetVersion 按版本号读取已发布（或已被取代）的版本。
func GetVersion(ctx context.Context, q store.DBTX, n store.AppNames, no int) (*Version, error) {
	return readVersion(ctx, q, n, "读取 DSL 版本", "version_no = $1", no)
}

// GetVersionByID 按 ID 读取版本。
func GetVersionByID(ctx context.Context, q store.DBTX, n store.AppNames, id uuid.UUID) (*Version, error) {
	return readVersion(ctx, q, n, "读取 DSL 版本", "id = $1", id)
}

// ListVersions 返回已发布的版本（不含内容），版本号降序。
func ListVersions(ctx context.Context, q store.DBTX, n store.AppNames, limit int) ([]Version, error) {
	rows, err := q.Query(ctx, `SELECT id, version_no, parent_no, status, content_hash, migration_id, created_by, created_at, published_by, published_at
  FROM `+tbl(n, "dsl_version")+` WHERE version_no IS NOT NULL ORDER BY version_no DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("读取版本历史: %w", err)
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.ID, &v.VersionNo, &v.ParentNo, &v.Status, &v.ContentHash, &v.MigrationID, &v.CreatedBy, &v.CreatedAt,
			&v.PublishedBy, &v.PublishedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SaveDraft 保存草稿：已有草稿时更新内容，否则插入（每个应用最多一个草稿）。v.ID、CreatedBy、CreatedAt 回填。
func SaveDraft(ctx context.Context, q store.DBTX, n store.AppNames, v *Version) error {
	id := uuid.Must(uuid.NewV7())
	err := q.QueryRow(ctx, `INSERT INTO `+tbl(n, "dsl_version")+` AS d
  (id, parent_no, status, content, sources, content_hash, created_by, created_at, updated_by, updated_at)
VALUES ($1, $2, 'draft', $3, $4, $5, $6, $7, $6, $7)
ON CONFLICT (status) WHERE status = 'draft' DO UPDATE
  SET parent_no = EXCLUDED.parent_no, content = EXCLUDED.content, sources = EXCLUDED.sources,
      content_hash = EXCLUDED.content_hash, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
RETURNING d.id, d.created_by, d.created_at`, id, v.ParentNo, v.Content, v.Sources, v.ContentHash, v.UpdatedBy, v.UpdatedAt).
		Scan(&v.ID, &v.CreatedBy, &v.CreatedAt)
	if err != nil {
		return fmt.Errorf("保存草稿: %w", err)
	}
	if err := SyncResources(ctx, q, n, v.ID); err != nil {
		return fmt.Errorf("保存草稿: %w", err)
	}
	v.Status = "draft"
	return nil
}

// Migration 是 migration 的一行。
type Migration struct {
	ID             string
	Kind           string
	Status         string
	DraftID        *uuid.UUID
	FromVersionNo  *int
	ToVersionNo    *int
	FromSnapshotNo int64
	ToSnapshotNo   *int64
	Plan           json.RawMessage
	PlanText       string
	Risk           string
	Options        json.RawMessage
	FencingToken   *int64
	Phase          *string
	BlockedBy      json.RawMessage
	Error          *string
	CreatedBy      uuid.UUID
	CreatedAt      time.Time
	ApprovedBy     *uuid.UUID
	ApprovedAt     *time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
}

const migrationCols = `id, kind, status, draft_id, from_version_no, to_version_no, from_snapshot_no, to_snapshot_no, plan, plan_text, risk,
       options, fencing_token, phase, blocked_by, error, created_by, created_at, approved_by, approved_at, started_at, finished_at`

func scanMigration(row pgx.Row) (*Migration, error) {
	var m Migration
	err := row.Scan(&m.ID, &m.Kind, &m.Status, &m.DraftID, &m.FromVersionNo, &m.ToVersionNo, &m.FromSnapshotNo, &m.ToSnapshotNo,
		&m.Plan, &m.PlanText, &m.Risk, &m.Options, &m.FencingToken, &m.Phase, &m.BlockedBy, &m.Error, &m.CreatedBy, &m.CreatedAt,
		&m.ApprovedBy, &m.ApprovedAt, &m.StartedAt, &m.FinishedAt)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// InsertMigration 写入迁移行。
func InsertMigration(ctx context.Context, q store.DBTX, n store.AppNames, m *Migration) error {
	if m.Options == nil {
		m.Options = json.RawMessage(`{}`)
	}
	_, err := q.Exec(ctx, `INSERT INTO `+tbl(n, "migration")+` (id, kind, status, draft_id, from_version_no, to_version_no, from_snapshot_no,
  plan, plan_text, risk, options, created_by, created_at, approved_by, approved_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		m.ID, m.Kind, m.Status, m.DraftID, m.FromVersionNo, m.ToVersionNo, m.FromSnapshotNo, m.Plan, m.PlanText, m.Risk, m.Options,
		m.CreatedBy, m.CreatedAt, m.ApprovedBy, m.ApprovedAt)
	if err != nil {
		return fmt.Errorf("写入迁移 %s: %w", m.ID, err)
	}
	return nil
}

// GetMigration 读取迁移。
func GetMigration(ctx context.Context, q store.DBTX, n store.AppNames, id string) (*Migration, error) {
	m, err := scanMigration(q.QueryRow(ctx, `SELECT `+migrationCols+` FROM `+tbl(n, "migration")+` WHERE id = $1`, id))
	if err != nil {
		return nil, notFound(err, "读取迁移")
	}
	return m, nil
}

// LockMigration 读取迁移并加 FOR UPDATE 锁。
func LockMigration(ctx context.Context, q store.DBTX, n store.AppNames, id string) (*Migration, error) {
	m, err := scanMigration(q.QueryRow(ctx, `SELECT `+migrationCols+` FROM `+tbl(n, "migration")+` WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return nil, notFound(err, "读取迁移")
	}
	return m, nil
}

// ListMigrations 按创建时间倒序返回迁移。
func ListMigrations(ctx context.Context, q store.DBTX, n store.AppNames, limit int) ([]Migration, error) {
	rows, err := q.Query(ctx, `SELECT `+migrationCols+` FROM `+tbl(n, "migration")+` ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("读取迁移列表: %w", err)
	}
	defer rows.Close()
	var out []Migration
	for rows.Next() {
		m, err := scanMigration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// Step 是 migration_step 的一行。
type Step struct {
	MigrationID string
	Seq         int
	Phase       string
	TxnGroup    *int
	Kind        string
	Statements  []string
	DoneCheck   json.RawMessage
	Status      string // pending | running | done | failed | skipped
	Progress    json.RawMessage
	Attempts    int
	LastError   *string
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// InsertSteps 写入步骤（只由迁移器写入）。
func InsertSteps(ctx context.Context, q store.DBTX, n store.AppNames, steps []Step) error {
	for _, s := range steps {
		if s.Statements == nil {
			s.Statements = []string{}
		}
		if s.Status == "" {
			s.Status = "pending"
		}
		_, err := q.Exec(ctx, `INSERT INTO `+tbl(n, "migration_step")+` (migration_id, seq, phase, txn_group, kind, statements, done_check, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, s.MigrationID, s.Seq, s.Phase, s.TxnGroup, s.Kind, s.Statements, s.DoneCheck, s.Status)
		if err != nil {
			return fmt.Errorf("写入步骤 %d: %w", s.Seq, err)
		}
	}
	return nil
}

// ListSteps 按序号返回迁移的全部步骤。
func ListSteps(ctx context.Context, q store.DBTX, n store.AppNames, migrationID string) ([]Step, error) {
	rows, err := q.Query(ctx, `SELECT migration_id, seq, phase, txn_group, kind, statements, done_check, status, progress, attempts,
       last_error, started_at, finished_at FROM `+tbl(n, "migration_step")+` WHERE migration_id = $1 ORDER BY seq`, migrationID)
	if err != nil {
		return nil, fmt.Errorf("读取步骤: %w", err)
	}
	defer rows.Close()
	var out []Step
	for rows.Next() {
		var s Step
		if err := rows.Scan(&s.MigrationID, &s.Seq, &s.Phase, &s.TxnGroup, &s.Kind, &s.Statements, &s.DoneCheck, &s.Status, &s.Progress,
			&s.Attempts, &s.LastError, &s.StartedAt, &s.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SetStepStatus 更新步骤状态：running 时记录开始时间并增加尝试次数，done / skipped 时记录完成时间，failed 时记录错误。
func SetStepStatus(ctx context.Context, q store.DBTX, n store.AppNames, migrationID string, seq int, status, lastErr string, now time.Time) error {
	var errArg *string
	if lastErr != "" {
		errArg = &lastErr
	}
	_, err := q.Exec(ctx, `UPDATE `+tbl(n, "migration_step")+` SET status = $3,
       attempts = attempts + CASE WHEN $3 IN ('running', 'failed') AND status <> 'running' THEN 1 ELSE 0 END,
       started_at = CASE WHEN $3 = 'running' THEN $5 ELSE started_at END,
       finished_at = CASE WHEN $3 IN ('done', 'skipped') THEN $5 ELSE finished_at END,
       last_error = CASE WHEN $3 = 'failed' THEN $4 ELSE last_error END
 WHERE migration_id = $1 AND seq = $2`, migrationID, seq, status, errArg, now)
	if err != nil {
		return fmt.Errorf("更新步骤 %d: %w", seq, err)
	}
	return nil
}
