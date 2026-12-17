package authz

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

//go:embed roles.sql
var rolesSQLFile string

// rolesSQL 是 roles.sql 中按名称切分的语句。
var rolesSQL = parseNamedSQL(rolesSQLFile)

// parseNamedSQL 把 "-- name: x" 分段的 SQL 文件解析为名称 → 语句（去掉整行注释与末尾分号）。
func parseNamedSQL(src string) map[string]string {
	return sqlfile.ParseWith(src, sqlfile.Options{StripComments: true, TrimSemicolon: true})
}

// 示例引用的固定 ID（契约测试在库中准备同 ID 的用户与部门，使示例可执行）。
const (
	exampleRoleUserID = "0193b0c0-7a1e-7000-8000-00000000a001"
	exampleRoleDeptID = "0193b0c0-7a1e-7000-8000-00000000d001"
)

// RolesOptions 配置 Roles。
type RolesOptions struct {
	// DB 是 runtime 连接池（zeokeel_runtime）：应用事务 SET ROLE zeokeel_app_<key>_rw，
	// 读取平台用户、用户组、部门时 SET ROLE zeokeel_platform_rw。
	DB store.Beginner
	// Policies 返回应用当前快照的权限编译产物（角色清单）。
	Policies PolicySource
	// Subjects 可选：提交后使本实例的有效角色缓存立即失效（第 8.3 节）。
	Subjects *Subjects
	Now      func() time.Time
	NewID    func() uuid.UUID
}

// Roles 提供应用角色成员管理能力 <app>.role.list / members / bind / unbind / impact / explain（第 8.3 节、第 10.4.2 节）。
// 能力级授权（第 8.3.1 节矩阵）由 Decider 在 registry 第 ⑤ 步判定；"业务管理员只能授予业务角色" 由 handler 判定。
type Roles struct {
	o RolesOptions
}

// NewRoles 创建 Roles。
func NewRoles(o RolesOptions) *Roles {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	if o.Subjects == nil && o.DB != nil {
		// 业务管理员只能授予业务角色（第 8.3.1 节）：判定调用者的有效角色需要 Subjects
		o.Subjects = NewSubjects(o.DB, SubjectsOptions{})
	}
	return &Roles{o: o}
}

const roleIdemProp = `"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}`

const (
	roleProp        = `"role":{"type":"string","minLength":1,"maxLength":128,"description":"角色名（DSL 中 Role 的 metadata.name；内置角色为 admin（应用负责人）、developer（应用开发者）、biz_admin（业务管理员），与 DSL 同名时名称指 DSL 角色）或角色稳定 ID"}`
	subjectTypeProp = `"subjectType":{"type":"string","enum":["user","group","department"],"description":"成员类型：用户、用户组或部门"}`
	subjectIDProp   = `"subjectId":{"type":"string","format":"uuid","description":"用户、用户组或部门的 ID"}`
	includeSubProp  = `"includeSubDepartments":{"type":"boolean","description":"仅部门：是否包含下级部门的成员，默认 false"}`
	scopeDeptProp   = `"scopeDepartment":{"type":"string","format":"uuid","description":"按部门授予的角色：该绑定适用的部门（必填）；普通角色不填"}`
	scopeChildProp  = `"scopeIncludeChildren":{"type":"boolean","description":"按部门授予时是否含下级部门，默认 false"}`
	roleRefOut      = `"id":{"type":"string"},"name":{"type":"string"},"title":{"type":"string"}`
)

