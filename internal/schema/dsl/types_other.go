package dsl

import (
	"encoding/json"
	"fmt"

	"github.com/invopop/jsonschema"
)

// Role 是应用角色与权限（第 5.6 节、第 8 章）。
type Role struct {
	Header
	Spec RoleSpec `json:"spec" jsonschema:"required"`
}

// RoleSpec 是 Role.spec。
type RoleSpec struct {
	Permissions []Permission `json:"permissions,omitempty"`
	AppActions  []string     `json:"appActions,omitempty" jsonschema_description:"可执行的应用级 Action 名，或 \"*\""`
	Members     *RoleMembers `json:"members,omitempty" jsonschema_description:"默认成员（导入应用时使用）"`
	// ScopedByDepartment 为 true 时按部门授予（ADR-071）：绑定成员时须选择部门（可含下级），
	// department / departmentField 数据范围改用绑定的部门。
	ScopedByDepartment bool `json:"scopedByDepartment,omitempty" jsonschema_description:"按部门授予：绑定成员时须选择部门，数据范围按绑定的部门计算"`
	// Default 为 true 表示 "新成员通常给这个角色"（ADR-231）：只影响界面默认选中，不自动授予；至多一个角色。
	Default bool `json:"default,omitempty" jsonschema_description:"新成员通常给这个角色（界面默认选中，不自动授予）；至多一个角色"`
}

// Permission 是权限条目（第 8.4 节）。
type Permission struct {
	Objects []string     `json:"objects" jsonschema:"required,minItems=1" jsonschema_description:"对象名列表，或 \"*\""`
	Actions []string     `json:"actions" jsonschema:"required,minItems=1" jsonschema_description:"read create update delete restore assign export history share、流转名、对象级动作名，或 \"*\""`
	Rows    []RowScope   `json:"rows,omitempty" jsonschema_description:"数据范围，多项之间为或；省略表示 [{scope: all}]"`
	Fields  *FieldAccess `json:"fields,omitempty"`
	When    string       `json:"when,omitempty" jsonschema_description:"动作级 CEL 条件（内存中求值）"`
}

// RowScope 是数据范围的一项（第 8.5 节）：scope 或 filter 二选一。
type RowScope struct {
	Scope  string `json:"scope,omitempty" jsonschema:"enum=all,enum=owner,enum=subordinates,enum=department,enum=created_by_me,enum=field,enum=departmentField,enum=company"`
	Field  string `json:"field,omitempty" jsonschema_description:"scope: field 时的 user / multiuser 字段名；scope: departmentField 时的 department 字段名"`
	Filter string `json:"filter,omitempty" jsonschema_description:"CEL 可翻译子集（第 8.6 节）"`
	// IncludeChildren 只用于 departmentField：记录的部门为用户部门或其下级部门时可见（ADR-077）。
	IncludeChildren bool `json:"includeChildren,omitempty" jsonschema_description:"scope: departmentField 时是否含下级部门"`
	// IncludeSubsidiaries 只用于 company 范围（ADR-095）：是否含下属公司。
	IncludeSubsidiaries *bool `json:"includeSubsidiaries,omitempty" jsonschema_description:"scope: company 时是否含下属公司，默认 true"`
}

// FieldAccess 是字段权限。
type FieldAccess struct {
	Deny     []string `json:"deny,omitempty"`
	ReadOnly []string `json:"readOnly,omitempty"`
}

// RoleMembers 是默认成员。
type RoleMembers struct {
	Departments []string `json:"departments,omitempty"`
	Groups      []string `json:"groups,omitempty"`
}

// Workflow 是自动化流程；spec 是一份 Open Workflow 1.1.0 文档（第 5.7 节）。
type Workflow struct {
	Header
	Spec WorkflowSpec `json:"spec" jsonschema:"required"`
}

// WorkflowSpec 是 Open Workflow 文档。只类型化平台约定用到的部分，其余保持原样，
// 由官方 SDK 解析校验（第 5.16 节第 3 步）。
type WorkflowSpec struct {
	Document WorkflowDocument `json:"document" jsonschema:"required"`
	Evaluate *WorkflowEval    `json:"evaluate,omitempty"`
	Schedule map[string]any   `json:"schedule,omitempty"`
	Input    map[string]any   `json:"input,omitempty"`
	Output   map[string]any   `json:"output,omitempty"`
	Use      map[string]any   `json:"use,omitempty"`
	Timeout  any              `json:"timeout,omitempty"`
	Do       []map[string]any `json:"do" jsonschema:"required"`
}

