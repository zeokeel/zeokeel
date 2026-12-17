package dsl

import "slices"

// Object 是业务对象（第 5.5 节）。
type Object struct {
	Header
	Spec ObjectSpec `json:"spec" jsonschema:"required"`
}

// ObjectSpec 是 Object.spec。
type ObjectSpec struct {
	TitleField   string              `json:"titleField" jsonschema:"required" jsonschema_description:"记录显示名取自哪个字段"`
	Schema       *Schema             `json:"schema" jsonschema:"required" jsonschema_description:"JSON Schema 2020-12：字段、约束与对象级 CEL 规则"`
	Relations    map[string]Relation `json:"relations,omitempty" jsonschema_description:"反向关系（has_many），不产生列"`
	StateMachine *StateMachine       `json:"stateMachine,omitempty"`
	Indexes      []Index             `json:"indexes,omitempty"`
	Search       *ObjectSearch       `json:"search,omitempty"`
	Capabilities *ObjectCapabilities `json:"capabilities,omitempty"`
	MCP          *ObjectMCP          `json:"mcp,omitempty"`
	History      *bool               `json:"history,omitempty" jsonschema_description:"默认继承 Application.spec.recordHistory.enabled"`
	BI           *ObjectBI           `json:"bi,omitempty"`
	// Constraints 是对象级约束（第 5.5.x 节，ADR-063）：可用 ref/children，汇总变化、过账、转换回写后重跑。
	Constraints []Constraint `json:"constraints,omitempty" jsonschema_description:"对象级约束：汇总、过账、转换回写后也会重新检查"`
	// SLA 是对象级服务时限（ADR-091，结构见 types_m5.go）。
	SLA []SLASpec `json:"sla,omitempty" jsonschema_description:"服务时限：按工作日历计时，可暂停、预警、写回截止时间"`
	// Company 声明记录所属公司字段（ADR-095，结构见 types_m5.go）。
	Company *CompanySpec `json:"company,omitempty" jsonschema_description:"组织内多公司：记录所属公司字段"`
}

// Constraint 是 Object.spec.constraints 的一项（ADR-063）。
type Constraint struct {
	Name              string `json:"name" jsonschema:"required"`
	Rule              string `json:"rule" jsonschema:"required" jsonschema_description:"CEL；变量 self、oldSelf（可选）、ref、children、parent、now"`
	Message           string `json:"message,omitempty"`
	MessageExpression string `json:"messageExpression,omitempty"`
}

// Relation 是反向关系：对方对象中指向本对象的 ref 字段。
type Relation struct {
	Object string `json:"object" jsonschema:"required"`
	Field  string `json:"field" jsonschema:"required"`
	Title  string `json:"title,omitempty"`
	// Composition 为 true 表示组成关系（主从单据，ADR-060）：明细随父记录一起写入、删除与恢复。
	Composition bool `json:"composition,omitempty" jsonschema_description:"组成关系：明细随单据一起保存"`
	MinItems    *int `json:"minItems,omitempty" jsonschema:"minimum=0" jsonschema_description:"明细最少行数，默认 0"`
	MaxItems    *int `json:"maxItems,omitempty" jsonschema:"minimum=1,maximum=1000" jsonschema_description:"明细最多行数，默认 200，上限 1000"`
	// EditableWhen 是明细可编辑条件（CEL，变量 self 为父记录、user、now）。
	EditableWhen string   `json:"editableWhen,omitempty" jsonschema_description:"CEL：明细可编辑的条件，self 为单据"`
	OrderBy      []string `json:"orderBy,omitempty" jsonschema_description:"明细排序字段，缺省 created_at,id"`
}

// 组成关系明细行数的默认值与上限（ADR-060）。
const (
	CompositionDefaultMaxItems = 200
	CompositionMaxItemsLimit   = 1000
)

// Max 返回组成关系的 maxItems（缺省 200）。
func (r Relation) Max() int {
	if r.MaxItems == nil {
		return CompositionDefaultMaxItems
	}
	return *r.MaxItems
}

// Min 返回组成关系的 minItems（缺省 0）。
func (r Relation) Min() int {
	if r.MinItems == nil {
		return 0
	}
	return *r.MinItems
}

// StateMachine 是 Object.spec.stateMachine（第 5.5.7 节）。
type StateMachine struct {
	Field       string       `json:"field" jsonschema:"required" jsonschema_description:"状态字段名，必须是 enum 类型"`
	Initial     string       `json:"initial" jsonschema:"required"`
	Transitions []Transition `json:"transitions,omitempty"`
}

