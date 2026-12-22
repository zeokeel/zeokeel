package authz

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/store"
)

// AdminRoleID 是每个应用内置应用负责人角色的稳定 ID（第 8.3 节；ID 沿用 v1 的 "应用管理员"，ADR-227）。
const AdminRoleID = store.RoleAdminID

// AdminRoleName 是内置应用负责人的角色名，DSL 中不得定义。
const AdminRoleName = "admin"

// AdminRoleTitle 是内置应用负责人的显示名（ADR-227）。
const AdminRoleTitle = "应用负责人"

// 应用开发者、业务管理员（第 8.3.1 节，ADR-227）。名称是保留名：DSL 同名角色为警告，按名称引用时指 DSL 角色（ADR-228）。
const (
	DeveloperRoleID    = "rol_developer"
	DeveloperRoleName  = "developer"
	DeveloperRoleTitle = "应用开发者"
	BizAdminRoleID     = "rol_biz_admin"
	BizAdminRoleName   = "biz_admin"
	BizAdminRoleTitle  = "业务管理员"
)

// 角色级别（role.list 的 level，第 8.3.1 节）。
const (
	LevelOwner     = "owner"
	LevelDeveloper = "developer"
	LevelBizAdmin  = "biz_admin"
	LevelBusiness  = "business"
)

// bizAdminActions 是业务管理员内置条目授予的动作（全部数据只读，第 8.3.1 节）。
var bizAdminActions = []string{ActionRead, ActionExport, ActionHistory, "print"}

// IsBuiltinRoleID 报告 id 是否为内置角色（负责人、开发者、业务管理员）的保留 ID。
func IsBuiltinRoleID(id string) bool {
	return id == AdminRoleID || id == DeveloperRoleID || id == BizAdminRoleID
}

// 数据范围（第 8.5 节）。ScopeFilter 表示 rows[].filter。
const (
	ScopeAll          = "all"
	ScopeOwner        = "owner"
	ScopeSubordinates = "subordinates"
	ScopeDepartment   = "department"
	ScopeCreatedByMe  = "created_by_me"
	ScopeField        = "field"
	ScopeFilter       = "filter"
	// ScopeDepartmentField：记录上的部门字段属于用户部门（按部门授予的角色为绑定部门），可含下级（ADR-077）。
	ScopeDepartmentField = "departmentField"
	// ScopeCompany：记录的公司字段（Object.spec.company）属于用户所属公司，默认含下属公司（ADR-095）。
	ScopeCompany = "company"
)

// 第 8.4 节的固定动作。
const (
	ActionRead    = "read"
	ActionCreate  = "create"
	ActionUpdate  = "update"
	ActionDelete  = "delete"
	ActionRestore = "restore"
	ActionAssign  = "assign"
	ActionExport  = "export"
	ActionHistory = "history"
	ActionShare   = "share"
)

// CompileInput 是权限编译的输入。
type CompileInput struct {
	App AppInput
	// Engine 编译 rows[].filter 与 when（与快照中其他 CEL 共用缓存）。
	Engine *expr.Engine
}

// AppInput 是一份已通过校验的应用 DSL 中与权限有关的部分。authz 与 schema 同层，不 import DSL 类型，
// 由 cmd/zeokeel 把 dsl.App 适配为本结构（schema.PolicyCompiler 的实现）。
type AppInput struct {
	Key        string
	Env        contract.Env // v2：环境；测试环境以 <sk> = <key>_test 生成 schema 与角色名（第 3.9 节）
	TimeZone   string       // Application.spec.timezone（IANA）；空为 UTC
	AppActions []string     // 应用级 Action 名（spec.object 省略的 Action）
	Objects    []ObjectInput
	Roles      []RoleInput // DSL 中的 Role（不含内置 admin）
}

// ObjectInput 是一个对象。
type ObjectInput struct {
	Name        string // api_name（= 表名）
	Title       string // metadata.title（显示名，role.list 的 summary 用；空时用 Name）
	ID          string // 稳定 ID（obj_…）
	Fields      []FieldInput
	StateField  string // spec.stateMachine.field；无状态机为空
	Transitions []TransitionInput
	Actions     []string // 对象级 Action 名
	// Parent 非空表示本对象是组成关系的明细（ADR-060）：读权限取父对象的读谓词，写权限取父对象的 update；
	// 角色条目只保留字段限制。由 cmd/zeokeel 按父对象 spec.relations.<名>.composition 填写。
	Parent *ParentInput
	// CompanyField 是 Object.spec.company.field（ADR-095）；空表示对象不区分公司。
	CompanyField string
}

