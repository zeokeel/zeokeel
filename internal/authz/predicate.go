package authz

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 第 8.10 节 RLS 中的会话变量表达式 U、R、D。
var (
	SessionUserID  = sqlgen.SessionUserID
	SessionRoleIDs = "coalesce(nullif(current_setting('" + brand.SessionVar("role_ids") + "', true), ''), '{}')::text[]"
	SessionDeptIDs = sqlgen.SessionDeptIDs
)

// Subject 是判定所需的用户事实：用户 ID、在本应用的有效角色 ID、所属部门 ID（直属，不含下级，
// 即会话变量 zeokeel.dept_ids，第 4.2.3 节）。
type Subject struct {
	UserID      string
	RoleIDs     []string
	DeptIDs     []string
	PrimaryDept string // 主部门；CEL 中的 user.primaryDepartment
	// RoleDepts 是按部门授予的角色（ADR-071）适用的部门（已按绑定的“含下级”展开）：角色 ID → 部门 ID。
	// 只含至少有一条按部门绑定的角色；其余角色的部门范围按 DeptIDs。
	RoleDepts map[string][]string
	Level     int // 职级（CEL user.level，ADR-070）
	// CompanyIDs 是所属公司（每个所属部门向上最近的公司部门，去重，ADR-095）；PrimaryCompany 是主部门的公司。
	CompanyIDs     []string
	PrimaryCompany string
}

// SystemSubject 返回系统上下文的 Subject（第 8.10 节）：system 用户、{rol_admin}、无部门。
func SystemSubject() Subject {
	return Subject{UserID: contract.SystemUserID.String(), RoleIDs: []string{AdminRoleID}, DeptIDs: []string{}}
}

// HasRole 报告 Subject 是否拥有角色 ID。
func (s Subject) HasRole(id string) bool { return slices.Contains(s.RoleIDs, id) }

// IsOwner 报告 Subject 是否为应用负责人（rol_admin，含 system 与测试版的隐式负责人）。
func (s Subject) IsOwner() bool { return s.HasRole(AdminRoleID) }

// IsBizAdmin 报告 Subject 是否持有业务管理员（rol_biz_admin）。
func (s Subject) IsBizAdmin() bool { return s.HasRole(BizAdminRoleID) }

// CanDevelop 报告 Subject 能否修改应用结构：负责人或开发者（第 8.3.1 节）。
func (s Subject) CanDevelop() bool { return s.IsOwner() || s.HasRole(DeveloperRoleID) }

// CanManage 报告 Subject 能否管理成员与运维：负责人或业务管理员（第 8.3.1 节）。
func (s Subject) CanManage() bool { return s.IsOwner() || s.IsBizAdmin() }

func (s Subject) validate() error {
	if _, err := uuid.Parse(s.UserID); err != nil {
		return fmt.Errorf("用户 ID %q 不是 uuid", s.UserID)
	}
	for _, d := range s.DeptIDs {
		if _, err := uuid.Parse(d); err != nil {
			return fmt.Errorf("部门 ID %q 不是 uuid", d)
		}
	}
	return nil
}

var reAlias = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// binder 生成行谓词 SQL。user 非空时为查询编译器形式（:user_id、:user_dept_ids 为绑定参数），
// 为空时为 RLS 形式（会话变量表达式，字面量内联）。两种形式由同一套代码生成（第 8.10 节）。
type binder struct {
	p      *Policy
	alias  string
	offset int
	user   *Subject
	args   []any
	uidRef string
	didRef string
	cidRef string
	// role 是当前生成的条目所属角色 ID：按部门授予的角色（ADR-071）的部门范围用其绑定部门。
	role     string
	roleRefs map[string]string
}

func (p *Policy) binder(alias string, offset int, user *Subject) *binder {
	return &binder{p: p, alias: alias, offset: offset, user: user}
}

func (b *binder) param(v any) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d", b.offset+len(b.args))
}

func (b *binder) userID() string {
	if b.user == nil {
		return SessionUserID
	}
	if b.uidRef == "" {
		b.uidRef = b.param(b.user.UserID) + "::uuid"
	}
	return b.uidRef
}

