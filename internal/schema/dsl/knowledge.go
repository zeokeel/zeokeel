package dsl

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 本文件生成 AI 构建助手系统提示词中的 "DSL 规范摘要"（Knowledge.DSLSummary，第 14.3.1 节）：
// 资源类型、逻辑类型、生成的能力、平台事件、运行时默认值由代码中的注册表生成；各 kind 的写法要点为手写的
// assistant_guide.md，由测试保证覆盖各 kind JSON Schema 中的全部枚举取值。

//go:embed assistant_guide.md
var assistantGuide string

// kindPurposes 是各 kind 的一句话作用（第 5.3.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var kindPurposes = map[Kind]string{
	KindApplication:   "应用全局设置与站点外观（branding）",
	KindObject:        "业务对象：字段、关系、校验、计算、汇总、状态机、索引",
	KindRole:          "应用角色与权限（动作、数据范围、字段权限）",
	KindWorkflow:      "自动化流程（Open Workflow 1.1.0 + CloudEvents 触发）",
	KindApproval:      "审批流程定义",
	KindAction:        "自定义动作（按钮 / 能力），由 Workflow 或 Script 执行",
	KindScript:        "JavaScript 脚本（goja），供 Action 或流程运行",
	KindForm:          "表单布局（JSON Forms UI Schema）",
	KindView:          "列表、看板、日历、仪表盘、详情视图",
	KindNavigation:    "应用菜单",
	KindPrompt:        "MCP 提示词模板",
	KindConnector:     "外部 HTTP 接口（流程 call: http）",
	KindPosting:       "过账：单据流转时原子地增减余额类记录（库存、预算）",
	KindConversion:    "单据转换：从一张单据生成另一张（下推），回写已转数量",
	KindInbound:       "入站接口：第三方回调或邮件进来时调用能力或触发流程",
	KindPublicForm:    "公开表单：外部人员无需账号即可提交记录",
	KindPrintTemplate: "打印模板：单据与标签的打印版式",
}

// eventData 是各平台事件的 data 结构（第 5.7.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var eventData = map[string]string{
	"record.created":      "subject `<key>/<对象>`；data `{record, actor}`",
	"record.updated":      "subject `<key>/<对象>`；data `{record, changes, actor}`",
	"record.deleted":      "subject `<key>/<对象>`；data `{record, actor}`",
	"record.restored":     "subject `<key>/<对象>`；data `{record, actor}`",
	"record.transitioned": "subject `<key>/<对象>`；data `{record, transition, from, to, input, actor}`（用 `data: {transition: <流转名>}` 过滤）",
	"approval.requested":  "subject `<key>/<审批名>`；data `{instanceId, record, initiator}`",
	"approval.completed":  "subject `<key>/<审批名>`；data `{instanceId, record, initiator, result: approved|rejected|withdrawn}`",
	"schedule.fired":      "subject `<key>/<流程名>`；data `{scheduledAt}`（定时触发）",
	"inbound.received":    "subject `<key>/<接口名>`；data `{inbound, request, receivedAt}`",
}

// logicalNotes 是逻辑类型的补充说明（JSON 表示）。
// bounded: 只读常量表，初始化后不再写入。
var logicalNotes = map[LogicalType]string{
	TypeDecimal: "十进制字符串", TypeMoney: "十进制字符串，默认 (18,2)", TypePercent: "0–1 的小数", TypeDate: "YYYY-MM-DD",
	TypeDatetime: "RFC 3339", TypeTime: "HH:MM:SS", TypeRichtext: "HTML（服务端清洗）", TypeRef: "记录 ID，需 x-zeokeel-ref",
	TypeMultiref: "记录 ID 数组，需 x-zeokeel-ref", TypeUser: "用户 ID", TypeMultiuser: "用户 ID 数组", TypeDepartment: "部门 ID",
	TypeFile: "文件 ID", TypeMultifile: "文件 ID 数组", TypeAutonumber: "readOnly，需 x-zeokeel-autonumber", TypeEnum: "oneOf 选项值",
	TypeMultienum: "选项值数组", TypeJSON: "JSON 对象",
}

// AssistantSummary 生成 DSL 规范摘要（Markdown）。group 为本部署的 API 组名。
func AssistantSummary(group string) string {
	var b strings.Builder
	rev := naming.ReverseGroup(group)
	fmt.Fprintf(&b, "资源封装：`apiVersion: %s/v1`，`kind` 为下列之一（Application、Navigation 每个应用一个）：\n", group)
	for _, k := range AllKinds {
		n := "多个"
		if k.Singleton() {
			n = "1 个"
		}
		fmt.Fprintf(&b, "- `%s`（%s，id 前缀 `%s_`）：%s\n", k, n, k.IDPrefix(), kindPurposes[k])
	}
	b.WriteString("\n#### 字段逻辑类型（x-zeokeel-type → JSON Schema type/format → CEL 类型 → 默认控件；说明）\n")
	for _, lt := range AllLogicalTypes {
		info := LogicalTypes[lt]
		js := info.JSONType
		if info.Format != "" {
			js += "+" + info.Format
		}
		if info.ItemsUUID {
			js += "(uuid)"
		}
		fmt.Fprintf(&b, "- `%s`：%s → %s → %s", lt, js, info.CELType, info.Widget)
		if n := logicalNotes[lt]; n != "" {
			b.WriteString("；" + n)
		}
		b.WriteString("\n")
	}
	var defs []string
	for v, t := range runtimeDefaults {
		defs = append(defs, fmt.Sprintf("`%s`（%s）", v, t))
	}
	sort.Strings(defs)
	b.WriteString("\n运行时默认值（`default` 中使用；过滤条件中 `$me`、`$my_department`、`$today` 同样可用）：" + strings.Join(defs, "、") + "。\n")

	b.WriteString("\n#### 发布后生成的能力（能力 ID）\n")
	fmt.Fprintf(&b, "- 每个对象：`<app>.<obj>.<动词>`，动词 %s；每个流转 `<app>.<obj>.<流转名>`，每个对象级 Action `<app>.<obj>.<动作名>`。"+
		"`capabilities.disabled` 可去掉除 query、get 外的动词。\n", "`"+strings.Join(naming.GeneratedVerbs, "` `")+"`")
	b.WriteString("- 应用级 Action：`<app>.<动作名>`；另有 approval.*、file.*、job.*、search 等应用能力。\n")
	var reserved []string
	for n := range naming.ReservedDomainNames {
		reserved = append(reserved, n)
	}
	sort.Strings(reserved)
	b.WriteString("- 对象名与应用级 Action 名不得使用领域保留名：" + strings.Join(reserved, " ") + "。字段名不得使用系统列名或以 _ 开头。\n")
	b.WriteString("- Role.permissions[].actions 的固定动作：")
	var acts []string
	for a := range roleBaseActions {
		acts = append(acts, a)
	}
	sort.Strings(acts)
	b.WriteString(strings.Join(acts, " ") + "，另加流转名与对象级动作名。\n")

	b.WriteString("\n#### 平台事件（Workflow `schedule.on` / `listen` 的 type；`<key>` 为应用 key）\n")
	for _, s := range PlatformEventSuffixes {
		fmt.Fprintf(&b, "- `%s.%s`：%s\n", rev, s, eventData[s])
	}
	b.WriteString("记录事件的 `data.record` 是写入后的完整记录（NULL 字段不出现）。\n\n")
	b.WriteString(assistantGuide)
	return b.String()
}