// JSONSchemaExtend 允许 Open Workflow 的其他键。
func (WorkflowSpec) JSONSchemaExtend(s *jsonschema.Schema) { s.AdditionalProperties = nil }

// WorkflowDocument 是 Open Workflow 的 document 段。
type WorkflowDocument struct {
	DSL       string         `json:"dsl" jsonschema:"required,enum=1.0.0,enum=1.0.1,enum=1.1.0"`
	Namespace string         `json:"namespace" jsonschema:"required" jsonschema_description:"必须等于应用 key"`
	Name      string         `json:"name" jsonschema:"required" jsonschema_description:"必须等于 metadata.name 中的 _ 替换为 - 后的结果"`
	Version   string         `json:"version" jsonschema:"required" jsonschema_description:"语义化版本号"`
	Title     string         `json:"title,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Tags      map[string]any `json:"tags,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// WorkflowEval 是 evaluate 段。
type WorkflowEval struct {
	Language string `json:"language" jsonschema:"required,enum=cel" jsonschema_description:"必须写明 cel"`
	Mode     string `json:"mode,omitempty" jsonschema:"enum=strict"`
}

// Approval 是审批流程定义（第 5.8 节）。
type Approval struct {
	Header
	Spec ApprovalSpec `json:"spec" jsonschema:"required"`
}

// ApprovalSpec 是 Approval.spec。
type ApprovalSpec struct {
	Object        string           `json:"object,omitempty" jsonschema_description:"能力审批（capability_ 前缀）时可省略"`
	Steps         []ApprovalStep   `json:"steps" jsonschema:"required,minItems=1"`
	OnReject      *OnReject        `json:"onReject,omitempty" jsonschema_description:"字符串（back_to_initiator | back_to_previous | terminate）或对象 {to, resubmit}（ADR-074）"`
	AllowWithdraw *bool            `json:"allowWithdraw,omitempty"`
	Timeout       *ApprovalTimeout `json:"timeout,omitempty" jsonschema_description:"P1"`
	LockRecord    *bool            `json:"lockRecord,omitempty"`
	Dedupe        string           `json:"dedupe,omitempty" jsonschema:"enum=none,enum=adjacent,enum=all" jsonschema_description:"同一人已在相邻（adjacent）或任意之前（all）步骤同意时自动跳过；默认 none（ADR-072）"`
	SelfApprove   string           `json:"selfApprove,omitempty" jsonschema:"enum=exclude,enum=skip,enum=keep" jsonschema_description:"发起人出现在审批人中：exclude（默认，去掉，为空则挂起）| skip（只剩发起人时跳过该步）| keep（发起人也审批）"`
	AllowDelegate *bool            `json:"allowDelegate,omitempty" jsonschema_description:"默认 true：审批人委托期内待办交给受托人（ADR-075）"`
}

// OnReject 是 onReject：字符串（旧写法）或对象（ADR-074）。
type OnReject struct {
	Value    string `json:"-"` // 字符串写法
	To       string `json:"to,omitempty" jsonschema_description:"any_previous（审批人可退回任一已完成步骤）| initiator | previous | <步骤名>"`
	Resubmit string `json:"resubmit,omitempty" jsonschema:"enum=from_start,enum=to_returner" jsonschema_description:"退回发起人后重新提交：从头开始（默认）或直接回到退回人所在步骤"`
}

// UnmarshalJSON 接受字符串与对象两种写法。
func (o *OnReject) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &o.Value)
	}
	type plain OnReject
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*o = OnReject(p)
	return nil
}

// MarshalJSON 按原写法输出。
func (o OnReject) MarshalJSON() ([]byte, error) {
	if o.Value != "" {
		return json.Marshal(o.Value)
	}
	type plain OnReject
	return json.Marshal(plain(o))
}

// JSONSchema 描述两种写法。
func (OnReject) JSONSchema() *jsonschema.Schema {
	props := jsonschema.NewProperties()
	props.Set("to", &jsonschema.Schema{Type: "string", MinLength: ptrU(1), Description: "any_previous | initiator | previous | <步骤名>"})
	props.Set("resubmit", &jsonschema.Schema{Type: "string", Enum: []any{"from_start", "to_returner"}})
	return &jsonschema.Schema{OneOf: []*jsonschema.Schema{
		{Type: "string", Enum: []any{"back_to_initiator", "back_to_previous", "terminate"}},
		{Type: "object", Properties: props, Required: []string{"to"}, AdditionalProperties: jsonschema.FalseSchema},
	}}
}