// ParentInput 是组成明细的父对象与明细上指向父的 ref 字段。
type ParentInput struct {
	Object string // 父对象名
	FK     string // 明细中指向父记录的 ref 字段名
}

// FieldInput 是一个 DSL 字段（不含系统列）。
type FieldInput struct {
	Name      string // api_name（= 列名）
	Type      string // 逻辑类型（第 5.5.4 节）
	MaxLength int    // CEL 成本估算上界；0 表示未声明
	MaxItems  int
	// Computed 表示公式、汇总或自动编号字段（第 8.8 节：永不可写）。
	Computed bool
}

// TransitionInput 是状态机流转。
type TransitionInput struct {
	Name  string
	Roles []string // transitions[].roles（角色名）
}

// RoleInput 是 DSL 中的 Role（第 5.6 节）。
type RoleInput struct {
	Name        string
	ID          string
	Title       string // metadata.title（显示名，可为空）
	Permissions []PermissionInput
	AppActions  []string // 应用级 Action 名或 "*"
	// ScopedByDept 为 true 时按部门授予（ADR-071）。
	ScopedByDept bool
	// Default 为 true 表示 DSL 默认业务角色（spec.default，ADR-231），只影响界面。
	Default bool
}

// PermissionInput 是权限条目（第 8.4 节）。
type PermissionInput struct {
	Objects  []string // 对象名或 "*"
	Actions  []string
	Rows     []RowInput // 省略表示 [{scope: all}]
	Deny     []string   // fields.deny
	ReadOnly []string   // fields.readOnly
	When     string
}

// RowInput 是数据范围的一项（第 8.5 节）：Scope 或 Filter 二选一。
type RowInput struct {
	Scope  string
	Field  string // Scope = field 时的 user / multiuser 字段；departmentField 时的 department 字段
	Filter string
	// IncludeChildren 只用于 departmentField：含下级部门。
	IncludeChildren bool
	// IncludeSubsidiaries 只用于 company：含下属公司；nil 视为 true（ADR-095）。
	IncludeSubsidiaries *bool
}

// Policy 是一个应用快照的权限编译产物（第 8 章）：每个角色的功能权限、行级规则、字段权限与 when。
// 不可变，可并发使用。
type Policy struct {
	AppKey   string
	Env      contract.Env // v2：快照所属环境
	TimeZone string

	loc        *time.Location
	sk         string // 存储键 <sk>（sqlgen 的 round 翻译目标 app_<sk>_sys）
	schema     string // app_<sk>
	sysSchema  string // 已加引号的 "app_<key>_sys"
	rwRole     string
	roles      map[string]*Role
	roleByName map[string]string
	roleOrder  []string // 内置角色（负责人、开发者、业务管理员）在前，其后按 DSL 顺序
	objects    map[string]*Object
	objNames   []string
	appActions map[string]bool
}

// Role 是编译后的角色。
type Role struct {
	ID    string
	Name  string
	Title string
	Admin bool // 内置应用负责人（rol_admin）
	// Builtin 表示内置角色（负责人、开发者、业务管理员，第 8.3.1 节）。
	Builtin bool
	// Level 是角色级别：owner | developer | biz_admin | business。
	Level string
	// Default 是 DSL 默认业务角色（ADR-231）。
	Default bool
	// AppActions 是可执行的应用级 Action 名；AllAppActions 表示 "*"（admin 亦然）。
	AppActions    []string
	AllAppActions bool
	// ScopedByDept：按部门授予（ADR-071），成员绑定须带部门。
	ScopedByDept bool
}

// Object 是一个对象的物理信息与适用于它的权限条目。
type Object struct {
	Name  string
	ID    string // 对象稳定 ID
	Title string // 显示名（空时同 Name）
	Table string // 已加引号的 "app_<key>"."<表>"
	// Fields 是 DSL 字段名（不含系统列），按定义顺序。
	Fields []string
	// Grants 是适用于本对象的权限条目：先内置 admin，再按角色、条目顺序。
	Grants []*Grant

	columns  map[string]sqlgen.Column // 含系统列
	readOnly map[string]bool
	// parent 非空表示组成明细（ADR-060），parentFK 是明细上指向父记录的字段。
	parent      *Object
	parentFK    string
	transitions map[string][]string
	actions     map[string]bool // 对象级 Action 名
	record      *expr.Record
	company     string // 公司字段（ADR-095）；空表示不区分公司
}

