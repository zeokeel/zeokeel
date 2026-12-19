package dsl

// Features 是当前版本支持的 DSL 功能集合。DSL 的数据结构按完整规格定义；尚未实现的功能在校验中
// 给出 "尚未支持" 错误（CodeUnsupported），而不是静默忽略。
type Features struct {
	Name         string
	Kinds        map[Kind]bool
	LogicalTypes map[LogicalType]bool
	// Unsupported 列出尚未支持的键或取值，键见 Feature* 常量，值为计划支持的里程碑。
	Unsupported map[string]string
}

// 功能键。
const (
	FeatureAppWebhooks      = "Application.spec.webhooks"
	FeatureAppBI            = "Application.spec.bi"
	FeatureStateMachine     = "Object.spec.stateMachine"
	FeatureSearch           = "Object.spec.search"
	FeatureObjectBI         = "Object.spec.bi"
	FeatureFormula          = "x-zeokeel-formula"
	FeatureRollup           = "x-zeokeel-rollup"
	FeatureAutonumber       = "x-zeokeel-autonumber"
	FeatureValidations      = "x-zeokeel-validations"
	FeatureFile             = "x-zeokeel-file"
	FeatureSensitive        = "x-zeokeel-sensitive"
	FeatureEncrypted        = "x-zeokeel-encrypted"
	FeatureCrossAppRef      = "x-zeokeel-ref.app"
	FeatureRoleWhen         = "Role.spec.permissions[].when"
	FeatureRoleFields       = "Role.spec.permissions[].fields"
	FeatureRoleRowFilter    = "Role.spec.permissions[].rows[].filter"
	FeatureRoleScopePrefix  = "Role.spec.permissions[].rows[].scope="
	FeatureRoleAppActions   = "Role.spec.appActions"
	FeatureTransitionAction = "Role.spec.permissions[].actions=<流转或动作>"
	FeatureViewTypePrefix   = "View.spec.type="
	FeatureApprovalTimeout  = "Approval.spec.timeout"
	FeatureWorkflowHTTP     = "Workflow: call: http"
	FeatureWorkflowScript   = "Workflow: run: script"
	FeatureWorkflowSubflow  = "Workflow: run: workflow"
	FeatureWorkflowFork     = "Workflow: fork"
	FeatureWorkflowMCP      = "Workflow: call: mcp"
	FeatureExternal         = "Object: external 注解"
	// 单据引擎（ADR-060～066）。
	FeatureComposition     = "Object.spec.relations[].composition"
	FeatureCrossObjectExpr = "CEL: ref / parent / children"
	FeatureConstraints     = "Object.spec.constraints"
	FeatureLookup          = "x-zeokeel-lookup"
	FeaturePosting         = "kind: Posting"
	FeatureConversion      = "kind: Conversion"
	// 组织与授权（ADR-071、077）。
	FeatureRoleScopedByDept = "Role.spec.scopedByDepartment"
	// 组织内多公司（ADR-095）。
	FeatureObjectCompany = "Object.spec.company"
	FeatureApprovalOrg   = "Approval: 组织审批人、并行、抄送、审批人填写字段、退回与委托"
)

// documentFeatures 是单据引擎的功能键（ADR-060～066），在第 18 章 M5 及完整规格中支持。
// bounded: 只读常量表，初始化后不再写入。
var documentFeatures = map[string]string{
	FeatureComposition:     "M5",
	FeatureCrossObjectExpr: "M5",
	FeatureConstraints:     "M5",
	FeatureLookup:          "M5",
	FeaturePosting:         "M5",
	FeatureConversion:      "M5",
}

// orgFeatures 是按部门授予的角色与 departmentField 数据范围（ADR-071、077），在第 18 章 M5 及完整规格中支持。
// bounded: 只读常量表，初始化后不再写入。
var orgFeatures = map[string]string{
	FeatureRoleScopedByDept:                    "M5",
	FeatureRoleScopePrefix + "departmentField": "M5",
	FeatureApprovalOrg:                         "M5",
	FeatureObjectCompany:                       "M5",
	FeatureRoleScopePrefix + "company":         "M5",
}

