package dsl

import (
	"fmt"
	"strings"
	"testing"
)

// Inbound 与 PublicForm 的校验（第 5.20、5.21 节，ADR-081、086）。

const inboundDoc = `---
apiVersion: paas.example.com/v1
kind: Inbound
metadata: {name: gitlab, title: GitLab}
spec:
  auth: {type: token, secretRef: gitlab_hook, header: X-Gitlab-Token}
  accept: json
  ipAllowlist: [10.0.0.0/8, 192.168.1.5]
  when: "request.body.action == 'open'"
  dedupe: "string(request.body.id)"
  runAs: system
  call:
    capability: crm.customer.create
    args: "{'name': request.body.title}"
  response: {body: "{'id': result.id}"}
`

const publicFormDoc = `---
apiVersion: paas.example.com/v1
kind: PublicForm
metadata: {name: signup, title: 报名}
spec:
  object: opportunity
  fields: [name, customer_email, amount, close_date]
  defaults: {stage: "'lead'", rate: "1.0"}
  identity: {mode: email, emailField: customer_email}
  antiSpam: {proofOfWork: 12, minSeconds: 2}
  intro: 填写后我们会联系你
  success: 已收到 {name}
  status: {fields: [name, stage], days: 30}
`

// m4App 在 m1App 的商机对象上加一个 email 字段（公开表单的 emailField）。
func m4App(docs ...string) string {
	src := replace(m1App, "      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n",
		"      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n"+
			"      customer_email: {type: string, format: email, title: 联系邮箱}\n"+
			"      code: {type: string, title: 编号, readOnly: true, x-zeokeel-type: autonumber, x-zeokeel-autonumber: {format: 'O{seq:4}'}}\n"+
			"      total: {type: number, title: 合计, readOnly: true, x-zeokeel-formula: 'self.rate * 2.0'}\n")
	return src + strings.Join(docs, "")
}

func TestIntegrationValid(t *testing.T) {
	var calls []ExprRequest
	r := validate(t, m4App(inboundDoc, publicFormDoc), Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	if len(r.App.Inbounds) != 1 || r.App.Inbounds[0].Spec.Call.Capability != "crm.customer.create" || !r.App.Inbounds[0].Spec.InboundEnabled() {
		t.Fatalf("Inbound 解析：%+v", r.App.Inbounds)
	}
	pf := r.App.PublicForms[0]
	if pf.Spec.Identity.EmailField != "customer_email" || *pf.Spec.AntiSpam.ProofOfWork != 12 || pf.Spec.Status.Days != 30 {
		t.Fatalf("PublicForm 解析：%+v", pf.Spec)
	}
	got := map[string]string{}
	for _, c := range calls {
		if c.Kind == ExprInbound || c.Kind == ExprPublicForm {
			got[c.Expr] = c.Result + ":" + strings.Join(c.Vars, ",")
		}
	}
	want := map[string]string{
		"request.body.action == 'open'": "bool:request,user,now",
		"string(request.body.id)":       "string:request,user,now",
		"{'name': request.body.title}":  "map:request,user,now",
		"{'id': result.id}":             "dyn:request,result,user,now",
		"'lead'":                        "dyn:request,user,now",
		"1.0":                           "dyn:request,user,now",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s：得到 %q，应为 %q", k, got[k], v)
		}
	}
}