// Specs 返回应用 app 的 role.* 能力（第 10.4.2 节；风险与确认按第 10.1.2 节，注解按第 10.1.3 节）。
// app 为应用引用：测试环境（"<key>@test"）的能力读写测试环境的 role_binding，能力 ID 仍以 key 为前缀（第 6.20.6 节）。
func (r *Roles) Specs(app string) []contract.CapabilitySpec {
	key, _ := store.SplitAppRef(app)
	ex := func(title, in string) contract.Example {
		return contract.Example{Title: title, Input: json.RawMessage(in)}
	}
	query := func(verb, title, desc, props string, required []string, out string, h func(context.Context, *contract.Call) (*contract.Result, error),
		exs ...contract.Example) contract.CapabilitySpec {
		return contract.CapabilitySpec{
			ID: key + ".role." + verb, Scope: contract.ScopeApp, App: key, Kind: contract.KindQuery, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: objectSchema(props, required, true), Output: json.RawMessage(out), Examples: exs,
			Annotations: contract.Annotations{ReadOnly: true, Idempotent: true}, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
			Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
		}
	}
	mutation := func(verb, title, desc, props string, out string, h func(context.Context, *contract.Call) (*contract.Result, error),
		exs ...contract.Example) contract.CapabilitySpec {
		return contract.CapabilitySpec{
			ID: key + ".role." + verb, Scope: contract.ScopeApp, App: key, Kind: contract.KindMutation, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: objectSchema(props+","+roleIdemProp, []string{"role", "subjectType", "subjectId"}, true),
			Output: json.RawMessage(out), Examples: exs,
			Annotations: contract.Annotations{Destructive: true}, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman,
			Audit: contract.AuditMutation, Idempotent: true,
			Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
		}
	}
	bindingOut := `"role":{"type":"string"},"roleId":{"type":"string"},"subjectType":{"type":"string"},"subjectId":{"type":"string","format":"uuid"}`
	userArgs := `{"role":"sales","subjectType":"user","subjectId":"` + exampleRoleUserID + `"}`
	return []contract.CapabilitySpec{
		query("list", "应用角色", "列出本应用的角色及各角色的成员数：内置的应用负责人、应用开发者、业务管理员在前，其后是 DSL 中定义的业务角色。"+
			"level 为 owner | developer | biz_admin | business；summary 是一句能力说明；default 为 true 的是新成员通常给的业务角色。",
			"", nil,
			`{"type":"object","properties":{"roles":{"type":"array","items":{"type":"object","properties":{`+roleRefOut+
				`,"builtin":{"type":"boolean"},"memberCount":{"type":"integer"},"scopedByDepartment":{"type":"boolean"},"default":{"type":"boolean"},`+
				`"level":{"type":"string","enum":["owner","developer","biz_admin","business"]},"summary":{"type":"string"}},`+
				`"required":["id","name","title","builtin","memberCount","level","summary"]}}},"required":["roles"]}`,
			func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return r.list(ctx, app, c) },
			ex("列出角色", `{}`)),
		query("members", "角色成员", "列出某个角色的成员：用户、用户组、部门（部门可含下级部门）。用户在应用中的有效角色是直接绑定、所在用户组绑定与所在部门绑定的并集。",
			roleProp, []string{"role"},
			`{"type":"object","properties":{"role":{"type":"object","properties":{`+roleRefOut+`},"required":["id","name","title"]},`+
				`"members":{"type":"array","items":{"type":"object","properties":{"subjectType":{"type":"string"},"subjectId":{"type":"string","format":"uuid"},`+
				`"displayName":{"type":"string"},"includeSubDepartments":{"type":"boolean"},"createdBy":{"type":"string","format":"uuid"},`+
				`"createdAt":{"type":"string","format":"date-time"},"scopeDepartmentId":{"type":"string","format":"uuid"},"scopeDepartmentName":{"type":"string"},`+
				`"scopeIncludeChildren":{"type":"boolean"}},"required":["subjectType","subjectId","displayName","includeSubDepartments","createdAt"]}}},`+
				`"required":["role","members"]}`,
			func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return r.members(ctx, app, c) },
			ex("查看应用负责人", `{"role":"admin"}`)),
		r.impactSpec(app, key),
		r.explainSpec(app, key),
		r.withBuiltinGuard(app, true, r.withDryRun(app, mutation("bind", "绑定应用角色", "把角色授予用户、用户组或部门（部门可选含下级部门）；已绑定时不重复，只更新是否含下级部门。"+
			"内置角色（应用负责人 admin、应用开发者 developer、业务管理员 biz_admin）只有应用负责人可以授予；授予前可用 role.impact 查看影响。"+
			"按部门授予的角色（role.list 中 scopedByDepartment 为 true）须用 scopeDepartment 选择适用的部门，同一成员可在多个部门各绑定一次。",
			roleProp+","+subjectTypeProp+","+subjectIDProp+","+includeSubProp+","+scopeDeptProp+","+scopeChildProp,
			`{"type":"object","properties":{`+bindingOut+`,"includeSubDepartments":{"type":"boolean"},"created":{"type":"boolean"},`+
				`"scopeDepartment":{"type":"string","format":"uuid"},"scopeIncludeChildren":{"type":"boolean"}},`+
				`"required":["role","roleId","subjectType","subjectId","includeSubDepartments","created"]}`,
			func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return r.bind(ctx, app, c) },
			ex("把销售角色授予用户", userArgs),
			ex("把销售角色授予部门（含下级部门）", `{"role":"sales","subjectType":"department","subjectId":"`+exampleRoleDeptID+`","includeSubDepartments":true}`)))),
		r.withBuiltinGuard(app, false, mutation("unbind", "解除应用角色", "解除用户、用户组或部门的角色绑定；不存在时 removed 为 false。解除后应用不再有任何应用负责人时拒绝（conflict）。"+
			"按部门授予的绑定用 scopeDepartment 指明要解除哪个部门的绑定。",
			roleProp+","+subjectTypeProp+","+subjectIDProp+","+scopeDeptProp,
			`{"type":"object","properties":{`+bindingOut+`,"removed":{"type":"boolean"},"scopeDepartment":{"type":"string","format":"uuid"}},"required":["role","roleId","subjectType","subjectId","removed"]}`,
			func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return r.unbind(ctx, app, c) },
			ex("撤销用户的销售角色", userArgs))),
	}
}