func ptrU(n uint64) *uint64 { return &n }

// ApprovalStep 是审批步骤：assignees 与 parallel 二选一。
type ApprovalStep struct {
	Name      string     `json:"name" jsonschema:"required"`
	Title     string     `json:"title" jsonschema:"required"`
	When      string     `json:"when,omitempty"`
	Assignees []Assignee `json:"assignees,omitempty" jsonschema:"minItems=1" jsonschema_description:"与 parallel 二选一"`
	Mode      string     `json:"mode,omitempty" jsonschema:"enum=single,enum=all,enum=any"`
	// M3（ADR-073）。
	Parallel         []ApprovalBranch `json:"parallel,omitempty" jsonschema:"minItems=2" jsonschema_description:"步骤内并行的分支（最多 10 个），与 assignees 二选一"`
	Join             string           `json:"join,omitempty" jsonschema:"enum=all,enum=any" jsonschema_description:"并行分支全部完成（all，默认）或任一完成（any）后进入下一步"`
	CC               []Assignee       `json:"cc,omitempty" jsonschema_description:"抄送人（最多 20 项）"`
	CCOn             string           `json:"ccOn,omitempty" jsonschema:"enum=enter,enum=approved,enum=finished" jsonschema_description:"抄送时机：进入步骤（默认）、审批通过、审批结束"`
	EditableFields   []string         `json:"editableFields,omitempty" jsonschema_description:"本步审批人同意时可填写的字段（最多 20 个）"`
	ApproverRequired []string         `json:"approverRequired,omitempty" jsonschema_description:"editableFields 中必填的字段"`
}

// ApprovalBranch 是并行分支。
type ApprovalBranch struct {
	Name      string     `json:"name" jsonschema:"required"`
	Title     string     `json:"title,omitempty"`
	When      string     `json:"when,omitempty"`
	Assignees []Assignee `json:"assignees" jsonschema:"required,minItems=1"`
	Mode      string     `json:"mode,omitempty" jsonschema:"enum=single,enum=all,enum=any"`
}

// Assignee 是审批人项：恰好给出一个键。
type Assignee struct {
	User               string `json:"user,omitempty" jsonschema_description:"指定人的用户 ID"`
	Role               string `json:"role,omitempty" jsonschema_description:"应用角色名"`
	ManagerOf          string `json:"managerOf,omitempty" jsonschema_description:"CEL，结果为用户 ID"`
	DepartmentLeaderOf string `json:"departmentLeaderOf,omitempty" jsonschema_description:"CEL，结果为用户 ID"`
	Field              string `json:"field,omitempty" jsonschema_description:"记录中 user / multiuser 字段名"`
	Expr               string `json:"expr,omitempty" jsonschema_description:"CEL，结果为用户 ID 列表"`
	// 组织审批人（ADR-072）。
	ManagerChain     *ManagerChain     `json:"managerChain,omitempty" jsonschema_description:"逐级上级，展开为串行子步骤"`
	LeaderChain      *LeaderChain      `json:"leaderChain,omitempty" jsonschema_description:"逐级部门负责人，展开为串行子步骤"`
	DepartmentLeader *DepartmentRef    `json:"departmentLeader,omitempty" jsonschema_description:"部门的负责人"`
	Position         *PositionRef      `json:"position,omitempty" jsonschema_description:"担任岗位的人"`
	RoleInDepartment *RoleInDepartment `json:"roleInDepartment,omitempty" jsonschema_description:"按部门授予的角色中覆盖该部门的成员"`
}

// JSONSchemaExtend 要求恰好一个键。
func (Assignee) JSONSchemaExtend(s *jsonschema.Schema) {
	one := uint64(1)
	s.MinProperties, s.MaxProperties = &one, &one
}

// LevelExpr 是职级截止：整数，或结果为 int 的 CEL（如 "self.payable > 20000.0 ? 7 : 5"）。
type LevelExpr string

// UnmarshalJSON 接受整数与字符串。
func (x *LevelExpr) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*x = LevelExpr(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	if _, err := n.Int64(); err != nil {
		return fmt.Errorf("untilLevel 应为整数或 CEL 表达式：%s", b)
	}
	*x = LevelExpr(n.String())
	return nil
}