// Grant 是权限条目在某个对象上的实例（第 8.4 节）。
type Grant struct {
	RoleID string
	Entry  int // Role.spec.permissions 的下标；内置负责人为 -1，内置业务管理员为 -2
	// AllActions 表示 actions: "*"。
	AllActions bool
	Actions    map[string]bool
	Rows       []Row // 多项之间为或；省略时为 [{scope: all}]
	Deny       map[string]bool
	ReadOnly   map[string]bool
	When       *expr.Program // nil 表示无条件
	// parent 非空表示组成明细的条目：由父对象的条目派生（ADR-060），动作按 childAction 映射到父条目，
	// 行谓词为父条目行谓词的 EXISTS 包装；Rows 为空、When 为 nil（父条目的 when 由写入管道对父记录求值）。
	parent *Grant
}

// Row 是一项数据范围（第 8.5 节）。
type Row struct {
	Scope  string // Scope* 常量
	Field  string // ScopeField：user / multiuser 字段名
	Multi  bool   // ScopeField：multiuser
	Filter *expr.Program
	// IncludeChildren：ScopeDepartmentField 含下级部门；ScopeCompany 含下属公司。
	// ScopeCompany 的 Field 为对象的公司字段；为空表示对象未声明公司字段（"*" 条目），该项不授予任何记录。
	IncludeChildren bool
}

// Allows 报告条目是否授予动作 action。
func (g *Grant) Allows(action string) bool {
	if g.parent != nil {
		return g.parent.Allows(childAction(action))
	}
	return g.AllActions || g.Actions[action]
}

// childAction 把明细上的动作映射为父对象上的动作（ADR-060）：写明细（create / update / delete / restore）
// 等于修改父记录；其余（read、history、export 等）取父对象的同名动作。
func childAction(action string) string {
	switch action {
	case ActionCreate, ActionUpdate, ActionDelete, ActionRestore:
		return ActionUpdate
	}
	return action
}

// Parent 返回组成明细的父对象与外键字段；不是明细时返回 nil。
func (o *Object) Parent() (*Object, string) { return o.parent, o.parentFK }

// Role 按稳定 ID 返回角色（含内置角色）。
func (p *Policy) Role(id string) (*Role, bool) {
	r, ok := p.roles[id]
	return r, ok
}

// Roles 返回全部角色：内置角色（负责人、开发者、业务管理员）在前，其后按 DSL 顺序。
func (p *Policy) Roles() []*Role {
	out := make([]*Role, 0, len(p.roleOrder))
	for _, id := range p.roleOrder {
		out = append(out, p.roles[id])
	}
	return out
}

// RoleIDByName 把角色名（内置名或 DSL metadata.name）解析为稳定 ID；与内置名 developer / biz_admin 同名的
// DSL 角色优先（ADR-228）。
func (p *Policy) RoleIDByName(name string) (string, bool) {
	id, ok := p.roleByName[name]
	return id, ok
}

// RoleNames 把有效角色 ID 转为本应用中的角色名（CEL user.roles）：被 DSL 同名角色遮蔽的内置角色不贡献名称，
// 因此 hasRole('developer') 在冲突时指 DSL 角色（ADR-228）。未知 ID 忽略。
func (p *Policy) RoleNames(ids []string) []string {
	var out []string
	for _, id := range ids {
		r, ok := p.roles[id]
		if !ok || p.roleByName[r.Name] != id {
			continue
		}
		out = append(out, r.Name)
	}
	return out
}

// Object 按对象名返回对象。
func (p *Policy) Object(name string) (*Object, bool) {
	o, ok := p.objects[name]
	return o, ok
}

// ObjectNames 返回全部对象名（DSL 顺序）。
func (p *Policy) ObjectNames() []string { return slices.Clone(p.objNames) }

// IsAppAction 报告 name 是否为应用级 Action。
func (p *Policy) IsAppAction(name string) bool { return p.appActions[name] }

// AlwaysReadOnly 报告字段是否在字段权限之外永远不可写（第 8.8 节：公式、汇总、自动编号、状态机字段；
// 系统列不在 Fields 中，同样不可写）。
func (o *Object) AlwaysReadOnly(field string) bool { return o.readOnly[field] }