func TestInboundErrors(t *testing.T) {
	cases := []struct {
		old, new, path, msg string
	}{
		{"  call:\n    capability: crm.customer.create\n    args: \"{'name': request.body.title}\"\n  response: {body: \"{'id': result.id}\"}\n", "", "/spec", "call 与 emit"},
		{"  response: {body: \"{'id': result.id}\"}\n", "  response: {body: \"{'id': result.id}\"}\n  emit: {}\n", "/spec", "call 与 emit"},
		{"capability: crm.customer.create", "capability: crm.customer.fly", "/spec/call/capability", "不存在"},
		{"capability: crm.customer.create", "capability: hr.leave.create", "/spec/call/capability", "本应用"},
		{"ipAllowlist: [10.0.0.0/8, 192.168.1.5]", "ipAllowlist: [10.0.0.0/33]", "/spec/ipAllowlist/0", "10.0.0.0/33"},
		{"runAs: system", "runAs: 'Bad Name'", "/spec/runAs", "服务账号"},
		{"secretRef: gitlab_hook", "secretRef: Gitlab", "/spec/auth/secretRef", "Gitlab"},
		{"auth: {type: token, secretRef: gitlab_hook, header: X-Gitlab-Token}", "auth: {type: hmac, secretRef: gitlab_hook}", "/spec/auth/header", "签名头"},
		{"auth: {type: token, secretRef: gitlab_hook, header: X-Gitlab-Token}", "auth: {type: hmac, secretRef: k, header: X-Sign, payload: timestamp_body}", "/spec/auth/timestampHeader", "timestampHeader"},
		{"auth: {type: token, secretRef: gitlab_hook, header: X-Gitlab-Token}", "auth: {type: token, secretRef: k, header: X-T, query: t}", "/spec/auth", "二选一"},
		{"auth: {type: token, secretRef: gitlab_hook, header: X-Gitlab-Token}", "auth: {type: token, secretRef: k, algorithm: sha1}", "/spec/auth/algorithm", "hmac"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := m4App(replace(inboundDoc, c.old, c.new))
			r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
			code := CodeSemantic
			if strings.Contains(c.msg, "不存在") || strings.Contains(c.msg, "本应用") {
				code = CodeReference
			}
			expectDiag(t, r, 5, code, c.path, c.msg)
		})
	}
	// emit 模式不能带 response
	src := m4App(replace(inboundDoc, "  call:\n    capability: crm.customer.create\n    args: \"{'name': request.body.title}\"\n", "  emit: {}\n"))
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeSemantic, "/spec/response", "emit")
	// CEL 错误
	r = validate(t, m4App(replace(inboundDoc, "string(request.body.id)", "ERR")), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 6, CodeExpr, "/spec/dedupe", "ERR")
}

func TestPublicFormErrors(t *testing.T) {
	cases := []struct {
		old, new, path, msg string
	}{
		{"object: opportunity", "object: nope", "/spec/object", "nope"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, nope]", "/spec/fields/2", "nope"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, sales]", "/spec/fields/2", "不能"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, customer]", "/spec/fields/2", "不能"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, code]", "/spec/fields/2", "不能"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, total]", "/spec/fields/2", "不能"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, owner_id]", "/spec/fields/2", "不能"},
		{"fields: [name, customer_email, amount, close_date]", "fields: [name, customer_email, name]", "/spec/fields/2", "重复"},
		{"defaults: {stage: \"'lead'\", rate: \"1.0\"}", "defaults: {nope: \"'x'\"}", "/spec/defaults/nope", "nope"},
		{"identity: {mode: email, emailField: customer_email}", "identity: {mode: email, emailField: name}", "/spec/identity/emailField", "email"},
		{"identity: {mode: email, emailField: customer_email}", "identity: {mode: email}", "/spec/identity/emailField", "email"},
		{"status: {fields: [name, stage], days: 30}", "status: {fields: [nope]}", "/spec/status/fields/0", "nope"},
		{"  intro:", "  form: nope\n  intro:", "/spec/form", "nope"},
		{"  intro:", "  runAs: 'A B'\n  intro:", "/spec/runAs", "服务账号"},
		{"success: 已收到 {name}", "success: 已收到 {nope}", "/spec/success", "nope"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := m4App(replace(publicFormDoc, c.old, c.new))
			r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
			expectDiagAny(t, r, 5, c.path, c.msg)
		})
	}
	// 必填字段（商机的 customer）既不在 fields 也不在 defaults：customer 是关联字段，只能由 defaults 给出
	r := validate(t, m4App(publicFormDoc), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityWarning && strings.Contains(d.Message, "customer") {
			return
		}
	}
	t.Fatalf("缺少必填字段的警告：\n%s", r.Diagnostics.Error())
}

func expectDiagAny(t *testing.T, r *Result, step int, path, substr string) {
	t.Helper()
	for _, d := range r.Diagnostics {
		if d.Step == step && d.Severity == SeverityError && (path == "" || d.Path == path) && strings.Contains(d.Message, substr) {
			return
		}
	}
	t.Fatalf("未找到 step=%d path=%s %q；实际：\n%s", step, path, substr, r.Diagnostics.Error())
}