// MarshalJSON 整数按数字输出。
func (x LevelExpr) MarshalJSON() ([]byte, error) {
	var n json.Number = json.Number(x)
	if _, err := n.Int64(); err == nil {
		return []byte(x), nil
	}
	return json.Marshal(string(x))
}

// JSONSchema 描述两种写法。
func (LevelExpr) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{OneOf: []*jsonschema.Schema{{Type: "integer", Minimum: json.Number("0")}, {Type: "string", MinLength: ptrU(1)}}}
}

// IsLiteral 报告是否为整数字面量。
func (x LevelExpr) IsLiteral() bool {
	_, err := json.Number(x).Int64()
	return err == nil
}

// ManagerChain：从 of 的第 from 级上级起逐级向上，到职级达到 untilLevel（含）或 maxLevels 级为止。
type ManagerChain struct {
	Of         string    `json:"of,omitempty" jsonschema_description:"CEL，结果为用户 ID；默认发起人"`
	From       int       `json:"from,omitempty" jsonschema:"minimum=1,maximum=10" jsonschema_description:"从第几级上级开始，默认 1（直属上级）"`
	UntilLevel LevelExpr `json:"untilLevel,omitempty" jsonschema_description:"审到职级达到该值的人为止（含）"`
	MaxLevels  int       `json:"maxLevels,omitempty" jsonschema:"minimum=1,maximum=20" jsonschema_description:"最多级数，默认 10"`
}

// LeaderChain：从 department 的负责人起逐级取上级部门的负责人。
type LeaderChain struct {
	Department        string    `json:"department,omitempty" jsonschema_description:"CEL，结果为部门 ID；默认发起人主部门"`
	UntilLevel        LevelExpr `json:"untilLevel,omitempty"`
	MaxLevels         int       `json:"maxLevels,omitempty" jsonschema:"minimum=1,maximum=20"`
	IncludeSupervisor bool      `json:"includeSupervisor,omitempty" jsonschema_description:"最后加上该部门的分管领导"`
}

// DepartmentRef：部门（CEL）。
type DepartmentRef struct {
	Department string `json:"department,omitempty" jsonschema_description:"CEL，结果为部门 ID；默认发起人主部门"`
}

// PositionRef：岗位编码，可限定部门。
type PositionRef struct {
	Code            string `json:"code" jsonschema:"required,minLength=1"`
	Department      string `json:"department,omitempty" jsonschema_description:"CEL，结果为部门 ID；省略为全部门"`
	IncludeChildren bool   `json:"includeChildren,omitempty"`
}

// RoleInDepartment：按部门授予的角色中，授权范围覆盖 department 的成员（最近一层，ADR-071）。
type RoleInDepartment struct {
	Role       string `json:"role" jsonschema:"required"`
	Department string `json:"department,omitempty" jsonschema_description:"CEL，结果为部门 ID；默认发起人主部门"`
}

// ApprovalTimeout 是审批超时（P1）。
type ApprovalTimeout struct {
	After  string `json:"after" jsonschema:"required" jsonschema_description:"时长，如 48h、3d"`
	Action string `json:"action" jsonschema:"required,enum=remind,enum=auto_approve,enum=auto_reject,enum=escalate"`
}

// Action 是自定义动作（第 5.9.1 节）。
type Action struct {
	Header
	Spec ActionSpec `json:"spec" jsonschema:"required"`
}

// ActionSpec 是 Action.spec。
type ActionSpec struct {
	Object      string     `json:"object,omitempty" jsonschema_description:"省略表示应用级动作"`
	Kind        string     `json:"kind" jsonschema:"required,enum=query,enum=mutation"`
	Input       *Schema    `json:"input,omitempty"`
	Output      *Schema    `json:"output,omitempty"`
	Risk        Risk       `json:"risk,omitempty" jsonschema:"enum=low,enum=medium,enum=high,enum=critical"`
	Confirm     string     `json:"confirm,omitempty" jsonschema:"enum=none,enum=human,enum=approval"`
	Destructive *bool      `json:"destructive,omitempty" jsonschema_description:"默认 true"`
	MCP         *ActionMCP `json:"mcp,omitempty" jsonschema_description:"仅应用级动作"`
	Run         ActionRun  `json:"run" jsonschema:"required"`
	UI          *ActionUI  `json:"ui,omitempty" jsonschema_description:"站点上的按钮设置（ADR-050）"`
}

