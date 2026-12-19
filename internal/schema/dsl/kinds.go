package dsl

import (
	"github.com/zeokeel/zeokeel/internal/brand"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// Kind 是 DSL 资源类型（第 5.3.2 节）。
type Kind string

const (
	KindApplication Kind = "Application"
	KindObject      Kind = "Object"
	KindRole        Kind = "Role"
	KindWorkflow    Kind = "Workflow"
	KindApproval    Kind = "Approval"
	KindAction      Kind = "Action"
	KindScript      Kind = "Script"
	KindForm        Kind = "Form"
	KindView        Kind = "View"
	KindNavigation  Kind = "Navigation"
	KindPrompt      Kind = "Prompt"
	KindConnector   Kind = "Connector"
	KindPosting     Kind = "Posting"
	KindConversion  Kind = "Conversion"
	// 集成与输出（ADR-081、086、087）。
	KindInbound       Kind = "Inbound"
	KindPublicForm    Kind = "PublicForm"
	KindPrintTemplate Kind = "PrintTemplate"
)

// AllKinds 按第 5.3.2 节的顺序列出全部 kind。
var AllKinds = []Kind{KindApplication, KindObject, KindRole, KindWorkflow, KindApproval, KindAction,
	KindScript, KindForm, KindView, KindNavigation, KindPrompt, KindConnector,
	KindPosting, KindConversion, KindInbound, KindPublicForm, KindPrintTemplate}

// IDPrefix 返回该 kind 资源 metadata.id 的稳定 ID 前缀。
func (k Kind) IDPrefix() string {
	return kindPrefix[k]
}

// Known 报告 k 是否为已定义的 kind。
func (k Kind) Known() bool {
	_, ok := kindPrefix[k]
	return ok
}

// Singleton 报告每个应用是否只能有一个该 kind 的资源（Application、Navigation）。
func (k Kind) Singleton() bool { return k == KindApplication || k == KindNavigation }

// bounded: 只读常量表，初始化后不再写入。
var kindPrefix = map[Kind]string{
	KindApplication:   naming.PrefixApp,
	KindObject:        naming.PrefixObject,
	KindRole:          naming.PrefixRole,
	KindWorkflow:      naming.PrefixWorkflow,
	KindApproval:      naming.PrefixApproval,
	KindAction:        naming.PrefixAction,
	KindScript:        naming.PrefixScript,
	KindForm:          naming.PrefixForm,
	KindView:          naming.PrefixView,
	KindNavigation:    naming.PrefixNavigation,
	KindPrompt:        naming.PrefixPrompt,
	KindConnector:     naming.PrefixConnector,
	KindPosting:       naming.PrefixPosting,
	KindConversion:    naming.PrefixConversion,
	KindInbound:       naming.PrefixInbound,
	KindPublicForm:    naming.PrefixPublicForm,
	KindPrintTemplate: naming.PrefixPrintTemplate,
}

// DSL 版本（第 5.2.3 节）。
const (
	VersionV1Alpha1 = "v1alpha1"
	VersionV1       = "v1"
)

// SupportedVersions 是当前支持的 DSL 版本。两者结构相同，v1alpha1 不承诺兼容。
var SupportedVersions = []string{VersionV1Alpha1, VersionV1}

// ExampleAPIGroup 是提交到仓库的 JSON Schema、内置模板与示例使用的组名：即品牌固定的 API 组名（ADR-456）。
var ExampleAPIGroup = brand.APIGroup