// FeatureKeys 列出全部功能键（含带前缀的取值键）。
var FeatureKeys = []string{FeatureAppWebhooks, FeatureAppBI, FeatureStateMachine, FeatureSearch, FeatureObjectBI, FeatureFormula,
	FeatureRollup, FeatureAutonumber, FeatureValidations, FeatureFile, FeatureSensitive, FeatureEncrypted, FeatureCrossAppRef, FeatureRoleWhen,
	FeatureRoleFields, FeatureRoleRowFilter, FeatureRoleScopePrefix + "subordinates", FeatureRoleScopePrefix + "department",
	FeatureRoleScopePrefix + "created_by_me", FeatureRoleScopePrefix + "field", FeatureRoleAppActions, FeatureTransitionAction,
	FeatureViewTypePrefix + "kanban", FeatureViewTypePrefix + "calendar", FeatureViewTypePrefix + "dashboard",
	FeatureApprovalTimeout, FeatureWorkflowHTTP, FeatureWorkflowScript, FeatureWorkflowSubflow, FeatureWorkflowFork,
	FeatureWorkflowMCP, FeatureExternal, FeatureComposition, FeatureCrossObjectExpr, FeatureConstraints, FeatureLookup,
	FeaturePosting, FeatureConversion, FeatureRoleScopedByDept, FeatureRoleScopePrefix + "departmentField", FeatureApprovalOrg,
	FeatureObjectCompany, FeatureRoleScopePrefix + "company"}

