// Package model 是数据管道使用的应用模型（规格第 7 章）：对象、字段、物理名与权限条目。
//
// data 与 schema 同属第 3 层，不能互相 import（第 3.3 节），因此 data 不直接使用 DSL 类型；
// 构建快照时由 cmd/zeokeel 把 DSL 与物理模型转换为本包的类型（能力的 create / update inputSchema、
// 记录 outputSchema 也在那时由 schema 生成后放入 Object）。
package model

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// LogicalType 是字段的逻辑类型（第 5.5.4 节）。
type LogicalType string

const (
	TypeText       LogicalType = "text"
	TypeLongtext   LogicalType = "longtext"
	TypeRichtext   LogicalType = "richtext"
	TypeInteger    LogicalType = "integer"
	TypeDecimal    LogicalType = "decimal"
	TypeMoney      LogicalType = "money"
	TypePercent    LogicalType = "percent"
	TypeBoolean    LogicalType = "boolean"
	TypeDate       LogicalType = "date"
	TypeDatetime   LogicalType = "datetime"
	TypeTime       LogicalType = "time"
	TypeEnum       LogicalType = "enum"
	TypeMultienum  LogicalType = "multienum"
	TypeUser       LogicalType = "user"
	TypeMultiuser  LogicalType = "multiuser"
	TypeDepartment LogicalType = "department"
	TypeRef        LogicalType = "ref"
	TypeMultiref   LogicalType = "multiref"
	TypeFile       LogicalType = "file"
	TypeMultifile  LogicalType = "multifile"
	TypeEmail      LogicalType = "email"
	TypePhone      LogicalType = "phone"
	TypeURL        LogicalType = "url"
	TypeJSON       LogicalType = "json"
	TypeAutonumber LogicalType = "autonumber"
	// TypeID 是系统列 id（uuid，非引用）。
	TypeID LogicalType = "id"
)

// CastType 返回比较与参数转换使用的 PG 类型（不含精度）。
func (t LogicalType) CastType() string {
	switch t {
	case TypeInteger:
		return "bigint"
	case TypeDecimal, TypeMoney, TypePercent:
		return "numeric"
	case TypeBoolean:
		return "boolean"
	case TypeDate:
		return "date"
	case TypeDatetime:
		return "timestamptz"
	case TypeTime:
		return "time"
	case TypeUser, TypeDepartment, TypeRef, TypeFile, TypeID:
		return "uuid"
	case TypeMultienum:
		return "text[]"
	case TypeMultiuser:
		return "uuid[]"
	case TypeJSON:
		return "jsonb"
	}
	return "text"
}

// HasColumn 报告该类型是否在业务表中建列（multiref、multifile 不建列）。
func (t LogicalType) HasColumn() bool { return t != TypeMultiref && t != TypeMultifile }

// IsArray 报告是否为数组列。
func (t LogicalType) IsArray() bool { return t == TypeMultienum || t == TypeMultiuser }

// IsNumeric 报告是否为数值类型。
func (t LogicalType) IsNumeric() bool {
	return t == TypeInteger || t == TypeDecimal || t == TypeMoney || t == TypePercent
}

// DecimalString 报告 JSON 表示是否为十进制字符串（decimal、money）。
func (t LogicalType) DecimalString() bool { return t == TypeDecimal || t == TypeMoney }

// IsLongText 报告是否为列表中需要截断的长文本（第 7.2.3 节）。
func (t LogicalType) IsLongText() bool { return t == TypeLongtext || t == TypeRichtext }

// IsUUID 报告列是否为 uuid。
func (t LogicalType) IsUUID() bool { return t.CastType() == "uuid" }

// Ref 是 ref 字段的目标（第 5.5.3 节）。
type Ref struct {
	Object   string // 目标对象名
	OnDelete string // restrict（默认）| setNull | cascade
	// App 是跨应用引用的目标应用 key（x-zeokeel-ref.app，P1）；同应用引用为空。跨应用引用不建 FK、写入时
	// 不检查目标记录，expand 通过目标应用的 <app>.<object>.get 能力以当前用户身份取数。
	App string
}

// CrossApp 报告是否为跨应用引用。
func (r *Ref) CrossApp() bool { return r != nil && r.App != "" }

// Autonumber 是自动编号（第 7.10 节）。
type Autonumber struct {
	Format string // 如 OPP-{yyyy}-{seq:6}
	Reset  string // never | yearly | monthly
}