func objectSchema(props string, required []string, closed bool) json.RawMessage {
	s := `{"type":"object","properties":{` + props + `}`
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		s += `,"required":` + string(b)
	}
	if closed {
		s += `,"additionalProperties":false`
	}
	return json.RawMessage(s + "}")
}

// roleRef 是结果中的角色引用。
type roleRef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"`
}

type roleListItem struct {
	roleRef
	Builtin            bool   `json:"builtin"`
	MemberCount        int    `json:"memberCount"`
	ScopedByDepartment bool   `json:"scopedByDepartment,omitempty"`
	Default            bool   `json:"default,omitempty"`
	Level              string `json:"level"`
	Summary            string `json:"summary"`
}

type roleMember struct {
	SubjectType           string     `json:"subjectType"`
	SubjectID             uuid.UUID  `json:"subjectId"`
	DisplayName           string     `json:"displayName"`
	IncludeSubDepartments bool       `json:"includeSubDepartments"`
	CreatedBy             *uuid.UUID `json:"createdBy,omitempty"`
	CreatedAt             time.Time  `json:"createdAt"`
	// 按部门授予（ADR-071）
	ScopeDepartmentID    *uuid.UUID `json:"scopeDepartmentId,omitempty"`
	ScopeDepartmentName  *string    `json:"scopeDepartmentName,omitempty"`
	ScopeIncludeChildren *bool      `json:"scopeIncludeChildren,omitempty"`
}

type bindArgs struct {
	Role                  string `json:"role"`
	SubjectType           string `json:"subjectType"`
	SubjectID             string `json:"subjectId"`
	IncludeSubDepartments bool   `json:"includeSubDepartments"`
	ScopeDepartment       string `json:"scopeDepartment"`
	ScopeIncludeChildren  bool   `json:"scopeIncludeChildren"`
}

type bindingResult struct {
	Role                  string     `json:"role"`
	RoleID                string     `json:"roleId"`
	SubjectType           string     `json:"subjectType"`
	SubjectID             uuid.UUID  `json:"subjectId"`
	IncludeSubDepartments *bool      `json:"includeSubDepartments,omitempty"`
	Created               *bool      `json:"created,omitempty"`
	Removed               *bool      `json:"removed,omitempty"`
	ScopeDepartment       *uuid.UUID `json:"scopeDepartment,omitempty"`
	ScopeIncludeChildren  *bool      `json:"scopeIncludeChildren,omitempty"`
}

