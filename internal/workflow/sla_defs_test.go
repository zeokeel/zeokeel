package workflow

import (
	"encoding/json"
	"testing"
	"time"
)

func TestBuildSLADefs(t *testing.T) {
	content := json.RawMessage(`{"resources":[{"apiVersion":"paas.example.com/v1","kind":"Application","metadata":{"name":"itsm","id":"app_1"},
"spec":{"timezone":"Asia/Shanghai","calendar":"support"}},` + slaTicketObject + `]}`)
	d, err := BuildAppDefs("itsm", 1, content, testEngine, "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if d.Calendar != "support" || len(d.SLAs["ticket"]) != 1 {
		t.Fatalf("%+v", d)
	}
	s := d.SLAs["ticket"][0]
	if s.Name != "resolve" || s.Title != "解决时限" || s.WarnBefore != time.Hour || s.DueField != "resolve_due" || s.StateField != "resolve_sla" ||
		s.OnBreach.ToRole != "supervisor" || s.OnWarn.ToField != "assignee" || s.Pause == nil || s.Start != nil || s.ObjectID != "obj_ticket" {
		t.Fatalf("%+v", s)
	}
	e, _ := New(Deps{DB: nilBeginner{}, Defs: NewCatalog(nil, testEngine, "paas.example.com"), APIGroup: "paas.example.com"})
	ev := func(typ, data string) *CloudEvent {
		return &CloudEvent{Type: "com.example.paas.record." + typ, Subject: "itsm/ticket", Data: json.RawMessage(data)}
	}
	cases := []struct {
		ev   *CloudEvent
		want bool
	}{
		{ev("created", `{"record":{}}`), true},
		{ev("updated", `{"changes":{"status":["a","b"]}}`), true},
		{ev("updated", `{"changes":{"resolve_due":[null,"x"],"resolve_sla":[null,"running"]}}`), false},
		{ev("updated", `{"changes":{"resolve_due":[null,"x"],"title":["a","b"]}}`), true},
		{ev("deleted", `{}`), true},
		{&CloudEvent{Type: "com.example.paas.record.created", Subject: "itsm/other"}, false},
		{&CloudEvent{Type: "com.example.paas.sla.breached", Subject: "itsm/ticket"}, false},
	}
	for i, c := range cases {
		if got := e.slaSubscriber(c.ev, d); got != c.want {
			t.Errorf("%d：%v", i, got)
		}
	}
	// 表达式无效时构建失败
	bad := json.RawMessage(`{"resources":[` + `{"apiVersion":"paas.example.com/v1","kind":"Object","metadata":{"name":"x","id":"obj_x"},"spec":{"schema":{"type":"object","properties":{}},"sla":[{"name":"a","stop":"self.nope","target":"duration('1h')"}]}}]}`)
	if _, err := BuildAppDefs("itsm", 1, bad, testEngine, "paas.example.com"); err == nil {
		t.Fatal("应失败")
	}
}