// Transition 是状态机流转。
type Transition struct {
	Name           string              `json:"name" jsonschema:"required"`
	ID             string              `json:"id,omitempty" jsonschema_description:"稳定 ID（trn_ 前缀）"`
	Title          string              `json:"title" jsonschema:"required"`
	From           []string            `json:"from" jsonschema:"required,minItems=1" jsonschema_description:"起始状态列表；\"*\" 表示除 to 以外的所有状态"`
	To             string              `json:"to" jsonschema:"required"`
	Guard          string              `json:"guard,omitempty" jsonschema_description:"CEL 守卫条件"`
	GuardMessage   string              `json:"guardMessage,omitempty"`
	RequiredFields []string            `json:"requiredFields,omitempty"`
	Input          *Schema             `json:"input,omitempty" jsonschema_description:"流转参数的 JSON Schema"`
	Approval       *TransitionApproval `json:"approval,omitempty"`
	Roles          []string            `json:"roles,omitempty"`
}

// TransitionApproval 是流转需要的审批。
type TransitionApproval struct {
	Name string `json:"name" jsonschema:"required" jsonschema_description:"Approval 资源名"`
	When string `json:"when,omitempty" jsonschema_description:"CEL；省略表示总是需要"`
}

// Index 是 Object.spec.indexes 的一项（第 5.5.8 节）。
type Index struct {
	ID     string   `json:"id,omitempty" jsonschema_description:"稳定 ID（idx_ 前缀）"`
	Fields []string `json:"fields" jsonschema:"required,minItems=1"`
	Unique bool     `json:"unique,omitempty"`
	// NullsNotDistinct 仅用于 unique 索引：NULL 视为相同值（PG NULLS NOT DISTINCT）。
	NullsNotDistinct bool `json:"nullsNotDistinct,omitempty" jsonschema_description:"仅 unique 索引：空值视为相同"`
}

// ObjectSearch 是 Object.spec.search（P1）。
type ObjectSearch struct {
	Fields []string `json:"fields,omitempty"`
}

// ObjectCapabilities 是 Object.spec.capabilities。
type ObjectCapabilities struct {
	Disabled []string `json:"disabled,omitempty" jsonschema_description:"不生成的能力（生成动词）"`
}

// ObjectMCP 是 Object.spec.mcp。Hidden 是已废弃的键，出现即校验失败。
type ObjectMCP struct {
	Tier         Tier              `json:"tier,omitempty" jsonschema:"enum=core,enum=extended,enum=hidden"`
	Descriptions map[string]string `json:"descriptions,omitempty" jsonschema_description:"覆盖生成能力的描述，键为生成动词或流转名"`
	Names        map[string]string `json:"names,omitempty" jsonschema_description:"覆盖生成能力的 MCP 工具名"`
}

// ObjectBI 是 Object.spec.bi（P1）。
type ObjectBI struct {
	IncludeSensitive []string `json:"includeSensitive,omitempty"`
}

// ObjectTier 返回对象的 mcp.tier，默认 extended。
func (s *ObjectSpec) ObjectTier() Tier {
	if s.MCP == nil || s.MCP.Tier == "" {
		return TierExtended
	}
	return s.MCP.Tier
}

// Disabled 报告生成动词 verb 是否被 capabilities.disabled 禁用。
func (s *ObjectSpec) Disabled(verb string) bool {
	if s.Capabilities == nil {
		return false
	}
	for _, d := range s.Capabilities.Disabled {
		if d == verb {
			return true
		}
	}
	return false
}

// Field 返回名为 name 的字段；不存在时返回 nil。
func (o *Object) Field(name string) *Schema {
	if o.Spec.Schema == nil {
		return nil
	}
	return o.Spec.Schema.Properties.Get(name)
}

// SearchFields 返回参与全文检索的字段（第 13.2 节、ADR-103）：声明了 spec.search 时取 search.fields（空表示不检索）；
// 未声明时以标题字段（文本类）与自动编号字段兜底，使用户能按名称、编号找到记录。敏感与加密字段不参与兜底。
func (o *Object) SearchFields() []string {
	if o.Spec.Search != nil {
		return o.Spec.Search.Fields
	}
	var out []string
	ok := func(f *Schema, types ...LogicalType) bool {
		if f == nil || f.IsSensitive() || f.IsEncrypted() {
			return false
		}
		t, known := f.LogicalType()
		return known && slices.Contains(types, t)
	}
	if ok(o.Field(o.Spec.TitleField), TypeText, TypeLongtext, TypeAutonumber, TypeEmail, TypePhone) {
		out = append(out, o.Spec.TitleField)
	}
	if o.Spec.Schema != nil {
		for _, p := range o.Spec.Schema.Properties {
			if p.Name != o.Spec.TitleField && ok(p.Schema, TypeAutonumber) {
				out = append(out, p.Name)
			}
		}
	}
	return out
}

// DeclaresSearch 报告对象是否显式声明了非空的 search.fields（search 工具在 core 层；只有兜底时在 extended 层，ADR-103）。
func (o *Object) DeclaresSearch() bool {
	return o.Spec.Search != nil && len(o.Spec.Search.Fields) > 0
}