// TransitionRoles 返回流转的 transitions[].roles（角色名）；省略时为 nil（第 8.7 节）。
func (o *Object) TransitionRoles(name string) []string { return o.transitions[name] }

// IsTransition 报告 name 是否为本对象的流转名。
func (o *Object) IsTransition(name string) bool {
	_, ok := o.transitions[name]
	return ok
}

// IsAction 报告 name 是否为本对象的对象级 Action 名。
func (o *Object) IsAction(name string) bool { return o.actions[name] }

// HasField 报告 name 是否为本对象的 DSL 字段（不含系统列）。
func (o *Object) HasField(name string) bool { return slices.Contains(o.Fields, name) }

// Record 返回本对象在 CEL 中的记录结构（when 求值时转换 self 用）。
func (o *Object) Record() *expr.Record { return o.record }

func (o *Object) column(f string) (sqlgen.Column, bool) {
	c, ok := o.columns[f]
	return c, ok
}

// Compile 编译应用的全部角色（含内置 admin）。DSL 应已通过校验；这里仍对每条规则做防御性检查，
// 任何错误都使快照构建失败。
func Compile(in CompileInput) (*Policy, error) {
	if in.Engine == nil {
		return nil, errors.New("权限编译：缺少 CEL Engine")
	}
	names, err := store.AppNamesForEnv(in.App.Key, in.App.Env)
	if err != nil {
		return nil, fmt.Errorf("权限编译：%w", err)
	}
	p := &Policy{AppKey: in.App.Key, Env: in.App.Env, sk: names.SK, TimeZone: "UTC", sysSchema: pgx.Identifier{names.SysSchema}.Sanitize(),
		schema: names.Schema, rwRole: names.RWRole,
		roles: map[string]*Role{}, roleByName: map[string]string{}, objects: map[string]*Object{}, appActions: map[string]bool{}}
	if in.App.TimeZone != "" {
		p.TimeZone = in.App.TimeZone
	}
	loc, err := time.LoadLocation(p.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("权限编译：应用时区 %q：%w", p.TimeZone, err)
	}
	p.loc = loc
	for _, a := range in.App.AppActions {
		p.appActions[a] = true
	}
	c := &compiler{in: in, p: p, envs: map[string]*objectEnvs{}}
	for _, o := range in.App.Objects {
		if err := c.object(o); err != nil {
			return nil, err
		}
	}
	for _, b := range []*Role{
		{ID: AdminRoleID, Name: AdminRoleName, Title: AdminRoleTitle, Admin: true, Builtin: true, Level: LevelOwner, AllAppActions: true},
		{ID: DeveloperRoleID, Name: DeveloperRoleName, Title: DeveloperRoleTitle, Builtin: true, Level: LevelDeveloper},
		{ID: BizAdminRoleID, Name: BizAdminRoleName, Title: BizAdminRoleTitle, Builtin: true, Level: LevelBizAdmin},
	} {
		p.roles[b.ID] = b
		p.roleOrder = append(p.roleOrder, b.ID)
		p.roleByName[b.Name] = b.ID
	}
	bizActions := map[string]bool{}
	for _, a := range bizAdminActions {
		bizActions[a] = true
	}
	for _, name := range p.objNames {
		o := p.objects[name]
		// 负责人：全部动作、全部行；业务管理员：全部行只读（第 8.8 节）。开发者不贡献条目。
		o.Grants = append(o.Grants,
			&Grant{RoleID: AdminRoleID, Entry: -1, AllActions: true,
				Rows: []Row{{Scope: ScopeAll}}, Deny: map[string]bool{}, ReadOnly: map[string]bool{}},
			&Grant{RoleID: BizAdminRoleID, Entry: -2, Actions: bizActions,
				Rows: []Row{{Scope: ScopeAll}}, Deny: map[string]bool{}, ReadOnly: map[string]bool{}})
	}
	if err := c.linkParents(); err != nil {
		return nil, err
	}
	for _, r := range in.App.Roles {
		if err := c.role(r); err != nil {
			return nil, err
		}
	}
	c.deriveChildGrants()
	return p, nil
}

type compiler struct {
	in   CompileInput
	p    *Policy
	envs map[string]*objectEnvs
	// childFields 是角色在明细对象上声明的字段限制（明细对象 → 角色 ID → deny / readOnly 的并集）。
	childFields map[string]map[string]*Grant
}