// ActionUI 是 Action.spec.ui：站点按钮的确认文案与是否可对多条记录执行（第 5.9.1 节）。
type ActionUI struct {
	ConfirmText string `json:"confirmText,omitempty" jsonschema:"maxLength=200" jsonschema_description:"执行前的确认文案"`
	Bulk        bool   `json:"bulk,omitempty" jsonschema_description:"仅对象级动作：列表中可对选中的多条记录执行"`
}

// ActionMCP 是应用级动作的 mcp 设置。
type ActionMCP struct {
	Tier Tier `json:"tier,omitempty" jsonschema:"enum=core,enum=extended,enum=hidden"`
}

// ActionRun 是执行体：workflow 与 script 二选一。
type ActionRun struct {
	Workflow string `json:"workflow,omitempty"`
	Script   string `json:"script,omitempty"`
}

// JSONSchemaExtend 要求恰好一个键。
func (ActionRun) JSONSchemaExtend(s *jsonschema.Schema) {
	one := uint64(1)
	s.MinProperties, s.MaxProperties = &one, &one
}

// Script 是脚本源码（第 5.9.2 节）。
type Script struct {
	Header
	Spec ScriptSpec `json:"spec" jsonschema:"required"`
}

// ScriptSpec 是 Script.spec。SourceFile 只出现在导出目录中，导入时替换为 Source。
type ScriptSpec struct {
	Language   string `json:"language" jsonschema:"required,enum=javascript"`
	TimeoutMs  *int   `json:"timeoutMs,omitempty" jsonschema:"minimum=1,maximum=10000" jsonschema_description:"默认 1000"`
	Source     string `json:"source,omitempty" jsonschema:"maxLength=65536"`
	SourceFile string `json:"sourceFile,omitempty" jsonschema_description:"仅导出目录中使用"`
}

// Form 是表单布局（JSON Forms UI Schema，第 5.10 节）。
type Form struct {
	Header
	Spec FormSpec `json:"spec" jsonschema:"required"`
}

// FormSpec 是 Form.spec。
type FormSpec struct {
	Object   string    `json:"object" jsonschema:"required"`
	Purpose  []string  `json:"purpose,omitempty" jsonschema:"enum=create,enum=edit,enum=view"`
	UISchema UIElement `json:"uischema" jsonschema:"required"`
}

// UIElement 是 JSON Forms UI Schema 元素。
type UIElement struct {
	Type     string         `json:"type" jsonschema:"required,enum=VerticalLayout,enum=HorizontalLayout,enum=Group,enum=Categorization,enum=Category,enum=Control,enum=Label"`
	Label    any            `json:"label,omitempty"`
	Text     string         `json:"text,omitempty"`
	Scope    string         `json:"scope,omitempty"`
	Elements []UIElement    `json:"elements,omitempty"`
	Rule     *UIRule        `json:"rule,omitempty"`
	Options  map[string]any `json:"options,omitempty"`
}

// UIRule 是 JSON Forms 规则。
type UIRule struct {
	Effect    string      `json:"effect" jsonschema:"required,enum=SHOW,enum=HIDE,enum=ENABLE,enum=DISABLE,enum=READONLY,enum=WRITABLE"`
	Condition UICondition `json:"condition" jsonschema:"required"`
}

// UICondition 是规则条件：Schema 条件（scope + schema）、AND / OR 组合，或平台扩展 x-zeokeel-cel。
type UICondition struct {
	Type              string        `json:"type,omitempty" jsonschema:"enum=AND,enum=OR,enum=LEAF,enum=x-zeokeel-cel"`
	Scope             string        `json:"scope,omitempty"`
	Schema            any           `json:"schema,omitempty"`
	FailWhenUndefined *bool         `json:"failWhenUndefined,omitempty"`
	Conditions        []UICondition `json:"conditions,omitempty"`
	Expression        string        `json:"expression,omitempty" jsonschema_description:"type: x-zeokeel-cel 时的 CEL 表达式"`
}

// View 是视图（第 5.11 节）。
type View struct {
	Header
	Spec ViewSpec `json:"spec" jsonschema:"required"`
}