func fieldError(field, reason, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: reason, Message: msg}}
	return e
}

// appCtx 返回应用的权限编译产物与名称；应用不存在时为 not_found。
func (r *Roles) appCtx(app string) (*Policy, store.AppNames, error) {
	var pol *Policy
	if r.o.Policies != nil {
		pol, _ = r.o.Policies.Policy(app)
	}
	if pol == nil {
		return nil, store.AppNames{}, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在或未发布", app)
	}
	n, err := store.AppNamesFor(app)
	if err != nil {
		return nil, store.AppNames{}, err
	}
	return pol, n, nil
}

// resolveRole 按角色名或稳定 ID 查找角色。
func resolveRole(pol *Policy, ref string) (*Role, error) {
	if id, ok := pol.RoleIDByName(ref); ok {
		ref = id
	}
	if role, ok := pol.Role(ref); ok {
		return role, nil
	}
	return nil, fieldError("role", "not_found", fmt.Sprintf("应用 %s 没有角色 %s", pol.AppKey, ref))
}

func decodeCall(c *contract.Call, v any) error {
	if err := json.Unmarshal(c.Args, v); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
	}
	return nil
}

func sqlFor(name string, n store.AppNames) string {
	return strings.ReplaceAll(rolesSQL[name], "{{sys}}", pgx.Identifier{n.SysSchema}.Sanitize())
}

// session 返回应用事务的会话变量：调用者的有效角色与部门（role_binding 等系统表没有 RLS，主要用于审计上下文）。
func (r *Roles) session(ctx context.Context, app string, c *contract.Call) (store.Session, error) {
	p := c.Principal
	if p == nil {
		return store.Session{}, contract.Errorf(contract.CodeUnauthenticated, "缺少调用者")
	}
	if r.o.Subjects != nil {
		return r.o.Subjects.Session(ctx, app, p.UserID, c.RequestID)
	}
	return store.Session{UserID: p.UserID.String(), RoleIDs: []string{}, DeptIDs: []string{}, RequestID: c.RequestID}, nil
}

func (r *Roles) list(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	pol, n, err := r.appCtx(app)
	if err != nil {
		return nil, err
	}
	sess, err := r.session(ctx, app, c)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: n.RWRole, Session: sess, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlFor("member_counts", n))
		if err != nil {
			return err
		}
		var id string
		var cnt int
		_, err = pgx.ForEachRow(rows, []any{&id, &cnt}, func() error {
			counts[id] = cnt
			return nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取应用 %s 的角色成员数: %w", app, err)
	}
	items := []roleListItem{}
	for _, role := range pol.Roles() {
		items = append(items, roleListItem{roleRef: roleRef{ID: role.ID, Name: role.Name, Title: role.Title}, Builtin: role.Builtin, MemberCount: counts[role.ID],
			ScopedByDepartment: role.ScopedByDept, Default: role.Default, Level: role.Level, Summary: pol.RoleSummary(role)})
	}
	return &contract.Result{Value: map[string]any{"roles": items}}, nil
}

func (r *Roles) members(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	pol, n, err := r.appCtx(app)
	if err != nil {
		return nil, err
	}
	var in struct {
		Role string `json:"role"`
	}
	if err := decodeCall(c, &in); err != nil {
		return nil, err
	}
	role, err := resolveRole(pol, in.Role)
	if err != nil {
		return nil, err
	}
	sess, err := r.session(ctx, app, c)
	if err != nil {
		return nil, err
	}
	ms := []roleMember{}
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: n.RWRole, Session: sess, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlFor("members", n), role.ID)
		if err != nil {
			return err
		}
		var m roleMember
		var by uuid.UUID
		var scope *uuid.UUID
		var scopeChildren bool
		_, err = pgx.ForEachRow(rows, []any{&m.SubjectType, &m.SubjectID, &m.IncludeSubDepartments, &by, &m.CreatedAt, &scope, &scopeChildren}, func() error {
			x := m
			b := by
			x.CreatedBy = &b
			if scope != nil {
				sd, sc := *scope, scopeChildren
				x.ScopeDepartmentID, x.ScopeIncludeChildren = &sd, &sc
			}
			x.CreatedAt = x.CreatedAt.UTC()
			ms = append(ms, x)
			return nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取角色 %s 的成员: %w", role.ID, err)
	}
	if err := r.fillNames(ctx, c, ms); err != nil {
		return nil, err
	}
	return &contract.Result{Value: map[string]any{"role": roleRef{ID: role.ID, Name: role.Name, Title: role.Title}, "members": ms}}, nil
}