// linkParents 链接组成明细与父对象（ADR-060）：父对象必须存在且本身不是明细（最多两层）。
func (c *compiler) linkParents() error {
	for _, d := range c.in.App.Objects {
		if d.Parent == nil {
			continue
		}
		o := c.p.objects[d.Name]
		po, ok := c.p.objects[d.Parent.Object]
		if !ok || po == o {
			return fmt.Errorf("权限编译：明细对象 %s 的父对象 %q 不存在", d.Name, d.Parent.Object)
		}
		if _, ok := o.columns[d.Parent.FK]; !ok {
			return fmt.Errorf("权限编译：明细对象 %s 没有指向父对象的字段 %q", d.Name, d.Parent.FK)
		}
		o.parent, o.parentFK = po, d.Parent.FK
	}
	for _, name := range c.p.objNames {
		if o := c.p.objects[name]; o.parent != nil && o.parent.parent != nil {
			return fmt.Errorf("权限编译：明细对象 %s 的父对象 %s 本身也是明细，组成关系最多两层", name, o.parent.Name)
		}
	}
	return nil
}

// deriveChildGrants 为每个组成明细按父对象的条目派生条目（ADR-060）：每个父条目一个明细条目，
// 字段限制取该角色在明细上声明的 deny / readOnly 的并集。内置 admin 的条目同样派生（无字段限制）。
func (c *compiler) deriveChildGrants() {
	for _, name := range c.p.objNames {
		o := c.p.objects[name]
		if o.parent == nil {
			continue
		}
		o.Grants = nil
		for _, pg := range o.parent.Grants {
			g := &Grant{RoleID: pg.RoleID, Entry: pg.Entry, Actions: map[string]bool{}, Deny: map[string]bool{}, ReadOnly: map[string]bool{}, parent: pg}
			if fr := c.childFields[name][pg.RoleID]; fr != nil {
				g.Deny, g.ReadOnly = fr.Deny, fr.ReadOnly
			}
			o.Grants = append(o.Grants, g)
		}
	}
}

// objectEnvs 是对象的 CEL 环境（rows.filter、when），首次用到时创建：多数对象没有角色写过滤或条件，
// 大应用每次编译都为每个对象建两个环境会挤掉引擎的环境缓存（ADR-512）。
type objectEnvs struct {
	eng        *expr.Engine
	rec        *expr.Record
	loc        *time.Location
	name       string
	rows, when *expr.Env
}

func (e *objectEnvs) env(dst **expr.Env, decls expr.Decls) (*expr.Env, error) {
	if *dst == nil {
		env, err := e.eng.Env(decls, e.loc)
		if err != nil {
			return nil, fmt.Errorf("权限编译：对象 %s 的 CEL 环境：%w", e.name, err)
		}
		*dst = env
	}
	return *dst, nil
}

func (e *objectEnvs) rowsEnv() (*expr.Env, error) { return e.env(&e.rows, expr.FormulaDecls(e.rec)) }
func (e *objectEnvs) whenEnv() (*expr.Env, error) { return e.env(&e.when, expr.ConditionDecls(e.rec)) }

func (c *compiler) object(d ObjectInput) error {
	name := d.Name
	if _, dup := c.p.objects[name]; dup || name == "" {
		return fmt.Errorf("权限编译：对象名 %q 为空或重复", name)
	}
	if _, err := shortCode(d.ID); err != nil {
		return fmt.Errorf("权限编译：对象 %s：%w", name, err)
	}
	o := &Object{Name: name, ID: d.ID, Title: d.Title, Table: pgx.Identifier{c.p.schema, name}.Sanitize(),
		columns: map[string]sqlgen.Column{}, readOnly: map[string]bool{}, transitions: map[string][]string{},
		actions: map[string]bool{}, company: d.CompanyField}
	for _, a := range d.Actions {
		o.actions[a] = true
	}
	rec := &expr.Record{Name: name, Fields: expr.SystemFields()}
	for _, f := range rec.Fields {
		o.columns[f.Name] = sqlgen.Column{Name: f.Name, Type: f.Type}
	}
	for _, f := range d.Fields {
		rec.Fields = append(rec.Fields, expr.Field{Name: f.Name, Type: f.Type, MaxLength: f.MaxLength, MaxItems: f.MaxItems})
		o.Fields = append(o.Fields, f.Name)
		o.columns[f.Name] = sqlgen.Column{Name: f.Name, Type: f.Type}
		if f.Computed || f.Type == "autonumber" {
			o.readOnly[f.Name] = true
		}
	}
	if d.StateField != "" {
		o.readOnly[d.StateField] = true
	}
	for _, t := range d.Transitions {
		o.transitions[t.Name] = slices.Clone(t.Roles)
	}
	o.record = rec
	c.envs[name] = &objectEnvs{eng: c.in.Engine, rec: rec, loc: c.p.loc, name: name}
	c.p.objects[name] = o
	c.p.objNames = append(c.p.objNames, name)
	return nil
}

