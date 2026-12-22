package workflow

import (
	"encoding/json"
	"testing"
	"time"
)

func testContent(t *testing.T, resources ...string) json.RawMessage {
	t.Helper()
	all := append([]string{`{"apiVersion":"zeokeel.com/v1","kind":"Application","metadata":{"name":"crm","id":"app_1","title":"CRM"},"spec":{"timezone":"Asia/Shanghai"}}`}, resources...)
	s := `{"resources":[`
	for i, r := range all {
		if i > 0 {
			s += ","
		}
		s += r
	}
	return json.RawMessage(s + `]}`)
}

func wfResource(name, id, spec string) string {
	return `{"apiVersion":"zeokeel.com/v1","kind":"Workflow","metadata":{"name":"` + name + `","id":"` + id + `","title":"t"},"spec":` + spec + `}`
}

func TestBuildAppDefs(t *testing.T) {
	content := testContent(t,
		wfResource("on_opportunity_won", "flw_1", wonFlow),
		`{"apiVersion":"zeokeel.com/v1","kind":"Approval","metadata":{"name":"big_deal","id":"apv_1","title":"大额"},"spec":{"object":"opportunity","steps":[{"name":"a","title":"A","assignees":[{"role":"finance"}],"mode":"any"}],"lockRecord":true}}`,
		`{"apiVersion":"zeokeel.com/v1","kind":"Action","metadata":{"name":"calc","id":"act_1","title":"计算"},"spec":{"kind":"query","run":{"script":"pricing"},"output":{"type":"object"}}}`,
		`{"apiVersion":"zeokeel.com/v1","kind":"Script","metadata":{"name":"pricing","id":"scr_1","title":"脚本"},"spec":{"language":"javascript","timeoutMs":2000,"source":"async function main(ctx, input) { return {}; }"}}`,
	)
	d, err := BuildAppDefs("crm", 3, content, testEngine, "zeokeel.com")
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != 3 || d.Loc.String() != "Asia/Shanghai" {
		t.Fatalf("%+v", d)
	}
	if w := d.Workflows["flw_1"]; w == nil || d.WorkflowByName("on_opportunity_won") != w || w.Loc.String() != "Asia/Shanghai" {
		t.Fatal("workflow 未登记")
	}
	a := d.Approvals["big_deal"]
	if a == nil || a.ID != "apv_1" || !a.LockRecord || a.OnReject != "back_to_initiator" || !a.AllowWithdraw || a.Steps[0].Mode != "any" {
		t.Fatalf("approval %+v", a)
	}
	if d.ApprovalByID("apv_1") != a {
		t.Fatal("按 ID 查找审批")
	}
	if act := d.Actions["calc"]; act == nil || act.Kind != "query" || act.Run.Script != "pricing" {
		t.Fatalf("action %+v", act)
	}
	if s := d.Scripts["pricing"]; s == nil || s.TimeoutMs != 2000 {
		t.Fatalf("script %+v", s)
	}
}

func TestBuildAppDefsRejectsBadWorkflow(t *testing.T) {
	content := testContent(t, wfResource("bad", "flw_x", `{"document":{"dsl":"1.1.0","namespace":"crm","name":"bad","version":"1.0.0"},"do":[{"a":{"set":{"x":1}}}]}`))
	if _, err := BuildAppDefs("crm", 1, content, testEngine, "zeokeel.com"); err == nil {
		t.Fatal("非 CEL 流程应失败")
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"48h": 48 * time.Hour, "2d": 48 * time.Hour, "1d12h": 36 * time.Hour, "90m": 90 * time.Minute} {
		if d, err := ParseDuration(in); err != nil || d != want {
			t.Fatalf("%s: %v %v", in, d, err)
		}
	}
	for _, bad := range []string{"", "x", "-1h", "1x"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Fatalf("%q 应报错", bad)
		}
	}
}

func TestBuildAppDefsApprovalTimeout(t *testing.T) {
	ok := testContent(t, `{"apiVersion":"zeokeel.com/v1","kind":"Approval","metadata":{"name":"a","id":"apv_a"},"spec":{"steps":[],"timeout":{"after":"2d","action":"escalate"}}}`)
	d, err := BuildAppDefs("crm", 1, ok, testEngine, "zeokeel.com")
	if err != nil || d.Approvals["a"].Timeout == nil || d.Approvals["a"].Timeout.After != 48*time.Hour || d.Approvals["a"].Timeout.Action != "escalate" {
		t.Fatal(d, err)
	}
	bad := testContent(t, `{"apiVersion":"zeokeel.com/v1","kind":"Approval","metadata":{"name":"a","id":"apv_a"},"spec":{"steps":[],"timeout":{"after":"2d","action":"nope"}}}`)
	if _, err := BuildAppDefs("crm", 1, bad, testEngine, "zeokeel.com"); err == nil {
		t.Fatal("未知 action 应报错")
	}
}

// BuildAppDefsWith 的 CompileWorkflow 代替逐个编译流程（草稿第 8 步按流程缓存，ADR-512）：每个流程调用一次，
// 拿到的参数与内置编译相同，结果原样登记。
func TestBuildAppDefsWithCompileHook(t *testing.T) {
	content := testContent(t, wfResource("on_opportunity_won", "flw_1", wonFlow))
	var calls int
	d, err := BuildAppDefsWith("crm", 1, content, testEngine, "zeokeel.com", BuildOptions{
		CompileWorkflow: func(r WorkflowResource, loc *time.Location) (*Workflow, error) {
			calls++
			if r.ID != "flw_1" || r.Name != "on_opportunity_won" || loc.String() != "Asia/Shanghai" {
				t.Fatalf("参数 %+v %v", r, loc)
			}
			return CompileWorkflow(r, testEngine, loc, "zeokeel.com")
		}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || d.WorkflowByName("on_opportunity_won") == nil {
		t.Fatalf("calls = %d", calls)
	}
}