// ViewSpec 是 View.spec。专属配置键放在与 type 同名的键下。
type ViewSpec struct {
	Object    string         `json:"object" jsonschema:"required"`
	Type      string         `json:"type" jsonschema:"required,enum=table,enum=kanban,enum=calendar,enum=dashboard,enum=detail,enum=pivot,enum=gantt,enum=tree"`
	Table     *TableView     `json:"table,omitempty"`
	Kanban    *KanbanView    `json:"kanban,omitempty"`
	Calendar  *CalendarView  `json:"calendar,omitempty"`
	Dashboard *DashboardView `json:"dashboard,omitempty"`
	Detail    *DetailView    `json:"detail,omitempty"`
	Pivot     *PivotView     `json:"pivot,omitempty" jsonschema_description:"透视表（ADR-088）"`
	Gantt     *GanttView     `json:"gantt,omitempty" jsonschema_description:"甘特图（ADR-088）"`
	Tree      *TreeView      `json:"tree,omitempty" jsonschema_description:"树形列表（ADR-088）"`
	Filter    *FilterNode    `json:"filter,omitempty" jsonschema_description:"结构同 query 能力的 filter（第 7.2.1 节）"`
	Sort      []SortItem     `json:"sort,omitempty" jsonschema:"maxItems=3"`
	Actions   []string       `json:"actions,omitempty" jsonschema_description:"视图上显示的流转和动作按钮"`
}

// TableView 是 table 视图配置。
type TableView struct {
	Columns      []ViewColumn `json:"columns,omitempty"`
	PageSize     *int         `json:"pageSize,omitempty" jsonschema:"minimum=1,maximum=200" jsonschema_description:"默认 50"`
	QuickFilters []string     `json:"quickFilters,omitempty"`
}

// ViewColumn 是列：字段名字符串，或 {field, width}。
type ViewColumn struct {
	Field string `json:"field"`
	Width *int   `json:"width,omitempty"`
}

// UnmarshalJSON 接受字符串或对象。
func (c *ViewColumn) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*c = ViewColumn{Field: s}
		return nil
	}
	type plain ViewColumn
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("列应为字段名或 {field, width}: %w", err)
	}
	*c = ViewColumn(p)
	return nil
}

// JSONSchema 描述两种写法。
func (ViewColumn) JSONSchema() *jsonschema.Schema {
	props := jsonschema.NewProperties()
	props.Set("field", &jsonschema.Schema{Type: "string"})
	props.Set("width", &jsonschema.Schema{Type: "integer", Minimum: json.Number("1")})
	return &jsonschema.Schema{OneOf: []*jsonschema.Schema{
		{Type: "string"},
		{Type: "object", Properties: props, Required: []string{"field"}, AdditionalProperties: jsonschema.FalseSchema},
	}}
}

// KanbanView 是 kanban 视图配置。
type KanbanView struct {
	GroupBy string   `json:"groupBy" jsonschema:"required" jsonschema_description:"必须是 enum 字段"`
	Card    []string `json:"card,omitempty"`
}

// CalendarView 是 calendar 视图配置。
type CalendarView struct {
	StartField string `json:"startField" jsonschema:"required"`
	EndField   string `json:"endField,omitempty"`
	TitleField string `json:"titleField,omitempty"`
}

// DashboardView 是 dashboard 视图配置。
type DashboardView struct {
	Widgets []Widget `json:"widgets" jsonschema:"required"`
}

// Widget 是仪表盘部件。aggregate、pivot、sources 三者按 type 只出现一个（ADR-088）。
type Widget struct {
	Type      string         `json:"type" jsonschema:"required,enum=metric,enum=bar,enum=line,enum=pie,enum=table,enum=pivot"`
	Title     string         `json:"title" jsonschema:"required"`
	Object    string         `json:"object,omitempty" jsonschema_description:"统计的对象，默认为视图的 object"`
	Aggregate map[string]any `json:"aggregate,omitempty" jsonschema_description:"同 aggregate 能力参数（第 7.4 节）"`
	Pivot     *PivotView     `json:"pivot,omitempty" jsonschema_description:"type 为 pivot 时的交叉表配置"`
	// Sources 是多来源部件的各个来源（别名 → 对象与聚合参数，至多 4 个）。
	Sources  map[string]WidgetSource `json:"sources,omitempty" jsonschema_description:"多来源：别名 → {object, aggregate}，至多 4 个"`
	Join     string                  `json:"join,omitempty" jsonschema_description:"多来源按此分组字段对齐"`
	Computed []WidgetComputed        `json:"computed,omitempty" jsonschema:"maxItems=8"`
}

