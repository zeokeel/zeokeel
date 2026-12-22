package workflow

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/workflow/script"
)

// 本文件为 AI 构建助手的系统提示词生成 Workflow 任务类型与 Script 运行时说明（第 5.7.1 节、第 11.4 节、第 14.3.1 节）。
// 每个示例都由测试交给 CompileWorkflow 编译，保证说明与执行器实现一致。

// TaskDoc 是一种流程任务类型的说明。
type TaskDoc struct {
	Type    string // 任务类型，如 "call: zeokeel"
	Params  string // 参数说明
	Example string // 最小示例：do 列表中的一项（YAML）
}

// TaskDocs 列出执行器支持的全部任务类型（compile.go 中 walk 的各分支）。
var TaskDocs = []TaskDoc{
	{"call: zeokeel", "调用平台能力：`with.capability` 为能力 ID，`with.args` 为参数（值可含 ${ }）。保存时规范化为 `call: zeokeel:1.0.0@default`。" +
		"被调用能力必须是 query 或幂等（Idempotent）的 mutation / job；需要人工确认的能力在流程中返回 confirmation_unavailable；Confirm = approval 的能力返回 pending_approval。" +
		"参数必须符合能力的 inputSchema：保存时按定义检查字面量（类型、范围、枚举、未知参数、必填），整值是 ${ } 的参数运行时检查（ADR-505）。" +
		"查询能力的 limit 最大 200；需要更多时分页：args 带 `cursor: '${ has(context.cursor) ? context.cursor : null }'`，export 记下 `output.hasMore ? output.nextCursor : null` 与 `output.hasMore`，处理完后用 switch 在 hasMore 时 then 回查询步骤",
		"- notify:\n    call: zeokeel\n    with:\n      capability: platform.notification.send\n      args: {toRole: crm/finance, title: '${ \"赢单：\" + input.name }'}"},
	{"set", "设置任务输出（对象，值可含 ${ }）",
		"- init:\n    set: {total: '${ input.qty * 2 }', status: new}"},
	{"switch", "分支：`[{<分支名>: {when: ${ 布尔 }, then: <任务名>|continue|exit|end}}]`，无 when 的分支为默认",
		"- route:\n    switch:\n      - big: {when: '${ input.amount > 10000.0 }', then: end}\n      - other: {then: continue}"},
	{"do", "顺序执行子任务列表", "- steps:\n    do:\n      - a: {set: {x: 1}}"},
	{"for", "循环：`for: {each: <变量名>, in: ${ 列表 }, at?: <下标名>}` + `do`；循环变量为 `task.<each>`；最多 1000 次迭代；不支持 while",
		"- eachLine:\n    for: {each: line, in: '${ input.lines }'}\n    do:\n      - add: {set: {name: '${ task.line.name }'}}"},
	{"try", "捕获错误：`try: [任务]`，`catch: {as?: <名>, do?: [任务], retry?: {delay, backoff, limit: {attempt: {count}}}}`；错误为 `task.<as>`（默认 task.error）",
		"- safe:\n    try:\n      - c: {set: {x: 1}}\n    catch:\n      retry: {delay: {seconds: 10}, limit: {attempt: {count: 3}}}"},
	{"raise", "抛出错误：`raise.error: {type: <URI>, status, title, detail?}`",
		"- fail:\n    raise:\n      error: {type: 'https://example.com/errors/invalid', status: 422, title: 金额无效}"},
	{"wait", "持久化等待：`wait: {days|hours|minutes|seconds: n}`（不能出现在被 Action 同步调用的流程中）",
		"- pause:\n    wait: {hours: 24}"},
	{"emit", "发出 CloudEvents 事件到平台事件总线：`emit.event.with: {type, subject?, data}`",
		"- tell:\n    emit:\n      event:\n        with: {type: com.example.custom, subject: crm/order, data: {id: '${ input.id }'}}"},
	{"listen", "等待事件（如审批完成）：`listen.to.one|any: {with: {type, subject?, data?}}`；只支持相等 / 子集匹配；可设 timeout",
		"- waitApproval:\n    listen:\n      to:\n        one:\n          with: {type: com.zeokeel.approval.completed, subject: crm/big_deal_approval}"},
	{"call: http", "调用 Connector 中声明的外部 HTTP 接口：`with: {method, endpoint: <URL 或 ${ }>, query?, headers?, body?, output?: content|response|raw}`；" +
		"URL 必须落在某个 Connector 的 baseUrl 与 allowedPaths 内，认证由 Connector 提供（不能写 authentication）",
		"- getOrder:\n    call: http\n    with: {method: get, endpoint: '${ \"https://erp.example.com/api/orders/\" + string(input.id) }'}"},
	{"run: script", "运行 Script 资源：`run.script: {language: javascript, source: {endpoint: script:<Script 名>}, arguments?: {…}}`（不能内联 code）；返回值为任务输出",
		"- price:\n    run:\n      script:\n        language: javascript\n        source: {endpoint: 'script:pricing'}\n        arguments: {amount: '${ input.amount }'}"},
	{"run: workflow", "运行子流程：`run.workflow: {namespace: <应用 key>, name: <document.name>, version, input?}`",
		"- sub:\n    run:\n      workflow: {namespace: crm, name: child-flow, version: '1.0.0', input: {v: '${ input.v }'}}"},
	{"fork", "并行分支：`fork: {branches: [任务], compete?: bool}`",
		"- par:\n    fork:\n      branches:\n        - a: {set: {x: 1}}\n        - b: {set: {y: 2}}"},
	{"call: mcp", "调用已登记的外部 MCP 服务：`with: {method: tools/call|tools/list, parameters?: {name, arguments}, transport: {http: {endpoint}}}`；" +
		"不允许 headers；run-as: system 的流程不能使用",
		"- tool:\n    call: mcp\n    with:\n      method: tools/call\n      parameters: {name: search, arguments: {q: '${ input.q }'}}\n      transport: {http: {endpoint: 'https://mcp.example.com/mcp'}}"},
}

