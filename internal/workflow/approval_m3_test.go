package workflow

import (
	"testing"

	"github.com/google/uuid"
)

func TestBuildAppDefsApprovalM3(t *testing.T) {
	content := testContent(t, `{"apiVersion":"paas.example.com/v1","kind":"Approval","metadata":{"name":"claim","id":"apv_c"},"spec":{"object":"claim",
"onReject":{"to":"any_previous","resubmit":"to_returner"},"dedupe":"adjacent","selfApprove":"skip","allowDelegate":false,
"steps":[{"name":"line","title":"逐级","assignees":[{"managerChain":{"of":"self.owner_id","untilLevel":5,"maxLevels":4}}]},
{"name":"meet","title":"会审","join":"any","parallel":[{"name":"dept","title":"部门","assignees":[{"departmentLeader":{"department":"self.dept"}}]},
{"name":"fin","assignees":[{"roleInDepartment":{"role":"finance","department":"self.dept"}}],"mode":"all"}],"cc":[{"field":"owner_id"}],"ccOn":"finished"},
{"name":"cfo","title":"CFO","assignees":[{"position":{"code":"CFO"}}],"editableFields":["pay_date"],"approverRequired":["pay_date"]}]}}`,
		`{"apiVersion":"paas.example.com/v1","kind":"Approval","metadata":{"name":"old","id":"apv_o"},"spec":{"object":"claim","onReject":"terminate","steps":[{"name":"a","title":"A","assignees":[{"role":"x"}]}]}}`)
	d, err := BuildAppDefs("crm", 1, content, testEngine, "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	a := d.Approvals["claim"]
	if a.OnReject != "back_to_previous" || a.RejectTo != "any_previous" || a.Resubmit != "to_returner" || !a.AllowReturn {
		t.Fatalf("onReject 对象形式：%+v", a)
	}
	if a.Dedupe != "adjacent" || a.SelfApprove != "skip" || a.AllowDelegate {
		t.Fatalf("dedupe/selfApprove/allowDelegate：%+v", a)
	}
	ch := a.Steps[0].Assignees[0].ManagerChain
	if ch == nil || ch.Of != "self.owner_id" || ch.UntilLevel != "5" || ch.MaxLevels != 4 || ch.From != 1 {
		t.Fatalf("managerChain：%+v", ch)
	}
	if !a.Steps[0].hasChain() || a.Steps[1].hasChain() {
		t.Fatal("hasChain")
	}
	m := a.Steps[1]
	if m.Join != "any" || len(m.Parallel) != 2 || m.Parallel[0].Mode != "single" || m.Parallel[1].Mode != "all" || m.Parallel[0].Title != "部门" || m.Parallel[1].Title != "fin" {
		t.Fatalf("parallel：%+v", m)
	}
	if m.CCOn != "finished" || len(m.CC) != 1 || a.Steps[2].CCOn != "enter" {
		t.Fatalf("cc：%+v", m)
	}
	if a.Steps[0].Join != "all" {
		t.Fatalf("join 默认 all：%q", a.Steps[0].Join)
	}
	if k, v := a.Steps[2].Assignees[0].describe(); k != "position" || v != "CFO" {
		t.Fatalf("describe position：%s %s", k, v)
	}
	o := d.Approvals["old"]
	if o.OnReject != "terminate" || o.AllowReturn || !o.AllowDelegate || o.Dedupe != "none" || o.SelfApprove != "exclude" {
		t.Fatalf("旧写法与默认值：%+v", o)
	}
}

func TestCutChain(t *testing.T) {
	u := func(level int) OrgUser { return OrgUser{ID: uuid.New(), Level: level} }
	l := []OrgUser{u(2), u(4), u(5), u(7)}
	five := 5
	if got := cutChain(l, &five, 10); len(got) != 3 || got[2].ID != l[2].ID {
		t.Fatalf("到职级 5（含）为止：%v", got)
	}
	if got := cutChain(l, nil, 2); len(got) != 2 {
		t.Fatalf("maxLevels：%v", got)
	}
	nine := 9
	if got := cutChain(l, &nine, 10); len(got) != 4 {
		t.Fatalf("始终达不到时到顶：%v", got)
	}
	// 重复的人（汇报线成环或同一人兼任）只保留第一次
	dup := []OrgUser{l[0], l[1], l[0]}
	if got := cutChain(dup, nil, 10); len(got) != 2 {
		t.Fatalf("去重：%v", got)
	}
}

func TestStepOutcome(t *testing.T) {
	tk := func(branch, status string) taskRow {
		return taskRow{Branch: branch, Status: status, Kind: TaskKindApprove}
	}
	single := ApprovalStepDef{Name: "s", Mode: "single"}
	if o := stepOutcome(single, []taskRow{tk("", TaskPending)}); o.done || o.rejected {
		t.Fatalf("待定：%+v", o)
	}
	if o := stepOutcome(single, []taskRow{tk("", TaskApproved), tk("", TaskPending)}); !o.done {
		t.Fatalf("single 多人按 any：%+v", o)
	}
	all := ApprovalStepDef{Name: "s", Mode: "all"}
	if o := stepOutcome(all, []taskRow{tk("", TaskApproved), tk("", TaskPending)}); o.done {
		t.Fatalf("all 需全部同意：%+v", o)
	}
	if o := stepOutcome(all, []taskRow{tk("", TaskApproved), tk("", TaskTransferred), tk("", TaskApproved)}); !o.done {
		t.Fatalf("all 全部同意（转交的不计）：%+v", o)
	}
	if o := stepOutcome(all, []taskRow{tk("", TaskRejected), tk("", TaskPending)}); !o.rejected {
		t.Fatalf("任一拒绝：%+v", o)
	}
	par := ApprovalStepDef{Name: "p", Join: "all", Parallel: []ApprovalBranchDef{{Name: "a", Mode: "single"}, {Name: "b", Mode: "all"}}}
	ts := []taskRow{tk("a", TaskApproved), tk("b", TaskApproved), tk("b", TaskPending)}
	if o := stepOutcome(par, ts); o.done || len(o.branchDone) != 1 || o.branchDone[0] != "a" {
		t.Fatalf("join all：分支 a 完成、b 未完成：%+v", o)
	}
	ts[2].Status = TaskApproved
	if o := stepOutcome(par, ts); !o.done {
		t.Fatalf("join all：全部完成：%+v", o)
	}
	par.Join = "any"
	if o := stepOutcome(par, []taskRow{tk("a", TaskApproved), tk("b", TaskPending)}); !o.done {
		t.Fatalf("join any：%+v", o)
	}
	if o := stepOutcome(par, []taskRow{tk("a", TaskPending), tk("b", TaskRejected)}); !o.rejected {
		t.Fatalf("任一分支拒绝即步骤拒绝：%+v", o)
	}
	// 抄送任务不参与
	cc := taskRow{Status: TaskCC, Kind: TaskKindCC}
	if o := stepOutcome(single, []taskRow{cc, tk("", TaskApproved)}); !o.done {
		t.Fatalf("抄送不参与：%+v", o)
	}
}
