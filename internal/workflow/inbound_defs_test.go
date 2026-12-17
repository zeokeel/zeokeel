package workflow

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
)

const ticketObject = `{"apiVersion":"paas.example.com/v1","kind":"Object","metadata":{"name":"ticket","id":"obj_t"},"spec":{"schema":{"type":"object",
"required":["title","category","reporter"],"properties":{
"title":{"type":"string","title":"标题","maxLength":200,"x-zeokeel-id":"fld_1"},
"category":{"type":"string","title":"类别","oneOf":[{"const":"hw","title":"硬件"},{"const":"sw","title":"软件"}],"x-zeokeel-validations":[{"rule":"true"}]},
"contact_email":{"type":"string","format":"email","title":"邮箱"},
"status":{"type":"string","title":"状态","oneOf":[{"const":"new","title":"新建"},{"const":"done","title":"已解决"}]},
"reporter":{"type":"string","format":"uuid","x-zeokeel-type":"user","title":"报告人"}}}}}`

func TestBuildAppDefsIntegration(t *testing.T) {
	content := testContent(t, ticketObject,
		`{"apiVersion":"paas.example.com/v1","kind":"Inbound","metadata":{"name":"mail_in","id":"inb_1"},"spec":{"auth":{"type":"token","secretRef":"k"},"accept":"email","emit":{},"dedupe":"request.email.messageId"}}`,
		`{"apiVersion":"paas.example.com/v1","kind":"Inbound","metadata":{"name":"gl","id":"inb_2","title":"GitLab"},"spec":{"auth":{"type":"hmac","secretRef":"k","header":"X-S"},"maxBodyBytes":5000000,"when":"request.body.a == 1","call":{"capability":"crm.ticket.create","args":"{'title': request.body.t}"},"response":{"body":"{'id': result.id}"}}}`,
		`{"apiVersion":"paas.example.com/v1","kind":"PublicForm","metadata":{"name":"repair","id":"pbf_1","title":"报修"},"spec":{"object":"ticket","fields":["title","category","contact_email"],"defaults":{"status":"'new'"},"identity":{"mode":"email","emailField":"contact_email"},"antiSpam":{"proofOfWork":30,"honeypot":false},"status":{"fields":["status"]}}}`)
	d, err := BuildAppDefs("crm", 1, content, expr.NewEngine(expr.EngineOptions{}), "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mail := d.Inbounds["mail_in"]
	if mail == nil || mail.Mode() != "emit" || mail.Accept != "email" || mail.MaxBodyBytes != 256<<10 || mail.RateLimit != 60 || mail.RunAs != "system" || !mail.Enabled || mail.dedupe == nil {
		t.Fatalf("mail_in：%+v", mail)
	}
	gl := d.Inbounds["gl"]
	if gl.Mode() != "call" || gl.Capability != "crm.ticket.create" || gl.MaxBodyBytes != 1<<20 || gl.when == nil || gl.args == nil || gl.respBody == nil || gl.Accept != "json" {
		t.Fatalf("gl：%+v", gl)
	}
	pf := d.PublicForms["repair"]
	if pf == nil || pf.PoWBits != 22 || pf.Honeypot || pf.MinSeconds != 3 || pf.PerDay != 500 || pf.StatusDays != 180 || pf.defaults["status"] == nil {
		t.Fatalf("repair：%+v", pf)
	}
	b, _ := json.Marshal(pf.schema)
	var sc struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	_ = json.Unmarshal(b, &sc)
	if len(sc.Properties) != 3 || sc.Properties["title"]["x-zeokeel-id"] != nil || sc.Properties["category"]["x-zeokeel-validations"] != nil || sc.Properties["reporter"] != nil {
		t.Fatalf("schema 裁剪：%s", b)
	}
	if len(sc.Required) != 3 || sc.Required[2] != "contact_email" {
		t.Fatalf("required = %v", sc.Required)
	}
	if pf.fieldInfo["status"].Enum["done"] != "已解决" || pf.fieldInfo["category"].Title != "类别" {
		t.Fatalf("字段信息：%+v", pf.fieldInfo)
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	pf.Until = "2026-12-12"
	if !pf.open(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC), loc) || pf.open(time.Date(2026, 12, 12, 16, 30, 0, 0, time.UTC), loc) {
		t.Fatal("截止日按应用时区含当天")
	}
}
