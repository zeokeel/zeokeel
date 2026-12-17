package semantic

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// MaxDimensions 是向量维度上限（pgvector 的 HNSW 索引对 vector 类型最多支持 2000 维）。
const MaxDimensions = 2000

// ErrUnavailable 表示 pgvector 扩展未安装，语义检索关闭。
var ErrUnavailable = errors.New("pgvector 扩展未安装，语义检索不可用")

// ExtensionName 是 pgvector 在 pg_extension 中的名称。
const ExtensionName = "vector"

// Extension 是已安装的 pgvector 扩展。
type Extension struct {
	Schema  string // 扩展对象所在 schema（类型与运算符按此限定）
	Version string
	Usable  bool // 当前角色对 Schema 有 USAGE（平台撤销了 public 的 USAGE，扩展须装在专用 schema 并授予 USAGE，第 13.3 节）
}

// Detect 检查当前数据库是否已安装 pgvector（第 2.1.2 节：可选扩展，由 DBA 安装，平台不执行 CREATE EXTENSION）。
// 未安装时返回 nil；已安装但当前角色对其 schema 没有 USAGE 时 Usable 为 false（视为不可用）。
func Detect(ctx context.Context, q store.DBTX) (*Extension, error) {
	var e Extension
	err := q.QueryRow(ctx, `SELECT n.nspname, e.extversion, has_schema_privilege(n.oid, 'USAGE')
FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
WHERE e.extname = $1`, ExtensionName).Scan(&e.Schema, &e.Version, &e.Usable)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("检查 pgvector 扩展: %w", err)
	}
	return &e, nil
}

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

// TableDDL 生成应用向量表 app_<key>_sys.search_vec 的 DDL（第 13.3 节；按第 6.17 节惯例：属主为应用 owner，
// rw 有 DML）。每行对应 search_doc 的一行（同一主键），记录生成向量时的模型与 content 的 SHA-256；
// 不设外键：search_doc 重建时向量按 content_hash 复用，过期的行由 Sync / Backfill 清理，检索时与 search_doc 连接。
func TableDDL(key string, ext Extension, dims int) ([]string, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return nil, err
	}
	if dims < 1 || dims > MaxDimensions {
		return nil, fmt.Errorf("向量维度须为 1–%d，得到 %d", MaxDimensions, dims)
	}
	if ext.Schema == "" {
		return nil, errors.New("pgvector 扩展 schema 为空")
	}
	tbl := ident(n.SysSchema) + ".search_vec"
	x := ident(ext.Schema)
	return []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
  object_id    text NOT NULL,
  record_id    uuid NOT NULL,
  source       text NOT NULL,
  model        text NOT NULL,
  content_hash text NOT NULL,
  embedding    %s.vector(%d) NOT NULL,
  updated_at   timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, source)
)`, tbl, x, dims),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS ix_search_vec_embedding ON %s USING hnsw (embedding %s.vector_cosine_ops)`, tbl, x),
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE, DELETE ON %s TO %s`, tbl, ident(n.RWRole)),
	}, nil
}

// CreateTable 在迁移器事务 tx 中以应用 owner 执行 TableDDL（可重复执行）。扩展未安装或不可用时返回 ErrUnavailable；
// 表已存在且维度不同时报错（更换维度须先删除向量表再回填）。
func CreateTable(ctx context.Context, tx pgx.Tx, key string, dims int) error {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	ext, err := Detect(ctx, tx)
	if err != nil {
		return err
	}
	if ext == nil || !ext.Usable {
		return ErrUnavailable
	}
	ddl, err := TableDDL(key, *ext, dims)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ident(n.OwnerRole)); err != nil {
		return fmt.Errorf("切换到 %s: %w", n.OwnerRole, err)
	}
	if have, err := tableDims(ctx, tx, n); err != nil {
		return err
	} else if have != 0 && have != dims {
		return fmt.Errorf("向量表已存在且维度为 %d，与配置的 %d 不同", have, dims)
	}
	for _, s := range ddl {
		if _, err := tx.Exec(ctx, s); err != nil {
			return fmt.Errorf("创建向量表: %w", err)
		}
	}
	return nil
}

// tableDims 返回已存在向量表的维度；表不存在时返回 0。
func tableDims(ctx context.Context, q store.DBTX, n store.AppNames) (int, error) {
	var dims *int
	err := q.QueryRow(ctx, `SELECT a.atttypmod FROM pg_attribute a
WHERE a.attrelid = to_regclass($1) AND a.attname = 'embedding' AND NOT a.attisdropped`, ident(n.SysSchema)+".search_vec").Scan(&dims)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取向量表维度: %w", err)
	}
	if dims == nil {
		return 0, nil
	}
	return *dims, nil
}

// EnsureTable 供 app.provision（建系统表之后）与 zeokeel upgrade 调用：dims > 0（配置了嵌入接口）且 pgvector 可用时，
// 在迁移器连接池 db 上以一个事务执行 CreateTable；dims = 0 或扩展不可用时为空操作（语义检索关闭）。
func EnsureTable(ctx context.Context, db store.Beginner, key string, dims int) error {
	if dims == 0 {
		return nil
	}
	err := store.MigratorTx(ctx, db, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
		return CreateTable(ctx, tx, key, dims)
	})
	if errors.Is(err, ErrUnavailable) {
		return nil
	}
	return err
}