func (c *compiler) role(r RoleInput) error {
	name, id := r.Name, r.ID
	switch {
	case name == AdminRoleName:
		return fmt.Errorf("权限编译：角色名 admin 保留给内置应用负责人")
	case IsBuiltinRoleID(id):
		return fmt.Errorf("权限编译：角色 %s 不能使用保留 ID %s", name, id)
	case id == "":
		return fmt.Errorf("权限编译：角色 %s 缺少稳定 ID", name)
	}
	if _, dup := c.p.roles[id]; dup {
		return fmt.Errorf("权限编译：角色 ID %s 重复", id)
	}
	role := &Role{ID: id, Name: name, Title: r.Title, ScopedByDept: r.ScopedByDept, Level: LevelBusiness, Default: r.Default}
	for _, a := range r.AppActions {
		if a == "*" {
			role.AllAppActions = true
			continue
		}
		role.AppActions = append(role.AppActions, a)
	}
	c.p.roles[id] = role
	c.p.roleByName[name] = id
	c.p.roleOrder = append(c.p.roleOrder, id)
	for i, perm := range r.Permissions {
		if err := c.entry(role, i, perm); err != nil {
			return fmt.Errorf("权限编译：角色 %s 的 permissions[%d]：%w", name, i, err)
		}
	}
	return nil
}

func (c *compiler) entry(role *Role, idx int, perm PermissionInput) error {
	wildcard := slices.Contains(perm.Objects, "*")
	objs := perm.Objects
	if wildcard {
		objs = c.p.objNames
	}
	allActions := slices.Contains(perm.Actions, "*")
	if perm.When != "" && (allActions || slices.Contains(perm.Actions, ActionRead)) {
		return errors.New("不能对 read 动作设置 when（第 8.7 节）")
	}
	for _, name := range objs {
		o, ok := c.p.objects[name]
		if !ok {
			return fmt.Errorf("对象 %q 不存在", name)
		}
		if o.parent != nil {
			if len(perm.Rows) > 0 && !wildcard {
				return fmt.Errorf("明细对象 %s 的权限随单据 %s，条目只能声明字段限制，不能写 rows", name, o.parent.Name)
			}
			if err := c.childFieldRules(role, o, perm, wildcard); err != nil {
				return err
			}
			continue
		}
		g := &Grant{RoleID: role.ID, Entry: idx, AllActions: allActions, Actions: map[string]bool{},
			Deny: map[string]bool{}, ReadOnly: map[string]bool{}}
		for _, a := range perm.Actions {
			if a != "*" {
				g.Actions[a] = true
			}
		}
		envs := c.envs[name]
		rows := perm.Rows
		if len(rows) == 0 {
			rows = []RowInput{{Scope: ScopeAll}}
		}
		for j, rs := range rows {
			row, err := c.row(o, envs, rs)
			if err != nil {
				return fmt.Errorf("对象 %s 的 rows[%d]：%w", name, j, err)
			}
			if row.Scope == ScopeCompany && row.Field == "" && !wildcard {
				return fmt.Errorf("对象 %s 的 rows[%d]：scope: company 要求对象声明 spec.company", name, j)
			}
			g.Rows = append(g.Rows, row)
		}
		for _, set := range []struct {
			names []string
			into  map[string]bool
		}{{perm.Deny, g.Deny}, {perm.ReadOnly, g.ReadOnly}} {
			for _, n := range set.names {
				if !o.HasField(n) {
					if wildcard {
						continue
					}
					return fmt.Errorf("对象 %s 没有字段 %q", name, n)
				}
				set.into[n] = true
			}
		}
		if perm.When != "" {
			env, err := envs.whenEnv()
			if err != nil {
				return err
			}
			prog, err := env.Compile(perm.When, expr.BoolResult)
			if err != nil {
				return fmt.Errorf("对象 %s 的 when：%w", name, err)
			}
			g.When = prog
		}
		o.Grants = append(o.Grants, g)
	}
	return nil
}

