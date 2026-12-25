package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// DBTX 是事务、连接与连接池的公共查询接口。
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Beginner 可以开启事务（*pgxpool.Pool、*pgx.Conn 均满足）。
type Beginner interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// Session 是每个事务的会话变量（第 4.2.3 节）。
type Session struct {
	UserID    string   // uuid 文本；空表示匿名
	RoleIDs   []string // 有效角色 ID，只含 [A-Za-z0-9_]
	DeptIDs   []string // 部门 ID（uuid）
	RequestID string
}

// SystemSession 返回系统上下文（第 4.2.3、8.10 节）。
func SystemSession(requestID string) Session {
	return Session{UserID: SystemUserID, RoleIDs: []string{RoleAdminID}, DeptIDs: []string{}, RequestID: requestID}
}

// SessionRoleIDs 返回写入 zeokeel.role_ids 的角色集合（第 8.10 节，ADR-240）：有效角色含 rol_biz_admin 时额外含
// 全部可读标记 rol_admin（RLS 只约束读行范围，写权限由写入管道按有效角色判定）；rol_developer 不影响。
// 返回新切片（nil 输入返回空切片），不修改 ids。
func SessionRoleIDs(ids []string) []string {
	out := append([]string{}, ids...)
	biz, admin := false, false
	for _, id := range out {
		biz = biz || id == RoleBizAdminID
		admin = admin || id == RoleAdminID
	}
	if biz && !admin {
		out = append(out, RoleAdminID)
	}
	return out
}

var (
	roleIDRe   = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	roleNameRe = regexp.MustCompile(`^zeokeel_[a-z0-9_]+$`)
)

func (s Session) validate() error {
	if s.UserID != "" {
		if _, err := uuid.Parse(s.UserID); err != nil {
			return fmt.Errorf("会话变量 user_id 不是 uuid: %q", s.UserID)
		}
	}
	for _, r := range s.RoleIDs {
		if !roleIDRe.MatchString(r) {
			return fmt.Errorf("会话变量 role_ids 含非法角色 ID: %q", r)
		}
	}
	for _, d := range s.DeptIDs {
		if _, err := uuid.Parse(d); err != nil {
			return fmt.Errorf("会话变量 dept_ids 含非 uuid: %q", d)
		}
	}
	if strings.ContainsRune(s.RequestID, 0) {
		return fmt.Errorf("会话变量 request_id 含 NUL 字符")
	}
	return nil
}

// escapeLiteral 返回 E'…' 转义字符串字面量：反斜杠与单引号转义，与 standard_conforming_strings 的取值无关。
// 调用方保证不含 NUL。
func escapeLiteral(v string) string {
	return "E'" + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), "'", "''") + "'"
}

// arrayLiteral 生成 PG 数组字面量；元素已校验为不需要引号的字符。
func arrayLiteral(items []string) string { return "{" + strings.Join(items, ",") + "}" }

func validRoleName(r string) bool { return roleNameRe.MatchString(r) }

// setRoleSQL 返回 SET LOCAL ROLE 语句；角色名只能来自平台拼出的白名单格式。
func setRoleSQL(role string, local bool) (string, error) {
	if !validRoleName(role) {
		return "", fmt.Errorf("非法的角色名 %q", role)
	}
	kw := "SET ROLE "
	if local {
		kw = "SET LOCAL ROLE "
	}
	return kw + pgx.Identifier{role}.Sanitize(), nil
}

func isPlatformRole(role string) bool { return role == RolePlatformRW || role == RolePlatformOwner }

// TxOptions 描述一个运行时事务。
type TxOptions struct {
	Role     string // 必填：SET LOCAL ROLE 的功能角色（zeokeel_app_<key>_rw 或 zeokeel_platform_rw）
	Session  Session
	ReadOnly bool
	// StatementTimeout > 0 时 SET LOCAL statement_timeout（第 4.3 节：由调用点设置）。
	StatementTimeout time.Duration
}

// InTx 开启事务，SET LOCAL ROLE 并设置会话变量后执行 fn；fn 返回错误时回滚，否则提交。
// 平台角色的事务只设置 user_id、request_id（平台表没有 RLS）。
func InTx(ctx context.Context, db Beginner, opts TxOptions, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if err := opts.Session.validate(); err != nil {
		return err
	}
	if !validRoleName(opts.Role) {
		return fmt.Errorf("非法的角色名 %q", opts.Role)
	}
	txo := pgx.TxOptions{BeginQuery: txBegin(opts)}
	return runTx(ctx, db, txo, fn)
}