// fillNames 以 zeokeel_platform_rw 读取成员的显示名（已删除的成员为空串）。
func (r *Roles) fillNames(ctx context.Context, c *contract.Call, ms []roleMember) error {
	if len(ms) == 0 {
		return nil
	}
	ids := map[string][]uuid.UUID{"user": {}, "group": {}, "department": {}}
	for _, m := range ms {
		ids[m.SubjectType] = append(ids[m.SubjectType], m.SubjectID)
		if m.ScopeDepartmentID != nil {
			ids["department"] = append(ids["department"], *m.ScopeDepartmentID)
		}
	}
	names := map[string]string{}
	err := store.InTx(ctx, r.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true, Session: platformSession(c)},
		func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, rolesSQL["subject_names"], ids["user"], ids["group"], ids["department"])
			if err != nil {
				return err
			}
			var typ, name string
			var id uuid.UUID
			_, err = pgx.ForEachRow(rows, []any{&typ, &id, &name}, func() error {
				names[typ+":"+id.String()] = name
				return nil
			})
			return err
		})
	if err != nil {
		return fmt.Errorf("读取成员显示名: %w", err)
	}
	for i := range ms {
		ms[i].DisplayName = names[ms[i].SubjectType+":"+ms[i].SubjectID.String()]
		if d := ms[i].ScopeDepartmentID; d != nil {
			n := names["department:"+d.String()]
			ms[i].ScopeDepartmentName = &n
		}
	}
	return nil
}

func platformSession(c *contract.Call) store.Session {
	s := store.Session{RequestID: c.RequestID}
	if c.Principal != nil {
		s.UserID = c.Principal.UserID.String()
	}
	return s
}

// checkBinding 校验绑定参数：角色存在、成员类型合法、成员存在（平台表）、includeSubDepartments 只用于部门。
func (r *Roles) checkBinding(ctx context.Context, pol *Policy, c *contract.Call, in bindArgs, checkSubject bool) (*Role, uuid.UUID, error) {
	role, err := resolveRole(pol, in.Role)
	if err != nil {
		return nil, uuid.Nil, err
	}
	var q string
	switch in.SubjectType {
	case "user":
		q = "user_exists"
	case "group":
		q = "group_exists"
	case "department":
		q = "department_exists"
	default:
		return nil, uuid.Nil, fieldError("subjectType", "enum", "成员类型必须是 user、group 或 department")
	}
	id, err := uuid.Parse(in.SubjectID)
	if err != nil {
		return nil, uuid.Nil, fieldError("subjectId", "format", "成员 ID 必须是 uuid")
	}
	if in.IncludeSubDepartments && in.SubjectType != "department" {
		return nil, uuid.Nil, fieldError("includeSubDepartments", "not_applicable", "只有部门成员可以包含下级部门")
	}
	if !checkSubject {
		return role, id, nil
	}
	var ok bool
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true, Session: platformSession(c)},
		func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, rolesSQL[q], id).Scan(&ok) })
	if err != nil {
		return nil, uuid.Nil, fmt.Errorf("检查成员是否存在: %w", err)
	}
	if !ok {
		return nil, uuid.Nil, fieldError("subjectId", "not_found", "用户、用户组或部门不存在")
	}
	return role, id, nil
}

