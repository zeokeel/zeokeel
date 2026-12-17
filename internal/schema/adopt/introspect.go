package adopt

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

var (
	//go:embed tables.sql
	sqlTables string
	//go:embed table.sql
	sqlTable string
	//go:embed columns.sql
	sqlColumns string
)

// ListTables 列出 schema 中可接入的表（普通表与分区父表，不含分区子表、视图），按名称字节序排列。
func ListTables(ctx context.Context, q store.DBTX, schema string) ([]string, error) {
	rows, err := q.Query(ctx, sqlTables, schema)
	if err != nil {
		return nil, fmt.Errorf("adopt: 列出表: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("adopt: 列出表: %w", err)
	}
	return names, nil
}

// ReadTable 读取一张表的结构（pg_catalog）。表不存在或不是可接入的表时返回 contract.CodeNotFound 错误。
func ReadTable(ctx context.Context, q store.DBTX, schema, table string) (*Table, error) {
	t := &Table{Schema: schema, Name: table}
	var oid uint32
	err := q.QueryRow(ctx, sqlTable, schema, table).Scan(&oid, &t.Comment, &t.PrimaryKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "表 %s.%s 不存在或不是普通表", schema, table)
	}
	if err != nil {
		return nil, fmt.Errorf("adopt: 读取表 %s.%s: %w", schema, table, err)
	}
	if len(t.PrimaryKey) == 0 {
		t.PrimaryKey = nil
	}
	rows, err := q.Query(ctx, sqlColumns, oid)
	if err != nil {
		return nil, fmt.Errorf("adopt: 读取列 %s.%s: %w", schema, table, err)
	}
	t.Columns, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Column, error) {
		var c Column
		var kind string
		var typmod int32
		if err := r.Scan(&c.Name, &c.Type, &c.TypeName, &kind, &c.IsArray, &c.NotNull, &c.Comment, &typmod, &c.EnumLabels); err != nil {
			return c, err
		}
		if kind != "" {
			c.TypeKind = kind[0]
		}
		c.Length, c.Precision, c.Scale = -1, -1, -1
		switch c.TypeName {
		case "varchar", "bpchar":
			c.Length = varcharLength(int(typmod))
		case "numeric":
			c.Precision, c.Scale = numericPrecisionScale(int(typmod))
		}
		return c, nil
	})
	if err != nil {
		return nil, fmt.Errorf("adopt: 读取列 %s.%s: %w", schema, table, err)
	}
	return t, nil
}

// Request 是一次接入请求（能力 <app>.dsl.adopt 的输入，第 10.4.2 节）。
type Request struct {
	APIGroup   string
	Connection string
	Schema     string
	Tables     []string          // 为空时取 schema 中全部可接入的表
	Names      map[string]string // 表名 → 对象名（覆盖默认的表名）
}

// Report 是接入结果：生成的对象草稿与跳过的表。
type Report struct {
	Objects []*Result
	Skipped []Skipped // Name 为表名
}

// Adopt 读取 schema 中的表并逐表生成外部对象草稿（第 10.9.6 节）。q 应当是 local 连接的执行角色
// （zeokeel_app_<key>_rw）或外部连接只读账号上的只读事务。不能接入的表记入 Report.Skipped；
// 平台 schema 返回 invalid_input，schema 不存在返回 not_found。
func Adopt(ctx context.Context, q store.DBTX, req Request) (*Report, error) {
	if err := checkSchema(req.Schema); err != nil {
		return nil, err
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, req.Schema).Scan(&exists); err != nil {
		return nil, fmt.Errorf("adopt: 读取 schema: %w", err)
	}
	if !exists {
		return nil, contract.Errorf(contract.CodeNotFound, "schema %s 不存在", req.Schema)
	}
	tables := req.Tables
	if len(tables) == 0 {
		var err error
		if tables, err = ListTables(ctx, q, req.Schema); err != nil {
			return nil, err
		}
	}
	rep := &Report{}
	seen := map[string]string{}
	for _, name := range tables {
		t, err := ReadTable(ctx, q, req.Schema, name)
		if err != nil {
			if contract.AsError(err).Code == contract.CodeNotFound {
				rep.Skipped = append(rep.Skipped, Skipped{Name: name, Reason: "表不存在或不是普通表"})
				continue
			}
			return nil, err
		}
		r, err := Generate(t, Options{APIGroup: req.APIGroup, Connection: req.Connection, ObjectName: req.Names[name]})
		if err != nil {
			if errors.Is(err, ErrNotAdoptable) {
				rep.Skipped = append(rep.Skipped, Skipped{Name: name, Reason: err.Error()})
				continue
			}
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "接入参数不合法")
		}
		if prev, dup := seen[r.Name]; dup {
			rep.Skipped = append(rep.Skipped, Skipped{Name: name, Reason: fmt.Sprintf("对象名 %s 与表 %s 重复，请指定对象名", r.Name, prev)})
			continue
		}
		seen[r.Name] = name
		rep.Objects = append(rep.Objects, r)
	}
	return rep, nil
}

// checkSchema 拒绝平台自己的 schema（第 10.9.6 节：只接入 DBA 维护的业务 schema）。
func checkSchema(s string) error {
	switch {
	case s == "":
		return contract.Errorf(contract.CodeInvalidInput, "必须指定 schema")
	case s == "platform", s == "information_schema", strings.HasPrefix(s, "pg_"), strings.HasPrefix(s, "app_"):
		return contract.Errorf(contract.CodeInvalidInput, "schema %s 由平台或数据库管理，不能接入", s)
	}
	return nil
}