// Rollup 是汇总字段的定义（第 5.5.6、7.7 节）。
type Rollup struct {
	Child     string // 子对象名（spec.relations[relation].object）
	ChildRef  string // 子对象中指向本对象的 ref 字段名（spec.relations[relation].field）
	Aggregate string // count | sum | min | max | avg
	Field     string // 子对象中被汇总的字段；count 为空
	// FilterFields 是 filter 中引用的子对象字段名（child.<字段>）；这些字段变化也触发重算。
	FilterFields []string
	// Filter 是 x-zeokeel-rollup.filter 的 CEL 原文（第 8.6 节汇总过滤子集，变量 child）；空表示不过滤。
	// get 对回填中的汇总字段现场计算时翻译为 SQL（第 6.11.1 节第 4 条）。
	Filter string
	// Function 是迁移引擎生成的汇总函数名 rollup_<对象短码>_<字段短码>（位于 app_<key>_sys，第 6.4 节）。
	Function string
}

// Validation 是 x-zeokeel-validations 的一条（第 5.5.5 节）。
type Validation struct {
	Rule              string
	Message           string
	MessageExpression string
	Reason            string // 默认 FieldValueInvalid
	FieldPath         string
	OptionalOldSelf   bool
	When              string // create | update | always（默认）
}

// FieldCrypto 是加密字段的编解码（第 5.5.10 节；internal/data/sensitive.Codec 实现）。
type FieldCrypto interface {
	Seal(fieldID string, v any) (ciphertext, blindIndex any, err error)
	Open(v any) (any, error)
	Predicate(fieldID, column, bidxColumn, op string, v any, param func(any) string) (string, error)
}

// Field 是对象的一个字段或系统列。
type Field struct {
	ID         string // 稳定 ID；系统列为 "sys:<名>"
	Name       string // api_name = 列名
	Title      string
	Type       LogicalType
	System     bool
	NotNull    bool // 列为 NOT NULL（keyset 分页省略 IS NULL 分支）
	Enum       []string
	Ref        *Ref
	Default    any // DSL default（JSON 值）；"$me"、"$today" 为运行时默认值
	Formula    string
	Autonumber *Autonumber
	Rollup     *Rollup // 汇总字段；nil 表示不是
	Sensitive  bool
	// Encrypted 为 true 时列中存密文、_bidx_<字段短码> 列存盲索引（x-zeokeel-encrypted，第 5.5.10 节）；
	// Crypto 是该字段所属应用的编解码器（sensitive.Codec），由 cmd/zeokeel 构建模型时设置。
	Encrypted   bool
	Crypto      FieldCrypto
	ReadOnly    bool
	Backfilling bool // Column.Transition = backfilling（第 6.11.1 节）
	Scale       int  // decimal / money 的小数位
	// JSONNumber 为 true 时 decimal 的 JSON 表示为数字而不是十进制字符串：由 JSON Schema type: number
	// 推断的 decimal（第 5.5.4 节 "此时 JSON 表示为数字"）。
	JSONNumber  bool
	MaxLength   int
	MaxItems    int
	MaxCount    int      // multifile 的 x-zeokeel-file.maxCount（0 表示默认 20）
	MaxSize     int64    // file / multifile 的 x-zeokeel-file.maxSize（字节）；0 表示缺省
	Accept      []string // file / multifile 的 x-zeokeel-file.accept
	M2MTable    string   // multiref 的中间表名 m2m_<对象短码>_<字段短码>（位于 app_<key>，第 6.4 节）
	Validations []Validation
	// Lookup 非空表示带值字段（x-zeokeel-lookup，ADR-064）。
	Lookup *Lookup
}

// Lookup 是带值字段的来源（x-zeokeel-lookup，ADR-064）。
type Lookup struct {
	Ref      string // 本对象的 ref 字段名，或 "parent"（组成明细的父记录）
	Field    string // 目标记录的字段名
	Editable bool   // false 时字段对用户只读（快照）
}

// LookupParent 是 Lookup.Ref 中表示组成明细父记录的保留值。
const LookupParent = "parent"

// Composition 是组成关系（主从单据，ADR-060）：父对象 spec.relations.<Name>.composition: true。
type Composition struct {
	Name         string  // 关系名（父对象 spec.relations 的键）
	Title        string  // 关系显示名
	Parent       *Object // 父对象（加载后链接）
	ParentName   string  // 父对象名
	Child        *Object // 明细对象（加载后链接）
	ChildName    string  // 明细对象名
	FK           string  // 明细中指向父的 ref 字段名
	Min, Max     int     // minItems / maxItems（Max 缺省 200）
	EditableWhen string  // CEL（self 为父记录、user、now）；空表示总是可编辑
	OrderBy      []string
}

