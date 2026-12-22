package dsl

// ExprKind 是表达式所在的位置，决定可用变量、结果类型与是否要求可翻译为 SQL（第 5.15 节、第 8.6 节）。
type ExprKind string

const (
	ExprValidation        ExprKind = "validation"         // x-zeokeel-validations[].rule（对象级或字段级），结果 bool
	ExprMessageExpression ExprKind = "message_expression" // x-zeokeel-validations[].messageExpression，结果 string
	ExprFormula           ExprKind = "formula"            // x-zeokeel-formula，结果为字段的 CEL 类型
	ExprRollupFilter      ExprKind = "rollup_filter"      // x-zeokeel-rollup.filter，变量 child，可翻译子集
	ExprGuard             ExprKind = "guard"              // transitions[].guard，结果 bool
	ExprApprovalWhen      ExprKind = "approval_when"      // transitions[].approval.when，结果 bool
	ExprRowFilter         ExprKind = "row_filter"         // Role rows[].filter，可翻译子集，结果 bool
	ExprPermissionWhen    ExprKind = "permission_when"    // Role permissions[].when，结果 bool
	ExprStepWhen          ExprKind = "step_when"          // Approval steps[].when，结果 bool
	ExprAssigneeUser      ExprKind = "assignee_user"      // assignees managerOf / departmentLeaderOf，结果 string
	ExprAssigneeList      ExprKind = "assignee_list"      // assignees expr，结果 list(string)
	ExprAssigneeDept      ExprKind = "assignee_dept"      // 组织审批人的 department，结果 string（部门 ID，ADR-072）
	ExprChainLevel        ExprKind = "chain_level"        // managerChain / leaderChain 的 untilLevel，结果 int（ADR-072）
	ExprFormCondition     ExprKind = "form_condition"     // Form 条件 x-zeokeel-cel，结果 bool
	ExprConstraint        ExprKind = "constraint"         // spec.constraints[].rule，结果 bool（ADR-063）
	ExprEditableWhen      ExprKind = "editable_when"      // relations[].editableWhen，结果 bool（ADR-060）
	ExprPosting           ExprKind = "posting"            // Posting 的 where / key / increment / set（ADR-065）
	ExprConversion        ExprKind = "conversion"         // Conversion 的 when / map / lines（ADR-066）
	// ExprWorkflow 是 Workflow 中的 ${ … }（第 11.4.2 节）：变量为流程变量与 user、now；
	// 任务的 if 与 switch / catch 的 when 结果为 bool，其余为任意类型。
	ExprWorkflow ExprKind = "workflow"
	// ExprInbound 是 Inbound 的 when / dedupe / call.args / response.body（变量 request，response.body 另有 result，ADR-081）。
	ExprInbound ExprKind = "inbound"
	// ExprPublicForm 是 PublicForm 的 defaults（变量 request，ADR-086）。
	ExprPublicForm ExprKind = "public_form"
	// ExprSLA 是对象 sla 的 start / pause / stop（bool）与 target（duration），变量 self、user、now（ADR-091）。
	ExprSLA ExprKind = "sla"
)

// MaxExprLength 是表达式源码的长度上限（第 5.15.3 节）。
const MaxExprLength = 2048

// ExprRequest 描述一个需要检查的 CEL 表达式。类型用 CEL 类型名表示（string、int、double、bool、
// timestamp、list(string)、map、dyn），与第 5.5.4 节 "CEL 中的类型" 一列一致。
type ExprRequest struct {
	Expr string
	Kind ExprKind
	// Result 是期望的结果类型。
	Result string
	// Translatable 为 true 时表达式必须属于可翻译为 SQL 的子集（第 8.6 节）。
	Translatable bool
	// Vars 是可用的变量（self、oldSelf、user、now、input、child……）。
	Vars []string
	// Self 是 self 为记录时的字段类型（含系统列）；字段级规则时为 nil，改用 SelfType。
	Self map[string]Field
	// SelfType 是字段级规则中 self 的类型；SelfLogical / SelfMaxLength / SelfMaxItems 是该字段的逻辑类型与
	// 成本上界（与 checker.Request 一一对应）。
	SelfType      string
	SelfLogical   string
	SelfMaxLength int
	SelfMaxItems  int
	// OptionalOldSelf 为 true 时 oldSelf 声明为 optional（第 5.5.5 节）。
	OptionalOldSelf bool
	// Input 是 input 变量的字段类型（流转、动作参数）；nil 时 input 为 dyn。
	Input map[string]Field
	// Child 是 rollup filter 中 child 变量的字段类型。
	Child map[string]Field
	// 跨对象变量（ADR-062）：Vars 含 ref / parent / children / line 时按这些字段表声明。
	Ref         map[string]map[string]Field // ref 字段名 → 目标对象字段
	Parent      map[string]Field            // 组成明细的父对象字段
	Children    map[string]map[string]Field // 组成关系名 → 明细字段
	ChildrenMax map[string]int              // 组成关系名 → maxItems（成本估算）
	Line        map[string]Field            // 过账 / 转换的当前明细字段
}

// Field 是 CEL 环境中一个记录字段的类型与成本估算上界（第 5.15.3 节）。
type Field struct {
	Type string // CEL 类型名
	// Logical 是逻辑类型（第 5.5.4 节）；可翻译检查据此区分 uuid / ref / user、multiref / multifile 等。
	// 系统列为空（检查器按第 4.7 节的类型处理）。
	Logical   string
	MaxLength int // 字符串最大长度；0 表示未声明（按 4096 估算）
	MaxItems  int // 列表最大项数；0 表示未声明（按 1000 估算）
}

// ExprInfo 是检查通过后的表达式信息。
type ExprInfo struct {
	// Vars 是表达式实际引用的顶层变量名（用于判断是否引用 oldSelf、self 等）。
	Vars []string
	// RefPaths 是引用的跨对象字段：ref 字段名 → 目标字段（键 parent 为父记录字段）；ChildPaths 是
	// children.<关系名> → 明细字段（ADR-062）。
	RefPaths   map[string][]string
	ChildPaths map[string][]string
	// Paths 是以顶层变量开头的字段访问链（含各级前缀），用于核对 dyn 变量（流程的 event）的字段（ADR-509）。
	Paths [][]string
}

// ExprChecker 编译、类型检查并估算 CEL 表达式的成本（第 5.16 节第 6 步），由 internal/expr 实现、
// cmd/zeokeel 注入。返回的 error 消息直接展示给用户（中文）。
type ExprChecker interface {
	CheckExpr(req ExprRequest) (ExprInfo, error)
}