// WidgetSource 是多来源部件的一个来源。
type WidgetSource struct {
	Object    string         `json:"object" jsonschema:"required"`
	Aggregate map[string]any `json:"aggregate" jsonschema:"required" jsonschema_description:"同 aggregate 能力参数（第 7.4 节）"`
}

// WidgetComputed 是多来源部件的计算列：CEL，变量为各来源的指标别名（double）。
type WidgetComputed struct {
	As     string `json:"as" jsonschema:"required,pattern=^[a-z][a-z0-9_]*$,maxLength=63"`
	Title  string `json:"title" jsonschema:"required"`
	Expr   string `json:"expr" jsonschema:"required"`
	Format string `json:"format,omitempty" jsonschema:"enum=number,enum=percent,enum=money"`
}

// GroupBy 是分组：字段名字符串，或 {field, trunc}（日期截断，同 aggregate 的 groupBy）。
type GroupBy struct {
	Field string `json:"field"`
	Trunc string `json:"trunc,omitempty"`
}

// UnmarshalJSON 接受字符串或对象。
func (g *GroupBy) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*g = GroupBy{Field: s}
		return nil
	}
	type plain GroupBy
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("分组应为字段名或 {field, trunc}: %w", err)
	}
	*g = GroupBy(p)
	return nil
}

// JSONSchema 描述两种写法。
func (GroupBy) JSONSchema() *jsonschema.Schema {
	props := jsonschema.NewProperties()
	props.Set("field", &jsonschema.Schema{Type: "string"})
	props.Set("trunc", &jsonschema.Schema{Type: "string", Enum: []any{"day", "week", "month", "quarter", "year"}})
	return &jsonschema.Schema{OneOf: []*jsonschema.Schema{
		{Type: "string"},
		{Type: "object", Properties: props, Required: []string{"field"}, AdditionalProperties: jsonschema.FalseSchema},
	}}
}

// Metric 是聚合指标（同 aggregate 的 metrics）。
type Metric struct {
	Fn    string `json:"fn" jsonschema:"required,enum=count,enum=count_distinct,enum=sum,enum=avg,enum=min,enum=max"`
	Field string `json:"field,omitempty"`
	As    string `json:"as" jsonschema:"required,pattern=^[a-z][a-z0-9_]*$,maxLength=63"`
}

// PivotView 是透视表配置（ADR-088）。
type PivotView struct {
	Rows       []GroupBy    `json:"rows" jsonschema:"required,minItems=1,maxItems=2"`
	Columns    []GroupBy    `json:"columns,omitempty" jsonschema:"maxItems=1"`
	Metrics    []Metric     `json:"metrics" jsonschema:"required,minItems=1,maxItems=4"`
	Totals     *PivotTotals `json:"totals,omitempty"`
	MaxColumns *int         `json:"maxColumns,omitempty" jsonschema:"minimum=1,maximum=50" jsonschema_description:"列分组最多显示的列数，默认 20"`
}

// PivotTotals 是透视表的合计：rows 为每行的合计列，columns 为每列的合计行。
type PivotTotals struct {
	Rows    bool `json:"rows,omitempty"`
	Columns bool `json:"columns,omitempty"`
}

// GanttView 是甘特图配置（ADR-088）。
type GanttView struct {
	StartField     string `json:"startField" jsonschema:"required"`
	EndField       string `json:"endField" jsonschema:"required"`
	TitleField     string `json:"titleField,omitempty"`
	ProgressField  string `json:"progressField,omitempty" jsonschema_description:"percent（0–1）或 integer（0–100）"`
	DependsOnField string `json:"dependsOnField,omitempty" jsonschema_description:"前置任务：本对象的 multiref 字段"`
	ParentField    string `json:"parentField,omitempty" jsonschema_description:"上级任务：本对象的 ref 字段"`
	GroupBy        string `json:"groupBy,omitempty"`
	Scale          string `json:"scale,omitempty" jsonschema:"enum=day,enum=week,enum=month"`
}

// TreeView 是树形列表配置（ADR-088）。
type TreeView struct {
	ParentField string   `json:"parentField" jsonschema:"required" jsonschema_description:"本对象的 ref 字段（上级）"`
	TitleField  string   `json:"titleField,omitempty"`
	Columns     []string `json:"columns,omitempty" jsonschema:"maxItems=8"`
	ExpandDepth *int     `json:"expandDepth,omitempty" jsonschema:"minimum=0,maximum=3"`
	OrderBy     string   `json:"orderBy,omitempty"`
}

