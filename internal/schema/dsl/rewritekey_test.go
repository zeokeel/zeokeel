package dsl

import (
	"strings"
	"testing"
)

const keyTemplate = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm   # 模板 key
  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400
  title: 客户关系管理
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: on_won, title: 赢单}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-won, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    on:
      one:
        with: {type: com.example.paas.record.transitioned, subject: crm/opportunity}
  do:
    - a:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.contract.create
          args: {note: "crm.contract.create 不改", toRole: crm/finance}
    - b:
        call: zeokeel
        with: {capability: "platform.notification.send", args: {toRole: 'crm/finance'}}
    - c:
        call: zeokeel
        with: {capability: crmx.other.get}
`

// 模板安装时应用 key 可与模板名不同（第 6.19.1 节）：改写 Application 名、流程 namespace、能力 ID 与
// "<key>/" 形式的事件 subject、角色引用；保留注释与键顺序。
func TestRewriteAppKey(t *testing.T) {
	out, ds := RewriteAppKey([]byte(keyTemplate), "sales")
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	s := string(out)
	for _, want := range []string{
		"  name: sales   # 模板 key\n",
		"namespace: sales,",
		"subject: sales/opportunity}",
		"capability: sales.contract.create\n",
		`note: "crm.contract.create 不改"`,
		"toRole: sales/finance}",
		"toRole: 'sales/finance'}",
		`capability: "platform.notification.send"`,
		"capability: crmx.other.get}",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %q\n%s", want, s)
		}
	}
	r := ValidateSource(out, Options{APIGroup: ExampleAPIGroup, Features: FeaturesAll})
	if r.App == nil || r.App.Key != "sales" {
		t.Fatalf("改写后 key = %v", r.Diagnostics.Error())
	}
	// 相同 key 不变；非法 key 报错；缺少 Application 报错。
	if same, _ := RewriteAppKey([]byte(keyTemplate), "crm"); string(same) != keyTemplate {
		t.Fatal("相同 key 应不变")
	}
	if _, ds := RewriteAppKey([]byte(keyTemplate), "Bad-Key"); !ds.HasErrors() {
		t.Fatal("非法 key")
	}
	if _, ds := RewriteAppKey([]byte("apiVersion: paas.example.com/v1\nkind: Role\nmetadata: {name: r}\n"), "sales"); !ds.HasErrors() {
		t.Fatal("缺少 Application")
	}
}

const keyTemplateRefs = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, title: 客户关系管理}
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: opportunity, title: 商机}
spec:
  schema:
    type: object
    properties:
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-ref:
          object: customer
          app: crm   # 同应用引用
      employee:
        type: string
        format: uuid
        title: 员工
        x-zeokeel-ref: {object: employee, app: hr}
      partner:
        type: string
        format: uuid
        title: 伙伴
        x-zeokeel-ref: {object: partner, app: "crm"}
---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: notify, title: 通知}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: notify, version: '1.0.0'}
  do:
    - a:
        call: zeokeel
        with:
          capability: platform.notification.send
          args:
            title: 通知
            link:
              app: crm
              object: opportunity
    - b:
        call: zeokeel
        with: {capability: platform.notification.send, args: {title: x, link: {app: 'crm', object: o}}}
    - c:
        call: zeokeel
        with: {capability: platform.notification.send, args: {title: x, link: {app: hr, object: employee}}}
---
apiVersion: paas.example.com/v1
kind: Script
metadata: {name: pricing, title: 报价}
spec:
  language: javascript
  source: |
    async function main(ctx, input) {
      const a = await ctx.call("crm.opportunity.get", {id: ctx.record.id});
      const b = await ctx.call( 'crm.customer.get', {id: a.customer});
      const c = await ctx.call(` + "`crm.contract.query`" + `, {});
      const d = await ctx.call("hr.employee.get", {id: a.employee});
      const e = await ctx.call("crmx.other.get", {});
      return {note: "crm.opportunity.get 不改"};
    }
`

// 第 5 章中所有引用本应用 key 的位置都随 key 改写：x-zeokeel-ref.app、通知 link.app、脚本 ctx.call 的
// 能力 ID 前缀；指向其他应用的引用与自由文本不变。
func TestRewriteAppKeyAllRefs(t *testing.T) {
	out, ds := RewriteAppKey([]byte(keyTemplateRefs), "sales")
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	s := string(out)
	for _, want := range []string{
		"app: sales   # 同应用引用\n",
		"{object: employee, app: hr}",
		`{object: partner, app: "sales"}`,
		"              app: sales\n",
		"link: {app: 'sales', object: o}",
		"link: {app: hr, object: employee}",
		`ctx.call("sales.opportunity.get"`,
		`ctx.call( 'sales.customer.get'`,
		"ctx.call(`sales.contract.query`",
		`ctx.call("hr.employee.get"`,
		`ctx.call("crmx.other.get"`,
		`{note: "crm.opportunity.get 不改"}`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %q\n%s", want, s)
		}
	}
}