// Posting 是声明式过账（ADR-065）。Key、Increment、Set 的值是 CEL 源码。
type Posting struct {
	ID        string
	Name      string
	Title     string
	Object    string   // 源对象
	On        []string // 源对象流转名
	ReverseOn []string
	For       string // 组成关系名；空表示按源记录本身
	Where     string
	Target    string
	Key       map[string]string
	Increment map[string]string
	Set       map[string]string
	Create    bool
}

// Conversion 是单据转换（ADR-066）。
type Conversion struct {
	ID        string
	Name      string
	Title     string
	From      string
	To        string
	When      string
	Map       map[string]string // 目标表头字段 → CEL
	Lines     *ConvLines
	ReverseOn []string // 目标对象的流转名
	// ConfirmText 是转换按钮的确认文案（ui.confirmText）。
	ConfirmText string
}

// ConvLines 是转换的明细映射。
type ConvLines struct {
	From  string // 源组成关系名
	To    string // 目标组成关系名
	Where string
	// 部分转换的数量字段；Source 为空表示不做数量控制。
	Source    string // 源明细数量字段
	Converted string // 源明细已转数量字段
	Target    string // 目标明细数量字段
	// SourceRef 是目标明细上指向源明细的 ref 字段名（回写与冲销依赖它），由 Map 中值为 "line.id" 的项推出。
	SourceRef string
	Map       map[string]string // 目标明细字段 → CEL
}

// FileMaxCount 返回 multifile 的文件数上限（第 13.1.2 节：默认 20，与 maxItems 取较小者）。
func (f *Field) FileMaxCount() int {
	n := f.MaxCount
	if n <= 0 {
		n = 20
	}
	if f.MaxItems > 0 && f.MaxItems < n {
		n = f.MaxItems
	}
	return n
}

// Computed 报告是否为计算字段（公式、汇总、自动编号）。
func (f *Field) Computed() bool { return f.Formula != "" || f.Rollup != nil || f.Autonumber != nil }

// Transition 是状态机流转（第 5.5.7 节）。
type Transition struct {
	ID             string
	Name           string
	Title          string
	From           []string
	To             string
	Guard          string
	GuardMessage   string
	RequiredFields []string
	Approval       string // Approval 资源名；空表示不需要审批
	ApprovalWhen   string
	Roles          []string
	// Input 是 DSL 中 transitions[].input 的 JSON Schema（流转参数，不存入对象）；为空表示没有。
	// 能力的 inputSchema 由 data 按第 10.4.3 节生成。
	Input json.RawMessage
}

// AllowsFrom 报告当前状态 state 是否在 from 中（"*" 表示除 to 以外的所有状态，第 5.5.7 节）。
func (t *Transition) AllowsFrom(state string) bool {
	for _, f := range t.From {
		if f == state || (f == "*" && state != t.To) {
			return true
		}
	}
	return false
}

// StateMachine 是 Object.spec.stateMachine。
type StateMachine struct {
	Field       string
	Initial     string
	Transitions []*Transition
}

// Object 是业务对象。
type Object struct {
	ID          string
	Name        string
	Title       string
	Description string
	TitleField  string
	Fields      []*Field          // 业务字段，按 DSL 顺序
	Required    []string          // spec.schema.required
	Aliases     map[string]string // 别名保留期内的旧字段名 → 新名（第 10.4.3 节）
	Indexes     [][]string        // DSL 索引的字段列表（btree）
	// UniqueKeys 是只含一个字段的 unique 索引的字段名（DSL 顺序）；导入时按它解析关联（第 7.12.1 节）。
	UniqueKeys []string
	// EstimatedRows 是 pg_class.reltuples 估算行数（随快照加载读取，第 7.2.2 节）。
	EstimatedRows int64
	StateMachine  *StateMachine
	History       bool
	SearchFields  []string     // spec.search.fields（第 13.2 节）
	Validations   []Validation // 对象级规则
	CalcRev       int
	Disabled      []string // capabilities.disabled
	Tier          contract.Tier
	Descriptions  map[string]string // mcp.descriptions
	// CreateInput、UpdateInput 是 schema 生成的 inputSchema（第 10.4.3 节）。
	CreateInput json.RawMessage
	UpdateInput json.RawMessage
	// RecordOutput 是记录的 outputSchema（第 10.4.4 节）；为空时使用宽松的 {"type":"object"}。
	RecordOutput json.RawMessage
	// External 非空表示外部对象（第 10.9.6 节）。
	External *External
	// Compositions 是本对象作为父的组成关系（ADR-060）。
	Compositions []*Composition
	// Parent 非空表示本对象是某组成关系的明细（反向指针）。
	Parent *Composition
	// Constraints 是对象级约束（spec.constraints，ADR-063）；Reason 为 "Constraint"，FieldPath 为约束名。
	Constraints []Validation
	// Postings 是以本对象为源的过账（ADR-065）。
	Postings []*Posting
	// Conversions 是以本对象为源的转换（ADR-066）。
	Conversions []*Conversion
	// RefDeps 是本对象服务端表达式（校验、约束、守卫、审批条件、过账/转换等）用到的跨对象字段：
	// ref 字段名 → 目标字段名列表；键 "parent" 表示组成明细的父记录。由 cmd/zeokeel 预计算。
	RefDeps map[string][]string
	// ChildDeps 是表达式用到的 children.<关系名> 的明细字段：关系名 → 字段名列表。
	ChildDeps map[string][]string
	// Company 非空表示对象按公司隔离（Object.spec.company，ADR-095）。
	Company *CompanyField
}