// childFieldRules 记录角色在明细对象上的字段限制（deny / readOnly 并集）。
func (c *compiler) childFieldRules(role *Role, o *Object, perm PermissionInput, wildcard bool) error {
	if c.childFields == nil {
		c.childFields = map[string]map[string]*Grant{}
	}
	if c.childFields[o.Name] == nil {
		c.childFields[o.Name] = map[string]*Grant{}
	}
	g := c.childFields[o.Name][role.ID]
	if g == nil {
		g = &Grant{Deny: map[string]bool{}, ReadOnly: map[string]bool{}}
		c.childFields[o.Name][role.ID] = g
	}
	for _, set := range []struct {
		names []string
		into  map[string]bool
	}{{perm.Deny, g.Deny}, {perm.ReadOnly, g.ReadOnly}} {
		for _, n := range set.names {
			if !o.HasField(n) {
				if wildcard {
					continue
				}
				return fmt.Errorf("对象 %s 没有字段 %q", o.Name, n)
			}
			set.into[n] = true
		}
	}
	return nil
}

func (c *compiler) row(o *Object, envs *objectEnvs, rs RowInput) (Row, error) {
	if rs.IncludeChildren && rs.Scope != ScopeDepartmentField {
		return Row{}, errors.New("includeChildren 只能用于 scope: departmentField")
	}
	if rs.IncludeSubsidiaries != nil && rs.Scope != ScopeCompany {
		return Row{}, errors.New("includeSubsidiaries 只能用于 scope: company")
	}
	if rs.Filter != "" {
		if rs.Scope != "" {
			return Row{}, errors.New("scope 与 filter 只能二选一")
		}
		env, err := envs.rowsEnv()
		if err != nil {
			return Row{}, err
		}
		prog, err := env.Compile(rs.Filter, expr.BoolResult)
		if err != nil {
			return Row{}, fmt.Errorf("filter：%w", err)
		}
		if err := sqlgen.Check(prog, sqlgen.RowFilter); err != nil {
			return Row{}, fmt.Errorf("filter：%w", err)
		}
		return Row{Scope: ScopeFilter, Filter: prog}, nil
	}
	switch rs.Scope {
	case ScopeAll, ScopeOwner, ScopeSubordinates, ScopeDepartment, ScopeCreatedByMe:
		return Row{Scope: rs.Scope}, nil
	case ScopeField:
		col, ok := o.columns[rs.Field]
		if !ok || (col.Type != "user" && col.Type != "multiuser") {
			return Row{}, fmt.Errorf("scope: field 的字段 %q 必须是 user 或 multiuser 字段", rs.Field)
		}
		return Row{Scope: ScopeField, Field: rs.Field, Multi: col.Type == "multiuser"}, nil
	case ScopeDepartmentField:
		col, ok := o.columns[rs.Field]
		if !ok || col.Type != "department" {
			return Row{}, fmt.Errorf("scope: departmentField 的字段 %q 必须是 department 字段", rs.Field)
		}
		return Row{Scope: ScopeDepartmentField, Field: rs.Field, IncludeChildren: rs.IncludeChildren}, nil
	case ScopeCompany:
		if rs.Field != "" {
			return Row{}, errors.New("scope: company 不能给出 field（取对象的 spec.company.field）")
		}
		sub := rs.IncludeSubsidiaries == nil || *rs.IncludeSubsidiaries
		if o.company == "" {
			return Row{Scope: ScopeCompany, IncludeChildren: sub}, nil
		}
		col, ok := o.columns[o.company]
		if !ok || col.Type != "department" {
			return Row{}, fmt.Errorf("对象的公司字段 %q 必须是 department 字段", o.company)
		}
		return Row{Scope: ScopeCompany, Field: o.company, IncludeChildren: sub}, nil
	case "":
		return Row{}, errors.New("缺少 scope 或 filter")
	}
	return Row{}, fmt.Errorf("未知的数据范围 %q", rs.Scope)
}

// shortCode 返回稳定 ID 的短码：ULID 部分（26 位）的后 10 位小写（第 00 章）。
func shortCode(id string) (string, error) {
	i := strings.LastIndexByte(id, '_')
	if i < 0 || len(id)-i-1 != 26 {
		return "", fmt.Errorf("稳定 ID %q 不合法", id)
	}
	return strings.ToLower(id[len(id)-10:]), nil
}