// checkScope 校验按部门授予的部门（ADR-071）：按部门授予的角色在绑定时必须选择部门，普通角色不能带部门；
// checkExists 时部门须存在。返回 nil 表示普通授予。
func (r *Roles) checkScope(ctx context.Context, c *contract.Call, role *Role, in bindArgs, binding bool) (*uuid.UUID, error) {
	if in.ScopeDepartment == "" {
		if binding && role.ScopedByDept {
			return nil, fieldError("scopeDepartment", "required", "请选择部门：该角色按部门授予")
		}
		if in.ScopeIncludeChildren {
			return nil, fieldError("scopeIncludeChildren", "not_applicable", "只有按部门授予时可以包含下级部门")
		}
		return nil, nil
	}
	d, err := uuid.Parse(in.ScopeDepartment)
	if err != nil {
		return nil, fieldError("scopeDepartment", "format", "部门 ID 必须是 uuid")
	}
	if !binding {
		return &d, nil
	}
	if !role.ScopedByDept {
		return nil, fieldError("scopeDepartment", "not_applicable", "该角色不按部门授予，不能选择部门")
	}
	var ok bool
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true, Session: platformSession(c)},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, rolesSQL["department_exists"], d).Scan(&ok)
		})
	if err != nil {
		return nil, fmt.Errorf("检查部门是否存在: %w", err)
	}
	if !ok {
		return nil, fieldError("scopeDepartment", "not_found", "部门不存在")
	}
	return &d, nil
}

func (r *Roles) bind(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	pol, n, err := r.appCtx(app)
	if err != nil {
		return nil, err
	}
	var in bindArgs
	if err := decodeCall(c, &in); err != nil {
		return nil, err
	}
	if err := r.guardBuiltin(ctx, app, pol, c, in.Role, true); err != nil {
		return nil, err
	}
	role, id, err := r.checkBinding(ctx, pol, c, in, true)
	if err != nil {
		return nil, err
	}
	scope, err := r.checkScope(ctx, c, role, in, true)
	if err != nil {
		return nil, err
	}
	return r.mutate(ctx, app, n, c, func(ctx context.Context, tx pgx.Tx, now time.Time) (any, error) {
		var created bool
		if err := tx.QueryRow(ctx, sqlFor("bind", n), role.ID, in.SubjectType, id, in.IncludeSubDepartments, c.Principal.UserID, now,
			scope, in.ScopeIncludeChildren).Scan(&created); err != nil {
			return nil, fmt.Errorf("写 role_binding: %w", err)
		}
		sub := in.IncludeSubDepartments
		out := bindingResult{Role: role.Name, RoleID: role.ID, SubjectType: in.SubjectType, SubjectID: id,
			IncludeSubDepartments: &sub, Created: &created}
		if scope != nil {
			sc := in.ScopeIncludeChildren
			out.ScopeDepartment, out.ScopeIncludeChildren = scope, &sc
		}
		return out, nil
	})
}

func (r *Roles) unbind(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	pol, n, err := r.appCtx(app)
	if err != nil {
		return nil, err
	}
	var in bindArgs
	if err := decodeCall(c, &in); err != nil {
		return nil, err
	}
	if err := r.guardBuiltin(ctx, app, pol, c, in.Role, false); err != nil {
		return nil, err
	}
	// 解除时不要求成员仍存在（已删除的用户组、部门的绑定也可以解除）
	role, id, err := r.checkBinding(ctx, pol, c, in, false)
	if err != nil {
		return nil, err
	}
	scope, err := r.checkScope(ctx, c, role, in, false)
	if err != nil {
		return nil, err
	}
	return r.mutate(ctx, app, n, c, func(ctx context.Context, tx pgx.Tx, _ time.Time) (any, error) {
		tag, err := tx.Exec(ctx, sqlFor("unbind", n), role.ID, in.SubjectType, id, scope)
		if err != nil {
			return nil, fmt.Errorf("删除 role_binding: %w", err)
		}
		removed := tag.RowsAffected() > 0
		// 测试环境不适用 "不能移除最后一个应用负责人"：正式版负责人与开发者隐式为测试环境的 rol_admin（第 6.20.6 节）
		if removed && role.ID == AdminRoleID && !n.Env.IsTest() {
			var ok bool
			if err := tx.QueryRow(ctx, sqlFor("admin_holder_exists", n)).Scan(&ok); err != nil {
				return nil, fmt.Errorf("检查剩余的应用负责人: %w", err)
			}
			if !ok {
				return nil, contract.Errorf(contract.CodeConflict, "不能解除：解除后应用 %s 将不再有任何应用负责人，请先把「应用负责人」授予其他人", app)
			}
		}
		return bindingResult{Role: role.Name, RoleID: role.ID, SubjectType: in.SubjectType, SubjectID: id, Removed: &removed, ScopeDepartment: scope}, nil
	})
}

