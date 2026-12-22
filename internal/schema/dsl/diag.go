package dsl

import (
	"fmt"
	"sort"
	"strings"
)

// Severity 是诊断的严重程度。
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Diagnostic 是一条校验结果：带资源、路径、行号与中文消息（第 5.16 节）。
type Diagnostic struct {
	Severity Severity `json:"severity"`
	Step     int      `json:"step"`           // 第 5.16 节的步骤号 1–8
	Code     string   `json:"code"`           // 机器可读的错误码，见 Code* 常量
	Doc      int      `json:"doc"`            // 文档序号（0 起）；-1 表示与具体文档无关
	Kind     Kind     `json:"kind,omitempty"` // 资源 kind
	Name     string   `json:"name,omitempty"` // 资源 metadata.name
	Path     string   `json:"path"`           // JSON Pointer（RFC 6901），相对资源根
	Line     int      `json:"line,omitempty"` // 在输入文本中的行号（1 起）
	Column   int      `json:"column,omitempty"`
	Message  string   `json:"message"`

	// 以下为结构化字段（ADR-510），只增不改，空值在 JSON 中省略。
	ResourceID   string   `json:"resourceId,omitempty"`   // 资源稳定 ID（metadata.id）
	ResourceLine int      `json:"resourceLine,omitempty"` // 在该资源文档内的行号（1 起），便于只读该资源时定位
	Rule         string   `json:"rule,omitempty"`         // 细分规则，例如 ref.field、ref.role、ref.object
	Actual       string   `json:"actual,omitempty"`       // 出错位置当前值的 JSON（过长时省略）
	Allowed      []string `json:"allowed,omitempty"`      // 该位置可用的候选值（最多 maxAllowed 个）
	Suggestion   string   `json:"suggestion,omitempty"`   // 与当前值最接近的候选
	Fix          []FixOp  `json:"fix,omitempty"`          // 可直接套用的修复操作（JSON Patch 子集，路径相对资源根）
}

// FixOp 是一条修复操作（RFC 6902 子集：replace / remove / add）。
type FixOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// String 返回 "行:列 kind/name path: 消息" 形式的文本。
func (d Diagnostic) String() string {
	var b strings.Builder
	if d.Line > 0 {
		fmt.Fprintf(&b, "%d:%d ", d.Line, d.Column)
	}
	if d.Kind != "" || d.Name != "" {
		fmt.Fprintf(&b, "%s/%s ", d.Kind, d.Name)
	}
	if d.Path != "" {
		b.WriteString(d.Path)
		b.WriteString(": ")
	}
	if d.Severity == SeverityWarning {
		b.WriteString("警告：")
	}
	b.WriteString(d.Message)
	return b.String()
}

// 诊断错误码。
const (
	CodeSyntax      = "syntax"          // 第 1 步：YAML / JSON 语法
	CodeAPIVersion  = "api_version"     // 第 1 步：apiVersion 组名或版本
	CodeStructure   = "structure"       // 第 2 步：kind 的 JSON Schema
	CodeDeprecated  = "deprecated"      // 第 2 步：已废弃的键
	CodeUnsupported = "unsupported"     // 尚未支持的功能
	CodeEmbedded    = "embedded_schema" // 第 3 步：内嵌标准
	CodeKeyword     = "keyword"         // 第 3 步：禁止或不允许的关键字
	CodeFieldType   = "field_type"      // 第 3 步：字段类型与扩展关键字
	CodeName        = "name"            // 第 4 步：命名规则
	CodeReserved    = "reserved_name"   // 第 4 步：保留名
	// CodeRuntimeCompile 是第 8 步：服务端运行时编译器报告的问题（ADR-508）。
	CodeRuntimeCompile = "runtime_compile"
	CodeDuplicate      = "duplicate"      // 第 4 步：重名
	CodeNameReuse      = "name_reuse"     // 第 4 步：物理名重用
	CodeToolName       = "tool_name"      // 第 4 步：MCP 工具名
	CodeSchemaSize     = "schema_size"    // 第 4 步：inputSchema 大小
	CodeCoreTools      = "core_tools"     // 第 4 步：core 层工具数（警告）
	CodeID             = "stable_id"      // 稳定 ID
	CodeReference      = "reference"      // 第 5 步：引用
	CodeSemantic       = "semantic"       // 第 5 步：其他语义规则
	CodeCallArgs       = "call_args"      // 第 5 步：流程调用的参数不符合能力的 inputSchema（ADR-505）
	CodeAutonumber     = "autonumber"     // 第 5 步：自动编号格式
	CodeExpr           = "expr"           // 第 6 步：CEL
	CodeExprCombo      = "expr_old_self"  // 第 6 步：optionalOldSelf 与 when 的组合
	CodeExprUnchecked  = "expr_unchecked" // 第 6 步：未注入 ExprChecker（警告）
	CodeDependency     = "dependency"     // 第 7 步：公式 / 汇总依赖环、汇总层数
	CodeReachability   = "reachability"   // 第 7 步：状态机不可达状态（警告）
	// CodeReservedRoleName：第 4 步，DSL 角色与内置角色 developer / biz_admin 重名（警告，ADR-228）。
	CodeReservedRoleName = "reserved_role_name"
	// CodeDuplicateDefaultRole：第 5 步，多个角色声明 spec.default（ADR-231）。
	CodeDuplicateDefaultRole = "duplicate_default_role"
)

// Diagnostics 是诊断列表。
type Diagnostics []Diagnostic

// HasErrors 报告是否含有错误（不计警告）。
func (ds Diagnostics) HasErrors() bool {
	for _, d := range ds {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Errors 返回其中的错误。
func (ds Diagnostics) Errors() Diagnostics { return ds.filter(SeverityError) }

// Warnings 返回其中的警告。
func (ds Diagnostics) Warnings() Diagnostics { return ds.filter(SeverityWarning) }

func (ds Diagnostics) filter(s Severity) Diagnostics {
	var out Diagnostics
	for _, d := range ds {
		if d.Severity == s {
			out = append(out, d)
		}
	}
	return out
}

// Error 实现 error：每行一条。
func (ds Diagnostics) Error() string {
	lines := make([]string, len(ds))
	for i, d := range ds {
		lines[i] = d.String()
	}
	return strings.Join(lines, "\n")
}

// Sort 按步骤、文档、行、列排序（稳定）。
func (ds Diagnostics) Sort() {
	sort.SliceStable(ds, func(i, j int) bool {
		a, b := ds[i], ds[j]
		if a.Step != b.Step {
			return a.Step < b.Step
		}
		if a.Doc != b.Doc {
			return a.Doc < b.Doc
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Column < b.Column
	})
}