// CompanyField 是记录所属公司字段（ADR-095）：取值必须是公司部门；DefaultPrimary 为 true 时新建记录未给出则取创建者的主公司。
type CompanyField struct {
	Field          string
	DefaultPrimary bool
}

// Composition 返回名为 name 的组成关系；不存在时返回 nil。
func (o *Object) Composition(name string) *Composition {
	for _, c := range o.Compositions {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// systemFields 是第 4.7 节的系统列（不含 _calc_rev）。
var systemFields = []*Field{
	{ID: "sys:id", Name: "id", Title: "ID", Type: TypeID, System: true, NotNull: true},
	{ID: "sys:created_at", Name: "created_at", Title: "创建时间", Type: TypeDatetime, System: true, NotNull: true},
	{ID: "sys:created_by", Name: "created_by", Title: "创建人", Type: TypeUser, System: true, NotNull: true},
	{ID: "sys:updated_at", Name: "updated_at", Title: "更新时间", Type: TypeDatetime, System: true, NotNull: true},
	{ID: "sys:updated_by", Name: "updated_by", Title: "更新人", Type: TypeUser, System: true, NotNull: true},
	{ID: "sys:owner_id", Name: "owner_id", Title: "负责人", Type: TypeUser, System: true},
	{ID: "sys:row_version", Name: "row_version", Title: "行版本", Type: TypeInteger, System: true, NotNull: true},
	{ID: "sys:deleted_at", Name: "deleted_at", Title: "删除时间", Type: TypeDatetime, System: true},
	{ID: "sys:deleted_by", Name: "deleted_by", Title: "删除人", Type: TypeUser, System: true},
}

// SystemFields 返回系统列。
func SystemFields() []*Field { return systemFields }

// Field 返回名为 name 的字段（业务字段、系统列，或别名保留期内的旧名）；不存在时返回 nil。
func (o *Object) Field(name string) *Field {
	for _, f := range o.Fields {
		if f.Name == name {
			return f
		}
	}
	for _, f := range o.sysFields() {
		if f.Name == name {
			return f
		}
	}
	if cur, ok := o.Aliases[name]; ok && cur != name {
		return o.Field(cur)
	}
	return nil
}

// AllFields 返回系统列与业务字段。
func (o *Object) AllFields() []*Field {
	return append(append([]*Field{}, o.sysFields()...), o.Fields...)
}

// Indexed 报告是否存在以该字段为首列的 btree 索引（第 7.2.2 节）：主键、系统默认索引、
// DSL 索引、ref / file 的自动索引、自动编号唯一索引。
func (o *Object) Indexed(name string) bool {
	if o.External != nil {
		return name == "id" // 外部表的索引不在模型中；只有主键视为有索引
	}
	switch name {
	case "id", "owner_id", "updated_at", "created_at":
		return true
	}
	for _, ix := range o.Indexes {
		if len(ix) > 0 && ix[0] == name {
			return true
		}
	}
	if f := o.Field(name); f != nil && !f.System {
		return f.Type == TypeRef || f.Type == TypeFile || f.Autonumber != nil
	}
	return false
}

// BusinessKeys 返回唯一业务字段（第 7.12.1 节）：自动编号字段与 UniqueKeys 中的字段，按字段顺序、不重复。
func (o *Object) BusinessKeys() []*Field {
	var out []*Field
	for _, f := range o.Fields {
		if f.Autonumber != nil || slices.Contains(o.UniqueKeys, f.Name) {
			out = append(out, f)
		}
	}
	return out
}

// Transition 返回名为 name 的流转；对象没有状态机或没有该流转时返回 nil。
func (o *Object) Transition(name string) *Transition {
	if o.StateMachine == nil {
		return nil
	}
	for _, t := range o.StateMachine.Transitions {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// Disables 报告生成动词是否被禁用。
func (o *Object) Disables(verb string) bool { return slices.Contains(o.Disabled, verb) }

// App 是一个应用快照中数据管道需要的部分。
type App struct {
	Key          string
	SnapshotNo   int64
	TimeZone     string // IANA 时区名
	Calendar     string // Application.spec.calendar：工作日函数省略日历参数时的默认日历（ADR-090）；空为 default
	APIGroup     string // 事件 type 前缀取其反转组名（第 5.7.2 节）
	DeploymentID string // 事件 source：zeokeel://<部署 ID>/<key>
	TrashDays    int    // retention.trashDays：软删除记录的保留天数；0 时为 30（第 7.8 节）
	Objects      []*Object
	// Env 是快照所属环境（v2，第 6.20 节）；测试环境的存储键为 <key>_test。
	Env contract.Env
	// PostingsByTarget 是目标对象名 → 写入它的过账（ADR-065）。
	PostingsByTarget map[string][]*Posting
	// Converted 是转换目标对象名 → 以它为目标的转换（目标删除或 reverseOn 时冲回已转数量，ADR-066）。
	Converted map[string][]*Conversion
	// PrintTemplates 是打印模板（ADR-087，print.go）。
	PrintTemplates []*PrintTemplate
}

// Ref 返回环境限定的应用引用：正式版为 key，测试环境为 "<key>@test"（第 3.9 节）。注入接口（权限判定、审计链、
// 附件、快照）以它区分环境；能力 ID、事件 subject 仍用 Key。
func (a *App) Ref() string { return store.AppRef(a.Key, a.Env) }

// SK 返回存储键 <sk>：正式版为 key，测试环境为 key_test（第 4 章）。
func (a *App) SK() string {
	if a.Env.IsTest() {
		return a.Key + "_test"
	}
	return a.Key
}

// Schema 返回业务 schema 名 app_<sk>。
func (a *App) Schema() string { return "app_" + a.SK() }

// SysSchema 返回系统 schema 名 app_<sk>_sys。
func (a *App) SysSchema() string { return "app_" + a.SK() + "_sys" }

// RWRole 返回运行时功能角色 zeokeel_app_<sk>_rw。
func (a *App) RWRole() string { return "zeokeel_app_" + a.SK() + "_rw" }

// Object 返回名为 name 的对象。
func (a *App) Object(name string) *Object {
	for _, o := range a.Objects {
		if o.Name == name {
			return o
		}
	}
	return nil
}

// ObjectByID 返回稳定 ID 为 id 的对象。
func (a *App) ObjectByID(id string) *Object {
	for _, o := range a.Objects {
		if o.ID == id {
			return o
		}
	}
	return nil
}

// Location 返回应用时区；无效或为空时为 UTC。
func (a *App) Location() *time.Location {
	if a.TimeZone == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(a.TimeZone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// RefField 是引用某对象的一个 ref 字段。
type RefField struct {
	Object *Object
	Field  *Field
}

// Referencing 返回同一应用中引用对象 name 的全部 ref 字段（第 7.8 节）。
func (a *App) Referencing(name string) []RefField {
	var out []RefField
	for _, o := range a.Objects {
		for _, f := range o.Fields {
			if f.Type == TypeRef && f.Ref != nil && !f.Ref.CrossApp() && f.Ref.Object == name {
				out = append(out, RefField{Object: o, Field: f})
			}
		}
	}
	return out
}

// RollupRef 是一个汇总字段及其所在的父对象。
type RollupRef struct {
	Object *Object
	Field  *Field
}

// RollupsOver 返回同一应用中汇总子对象 child 的全部汇总字段（第 7.7 节）。
func (a *App) RollupsOver(child string) []RollupRef {
	var out []RollupRef
	for _, o := range a.Objects {
		for _, f := range o.Fields {
			if f.Rollup != nil && f.Rollup.Child == child {
				out = append(out, RollupRef{Object: o, Field: f})
			}
		}
	}
	return out
}
