// Package uimanifest 生成 <app>.ui.manifest（规格第 12.3.1 节、第 10.4.2 节）：应用界面渲染所需的元数据——
// Navigation、View、Form、对象的 JSON Schema（按当前用户的字段权限标注 x-zeokeel-access）、
// 对象稳定 ID → api_name 映射、当前用户保存的视图，以及 ETag。
//
// 本包属于 schema（第 3 层）：界面元数据来自已发布的 DSL（快照中的 *dsl.App）。
// 字段权限由 authz 经 Permissions 提供，保存的视图由 platform 经 SavedViews 提供，
// 两者都由 cmd/zeokeel 注入（第 3.3 节注入边 schema → authz、schema → platform）。
package uimanifest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// Access 是字段对当前用户的访问级别（x-zeokeel-access）。
type Access string

const (
	AccessNone  Access = "none"  // 不可读
	AccessRead  Access = "read"  // 可读不可写
	AccessWrite Access = "write" // 可读可写（create 或 update 中可写）
)

// User 是 CEL 的 user 变量（第 5.15.1 节），随 manifest 返回给前端执行 x-zeokeel-validations 与规则。
type User struct {
	ID                string   `json:"id"`
	Roles             []string `json:"roles"` // 本应用中的角色名
	Departments       []string `json:"departments"`
	PrimaryDepartment string   `json:"primaryDepartment,omitempty"`
	Company           string   `json:"company,omitempty"`   // 主公司（ADR-095）
	Companies         []string `json:"companies,omitempty"` // 所属公司
}

// ObjectPerms 回答当前用户对对象与字段的权限（第 8.8 节读规则、第 8.8 节写规则）。
type ObjectPerms interface {
	// Readable 报告对象是否存在授予 read 的条目。
	Readable(object string) bool
	// FieldAccess 返回字段的访问级别：所有授予 read 的条目都 deny 时为 none；
	// 在授予 create 或 update 的某个条目中可写时为 write；否则为 read。
	FieldAccess(object, field string) Access
	// ActionAllowed 报告能否执行 Action（ADR-050）：对象级（object 非空）为存在授予该动作名的条目
	// （行范围与 when 在执行时判定）；应用级（object 为空）按 Role.spec.appActions（第 8.4 节）。
	ActionAllowed(object, name string) bool
	// VerbAllowed 报告对象上是否存在授予 verb（create / update 等，第 8.4 节）的条目：
	// 组成明细能否编辑按父对象 update 判定（ADR-060）；转换按钮另需目标对象 create（ADR-066）。
	VerbAllowed(object, verb string) bool
}

// Viewer 是调用者在应用中的身份与权限。
type Viewer struct {
	User    User
	RoleIDs []string // 有效角色 ID（ETag）
	Perms   ObjectPerms
}

// Permissions 由 authz 实现、cmd/zeokeel 注入（注入边 schema → authz）。
// 调用者在应用中没有任何有效角色时返回 forbidden（第 8.11 节）。
type Permissions interface {
	Viewer(ctx context.Context, app string, p *contract.Principal) (*Viewer, error)
}