func (b *binder) deptIDs() string {
	if b.user == nil {
		return SessionDeptIDs
	}
	if b.didRef == "" {
		ids := b.user.DeptIDs
		if ids == nil {
			ids = []string{}
		}
		b.didRef = b.param(ids) + "::uuid[]"
	}
	return b.didRef
}

// companyIDs 返回用户所属公司（ADR-095）：查询编译器形式为 Subject.CompanyIDs 的绑定参数，RLS 形式为按会话用户
// 计算的子查询（每个所属部门向上最近的公司部门，与 Subjects 的预取一致）。
func (b *binder) companyIDs() string {
	if b.user == nil {
		return rlsCompanyIDs
	}
	if b.cidRef == "" {
		ids := b.user.CompanyIDs
		if ids == nil {
			ids = []string{}
		}
		b.cidRef = b.param(ids) + "::uuid[]"
	}
	return b.cidRef
}

// rlsCompanyIDs 是 RLS 中会话用户所属公司的子查询；应用 rw 角色持有 platform.department (id, is_company) 的列级 SELECT。
var rlsCompanyIDs = "ARRAY(SELECT DISTINCT ON (ud.dept_id) dc.ancestor_id FROM platform.user_department ud" +
	" JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id JOIN platform.department d ON d.id = dc.ancestor_id AND d.is_company" +
	" WHERE ud.user_id = " + SessionUserID + " ORDER BY ud.dept_id, dc.depth)"

// roleDeptIDs 返回当前角色的部门范围（department / departmentField 使用）：角色按部门授予时，查询编译器形式
// 为 Subject.RoleDepts[角色]（没有按部门绑定时退回 DeptIDs），RLS 形式为读取 role_binding 的子查询；其余为 deptIDs()。
func (b *binder) roleDeptIDs() string {
	r, ok := b.p.roles[b.role]
	if !ok || !r.ScopedByDept {
		return b.deptIDs()
	}
	if b.user == nil {
		return b.rlsRoleDepts(r.ID)
	}
	ids, ok := b.user.RoleDepts[r.ID]
	if !ok {
		return b.deptIDs()
	}
	if ref, ok := b.roleRefs[r.ID]; ok {
		return ref
	}
	if ids == nil {
		ids = []string{}
	}
	if b.roleRefs == nil {
		b.roleRefs = map[string]string{}
	}
	ref := b.param(ids) + "::uuid[]"
	b.roleRefs[r.ID] = ref
	return ref
}

// rlsRoleDepts 是 RLS 中按部门授予角色的部门集合（与 Subjects.loadDB 的展开一致）：会话用户经直接、用户组、部门
// （可含下级）成为成员的该角色绑定中，带部门的绑定给出该部门（含下级时按闭包展开）；存在不带部门的绑定时并上用户自己的部门。
func (b *binder) rlsRoleDepts(roleID string) string {
	u := SessionUserID
	member := "((rb.subject_type = 'user' AND rb.subject_id = " + u + ")" +
		" OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = " + u + "))" +
		" OR (rb.subject_type = 'department' AND rb.subject_id IN (SELECT ud.dept_id FROM platform.user_department ud WHERE ud.user_id = " + u + "))" +
		" OR (rb.subject_type = 'department' AND rb.include_sub_departments AND rb.subject_id IN (SELECT dc.ancestor_id FROM platform.user_department ud" +
		" JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE ud.user_id = " + u + ")))"
	rb := b.p.sysSchema + ".role_binding rb"
	role := "rb.role_id = " + quoteLiteral(roleID)
	return "ARRAY(SELECT dc.descendant_id FROM " + rb + " JOIN platform.department_closure dc ON dc.ancestor_id = rb.scope_dept_id" +
		" AND (rb.scope_include_children OR dc.depth = 0) WHERE " + role + " AND " + member +
		" UNION SELECT unnest(" + SessionDeptIDs + ") WHERE EXISTS (SELECT 1 FROM " + rb + " WHERE " + role +
		" AND rb.scope_dept_id IS NULL AND " + member + "))"
}

