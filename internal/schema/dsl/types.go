package dsl

import "github.com/invopop/jsonschema"

// 本文件定义 KRM 信封与各 kind 的公共部分（第 5.3.1 节）。
// 字段的 json 名即 DSL 中的键名；jsonschema 标签用于生成 dsl/schemas/ 中的 JSON Schema。

// Header 是每个资源的 apiVersion、kind、metadata。
type Header struct {
	APIVersion string   `json:"apiVersion" jsonschema:"required" jsonschema_description:"<api-group>/v1alpha1 或 <api-group>/v1"`
	Kind       Kind     `json:"kind" jsonschema:"required"`
	Metadata   Metadata `json:"metadata" jsonschema:"required"`
}

// Head 返回资源头部。
func (h *Header) Head() *Header { return h }

// Metadata 是资源元数据。id、title、titles、description 是平台扩展字段。
type Metadata struct {
	Name        string            `json:"name" jsonschema:"required" jsonschema_description:"api_name；同一应用、同一 kind 内唯一"`
	ID          string            `json:"id,omitempty" jsonschema_description:"稳定 ID；新建时可省略，保存草稿时由平台生成，此后不可修改"`
	Title       string            `json:"title" jsonschema:"required" jsonschema_description:"默认语言的显示名"`
	Titles      Titles            `json:"titles,omitempty" jsonschema_description:"其他语言的显示名"`
	Description string            `json:"description,omitempty" jsonschema_description:"说明；用于 MCP 工具描述"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty" jsonschema_description:"<api-group>/ 前缀保留给平台"`
}

// Titles 是多语言显示名：BCP 47 语言标记 → 显示名（第 5.3.1 节，ADR-052）。
type Titles map[string]string

// JSONSchemaExtend 要求值为非空字符串。
func (Titles) JSONSchemaExtend(s *jsonschema.Schema) {
	one := uint64(1)
	s.AdditionalProperties = &jsonschema.Schema{Type: "string", MinLength: &one}
}

// Resource 是任一 kind 的类型化资源。
type Resource interface {
	Head() *Header
}

// Risk 是能力风险等级（第 10.1.2 节）。
type Risk string

const (
	RiskLow      Risk = "low"
	RiskMedium   Risk = "medium"
	RiskHigh     Risk = "high"
	RiskCritical Risk = "critical"
)

// RiskRank 返回风险等级的序号（low=1 … critical=4），未知为 0。
func RiskRank(r Risk) int {
	switch r {
	case RiskLow:
		return 1
	case RiskMedium:
		return 2
	case RiskHigh:
		return 3
	case RiskCritical:
		return 4
	}
	return 0
}

// Tier 是能力在渐进式披露中的层级（第 10.9.1 节）。
type Tier string

const (
	TierCore     Tier = "core"
	TierExtended Tier = "extended"
	TierHidden   Tier = "hidden"
)

// newResource 返回 kind 对应的空资源；未知 kind 返回 nil。
func newResource(k Kind) Resource {
	switch k {
	case KindApplication:
		return &Application{}
	case KindObject:
		return &Object{}
	case KindRole:
		return &Role{}
	case KindWorkflow:
		return &Workflow{}
	case KindApproval:
		return &Approval{}
	case KindAction:
		return &Action{}
	case KindScript:
		return &Script{}
	case KindForm:
		return &Form{}
	case KindView:
		return &View{}
	case KindNavigation:
		return &Navigation{}
	case KindPrompt:
		return &Prompt{}
	case KindConnector:
		return &Connector{}
	case KindPosting:
		return &Posting{}
	case KindConversion:
		return &Conversion{}
	case KindInbound:
		return &Inbound{}
	case KindPublicForm:
		return &PublicForm{}
	case KindPrintTemplate:
		return &PrintTemplate{}
	}
	return nil
}