// SavedView 是当前用户的一个保存的视图（第 12.9 节）。
type SavedView struct {
	ID        uuid.UUID       `json:"id"`
	Object    string          `json:"object"`   // 对象 api_name
	BaseView  *string         `json:"baseView"` // View api_name；null 表示对象默认列表
	Name      string          `json:"name"`
	Spec      json.RawMessage `json:"spec"` // 字段为稳定 ID
	IsDefault bool            `json:"isDefault"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// SavedViews 由 platform 实现、cmd/zeokeel 注入（注入边 schema → platform）：
// 返回调用者在应用中的保存的视图（已跳过所属对象已删除或不可读的项）。
type SavedViews interface {
	List(ctx context.Context, p *contract.Principal, app string) ([]SavedView, error)
}

// AppStatus 由 platform 提供、cmd/zeokeel 注入（注入边 schema → platform）：
// 应用是否已上线（platform.app.launched_at 非空，第 6.19 节）。
type AppStatus interface {
	Launched(ctx context.Context, app string) (bool, error)
}

// Deps 是 Service 的依赖。
type Deps struct {
	Permissions Permissions
	SavedViews  SavedViews // 可选：为空时 savedViews 为空列表
	AppStatus   AppStatus  // 可选：为空时 app.launched 恒为 true
}

// AppInfo 是 manifest 的 app 字段（v2，第 10.4.2 节）：站点外壳据此显示标题、Logo、主题色、环境与 "尚未发布" 状态。
type AppInfo struct {
	Key    string     `json:"key"`
	Title  string     `json:"title"`
	Titles dsl.Titles `json:"titles,omitempty"` // Application.metadata.titles（ADR-052）
	// DefaultLocale 是 DSL 中 title 所用的语言（Application.spec.defaultLocale，默认 zh-CN）：前端据此选显示名（ADR-052）。
	DefaultLocale string       `json:"defaultLocale"`
	Description   string       `json:"description,omitempty"`
	Icon          string       `json:"icon,omitempty"`
	Branding      dsl.Branding `json:"branding"` // 已填入默认值（第 5.4 节）
	Env           string       `json:"env"`      // prod | test
	Launched      bool         `json:"launched"`
	ActAs         string       `json:"actAs,omitempty"` // 测试环境中应用管理员的角色视角（第 6.20.3 节）
}

// Service 生成 ui.manifest。
type Service struct{ d Deps }

// New 创建 Service。
func New(d Deps) *Service { return &Service{d: d} }

// Manifest 是 <app>.ui.manifest 的输出（与前端 renderer/src/manifest.ts 的 UiManifest 一致）。
type Manifest struct {
	ETag       string              `json:"etag"`
	Snapshot   int64               `json:"snapshot"`
	TimeZone   string              `json:"timeZone,omitempty"`
	User       User                `json:"user"`
	Objects    objects             `json:"objects"`   // 按 DSL 顺序；只含可读对象
	ObjectIDs  map[string]string   `json:"objectIds"` // 对象稳定 ID → api_name（只含可读对象）
	Navigation *dsl.NavigationSpec `json:"navigation,omitempty"`
	Views      map[string]ViewDef  `json:"views"`
	Forms      map[string]FormDef  `json:"forms"`
	Actions    map[string]Action   `json:"actions"` // 当前用户可执行的 Action（ADR-050）
	SavedViews []SavedView         `json:"savedViews"`
	App        AppInfo             `json:"app"`
	// PrintTemplates 是当前用户可见的打印模板（print.go，ADR-087）。
	PrintTemplates map[string]PrintTemplateDef `json:"printTemplates,omitempty"`
}

// Object 是 manifest 中的一个对象。
type Object struct {
	ID           string              `json:"id"`
	Title        string              `json:"title,omitempty"`
	Titles       dsl.Titles          `json:"titles,omitempty"`
	TitleField   string              `json:"titleField,omitempty"`
	Schema       json.RawMessage     `json:"schema"` // 字段带 x-zeokeel-access
	StateMachine *StateMachine       `json:"stateMachine,omitempty"`
	Relations    map[string]Relation `json:"relations,omitempty"`
	// Compositions 是组成关系（主从单据，ADR-060），按关系名排序；明细对象不可读时不下发。
	Compositions []Composition `json:"compositions,omitempty"`
	History      bool          `json:"history"`
	// SLA 是对象的服务时限（ADR-091）：详情页据此调用 <app>.sla.get 显示时限区块。
	SLA []SLA `json:"sla,omitempty"`
}

// SLA 是对象的一个服务时限（名称与标题；未写标题时为名称）。
type SLA struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// DueField 与 StateField 是写回截止时间与状态的字段（未声明时省略）；状态字段在界面中按颜色徽标显示。
	DueField   string `json:"dueField,omitempty"`
	StateField string `json:"stateField,omitempty"`
}

// slaStateColors 是服务时限状态写回字段的颜色（x-zeokeel-ui.colors）：计时中蓝、已暂停灰、按时完成绿、已超时红。
var slaStateColors = json.RawMessage(`{"running":"blue","paused":"default","met":"green","breached":"red"}`)

// Composition 是对象的一个组成关系（第 12.3.1 节）：界面据此在表单中渲染明细子表、在详情中显示明细。
type Composition struct {
	Name     string `json:"name"`   // 关系名（create / update 入参中明细数组的键）
	Object   string `json:"object"` // 明细对象
	FK       string `json:"fk"`     // 明细上指向父记录的 ref 字段（界面不显示，由服务端填）
	Title    string `json:"title,omitempty"`
	MinItems int    `json:"minItems"`
	MaxItems int    `json:"maxItems"`
	// Editable 为当前用户能否编辑明细：父对象的 update 授权（行范围、审批锁与 editableWhen 在保存时判定）。
	Editable bool `json:"editable"`
	// EditableWhen 是明细可编辑条件（CEL，self 为父记录）；界面在编辑时按已保存的记录求值。
	EditableWhen string   `json:"editableWhen,omitempty"`
	OrderBy      []string `json:"orderBy,omitempty"`
}

// StateMachine 是对象状态机中界面需要的部分。
type StateMachine struct {
	Field       string       `json:"field"`
	Initial     string       `json:"initial,omitempty"`
	Transitions []Transition `json:"transitions"`
}

// Transition 是一个流转；from 中的 "*" 已展开为除 to 以外的全部状态。
type Transition struct {
	Name           string      `json:"name"`
	Title          string      `json:"title,omitempty"`
	From           []string    `json:"from"`
	To             string      `json:"to"`
	RequiredFields []string    `json:"requiredFields,omitempty"`
	Input          *dsl.Schema `json:"input,omitempty"`
}

// Relation 是反向关系。
type Relation struct {
	Object string `json:"object"`
	Field  string `json:"field"`
	Title  string `json:"title,omitempty"`
}

// ViewDef 是一个 View：title、titles 来自 metadata，spec 同 DSL。
type ViewDef struct {
	ID     string       `json:"id,omitempty"`
	Title  string       `json:"title,omitempty"`
	Titles dsl.Titles   `json:"titles,omitempty"`
	Spec   dsl.ViewSpec `json:"spec"`
}

// FormDef 是一个 Form。
type FormDef struct {
	ID     string       `json:"id,omitempty"`
	Title  string       `json:"title,omitempty"`
	Titles dsl.Titles   `json:"titles,omitempty"`
	Spec   dsl.FormSpec `json:"spec"`
}

// Action 是 manifest 中的一个动作（第 5.9.1 节，ADR-050）：站点据此显示按钮、参数表单与确认。
type Action struct {
	ID          string      `json:"id,omitempty"`
	Title       string      `json:"title"`
	Titles      dsl.Titles  `json:"titles,omitempty"`
	Description string      `json:"description,omitempty"`
	Object      string      `json:"object,omitempty"` // 省略为应用级动作
	Kind        string      `json:"kind"`             // query | mutation
	Input       *dsl.Schema `json:"input,omitempty"`
	Output      *dsl.Schema `json:"output,omitempty"`
	Risk        dsl.Risk    `json:"risk"`    // 已填入默认值 low
	Confirm     string      `json:"confirm"` // 已填入默认值 none
	ConfirmText string      `json:"confirmText,omitempty"`
	Bulk        bool        `json:"bulk"`
	// 以下只用于 kind=conversion（单据转换，ADR-066）。
	To             string           `json:"to,omitempty"`             // 目标对象
	When           string           `json:"when,omitempty"`           // 源单据可转换的条件（CEL，self 为源单据）
	WhenServerOnly bool             `json:"whenServerOnly,omitempty"` // when 引用跨对象变量：界面不求值
	Lines          *ConversionLines `json:"lines,omitempty"`
}

// ConversionLines 是转换按钮对话框需要的明细信息：源组成关系与数量字段（部分转换）。
type ConversionLines struct {
	From      string `json:"from"`                // 源对象的组成关系名
	To        string `json:"to"`                  // 目标对象的组成关系名
	Quantity  string `json:"quantity,omitempty"`  // 源明细的数量字段
	Converted string `json:"converted,omitempty"` // 源明细的已转数量字段
}

type namedObject struct {
	name string
	obj  *Object
}

// objects 按 DSL 顺序编码为 JSON 对象（前端没有 Navigation 时按此顺序列出对象）。
type objects []namedObject

// MarshalJSON 按顺序编码。
func (os objects) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, o := range os {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(o.name)
		v, err := json.Marshal(o.obj)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

// Build 为调用者生成应用 a（快照号 snapshotNo）的 manifest。
func (s *Service) Build(ctx context.Context, a *dsl.App, snapshotNo int64, p *contract.Principal) (*Manifest, error) {
	v, err := s.d.Permissions.Viewer(ctx, a.Key, p)
	if err != nil {
		return nil, err
	}
	views := []SavedView{}
	if s.d.SavedViews != nil {
		got, err := s.d.SavedViews.List(ctx, p, a.Key)
		if err != nil {
			return nil, fmt.Errorf("读取保存的视图: %w", err)
		}
		if got != nil {
			views = got
		}
	}
	u := v.User
	if u.Roles == nil {
		u.Roles = []string{}
	}
	if u.Departments == nil {
		u.Departments = []string{}
	}
	m := &Manifest{
		ETag: ETag(snapshotNo, v.RoleIDs, u.Departments, views), Snapshot: snapshotNo, User: u,
		Objects: objects{}, ObjectIDs: map[string]string{}, Views: map[string]ViewDef{}, Forms: map[string]FormDef{},
		Actions: map[string]Action{}, SavedViews: views,
	}
	if m.App, err = s.appInfo(ctx, a, p); err != nil {
		return nil, err
	}
	historyDefault := true
	if a.Application != nil {
		m.TimeZone = a.Application.Spec.Timezone
		historyDefault = a.Application.Spec.HistoryEnabled()
	}
	readable := func(name string) bool { return a.Object(name) != nil && v.Perms.Readable(name) }
	for _, o := range a.Objects {
		name := o.Metadata.Name
		if !v.Perms.Readable(name) {
			continue
		}
		obj, err := buildObject(o, historyDefault, readable, func(f string) Access { return v.Perms.FieldAccess(name, f) })
		if err != nil {
			return nil, fmt.Errorf("对象 %s: %w", name, err)
		}
		obj.Compositions = compositions(o, readable, v.Perms.VerbAllowed(name, "update"))
		m.Objects = append(m.Objects, namedObject{name: name, obj: obj})
		if o.Metadata.ID != "" {
			m.ObjectIDs[o.Metadata.ID] = name
		}
	}
	viewOK := map[string]bool{}
	for _, vw := range a.Views {
		if readable(vw.Spec.Object) {
			viewOK[vw.Metadata.Name] = true
			m.Views[vw.Metadata.Name] = ViewDef{ID: vw.Metadata.ID, Title: vw.Metadata.Title, Titles: vw.Metadata.Titles,
				Spec: trimWidgets(vw.Spec, readable)} // 不可读对象的部件（print.go）
		}
	}
	for _, f := range a.Forms {
		if readable(f.Spec.Object) {
			m.Forms[f.Metadata.Name] = FormDef{ID: f.Metadata.ID, Title: f.Metadata.Title, Titles: f.Metadata.Titles, Spec: f.Spec}
		}
	}
	for _, ac := range a.Actions {
		obj := ac.Spec.Object
		if (obj != "" && !readable(obj)) || !v.Perms.ActionAllowed(obj, ac.Metadata.Name) {
			continue
		}
		m.Actions[ac.Metadata.Name] = actionDef(ac)
	}
	// 单据转换（ADR-066）：源对象上的转换授权 + 目标对象 create；与 Action 同名时 Action 优先（名称冲突由 DSL 校验拒绝）。
	for _, cv := range a.Conversions {
		sp := cv.Spec
		if _, dup := m.Actions[cv.Metadata.Name]; dup || !readable(sp.From) || !readable(sp.To) ||
			!v.Perms.ActionAllowed(sp.From, cv.Metadata.Name) || !v.Perms.VerbAllowed(sp.To, "create") {
			continue
		}
		m.Actions[cv.Metadata.Name] = conversionDef(cv)
	}
	if pts := printTemplates(a, readable, u.Roles); len(pts) > 0 {
		m.PrintTemplates = pts
	}
	if a.Navigation != nil {
		m.Navigation = &dsl.NavigationSpec{Items: navItems(a.Navigation.Spec.Items, readable, func(n string) bool { return viewOK[n] })}
	}
	return m, nil
}

// appInfo 生成 manifest 的 app 字段。a 是调用环境的快照：测试版为草稿，因此 branding 取草稿（第 5.4 节）。
func (s *Service) appInfo(ctx context.Context, a *dsl.App, p *contract.Principal) (AppInfo, error) {
	info := AppInfo{Key: a.Key, Title: a.Key, Env: contract.EnvProd.String(), Launched: true, DefaultLocale: "zh-CN"}
	if p != nil {
		info.Env, info.ActAs = p.Env.String(), p.ActAs
	}
	if app := a.Application; app != nil {
		if app.Metadata.Title != "" {
			info.Title = app.Metadata.Title
		}
		info.Titles = app.Metadata.Titles
		if app.Spec.DefaultLocale != "" {
			info.DefaultLocale = app.Spec.DefaultLocale
		}
		info.Description, info.Icon = app.Metadata.Description, app.Spec.Icon
		info.Branding = app.ResolveBranding()
	} else {
		info.Branding = (&dsl.Application{Header: dsl.Header{Metadata: dsl.Metadata{Name: a.Key}}}).ResolveBranding()
	}
	if s.d.AppStatus != nil {
		l, err := s.d.AppStatus.Launched(ctx, a.Key)
		if err != nil {
			return AppInfo{}, fmt.Errorf("读取应用状态: %w", err)
		}
		info.Launched = l
	}
	return info, nil
}

// navItems 按权限过滤菜单（第 5.12 节）：无读权限的对象和视图不显示；子项全部被过滤的分组去掉。
func navItems(items []dsl.NavItem, object, view func(string) bool) []dsl.NavItem {
	out := []dsl.NavItem{}
	for _, it := range items {
		switch {
		case it.View != "":
			if !view(it.View) {
				continue
			}
		case it.Object != "":
			if !object(it.Object) {
				continue
			}
		case it.Builtin != "":
		case len(it.Children) > 0:
			it.Children = navItems(it.Children, object, view)
			if len(it.Children) == 0 {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

func buildObject(o *dsl.Object, historyDefault bool, readable func(string) bool, access func(string) Access) (*Object, error) {
	colors := map[string]json.RawMessage{}
	for _, x := range o.Spec.SLA {
		if x.Fields != nil && x.Fields.State != "" {
			colors[x.Fields.State] = slaStateColors
		}
	}
	sch, err := objectSchema(o.Spec.Schema, access, colors)
	if err != nil {
		return nil, err
	}
	out := &Object{ID: o.Metadata.ID, Title: o.Metadata.Title, Titles: o.Metadata.Titles, TitleField: o.Spec.TitleField, Schema: sch, History: historyDefault}
	if o.Spec.History != nil {
		out.History = *o.Spec.History
	}
	if o.Spec.Disabled("history") {
		out.History = false
	}
	for _, x := range o.Spec.SLA {
		t := x.Title
		if t == "" {
			t = x.Name
		}
		sla := SLA{Name: x.Name, Title: t}
		if x.Fields != nil {
			sla.DueField, sla.StateField = x.Fields.Due, x.Fields.State
		}
		out.SLA = append(out.SLA, sla)
	}
	if sm := o.Spec.StateMachine; sm != nil {
		var states []string
		if f := o.Field(sm.Field); f != nil {
			states = f.EnumValues()
		}
		out.StateMachine = &StateMachine{Field: sm.Field, Initial: sm.Initial, Transitions: []Transition{}}
		for _, t := range sm.Transitions {
			out.StateMachine.Transitions = append(out.StateMachine.Transitions, Transition{
				Name: t.Name, Title: t.Title, From: expandFrom(t.From, t.To, states), To: t.To,
				RequiredFields: t.RequiredFields, Input: t.Input,
			})
		}
	}
	for name, r := range o.Spec.Relations {
		if !readable(r.Object) {
			continue
		}
		if out.Relations == nil {
			out.Relations = map[string]Relation{}
		}
		out.Relations[name] = Relation{Object: r.Object, Field: r.Field, Title: r.Title}
	}
	return out, nil
}

// actionDef 生成 manifest 中的动作：risk、confirm 填入默认值（第 5.9.1 节）。
func actionDef(ac *dsl.Action) Action {
	sp := ac.Spec
	out := Action{
		ID: ac.Metadata.ID, Title: ac.Metadata.Title, Titles: ac.Metadata.Titles, Description: ac.Metadata.Description,
		Object: sp.Object, Kind: sp.Kind, Input: sp.Input, Output: sp.Output, Risk: sp.Risk, Confirm: sp.Confirm,
	}
	if out.Risk == "" {
		out.Risk = dsl.RiskLow
	}
	if out.Confirm == "" {
		out.Confirm = "none"
	}
	if sp.UI != nil {
		out.ConfirmText, out.Bulk = sp.UI.ConfirmText, sp.UI.Bulk && sp.Object != ""
	}
	return out
}

// compositions 返回对象的组成关系（按关系名排序）；明细对象不可读的跳过。
func compositions(o *dsl.Object, readable func(string) bool, editable bool) []Composition {
	var out []Composition
	for _, name := range slices.Sorted(maps.Keys(o.Spec.Relations)) {
		r := o.Spec.Relations[name]
		if !r.Composition || !readable(r.Object) {
			continue
		}
		out = append(out, Composition{
			Name: name, Object: r.Object, FK: r.Field, Title: r.Title, MinItems: r.Min(), MaxItems: r.Max(),
			Editable: editable, EditableWhen: r.EditableWhen, OrderBy: r.OrderBy,
		})
	}
	return out
}

// conversionDef 生成 manifest 中的转换按钮（kind=conversion）。
func conversionDef(cv *dsl.Conversion) Action {
	sp := cv.Spec
	out := Action{
		ID: cv.Metadata.ID, Title: cv.Metadata.Title, Titles: cv.Metadata.Titles, Description: cv.Metadata.Description,
		Object: sp.From, Kind: "conversion", Risk: dsl.RiskLow, Confirm: "none", To: sp.To, When: sp.When,
		WhenServerOnly: sp.When != "" && ServerOnlyExpr(sp.When),
	}
	if sp.UI != nil {
		out.ConfirmText = sp.UI.ConfirmText
	}
	if l := sp.Lines; l != nil {
		out.Lines = &ConversionLines{From: l.From, To: l.To}
		if q := l.Quantity; q != nil {
			out.Lines.Quantity, out.Lines.Converted = q.Source, q.Converted
		}
	}
	return out
}

// expandFrom 把 "*" 展开为除 to 以外的全部状态（第 5.5.7 节），保持状态声明顺序。
func expandFrom(from []string, to string, states []string) []string {
	if !slices.Contains(from, "*") {
		return from
	}
	out := []string{}
	for _, s := range states {
		if s != to {
			out = append(out, s)
		}
	}
	return out
}

// objectSchema 返回对象的 JSON Schema：保持字段顺序，每个字段加 x-zeokeel-access；
// 去掉只与物理存储有关的 x-zeokeel-db。colors 为字段的 x-zeokeel-ui.colors（服务时限状态字段）。
func objectSchema(s *dsl.Schema, access func(string) Access, colors map[string]json.RawMessage) (json.RawMessage, error) {
	if s == nil {
		return json.RawMessage(`{"type":"object","properties":{}}`), nil
	}
	top := *s
	top.Properties = nil
	top.XValidations = nil
	head, err := json.Marshal(&top)
	if err != nil {
		return nil, err
	}
	if rules, err := rulesJSON(s.XValidations); err != nil {
		return nil, err
	} else if rules != nil {
		head = withKey(head, "x-zeokeel-validations", rules)
	}
	var props strings.Builder
	props.WriteByte('{')
	for i, p := range s.Properties {
		if i > 0 {
			props.WriteByte(',')
		}
		f := dsl.Schema{}
		if p.Schema != nil {
			f = *p.Schema
		}
		f.XDB = nil
		f.XValidations = nil
		raw, err := json.Marshal(&f)
		if err != nil {
			return nil, err
		}
		if p.Schema != nil {
			rules, err := rulesJSON(p.Schema.XValidations)
			if err != nil {
				return nil, err
			}
			if rules != nil {
				raw = withKey(raw, "x-zeokeel-validations", rules)
			}
		}
		if c, ok := colors[p.Name]; ok {
			if raw, err = withUIColors(raw, c); err != nil {
				return nil, err
			}
		}
		acc, _ := json.Marshal(access(p.Name))
		k, _ := json.Marshal(p.Name)
		props.Write(k)
		props.WriteByte(':')
		props.Write(withKey(raw, "x-zeokeel-access", acc))
	}
	props.WriteByte('}')
	return withKey(head, "properties", []byte(props.String())), nil
}

// withUIColors 在字段的 x-zeokeel-ui 中设置 colors（保留其他键）。
func withUIColors(field []byte, colors json.RawMessage) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(field, &m); err != nil {
		return nil, err
	}
	ui := map[string]json.RawMessage{}
	if raw, ok := m["x-zeokeel-ui"]; ok {
		if err := json.Unmarshal(raw, &ui); err != nil {
			return nil, err
		}
	}
	ui["colors"] = colors
	b, err := json.Marshal(ui)
	if err != nil {
		return nil, err
	}
	m["x-zeokeel-ui"] = b
	return json.Marshal(m)
}

// withKey 在 JSON 对象 obj 末尾加入键 key（obj 中不含该键）。
func withKey(obj []byte, key string, val []byte) []byte {
	k, _ := json.Marshal(key)
	body := strings.TrimSpace(string(obj))
	body = strings.TrimSuffix(body, "}")
	sep := ","
	if strings.TrimSpace(body) == "{" {
		sep = ""
	}
	return []byte(body + sep + string(k) + ":" + string(val) + "}")
}

// ETag 由快照号、用户的有效角色集合、所属部门（CEL user.departments）与保存的视图（条数、最近修改时间）计算
// （第 12.3.1 节）：任一变化即改变。与各集合的顺序无关。返回带引号的强 ETag。
func ETag(snapshotNo int64, roleIDs, deptIDs []string, views []SavedView) string {
	sorted := func(s []string) string {
		c := slices.Clone(s)
		slices.Sort(c)
		return strings.Join(c, ",")
	}
	var latest time.Time
	for _, v := range views {
		if v.UpdatedAt.After(latest) {
			latest = v.UpdatedAt
		}
	}
	h := sha256.New()
	for _, part := range []string{strconv.FormatInt(snapshotNo, 10), sorted(roleIDs), sorted(deptIDs),
		strconv.Itoa(len(views)), latest.UTC().Format(time.RFC3339Nano)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return `"` + hex.EncodeToString(h.Sum(nil))[:32] + `"`
}