// mutate 在一个 zeokeel_app_<key>_rw 事务中执行成员变更（registry 第 ⑧ 步）：幂等占位、fn、
// NOTIFY roles_changed（带应用 key，随提交送达）、应用审计；提交前把幂等行置为 done。
// 提交后使本实例的有效角色缓存失效（第 8.3 节）。
func (r *Roles) mutate(ctx context.Context, app string, n store.AppNames, c *contract.Call,
	fn func(ctx context.Context, tx pgx.Tx, now time.Time) (any, error)) (*contract.Result, error) {
	sess, err := r.session(ctx, app, c)
	if err != nil {
		return nil, err
	}
	start := r.o.Now()
	p := c.Principal
	var res *contract.Result
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: n.RWRole, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		res = nil
		if c.IdempotencyKey != "" {
			replayed, err := idemPlaceholder(ctx, tx, sqlFor("idempotency_placeholder", n), c)
			if err != nil || replayed != nil {
				res = replayed
				return err
			}
		}
		now := r.o.Now().UTC()
		out, err := fn(ctx, tx, now)
		if err != nil {
			return err
		}
		if err := NotifyRolesChanged(ctx, tx, app); err != nil {
			return fmt.Errorf("通知 roles_changed: %w", err)
		}
		b, err := json.Marshal(out)
		if err != nil {
			return fmt.Errorf("编码结果: %w", err)
		}
		args := []byte(c.Args)
		if len(args) == 0 {
			args = []byte(`{}`)
		}
		// 接入应用审计哈希链（第 10.8.1 节）。
		chain, err := store.AppAuditChain(n.Ref) // 测试环境写测试环境的审计链（<key>@test）
		if err != nil {
			return err
		}
		uid, client, ch, trace := p.UserID, p.ClientID, string(p.Channel), c.RequestID
		dur := int(r.o.Now().Sub(start).Milliseconds())
		if _, err := store.AppendAudit(ctx, tx, chain, store.AuditEntry{ID: r.o.NewID(), At: now, UserID: &uid, ClientID: &client,
			Channel: &ch, CapabilityID: c.CapabilityID, Outcome: "ok", Args: args, ResultSummary: b, TraceID: &trace, DurationMS: &dur}); err != nil {
			return fmt.Errorf("写应用审计: %w", err)
		}
		if c.IdempotencyKey != "" {
			if _, err := tx.Exec(ctx, sqlFor("idempotency_done", n), p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, b); err != nil {
				return fmt.Errorf("幂等行置为 done: %w", err)
			}
		}
		var v any
		_ = json.Unmarshal(b, &v)
		res = &contract.Result{Value: v}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !res.Replayed && r.o.Subjects != nil {
		r.o.Subjects.Invalidate(app)
	}
	return res, nil
}

// idemPlaceholder 执行幂等占位（第 10.7 节）。返回非空结果表示重放；(nil, nil) 表示继续执行。
// 各应用系统表的占位 SQL 由 sqlFor 提供，行解释与重放提示统一由 internal/store 提供（与 platform/federation/data 一致）。
func idemPlaceholder(ctx context.Context, tx pgx.Tx, sql string, c *contract.Call) (*contract.Result, error) {
	p := c.Principal
	row, err := store.ScanIdemRow(tx.QueryRow(ctx, sql, p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, c.ArgsHash))
	if err != nil {
		return nil, fmt.Errorf("幂等占位: %w", err)
	}
	return store.HandleExistingIdem(c, row)
}
