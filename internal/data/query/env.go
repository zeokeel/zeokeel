// Package query 是查询编译器（规格第 7.2–7.4 节）：过滤语法解析与校验、权限谓词注入、
// 字段读规则、投影、keyset 分页与聚合。只生成参数化 SQL：所有值都是绑定参数，标识符只来自模型并加引号。
package query

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// Purpose 是签名用途（第 4.4 节）。
type Purpose = crypto.Purpose

// Signer 用平台签名密钥签名游标（第 7.2.2 节）；由 crypto.Signer 实现、注入。
type Signer interface {
	Sign(purpose Purpose, msg []byte) []byte
	Verify(purpose Purpose, msg, mac []byte) bool
}

// EntriesFunc 返回当前用户在对象 o 上授予 action 的权限条目，行谓词以 alias 为表别名。
type EntriesFunc func(ctx context.Context, o *model.Object, action, alias string) ([]model.Entry, error)

// Env 是一次编译的环境。
type Env struct {
	App     *model.App
	User    *model.Subject
	Now     time.Time
	Entries EntriesFunc
	Signer  Signer
}

func (e *Env) loc() *time.Location { return e.App.Location() }

// access 是用户在一个对象上的读条目（第 8.8 节读规则）。
type access struct {
	obj     *model.Object
	entries []model.Entry
}

// uniform 报告字段在所有授予 read 的条目中都未被 deny（读规则第 4 条）。
func (a *access) uniform(name string) bool {
	if len(a.entries) == 0 {
		return false
	}
	for _, e := range a.entries {
		if slices.Contains(e.Deny, name) {
			return false
		}
	}
	return true
}

// hidden 报告字段对任何条目都不可读。共享记录的字段集合是条目中最宽的（deny 的交集，第 8.9 节），
// 因此所有条目都 deny 时共享记录上同样不可读。
func (a *access) hidden(name string) bool {
	for _, e := range a.entries {
		if !slices.Contains(e.Deny, name) {
			return false
		}
	}
	return true
}

// compiler 编译一个对象上的查询。
type compiler struct {
	ctx   context.Context
	env   *Env
	obj   *model.Object
	acc   *access
	b     *builder
	conds int
}

func newCompiler(ctx context.Context, env *Env, obj *model.Object, alias string) (*compiler, error) {
	c := &compiler{ctx: ctx, env: env, obj: obj, b: &builder{}}
	acc, err := c.access(obj, alias)
	if err != nil {
		return nil, err
	}
	if len(acc.entries) == 0 {
		return nil, forbidden("无权读取对象 %s", obj.Name)
	}
	c.acc = acc
	return c, nil
}

func (c *compiler) access(o *model.Object, alias string) (*access, error) {
	es, err := c.env.Entries(c.ctx, o, "read", alias)
	if err != nil {
		return nil, fmt.Errorf("读取权限条目: %w", err)
	}
	return &access{obj: o, entries: es}, nil
}

// rows 返回行集合谓词（第 8.8 节读规则第 1 条）：各条目行谓词之 OR，再 OR 共享子查询。
func (c *compiler) rows(acc *access, alias string) string {
	if len(acc.entries) == 0 {
		return "false"
	}
	parts := make([]string, 0, len(acc.entries)+1)
	for _, e := range acc.entries {
		parts = append(parts, "("+c.b.frag(e.Rows)+")")
	}
	parts = append(parts, c.share(acc.obj, alias))
	return joinOr(parts)
}

// share 返回共享行谓词（第 8.9 节）。只对至少有一个读条目的用户加入（由调用方保证）。
func (c *compiler) share(o *model.Object, alias string) string { return c.shareLevel(o, alias, false) }

// shareLevel 返回共享谓词；editOnly 为 true 时只匹配 edit 级共享。
func (c *compiler) shareLevel(o *model.Object, alias string, editOnly bool) string {
	if o.External != nil {
		return "false" // 外部对象没有共享（第 10.9.6 节）
	}
	u := c.env.User
	level := ""
	if editOnly {
		level = " AND s.level = 'edit'"
	}
	depts := u.DeptIDs
	if depts == nil {
		depts = []string{}
	}
	return "EXISTS (SELECT 1 FROM " + ident(c.env.App.SysSchema(), "record_share") + " s" +
		" WHERE s.object_id = " + c.b.param(o.ID) + " AND s.record_id = " + alias + `."id"` + level +
		" AND (s.expires_at IS NULL OR s.expires_at > now())" +
		" AND ((s.subject_type = 'user' AND s.subject_id = " + c.b.param(u.UserID) + "::uuid)" +
		" OR (s.subject_type = 'group' AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = " + c.b.param(u.UserID) + "::uuid))" +
		" OR (s.subject_type = 'department' AND s.subject_id = ANY(" + c.b.param(depts) + "::uuid[]))))"
}

func joinOr(parts []string) string {
	switch len(parts) {
	case 0:
		return "false"
	case 1:
		return parts[0]
	}
	s := "("
	for i, p := range parts {
		if i > 0 {
			s += " OR "
		}
		s += p
	}
	return s + ")"
}

func invalid(format string, a ...any) error {
	return contract.Errorf(contract.CodeInvalidInput, format, a...)
}

func forbidden(format string, a ...any) error {
	return contract.Errorf(contract.CodeForbidden, format, a...)
}

func unavailable(format string, a ...any) error {
	e := contract.Errorf(contract.CodeUnavailable, format, a...)
	e.Retryable = true
	return e
}