// UnsupportedTasks 是执行器拒绝的写法（校验报错），示例由测试确认确实被拒绝。
var UnsupportedTasks = []TaskDoc{
	{Type: "call: grpc / openapi / asyncapi / a2a", Example: "- g: {call: grpc, with: {}}"},
	{Type: "run: container / shell", Example: "- r: {run: {shell: {command: ls}}}"},
	{Type: "listen 的 all / until 消费策略", Example: "- l: {listen: {to: {all: [{with: {type: a}}, {with: {type: b}}]}}}"},
	{Type: "for.while", Example: "- f: {for: {each: x, in: '${ input.l }'}, while: '${ true }', do: [{s: {set: {a: 1}}}]}"},
}

// KnowledgeText 生成 Workflow 与 Script 的说明（Markdown）。
func KnowledgeText() string {
	var b strings.Builder
	b.WriteString("Workflow 的 spec 是 Open Workflow 1.1.0 文档：`document: {dsl: '1.1.0', namespace: <应用 key>, name: <metadata.name 的 _ 换成 ->, version: '1.0.0'}`、" +
		"`evaluate: {language: cel}`（必须）、`do: [ {<任务名>: <任务>} ]`。表达式写在 `${ … }` 中（CEL，变量见 CEL 函数库）；" +
		"if、switch.when、for.in、catch.when 必须写成 `${ … }`。每个任务可带 `if`、`input.from`、`output.as`、`export.as`（写入 context）。\n")
	b.WriteString("- 触发：`schedule.on: {one|any: {with: {type: <事件类型>, subject: <应用 key>/<对象或审批名>, data?: {…}}}}`（事件触发）；" +
		"`schedule.cron: '分 时 日 月 周'`（恰好 5 个字段，应用时区）；或被 Action（`run.workflow`）/ 其他流程（run: workflow）调用。\n")
	b.WriteString("- 运行身份 `metadata.annotations[\"<api-group>/run-as\"]`：system（默认；只能调用本应用能力与 platform.notification.send，不能用 call: mcp）" +
		"或 initiator（按触发者权限，可调用其他应用）。被 Action 调用时以调用者身份同步执行：不能含 wait、listen、call: http，10 秒超时。\n")
	fmt.Fprintf(&b, "- 限制：每个流程 ≤ %d 个任务；for ≤ %d 次迭代；context ≤ %d KB；事件链深度 ≤ 5。\n", MaxTasks, MaxForItems, MaxContextBytes>>10)
	b.WriteString("\n任务类型（示例为 do 列表中的一项）：\n")
	for _, d := range TaskDocs {
		fmt.Fprintf(&b, "- **%s**：%s\n```yaml\n%s\n```\n", d.Type, d.Params, d.Example)
	}
	b.WriteString("\n不支持（校验报错）：")
	for i, u := range UnsupportedTasks {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(u.Type)
	}
	b.WriteString("。\n\n### Script 与 ctx\n")
	b.WriteString(script.KnowledgeText())
	return b.String()
}