func (b *binder) col(name string) string {
	id := pgx.Identifier{name}.Sanitize()
	if b.alias == "" {
		return id
	}
	return b.alias + "." + id
}

// row 返回一项数据范围的 SQL（第 8.5 节表格）。
func (b *binder) row(o *Object, r Row) (string, error) {
	switch r.Scope {
	case ScopeAll:
		return "true", nil
	case ScopeOwner:
		return b.col("owner_id") + " = " + b.userID(), nil
	case ScopeSubordinates:
		return b.col("owner_id") + " IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = " +
			b.userID() + " AND uc.depth > 0)", nil
	case ScopeDepartment:
		return b.col("owner_id") + " IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc" +
			" ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY(" + b.roleDeptIDs() + "))", nil
	case ScopeDepartmentField:
		c, ok := o.column(r.Field)
		if !ok {
			return "", fmt.Errorf("对象 %s 没有字段 %s", o.Name, r.Field)
		}
		if r.IncludeChildren {
			return b.col(c.Name) + " IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY(" +
				b.roleDeptIDs() + "))", nil
		}
		return b.col(c.Name) + " = ANY(" + b.roleDeptIDs() + ")", nil
	case ScopeCompany:
		if r.Field == "" { // 对象未声明公司字段（"*" 条目）
			return "false", nil
		}
		c, ok := o.column(r.Field)
		if !ok {
			return "", fmt.Errorf("对象 %s 没有字段 %s", o.Name, r.Field)
		}
		if r.IncludeChildren {
			return b.col(c.Name) + " IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY(" +
				b.companyIDs() + "))", nil
		}
		return b.col(c.Name) + " = ANY(" + b.companyIDs() + ")", nil
	case ScopeCreatedByMe:
		return b.col("created_by") + " = " + b.userID(), nil
	case ScopeField:
		c, ok := o.column(r.Field)
		if !ok {
			return "", fmt.Errorf("对象 %s 没有字段 %s", o.Name, r.Field)
		}
		if r.Multi {
			return b.userID() + " = ANY(" + b.col(c.Name) + ")", nil
		}
		return b.col(c.Name) + " = " + b.userID(), nil
	case ScopeFilter:
		opts := sqlgen.Options{Mode: sqlgen.RowFilter, Columns: o.column, Alias: b.alias, AppKey: b.p.sk,
			TimeZone: b.p.TimeZone, ArgOffset: b.offset + len(b.args)}
		if b.user != nil {
			opts.User = &sqlgen.UserValues{ID: b.user.UserID, DeptIDs: b.user.DeptIDs}
		} else {
			opts.Inline = true
		}
		f, err := sqlgen.Translate(r.Filter, opts)
		if err != nil {
			return "", fmt.Errorf("对象 %s 的 filter：%w", o.Name, err)
		}
		b.args = append(b.args, f.Args...)
		return f.SQL, nil
	}
	return "", fmt.Errorf("未知的数据范围 %q", r.Scope)
}

// rows 返回 rows(e)：多项之间为或（第 8.5 节），整体加括号。
func (b *binder) rows(o *Object, rows []Row) (string, error) {
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.Scope == ScopeAll {
			return "true", nil
		}
		s, err := b.row(o, r)
		if err != nil {
			return "", err
		}
		parts = append(parts, s)
	}
	return "(" + strings.Join(parts, " OR ") + ")", nil
}

// grantRows 返回条目 g 在对象 o 上的 rows(e)。组成明细的条目（ADR-060）为
// EXISTS (父记录 p 未删除且满足父条目的 rows(e)[，或父记录对用户共享])，父表别名为 <alias>_p，参数顺延。
// withShare 为 true 时（读类动作）父谓词中或上父对象的共享子句（明细不单独共享，第 8.9 节）。
func (b *binder) grantRows(o *Object, g *Grant, withShare bool) (string, error) {
	b.role = g.RoleID
	if g.parent == nil {
		return b.rows(o, g.Rows)
	}
	po := o.parent
	fk := b.col(o.parentFK)
	pa := "p"
	if b.alias != "" {
		pa = b.alias + "_p"
	}
	saved := b.alias
	b.alias = pa
	defer func() { b.alias = saved }()
	inner, err := b.rows(po, g.parent.Rows)
	if err != nil {
		return "", err
	}
	if withShare && inner != "true" {
		inner = "(" + inner + " OR " + b.share(po, "") + ")"
	}
	return "EXISTS (SELECT 1 FROM " + po.Table + " " + pa + " WHERE " + b.col("id") + " = " + fk + " AND " + b.col("deleted_at") +
		" IS NULL AND " + inner + ")", nil
}

