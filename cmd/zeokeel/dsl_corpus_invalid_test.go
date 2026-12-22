package main

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// invalidCase 是负向用例：对正向用例 kitchen.yaml 做一处替换，检查器必须拒绝，并在 path（JSON Pointer 前缀，
// 空为不限）给出含 msg 的错误（ADR-508）。按类别组织：语法、结构、命名、类型、引用、逻辑矛盾、表达式、流程、权限。
type invalidCase struct {
	name, old, new string
	kind           dsl.Kind
	path, msg      string
}

var invalidCorpus = []invalidCase{
	// —— 语法与结构 ——
	{"YAML 语法错误", "  titleField: product\n", "  titleField: [product\n", "", "", ""},
	{"重复的键", "      product: {type: string, title: 产品}\n", "      product: {type: string, title: 产品}\n      product: {type: string, title: 产品2}\n", "", "", "重复"},
	{"未知类别", "kind: Prompt\n", "kind: Promptx\n", "", "/kind", ""},
	{"同类资源重名", "metadata: {name: pricing, title: 报价}", "metadata: {name: lookup, title: 报价}", dsl.KindScript, "/metadata/name", "lookup"},
	{"未知顶层键", "metadata: {name: erp, title: ERP}\nspec:\n", "metadata: {name: erp, title: ERP}\nextra: 1\nspec:\n", dsl.KindConnector, "", ""},
	// —— 命名 ——
	{"对象名不合法", "metadata: {name: line, title: 明细}", "metadata: {name: Line-1, title: 明细}", dsl.KindObject, "/metadata/name", ""},
	{"字段名用系统列", "      product: {type: string, title: 产品}\n", "      created_at: {type: string, title: 产品}\n", dsl.KindObject, "/spec/schema/properties/created_at", ""},
	// —— 字段类型 ——
	{"缺少 title", "      product: {type: string, title: 产品}\n", "      product: {type: string}\n", dsl.KindObject, "/spec/schema/properties/product", "title"},
	{"未知逻辑类型", "x-zeokeel-type: money}\n", "x-zeokeel-type: dollars}\n", dsl.KindObject, "/spec/schema/properties/subtotal", "dollars"},
	{"小数位大于精度", "x-zeokeel-precision: 18, x-zeokeel-scale: 2", "x-zeokeel-precision: 2, x-zeokeel-scale: 5", dsl.KindObject, "/spec/schema/properties/amount/x-zeokeel-scale", "精度"},
	{"字符串关键字用在数值上", "quantity: {type: integer, title: 数量, minimum: 0", "quantity: {type: integer, title: 数量, maxLength: 3, minimum: 0", dsl.KindObject, "/spec/schema/properties/quantity/maxLength", "字符串"},
	{"默认值不满足约束", "minimum: 0, default: 1,", "minimum: 0, default: -5,", dsl.KindObject, "/spec/schema/properties/quantity", ""},
	{"默认值类型错误", "minimum: 0, default: 1,", "minimum: 0, default: abc,", dsl.KindObject, "/spec/schema/properties/quantity", ""},
	{"枚举重复", "enum: [lead, won, lost]", "enum: [lead, won, won, lost]", dsl.KindObject, "/spec/schema/properties/stage", ""},
	// —— 逻辑矛盾（字段约束） ——
	{"minLength 大于 maxLength", "name: {type: string, title: 客户名称, maxLength: 200", "name: {type: string, title: 客户名称, minLength: 300, maxLength: 200", dsl.KindObject, "/spec/schema/properties/name/minLength", "maxLength"},
	{"minimum 大于 maximum", "quantity: {type: integer, title: 数量, minimum: 0", "quantity: {type: integer, title: 数量, minimum: 10, maximum: 1", dsl.KindObject, "/spec/schema/properties/quantity/minimum", "maximum"},
	{"开区间为空", "rate: {type: number, title: 比率,", "rate: {type: number, title: 比率, exclusiveMinimum: 1, exclusiveMaximum: 1,", dsl.KindObject, "/spec/schema/properties/rate", "没有值"},
	{"区间内没有倍数", "quantity: {type: integer, title: 数量, minimum: 0", "quantity: {type: integer, title: 数量, minimum: 1, maximum: 4, multipleOf: 5", dsl.KindObject, "/spec/schema/properties/quantity/multipleOf", "倍数"},
	{"长度超过平台上限", "maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402", "minLength: 1099511627776, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402", dsl.KindObject, "/spec/schema/properties/name/minLength", "上限"},
	// —— 引用 ——
	{"引用不存在的对象", "x-zeokeel-ref: {object: customer, onDelete: restrict}", "x-zeokeel-ref: {object: client, onDelete: restrict}", dsl.KindObject, "/spec/schema/properties/customer", "client"},
	{"titleField 不存在", "  titleField: product\n", "  titleField: nope\n", dsl.KindObject, "/spec/titleField", "nope"},
	{"索引字段不存在", "fields: [customer, stage]", "fields: [customer, phase]", dsl.KindObject, "/spec/indexes/0/fields/1", "phase"},
	{"明细关系字段不存在", "lines: {object: line, field: opportunity, title: 明细}", "lines: {object: line, field: opp, title: 明细}", dsl.KindObject, "/spec/relations/lines", "opp"},
	{"审批不存在", "approval: {name: big_deal}", "approval: {name: huge_deal}", dsl.KindObject, "/spec/stateMachine/transitions/0/approval", "huge_deal"},
	{"流转角色不存在", "        roles: [sales]\n", "        roles: [boss]\n", dsl.KindObject, "/spec/stateMachine/transitions/0/roles/0", "boss"},
	{"角色权限对象不存在", "    - objects: [customer, opportunity]", "    - objects: [customer, deal]", dsl.KindRole, "/spec/permissions/0/objects/1", "deal"},
	{"动作脚本不存在", "run: {script: pricing}", "run: {script: quote}", dsl.KindAction, "/spec/run/script", "quote"},
	{"动作流程不存在", "run: {workflow: sync_flow}", "run: {workflow: sync}", dsl.KindAction, "/spec/run/workflow", "sync"},
	{"表单字段不存在", "scope: \"#/properties/name\"}", "scope: \"#/properties/title\"}", dsl.KindForm, "/spec/uischema/elements/0/scope", "title"},
	{"视图过滤字段不存在", "{field: customer.level, op: eq", "{field: customer.grade, op: eq", dsl.KindView, "/spec/filter/and/1/field", "grade"},
	{"导航视图不存在", "children: [{view: pipeline}", "children: [{view: board}", dsl.KindNavigation, "/spec/items/0/children/0/view", "board"},
	{"流程调用的本应用能力不存在", "capability: crm.customer.query\n          args: {limit: 50}", "capability: crm.client.query\n          args: {limit: 50}", dsl.KindWorkflow, "/spec/do/0/find/with/capability", "crm.client.query"},
	// —— 状态机逻辑 ——
	{"初始状态不在枚举中", "    initial: lead\n", "    initial: draft\n", dsl.KindObject, "/spec/stateMachine/initial", "draft"},
	{"流转目标不在枚举中", "        to: won\n", "        to: closed\n", dsl.KindObject, "/spec/stateMachine/transitions/0/to", "closed"},
	{"流转来源不在枚举中", "        from: [lead]\n", "        from: [open]\n", dsl.KindObject, "/spec/stateMachine/transitions/0/from/0", "open"},
	{"流转重名", "      - name: lose\n", "      - name: win\n", dsl.KindObject, "/spec/stateMachine/transitions/1/name", "win"},
	{"流转必填字段不存在", "requiredFields: [close_date]", "requiredFields: [close_day]", dsl.KindObject, "/spec/stateMachine/transitions/0/requiredFields/0", "close_day"},
	// —— 流程 ——
	{"不支持的调用", "        call: zeokeel\n        with:\n          capability: crm.customer.query", "        call: read\n        with:\n          capability: crm.customer.query", dsl.KindWorkflow, "/spec/do/0/find/call", "不支持的调用"},
	{"缺少 with.capability", "          capability: crm.customer.query\n          args: {limit: 50}", "          args: {limit: 50}", dsl.KindWorkflow, "/spec/do/0/find/with/capability", "capability"},
	{"流程参数不符合能力定义", "          args: {limit: 50}", "          args: {limit: 5000}", dsl.KindWorkflow, "/spec/do/0/find/with/args/limit", ""},
	{"流程参数未知", "          args: {limit: 50}", "          args: {limit: 50, top: 3}", dsl.KindWorkflow, "/spec/do/0/find/with/args", "top"},
	{"缺少事件过滤器", "      one:\n        with: {type: com.zeokeel.record.created, subject: crm/opportunity}\n", "      {}\n", dsl.KindWorkflow, "/spec/schedule/on", "事件过滤器"},
	{"事件过滤用表达式", "subject: crm/opportunity}", "subject: '${ \"crm/\" + \"x\" }'}", dsl.KindWorkflow, "/spec/schedule/on/one/with/subject", "表达式"},
	{"cron 不是 5 段", "schedule: {cron: '0 2 * * *'}", "schedule: {cron: '0 0 2 * * *'}", dsl.KindWorkflow, "/spec/schedule/cron", "5"},
	{"非事件流程引用 event", "when: ${ now.getHours() > 100 }", "when: ${ event.data.x > 1 }", dsl.KindWorkflow, "", "event"},
	{"条件结果不是 bool", "when: ${ now.getHours() > 100 }", "when: ${ now.getHours() }", dsl.KindWorkflow, "", "bool"},
	{"CEL 语法错误", "when: ${ now.getHours() > 100 }", "when: ${ now.getHours( > 100 }", dsl.KindWorkflow, "", ""},
	{"for 变量用保留名", "for: {each: c, at: i,", "for: {each: input, at: i,", dsl.KindWorkflow, "/spec/do/1/each/for/each", "保留名"},
	{"then 跳到不存在的任务", "              then: end\n", "              then: nowhere\n", dsl.KindWorkflow, "", "nowhere"},
	{"system 流程调用其他应用", "capability: crm.customer.query\n          args: {limit: 50}", "capability: hr.employee.query\n          args: {limit: 50}", dsl.KindWorkflow, "/spec/do/0/find/with/capability", "run-as"},
	{"同步动作的流程含等待", "        set: {a: 1}\n", "        wait: {seconds: 1}\n", dsl.KindAction, "/spec/run/workflow", "wait"},
	{"document.name 不匹配", "name: sync-flow, version", "name: sync-flows, version", dsl.KindWorkflow, "/spec/document/name", "sync-flow"},
	// —— 脚本与连接器 ——
	{"脚本语法错误", "source: \"function main(ctx, input) { return {}; }\"", "source: \"function main(ctx, input) { return {; }\"", dsl.KindScript, "", "语法"},
	{"连接器地址不是 http(s)", "baseUrl: https://erp.example.com/api", "baseUrl: ftp://erp.example.com/api", dsl.KindConnector, "/spec/baseUrl", ""},
	{"连接器缺少密钥引用", "auth: {type: bearer, secretRef: erp_token}", "auth: {type: bearer}", dsl.KindConnector, "/spec/auth", "secretRef"},
	// —— 逻辑矛盾（跨资源） ——
	{"公式引用自己", "rate: {type: number, title: 比率,", "rate: {type: number, title: 比率, readOnly: true, x-zeokeel-formula: 'self.rate * 2.0',", dsl.KindObject, "/spec/schema/properties/rate", "rate"},
	{"默认值不在枚举中", "enum: [lead, won, lost], x-zeokeel-id", "enum: [lead, won, lost], default: closed, x-zeokeel-id", dsl.KindObject, "/spec/schema/properties/stage", ""},
	{"索引中字段重复", "fields: [customer, stage]", "fields: [customer, customer]", dsl.KindObject, "/spec/indexes/0/fields", "customer"},
	{"两个 Application", "kind: Prompt\nmetadata: {name: weekly, title: 周报}\nspec:\n  arguments: [{name: week, description: 第几周, required: true}]\n  messages: [{role: user, text: 写本周销售周报}]", "kind: Application\nmetadata: {name: crm2, title: 二}\nspec: {timezone: Asia/Shanghai}", "", "", "Application"},
	{"状态机字段不是枚举", "    field: stage\n", "    field: name\n", dsl.KindObject, "/spec/stateMachine/field", ""},
	{"流转必填字段是只读字段", "requiredFields: [close_date]", "requiredFields: [updated_at]", dsl.KindObject, "/spec/stateMachine/transitions/0/requiredFields/0", "updated_at"},
	{"明细关系指向非引用字段", "lines: {object: line, field: opportunity, title: 明细}", "lines: {object: line, field: product, title: 明细}", dsl.KindObject, "/spec/relations/lines", "product"},
	{"看板分组不是枚举", "groupBy: stage", "groupBy: name", dsl.KindView, "/spec/kanban/groupBy", ""},
	{"表单绑定的对象不存在", "kind: Form\nmetadata: {name: opp_form, title: 表单}\nspec:\n  object: opportunity", "kind: Form\nmetadata: {name: opp_form, title: 表单}\nspec:\n  object: deal", dsl.KindForm, "/spec/object", "deal"},
	// —— 事件、过滤值与脚本调用（ADR-509） ——
	{"事件类型拼错", "with: {type: com.zeokeel.record.created, subject: crm/opportunity}", "with: {type: com.zeokeel.record.create, subject: crm/opportunity}", dsl.KindWorkflow, "/spec/schedule/on/one/with/type", "record.created"},
	{"事件主体对象不存在", "with: {type: com.zeokeel.record.created, subject: crm/opportunity}", "with: {type: com.zeokeel.record.created, subject: crm/deal}", dsl.KindWorkflow, "/spec/schedule/on/one/with/subject", "deal"},
	{"事件 data 键不存在", "with: {type: com.zeokeel.record.created, subject: crm/opportunity}", "with: {type: com.zeokeel.record.created, subject: crm/opportunity, data: {transition: win}}", dsl.KindWorkflow, "/spec/schedule/on/one/with/data/transition", "record.created"},
	{"表达式中事件记录字段拼错", "'${ event.data.record.id }'", "'${ event.data.record.amout }'", dsl.KindWorkflow, "", "amout"},
	{"视图过滤值不在枚举中", "{field: stage, op: nin, value: [won]}", "{field: stage, op: nin, value: [closed]}", dsl.KindView, "/spec/filter/and/0/value/0", "closed"},
	{"脚本调用不存在的能力", `ctx.call("crm.customer.query", {limit: 10})`, `ctx.call("crm.client.query", {limit: 10})`, dsl.KindScript, "/spec/source", "crm.client.query"},
	{"脚本调用参数超出定义", `ctx.call("crm.customer.query", {limit: 10})`, `ctx.call("crm.customer.query", {limit: 5000})`, dsl.KindScript, "/spec/source", "limit"},
	// —— 权限 ——
	{"未知的权限动作", "      actions: [read, create, update]", "      actions: [read, fly]", dsl.KindRole, "/spec/permissions/0/actions/1", "fly"},
	{"审批人字段不存在", "{field: sales}", "{field: seller}", dsl.KindApproval, "/spec/steps/0/assignees/1", "seller"},
	{"禁用了不存在的生成能力", "disabled: [bulk_delete]", "disabled: [bulk_fly]", dsl.KindObject, "/spec/capabilities/disabled/0", "bulk_fly"},
}