func boolSet[T comparable](xs ...T) map[T]bool {
	m := make(map[T]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// FeaturesAll 是完整规格的功能集合。
var FeaturesAll = &Features{
	Name:         "all",
	Kinds:        boolSet(AllKinds...),
	LogicalTypes: boolSet(AllLogicalTypes...),
	Unsupported:  map[string]string{},
}

// m4Features 是第 18 章 M4 才支持的功能（P1：Webhook、BI、全文检索、跨应用引用、仪表盘、审批超时、
// 流程中的 call: http / run: script / run: workflow / fork）。
// bounded: 只读常量表，初始化后不再写入。
var m4Features = map[string]string{
	FeatureAppWebhooks:                  "M4",
	FeatureAppBI:                        "M4",
	FeatureSearch:                       "M4",
	FeatureObjectBI:                     "M4",
	FeatureCrossAppRef:                  "M4",
	FeatureViewTypePrefix + "dashboard": "M4",
	FeatureApprovalTimeout:              "M4",
	FeatureWorkflowHTTP:                 "M4",
	FeatureWorkflowScript:               "M4",
	FeatureWorkflowSubflow:              "M4",
	FeatureWorkflowFork:                 "M4",
}

// m3Features 是第 18 章 M3 才支持的功能（汇总、敏感字段、应用级动作权限、看板与日历视图）。
// bounded: 只读常量表，初始化后不再写入。
var m3Features = map[string]string{
	FeatureRollup:                      "M3",
	FeatureSensitive:                   "M3",
	FeatureRoleAppActions:              "M3",
	FeatureViewTypePrefix + "kanban":   "M3",
	FeatureViewTypePrefix + "calendar": "M3",
}

// m5Features 是第 18 章 M5 才支持的、影响 DSL 的功能：敏感字段加密与盲索引（第 5.5.10 节）、
// 已有数据库接入（外部对象，第 10.9.6 节）、流程 call: mcp（第 10.14 节）。
// bounded: 只读常量表，初始化后不再写入。
var m5Features = map[string]string{
	FeatureEncrypted:   "M5",
	FeatureExternal:    "M5",
	FeatureWorkflowMCP: "M5",
}

func merge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// FeaturesM2 是里程碑 M2 的功能集合（第 18 章 M2 "DSL" 行）：全部逻辑类型（汇总、敏感字段除外）、
// x-zeokeel-validations、stateMachine、Form、View（table / detail）、Navigation；Role 的全部数据范围、字段权限、when。
var FeaturesM2 = &Features{
	Name:         "M2",
	Kinds:        boolSet(KindApplication, KindObject, KindRole, KindForm, KindView, KindNavigation),
	LogicalTypes: boolSet(AllLogicalTypes...),
	Unsupported:  merge(m3Features, m4Features, m5Features, documentFeatures, orgFeatures),
}

// FeaturesM3 是里程碑 M3 的功能集合（第 18 章 M3 "DSL" 行）：另加 Workflow、Approval、Action、Script、
// rollup、View（kanban / calendar）。Prompt、Connector 与 P1 功能在 M4。
var FeaturesM3 = &Features{
	Name: "M3",
	Kinds: boolSet(KindApplication, KindObject, KindRole, KindForm, KindView, KindNavigation, KindWorkflow, KindApproval,
		KindAction, KindScript),
	LogicalTypes: boolSet(AllLogicalTypes...),
	Unsupported:  merge(m4Features, m5Features, documentFeatures, orgFeatures),
}

// FeaturesM4 是里程碑 M4 的功能集合：全部 kind 与类型（Prompt、Connector、Webhook、BI、全文检索、跨应用引用、仪表盘、
// 审批超时、流程的 P1 任务类型），M5 的功能除外。
var FeaturesM4 = &Features{
	Name:         "M4",
	Kinds:        boolSet(AllKinds...),
	LogicalTypes: boolSet(AllLogicalTypes...),
	Unsupported:  merge(m5Features, documentFeatures, orgFeatures),
}

// FeaturesM5 是里程碑 M5 的功能集合：完整规格（另加敏感字段加密与盲索引）。
var FeaturesM5 = &Features{
	Name:         "M5",
	Kinds:        boolSet(AllKinds...),
	LogicalTypes: boolSet(AllLogicalTypes...),
	Unsupported:  map[string]string{},
}

// FeaturesM1 是里程碑 M1 的功能集合（第 18 章 M1 "DSL" 行）：Application、Object（文本、数字、小数、
// 金额、日期、布尔、枚举、关联、人员）与 Role（rows: all / owner）。
var FeaturesM1 = &Features{
	Name:  "M1",
	Kinds: boolSet(KindApplication, KindObject, KindRole),
	LogicalTypes: boolSet(TypeText, TypeInteger, TypeDecimal, TypeMoney, TypeDate, TypeBoolean, TypeEnum,
		TypeRef, TypeUser),
	Unsupported: map[string]string{
		FeatureAppWebhooks:                         "P1",
		FeatureAppBI:                               "P1",
		FeatureStateMachine:                        "M2",
		FeatureSearch:                              "P1",
		FeatureObjectBI:                            "P1",
		FeatureFormula:                             "M2",
		FeatureRollup:                              "M3",
		FeatureAutonumber:                          "M2",
		FeatureValidations:                         "M2",
		FeatureFile:                                "M2",
		FeatureSensitive:                           "M3",
		FeatureEncrypted:                           "M5",
		FeatureCrossAppRef:                         "P1",
		FeatureRoleWhen:                            "M2",
		FeatureRoleFields:                          "M2",
		FeatureRoleRowFilter:                       "M2",
		FeatureRoleScopePrefix + "subordinates":    "M2",
		FeatureRoleScopePrefix + "department":      "M2",
		FeatureRoleScopePrefix + "created_by_me":   "M2",
		FeatureRoleScopePrefix + "field":           "M2",
		FeatureRoleAppActions:                      "M3",
		FeatureTransitionAction:                    "M2",
		FeatureViewTypePrefix + "kanban":           "M3",
		FeatureViewTypePrefix + "calendar":         "M3",
		FeatureViewTypePrefix + "dashboard":        "M4",
		FeatureApprovalTimeout:                     "M4",
		FeatureWorkflowHTTP:                        "M4",
		FeatureWorkflowScript:                      "M4",
		FeatureWorkflowSubflow:                     "M4",
		FeatureWorkflowFork:                        "M4",
		FeatureWorkflowMCP:                         "M5",
		FeatureExternal:                            "M5",
		FeatureComposition:                         "M5",
		FeatureCrossObjectExpr:                     "M5",
		FeatureConstraints:                         "M5",
		FeatureLookup:                              "M5",
		FeaturePosting:                             "M5",
		FeatureConversion:                          "M5",
		FeatureRoleScopedByDept:                    "M5",
		FeatureRoleScopePrefix + "departmentField": "M5",
		FeatureApprovalOrg:                         "M5",
		FeatureObjectCompany:                       "M5",
		FeatureRoleScopePrefix + "company":         "M5",
	},
}

// unsupported 返回功能 key 尚未支持时的里程碑说明；支持时返回 ""。
func (f *Features) unsupported(key string) string {
	return f.Unsupported[key]
}
