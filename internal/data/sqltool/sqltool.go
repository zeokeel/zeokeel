// Package sqltool 实现只读 SQL 工具 <app>.sql.query（规格第 10.4.5 节，P2）。
//
// 每次调用以登录角色 zeokeel_sql_<key>（zeokeel_app_<key>_bi 的成员，第 4.2.1 节）新建一条连接，
// 在只读事务中设置语句超时后以扩展查询协议执行调用方的 SQL，读取至多 limit 行，按列类型序列化。
// 不做语法树改写（第 19 章 Q12）：越权由 PG 权限阻止，写入由只读事务阻止。
package sqltool

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 规格第 10.4.5 节的限制。
const (
	DefaultStatementTimeout = 10 * time.Second
	DefaultMaxConcurrent    = 2
	DefaultLimit            = 100
	MaxLimit                = 1000
	MaxSQLLength            = 20000
	MaxParams               = 100
	// clientGrace 是客户端上下文截止时间相对语句超时的余量。
	clientGrace = 2 * time.Second
)

// PurposeSQLLogin 是派生 zeokeel_sql_<key> 密码的签名用途标签（第 4.4 节）。
const PurposeSQLLogin = crypto.PurposeSQLLogin

// MAC 以平台签名密钥计算带用途前缀的 HMAC-SHA256（crypto.Signer 满足）。
type MAC interface {
	Sign(purpose crypto.Purpose, msg []byte) []byte
}

// Provisioner 经迁移器连接池创建 zeokeel_sql_<key> 或重设其密码（cmd/zeokeel 用 store.EnsureSQLLogin 实现）。
type Provisioner interface {
	EnsureSQLLogin(ctx context.Context, app, password string) error
}

// LoginPassword 返回 zeokeel_sql_<app> 的密码：Base64url（无填充）(HMAC(平台签名密钥, "sql_login:" ‖ app))。
// 各实例可独立算出，不存库。
func LoginPassword(m MAC, app string) string {
	return base64.RawURLEncoding.EncodeToString(m.Sign(PurposeSQLLogin, []byte(app)))
}

// Options 配置 SQL 工具。
type Options struct {
	// ConnConfig 是平台库的基础连接配置（主机、端口、数据库、TLS）；用户名与密码由本包替换。
	ConnConfig  *pgx.ConnConfig
	MAC         MAC
	Provisioner Provisioner
	// StatementTimeout 默认 10 秒；MaxConcurrent 是本实例同时进行的调用数上限，默认 2。
	StatementTimeout time.Duration
	MaxConcurrent    int
}

// Service 执行只读 SQL 查询。
type Service struct {
	opts Options
	sem  chan struct{}
}

// New 构造 Service。
func New(opts Options) (*Service, error) {
	if opts.ConnConfig == nil || opts.MAC == nil || opts.Provisioner == nil {
		return nil, errors.New("sqltool: ConnConfig、MAC、Provisioner 均必须提供")
	}
	if opts.StatementTimeout <= 0 {
		opts.StatementTimeout = DefaultStatementTimeout
	}
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = DefaultMaxConcurrent
	}
	return &Service{opts: opts, sem: make(chan struct{}, opts.MaxConcurrent)}, nil
}