// invalidMulti 是需要同时改几处的负向用例：先做 pre 中的替换（使用例只剩一个问题），再按 invalidCase 判定。
var invalidMulti = []struct {
	pre []string // 成对的 old、new
	invalidCase
}{
	{[]string{"{role: sales}, {field: sales}]}\n", "{role: sales}]}\n"},
		invalidCase{"流转的审批属于别的对象", "kind: Approval\nmetadata: {name: big_deal, title: 大额}\nspec:\n  object: opportunity",
			"kind: Approval\nmetadata: {name: big_deal, title: 大额}\nspec:\n  object: customer", dsl.KindObject, "/spec/stateMachine/transitions/0/approval", "customer"}},
}

// TestDSLCorpusInvalid：负向用例库中的每个用例都被检查器拒绝，错误定位到出错的资源与位置，提示含关键信息（ADR-508）。
func TestDSLCorpusInvalid(t *testing.T) {
	base, err := os.ReadFile("testdata/dslcorpus/valid/kitchen.yaml")
	if err != nil {
		t.Fatal(err)
	}
	type prepared struct {
		invalidCase
		src string
	}
	var all []prepared
	for _, c := range invalidCorpus {
		all = append(all, prepared{c, string(base)})
	}
	for _, m := range invalidMulti {
		src := string(base)
		for i := 0; i+1 < len(m.pre); i += 2 {
			if !strings.Contains(src, m.pre[i]) {
				t.Fatalf("%s：预处理的原文不在 kitchen.yaml 中：%q", m.name, m.pre[i])
			}
			src = strings.Replace(src, m.pre[i], m.pre[i+1], 1)
		}
		if _, err := loadLikeRuntime("crm", []byte(src)); err != nil {
			t.Fatalf("%s：预处理后应仍合法：%v", m.name, err)
		}
		all = append(all, prepared{m.invalidCase, src})
	}
	for _, c := range all {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(c.src, c.old) {
				t.Fatalf("用例的原文不在 kitchen.yaml 中：%q", c.old)
			}
			src := strings.Replace(c.src, c.old, c.new, 1)
			r, err := loadLikeRuntime("crm", []byte(src))
			if !errors.Is(err, errRejected) {
				t.Fatalf("检查器应拒绝，实际：%v", err)
			}
			if r == nil {
				return // 稳定 ID 阶段已拒绝（语法错误）
			}
			for _, d := range r.Diagnostics.Errors() {
				if (c.kind == "" || d.Kind == c.kind) && strings.HasPrefix(d.Path, c.path) && strings.Contains(d.Message, c.msg) {
					return
				}
			}
			t.Fatalf("没有定位到 %s %s 含 %q 的错误；实际：\n%s", c.kind, c.path, c.msg, describeDiags(r.Diagnostics.Errors()))
		})
	}
}

func describeDiags(ds dsl.Diagnostics) string {
	var b strings.Builder
	for _, d := range ds {
		b.WriteString(string(d.Kind) + "/" + d.Name + " " + d.Path + " [" + d.Code + "] " + d.Message + "\n")
	}
	return b.String()
}