// txBegin 把 BEGIN 与准备语句拼成一条简单协议的多语句请求，一次往返完成（ADR-536）：切换角色
// （set_config('role', …, true) 与 SET LOCAL ROLE 等价）、会话变量与语句超时合并为一条 SELECT（ADR-099）。
// 值直接以字面量写入：角色名、user_id、role_ids、dept_ids 已按白名单格式校验，request_id 以 E'…' 转义。
func txBegin(opts TxOptions) string {
	s := opts.Session
	var b strings.Builder
	b.WriteString("BEGIN")
	if opts.ReadOnly {
		b.WriteString(" READ ONLY")
	}
	b.WriteString("; SELECT ")
	n := 0
	set := func(name, v string) {
		if n++; n > 1 {
			b.WriteString(", ")
		}
		b.WriteString("set_config('" + name + "', " + escapeLiteral(v) + ", true)")
	}
	set("role", opts.Role)
	set(brand.SessionVar("user_id"), s.UserID)
	set(brand.SessionVar("request_id"), s.RequestID)
	if !isPlatformRole(opts.Role) { // 平台角色的事务只设置 user_id、request_id（平台表没有 RLS）
		set(brand.SessionVar("role_ids"), arrayLiteral(s.RoleIDs))
		set(brand.SessionVar("dept_ids"), arrayLiteral(s.DeptIDs))
	}
	if opts.StatementTimeout > 0 {
		set("statement_timeout", durationMS(opts.StatementTimeout))
	}
	return b.String()
}

// MigratorTxOptions 描述迁移器事务（第 4.2.3 节 "迁移器"）。
type MigratorTxOptions struct {
	Role        string        // zeokeel_app_<key>_owner（DDL）、zeokeel_app_<key>_migrator（数据）或 zeokeel_platform_owner
	LockTimeout time.Duration // 0 表示不设置
	// StatementTimeout > 0 时设置。
	StatementTimeout time.Duration
}

// MigratorTx 在事务中 SET LOCAL ROLE、row_security = off 与超时后执行 fn。
func MigratorTx(ctx context.Context, db Beginner, opts MigratorTxOptions, fn func(ctx context.Context, tx pgx.Tx) error) error {
	roleSQL, err := setRoleSQL(opts.Role, true)
	if err != nil {
		return err
	}
	return runTx(ctx, db, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, roleSQL); err != nil {
			return fmt.Errorf("切换角色 %s: %w", opts.Role, err)
		}
		if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
			return fmt.Errorf("关闭 row_security: %w", err)
		}
		if opts.LockTimeout > 0 {
			if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", durationMS(opts.LockTimeout)); err != nil {
				return fmt.Errorf("设置 lock_timeout: %w", err)
			}
		}
		if opts.StatementTimeout > 0 {
			if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", durationMS(opts.StatementTimeout)); err != nil {
				return fmt.Errorf("设置 statement_timeout: %w", err)
			}
		}
		return fn(ctx, tx)
	})
}

// ExclusiveConnOptions 描述在独占连接上执行不能在事务块中执行的语句（CIC 等）的会话设置。
type ExclusiveConnOptions struct {
	Role             string
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

// WithExclusiveConn 从连接池独占取出一条连接，会话级 SET ROLE、row_security = off 与超时后执行 fn，
// 结束后 RESET ALL; RESET ROLE 再归还；重置失败时关闭该连接（第 4.2.3 节例外）。
func WithExclusiveConn(ctx context.Context, pool *pgxpool.Pool, opts ExclusiveConnOptions, fn func(ctx context.Context, conn *pgx.Conn) error) (err error) {
	roleSQL, err := setRoleSQL(opts.Role, false)
	if err != nil {
		return err
	}
	pc, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("获取连接: %w", err)
	}
	conn := pc.Conn()
	defer func() {
		// 使用独立上下文重置：调用方上下文可能已取消。
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, rerr := conn.Exec(rctx, "RESET ALL; RESET ROLE"); rerr != nil {
			_ = pc.Hijack().Close(rctx)
			return
		}
		pc.Release()
	}()
	stmts := []string{roleSQL, "SET row_security = off"}
	if opts.LockTimeout > 0 {
		stmts = append(stmts, "SET lock_timeout = "+quoteLiteral(durationMS(opts.LockTimeout)))
	}
	if opts.StatementTimeout > 0 {
		stmts = append(stmts, "SET statement_timeout = "+quoteLiteral(durationMS(opts.StatementTimeout)))
	}
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			return fmt.Errorf("会话设置 %q: %w", s, err)
		}
	}
	return fn(ctx, conn)
}

func durationMS(d time.Duration) string { return fmt.Sprintf("%dms", d.Milliseconds()) }

// runTx 执行事务；fn 出错或 panic 时回滚。
func runTx(ctx context.Context, db Beginner, txo pgx.TxOptions, fn func(ctx context.Context, tx pgx.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, txo)
	if err != nil {
		// 自定义 BeginQuery 中 BEGIN 之后的语句失败时，连接停在失败的事务块中：连接池在归还时销毁这种连接，
		// 单连接需要在这里回滚。
		if c, ok := db.(*pgx.Conn); ok && txo.BeginQuery != "" && !c.IsClosed() && c.PgConn().TxStatus() != 'I' {
			_, _ = c.Exec(context.WithoutCancel(ctx), "ROLLBACK")
		}
		return fmt.Errorf("开启事务: %w", err)
	}
	defer func() {
		if err != nil {
			rerr := tx.Rollback(context.WithoutCancel(ctx))
			if rerr != nil && !errors.Is(rerr, pgx.ErrTxClosed) {
				err = errors.Join(err, fmt.Errorf("回滚: %w", rerr))
			}
		}
	}()
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(p)
		}
	}()
	if err = fn(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("提交事务: %w", err)
	}
	return nil
}