// Query 是 <app>.sql.query 的输入。
type Query struct {
	SQL    string `json:"sql"`
	Params []any  `json:"params,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// Column 是结果列。
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Result 是 <app>.sql.query 的输出。
type Result struct {
	Columns   []Column `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"rowCount"`
	Truncated bool     `json:"truncated"`
}

func invalid(format string, a ...any) error {
	return contract.Errorf(contract.CodeInvalidInput, format, a...)
}

func (q *Query) validate() error {
	if strings.TrimSpace(q.SQL) == "" {
		return invalid("sql 不能为空")
	}
	if utf8.RuneCountInString(q.SQL) > MaxSQLLength {
		return invalid("sql 不能超过 %d 个字符", MaxSQLLength)
	}
	if q.Limit < 0 || q.Limit > MaxLimit {
		return invalid("limit 必须在 1–%d 之间", MaxLimit)
	}
	if len(q.Params) > MaxParams {
		return invalid("params 最多 %d 项", MaxParams)
	}
	for i, p := range q.Params {
		switch p.(type) {
		case nil, string, bool, float64, int, int64:
		default:
			return invalid("params[%d] 必须是字符串、数字、布尔值或 null", i)
		}
	}
	return nil
}

// Query 以 zeokeel_sql_<app> 执行只读查询（第 10.4.5 节）。
func (s *Service) Query(ctx context.Context, app string, q Query) (*Result, error) {
	if err := store.ValidateAppKey(app); err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "应用 key 不合法")
	}
	if err := q.validate(); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		e := contract.Errorf(contract.CodeRateLimited, "本实例同时进行的 SQL 查询已达 %d 个，请稍后重试", s.opts.MaxConcurrent)
		e.Retryable = true
		e.RetryAfterMs = 1000
		return nil, e
	}
	conn, err := s.connect(ctx, app)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	return s.run(ctx, conn, q, limit)
}

// connect 以 zeokeel_sql_<app> 登录；认证失败（角色不存在或密码不符）时经 Provisioner 建角色 / 重设密码后重试一次。
func (s *Service) connect(ctx context.Context, app string) (*pgx.Conn, error) {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return nil, err
	}
	pw := LoginPassword(s.opts.MAC, app)
	cfg := s.opts.ConnConfig.Copy()
	cfg.User = n.SQLLogin
	cfg.Password = pw
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["application_name"] = "zeokeel/sql/" + app
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err == nil {
		return conn, nil
	}
	if !authFailed(err) {
		return nil, fmt.Errorf("连接 %s: %w", n.SQLLogin, err)
	}
	if err := s.opts.Provisioner.EnsureSQLLogin(ctx, app, pw); err != nil {
		return nil, fmt.Errorf("创建 SQL 工具登录角色: %w", err)
	}
	conn, err = pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("连接 %s: %w", n.SQLLogin, err)
	}
	return conn, nil
}

func authFailed(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "28P01" || pe.Code == "28000")
}

const stmtName = "zeokeel_sql_query"

func (s *Service) run(ctx context.Context, conn *pgx.Conn, q Query, limit int) (*Result, error) {
	timeout := s.opts.StatementTimeout
	qctx, cancel := context.WithTimeout(ctx, timeout+clientGrace)
	defer cancel()
	tx, err := conn.BeginTx(qctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, mapError(err, timeout)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(qctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeout.Milliseconds())); err != nil {
		return nil, mapError(err, timeout)
	}
	// 先 Prepare：一次只能一条语句（多条语句由 PG 拒绝），并取得列类型名。
	sd, err := tx.Prepare(qctx, stmtName, q.SQL)
	if err != nil {
		return nil, mapError(err, timeout)
	}
	cols, err := columnTypes(qctx, tx, sd.Fields)
	if err != nil {
		return nil, mapError(err, timeout)
	}
	rows, err := tx.Query(qctx, stmtName, q.Params...)
	if err != nil {
		return nil, mapError(err, timeout)
	}
	res := &Result{Columns: cols, Rows: [][]any{}}
	tm := conn.TypeMap()
	for rows.Next() {
		if len(res.Rows) == limit {
			res.Truncated = true
			break
		}
		vals, err := rows.Values()
		if err != nil {
			rows.Close()
			return nil, mapError(err, timeout)
		}
		out := make([]any, len(vals))
		for i, v := range vals {
			out[i] = jsonValue(tm, sd.Fields[i].DataTypeOID, v)
		}
		res.Rows = append(res.Rows, out)
	}
	if res.Truncated {
		cancel() // 不读取剩余的行：取消查询，连接随后关闭
		rows.Close()
	} else {
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, mapError(err, timeout)
		}
	}
	res.RowCount = len(res.Rows)
	return res, nil
}

// columnTypes 返回列名与 PG 类型名（pg_type.typname）。
func columnTypes(ctx context.Context, tx pgx.Tx, fields []pgconn.FieldDescription) ([]Column, error) {
	cols := make([]Column, len(fields))
	if len(fields) == 0 {
		return cols, nil
	}
	oids := make([]uint32, len(fields))
	for i, f := range fields {
		oids[i] = f.DataTypeOID
	}
	rows, err := tx.Query(ctx, `SELECT oid, typname::text FROM pg_catalog.pg_type WHERE oid = ANY($1::oid[])`, oids)
	if err != nil {
		return nil, err
	}
	names := map[uint32]string{}
	for rows.Next() {
		var oid uint32
		var name string
		if err := rows.Scan(&oid, &name); err != nil {
			rows.Close()
			return nil, err
		}
		names[oid] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, f := range fields {
		t := names[f.DataTypeOID]
		if t == "" {
			t = "unknown"
		}
		cols[i] = Column{Name: f.Name, Type: t}
	}
	return cols, nil
}

// mapError 把执行错误映射为对外错误（第 10.4.5 节）。
func mapError(err error, timeout time.Duration) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch {
		case pe.Code == "57014":
			return contract.Wrap(contract.CodeInvalidInput, err, fmt.Sprintf("查询超过 %s 被取消，请缩小范围或增加过滤条件", seconds(timeout)))
		case pe.Code == "42501":
			return contract.Wrap(contract.CodeForbidden, err, "无权访问："+pe.Message+"（只能读取 BI 视图）")
		case pe.Code == "25006":
			return contract.Wrap(contract.CodeForbidden, err, "只读 SQL 工具不能修改数据")
		case strings.HasPrefix(pe.Code, "42"), strings.HasPrefix(pe.Code, "22"):
			return contract.Wrap(contract.CodeInvalidInput, err, "SQL 错误："+pe.Message)
		}
		return contract.Wrap(contract.CodeInternal, err, "执行 SQL 失败")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return contract.Wrap(contract.CodeInvalidInput, err, fmt.Sprintf("查询超过 %s 被取消，请缩小范围或增加过滤条件", seconds(timeout)))
	}
	return contract.Wrap(contract.CodeInternal, err, "执行 SQL 失败")
}

func seconds(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d 秒", int(d/time.Second))
	}
	return d.String()
}