// DetailView 是 detail 视图配置。
type DetailView struct {
	Sections []DetailSection `json:"sections" jsonschema:"required"`
}

// DetailSection 是详情页的一节；fields 节列出字段，related 节给出反向关系名。
type DetailSection struct {
	Type     string   `json:"type" jsonschema:"required,enum=fields,enum=related,enum=history,enum=files,enum=approvals,enum=comments"`
	Title    string   `json:"title,omitempty"`
	Fields   []string `json:"fields,omitempty"`
	Relation string   `json:"relation,omitempty"`
}

// JSONSchemaExtend 允许节的其他配置键。
func (DetailSection) JSONSchemaExtend(s *jsonschema.Schema) { s.AdditionalProperties = nil }

// FilterNode 是过滤节点（第 7.2.1 节）：条件 {field, op, value}，或 and / or / not 组合。
type FilterNode struct {
	Field string       `json:"field,omitempty"`
	Op    string       `json:"op,omitempty" jsonschema:"enum=eq,enum=ne,enum=gt,enum=gte,enum=lt,enum=lte,enum=between,enum=in,enum=nin,enum=contains,enum=starts_with,enum=is_null,enum=has_any,enum=has_all,enum=subordinate_of,enum=in_department,enum=relative_date"`
	Value any          `json:"value,omitempty"`
	And   []FilterNode `json:"and,omitempty"`
	Or    []FilterNode `json:"or,omitempty"`
	Not   *FilterNode  `json:"not,omitempty"`
}

// SortItem 是排序项。
type SortItem struct {
	Field string `json:"field" jsonschema:"required"`
	Dir   string `json:"dir,omitempty" jsonschema:"enum=asc,enum=desc"`
}

// Navigation 是应用菜单（第 5.12 节）。
type Navigation struct {
	Header
	Spec NavigationSpec `json:"spec" jsonschema:"required"`
}

// NavigationSpec 是 Navigation.spec。
type NavigationSpec struct {
	Items []NavItem `json:"items" jsonschema:"required"`
}

// NavItem 是菜单项：分组（title + children）、视图、对象或内置页面。
type NavItem struct {
	Title    string    `json:"title,omitempty"`
	Icon     string    `json:"icon,omitempty"`
	Children []NavItem `json:"children,omitempty"`
	View     string    `json:"view,omitempty"`
	Object   string    `json:"object,omitempty"`
	Builtin  string    `json:"builtin,omitempty" jsonschema:"enum=my_tasks,enum=my_approvals,enum=notifications"`
}

// Prompt 是 MCP 提示词模板（第 5.13 节）。
type Prompt struct {
	Header
	Spec PromptSpec `json:"spec" jsonschema:"required"`
}

// PromptSpec 是 Prompt.spec。
type PromptSpec struct {
	Arguments []PromptArgument `json:"arguments,omitempty"`
	Messages  []PromptMessage  `json:"messages" jsonschema:"required,minItems=1"`
}

// PromptArgument 是提示词参数。
type PromptArgument struct {
	Name        string `json:"name" jsonschema:"required"`
	Description string `json:"description,omitempty"`
	Required    *bool  `json:"required,omitempty"`
}

// PromptMessage 是提示词消息。
type PromptMessage struct {
	Role string `json:"role" jsonschema:"required,enum=user,enum=assistant"`
	Text string `json:"text" jsonschema:"required"`
}

// Connector 是外部 HTTP 接口（P1，第 5.14 节）。
type Connector struct {
	Header
	Spec ConnectorSpec `json:"spec" jsonschema:"required"`
}

// ConnectorSpec 是 Connector.spec。
type ConnectorSpec struct {
	BaseURL      string        `json:"baseUrl" jsonschema:"required"`
	Auth         ConnectorAuth `json:"auth" jsonschema:"required"`
	AllowedPaths []string      `json:"allowedPaths" jsonschema:"required,minItems=1"`
	TimeoutMs    *int          `json:"timeoutMs,omitempty" jsonschema:"minimum=1" jsonschema_description:"实际超时 = min(timeoutMs, 30000)，省略时 10000"`
}

// ConnectorAuth 是连接器认证。
type ConnectorAuth struct {
	Type      string `json:"type" jsonschema:"required,enum=none,enum=basic,enum=bearer,enum=oauth2_client_credentials"`
	SecretRef string `json:"secretRef,omitempty"`
}