// share 返回共享部分的谓词（第 8.9 节）。
// level 非空时只匹配该级别（edit）。
func (b *binder) share(o *Object, level string) string {
	uid := b.userID()
	lv := ""
	if level != "" {
		lv = " AND s.level = " + quoteLiteral(level)
	}
	return "EXISTS (SELECT 1 FROM " + b.p.sysSchema + ".record_share s WHERE s.object_id = " + quoteLiteral(o.ID) +
		" AND s.record_id = " + b.col("id") + lv +
		" AND (s.expires_at IS NULL OR s.expires_at > now())" +
		" AND ((s.subject_type = 'user' AND s.subject_id = " + uid + ")" +
		" OR (s.subject_type = 'group' AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = " + uid + "))" +
		" OR (s.subject_type = 'department' AND s.subject_id = ANY(" + b.deptIDs() + "))))"
}

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// grantsFor 返回 Subject 的有效角色中授予动作 action 的条目（按编译顺序）。
func (o *Object) grantsFor(s Subject, action string) []*Grant {
	var out []*Grant
	for _, g := range o.Grants {
		if g.Allows(action) && s.HasRole(g.RoleID) {
			out = append(out, g)
		}
	}
	return out
}

func (p *Policy) lookup(s Subject, object, alias string) (*Object, error) {
	o, ok := p.objects[object]
	if !ok {
		return nil, fmt.Errorf("应用 %s 没有对象 %s", p.AppKey, object)
	}
	if alias != "" && !reAlias.MatchString(alias) {
		return nil, fmt.Errorf("非法的表别名 %q", alias)
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return o, nil
}

// orTerms 用 OR 组合谓词：任一项为 true 时整体为 true，没有项时为 false。
func orTerms(terms []string) string {
	if len(terms) == 0 {
		return "false"
	}
	if slices.Contains(terms, "true") {
		return "true"
	}
	if len(terms) == 1 {
		return terms[0]
	}
	return "(" + strings.Join(terms, " OR ") + ")"
}

// ReadPredicate 返回查询编译器使用的读行谓词（第 8.8 节读规则第 1 条、第 7.3 节）：Subject 的有效角色中
// 授予 read 的条目的 rows(e) 之或，再或共享子查询；没有任何条目时为 false。alias 为目标表别名，
// 绑定参数从 $(argOffset+1) 开始编号。
func (p *Policy) ReadPredicate(s Subject, object, alias string, argOffset int) (sqlgen.Fragment, error) {
	o, err := p.lookup(s, object, alias)
	if err != nil {
		return sqlgen.Fragment{}, err
	}
	b := p.binder(alias, argOffset, &s)
	sql, err := b.readTerms(o, o.grantsFor(s, ActionRead))
	if err != nil {
		return sqlgen.Fragment{}, err
	}
	return sqlgen.Fragment{SQL: sql, Args: b.args}, nil
}

// readTerms 组合给定 read 条目的行谓词与共享谓词（有条目时才加入共享，第 8.9 节）。
func (b *binder) readTerms(o *Object, grants []*Grant) (string, error) {
	var terms []string
	for _, g := range grants {
		if hasAll(g) {
			return "true", nil
		}
	}
	for _, g := range grants {
		s, err := b.grantRows(o, g, true)
		if err != nil {
			return "", err
		}
		terms = append(terms, s)
	}
	if len(terms) > 0 {
		terms = append(terms, b.share(o, ""))
	}
	return orTerms(terms), nil
}

func hasAll(g *Grant) bool {
	return slices.ContainsFunc(g.Rows, func(r Row) bool { return r.Scope == ScopeAll })
}
