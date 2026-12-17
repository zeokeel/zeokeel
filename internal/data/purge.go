package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 软删除记录清理任务（第 7.8 节；与回收站清理同时，每天 03:00 由 cmd/zeokeel 按应用入队）。
const (
	PurgeJobKind  = "data.purge_deleted"
	PurgeJobQueue = "maintenance"
	// DefaultTrashDays 是 retention.trashDays 的默认值。
	DefaultTrashDays = 30
	purgeBatch       = 500
)

// PurgePayload 是 data.purge_deleted 任务的 payload。
type PurgePayload struct {
	App string `json:"app"`
}

// DecodePurgePayload 解码任务参数。
func DecodePurgePayload(b []byte) (PurgePayload, error) {
	var p PurgePayload
	if err := json.Unmarshal(b, &p); err != nil || p.App == "" {
		return p, fmt.Errorf("解码 %s 任务参数: %v", PurgeJobKind, err)
	}
	return p, nil
}

// PurgeDeleted 物理删除软删除超过 app.TrashDays 天的记录（第 7.8 节），返回删除的条数。
// 以 zeokeel_app_<key>_migrator 执行，每批 ≤ 500 条一个事务：逐条先删中间表行（两个方向）、record_share、
// search_doc（及语义向量 search_vec，若存在）、file_link、评论，再删记录；不再被引用的文件经 Linker 转为 orphan。
// 记录仍被引用（FK ON DELETE RESTRICT 报 23001，NO ACTION 报 23503）时以 SAVEPOINT 跳过，下次再试。物理删除不产生事件、不写历史。外部对象不处理。
func (s *Service) PurgeDeleted(ctx context.Context, app *model.App) (int64, error) {
	if s.d.Migrator == nil {
		return 0, errors.New("未配置迁移器连接池，不能清理软删除记录")
	}
	days := app.TrashDays
	if days <= 0 {
		days = DefaultTrashDays
	}
	cutoff := s.d.Now().Add(-time.Duration(days) * 24 * time.Hour)
	names, err := store.AppNamesFor(app.Ref())
	if err != nil {
		return 0, err
	}
	var total int64
	for _, o := range app.Objects {
		if o.IsExternal() {
			continue
		}
		skip := []uuid.UUID{} // 非 nil：nil 会编码为 NULL，使 NOT (id = ANY (NULL)) 恒不成立
		for {
			var n int
			var done bool
			err := store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
				var err error
				n, done, skip, err = s.purgeBatch(ctx, tx, app, o, cutoff, skip)
				return err
			})
			if err != nil {
				return total, fmt.Errorf("清理 %s 的软删除记录: %w", o.Name, err)
			}
			total += int64(n)
			if done {
				break
			}
		}
	}
	return total, nil
}

// purgeBatch 处理一批到期记录；done 表示该对象已没有其他可处理的记录。
func (s *Service) purgeBatch(ctx context.Context, tx pgx.Tx, app *model.App, o *model.Object, cutoff time.Time, skip []uuid.UUID) (int, bool, []uuid.UUID, error) {
	tbl := query.Ident(app.Schema(), o.Name)
	rows, err := tx.Query(ctx, "SELECT id FROM "+tbl+" WHERE deleted_at < $1 AND NOT (id = ANY ($2)) ORDER BY id LIMIT $3", cutoff, skip, purgeBatch)
	if err != nil {
		return 0, false, skip, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, false, skip, err
	}
	if len(ids) == 0 {
		return 0, true, skip, nil
	}
	var hasVec bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", app.SysSchema()+".search_vec").Scan(&hasVec); err != nil {
		return 0, false, skip, err
	}
	stmts := purgeStatements(app, o, hasVec)
	var released []uuid.UUID
	n := 0
	for _, id := range ids {
		files, ok, err := purgeOne(ctx, tx, app, stmts, o, id, cutoff)
		if err != nil {
			return 0, false, skip, err
		}
		if !ok {
			skip = append(skip, id)
			continue
		}
		released = append(released, files...)
		n++
	}
	if len(released) > 0 && s.d.Linker != nil {
		if err := s.d.Linker.ReleaseUnlinked(ctx, tx, app.Ref(), released); err != nil {
			return 0, false, skip, err
		}
	}
	return n, len(ids) < purgeBatch, skip, nil
}

// purgeStmt 是删除一条记录的附属数据的语句：byObject 为 true 时参数为（对象稳定 ID，记录 ID），否则只有记录 ID。
type purgeStmt struct {
	sql      string
	byObject bool
}

// purgeStatements 返回删除一条记录的附属数据的语句（file_link 由 purgeOne 单独处理）。
func purgeStatements(app *model.App, o *model.Object, hasVec bool) []purgeStmt {
	var out []purgeStmt
	for _, f := range o.Fields {
		if f.Type == model.TypeMultiref && f.M2MTable != "" {
			out = append(out, purgeStmt{sql: "DELETE FROM " + query.Ident(app.Schema(), f.M2MTable) + " WHERE source_id = $1"})
		}
	}
	for _, other := range app.Objects {
		for _, f := range other.Fields {
			if f.Type == model.TypeMultiref && f.M2MTable != "" && f.Ref != nil && f.Ref.Object == o.Name {
				out = append(out, purgeStmt{sql: "DELETE FROM " + query.Ident(app.Schema(), f.M2MTable) + " WHERE target_id = $1"})
			}
		}
	}
	sys := app.SysSchema()
	tables := []string{"record_share", "search_doc", "comment"}
	if hasVec {
		tables = append(tables, "search_vec")
	}
	for _, t := range tables {
		out = append(out, purgeStmt{sql: "DELETE FROM " + query.Ident(sys, t) + " WHERE object_id = $1 AND record_id = $2", byObject: true})
	}
	return out
}

// purgeOne 在 SAVEPOINT 中删除一条记录及其附属数据，返回被解除关联的文件；
// 记录已不满足条件或仍被引用（23001 / 23503）时回滚到 SAVEPOINT 并返回 ok = false。
func purgeOne(ctx context.Context, tx pgx.Tx, app *model.App, stmts []purgeStmt, o *model.Object, id uuid.UUID, cutoff time.Time) (files []uuid.UUID, ok bool, err error) {
	sp, err := tx.Begin(ctx) // 嵌套事务即 SAVEPOINT
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if !ok {
			_ = sp.Rollback(ctx)
		}
	}()
	for _, st := range stmts {
		args := []any{id}
		if st.byObject {
			args = []any{o.ID, id}
		}
		if _, err := sp.Exec(ctx, st.sql, args...); err != nil {
			return nil, false, err
		}
	}
	rows, err := sp.Query(ctx, "DELETE FROM "+query.Ident(app.SysSchema(), "file_link")+" WHERE object_id = $1 AND record_id = $2 RETURNING file_id", o.ID, id)
	if err != nil {
		return nil, false, err
	}
	if files, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		return nil, false, err
	}
	tag, err := sp.Exec(ctx, "DELETE FROM "+query.Ident(app.Schema(), o.Name)+" WHERE id = $1 AND deleted_at < $2", id, cutoff)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && (pe.Code == pgerrcode.RestrictViolation || pe.Code == pgerrcode.ForeignKeyViolation) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if tag.RowsAffected() != 1 {
		return nil, false, nil
	}
	if err := sp.Commit(ctx); err != nil {
		return nil, false, err
	}
	return files, true, nil
}
