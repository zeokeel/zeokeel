package workflow

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func newPagedFixture(t *testing.T) *approvalFixture {
	t.Helper()
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	f.deps.Signer = testSigner(t)
	f.rebuild(t)
	return f
}

func pageIDs(t *testing.T, out map[string]any, key string) []string {
	t.Helper()
	var ids []string
	for _, it := range out["items"].([]any) {
		ids = append(ids, it.(map[string]any)[key].(string))
	}
	return ids
}

// list_tasks 游标分页（与 query 的游标一致，签名用途 cursor）。
func TestApprovalListTasksCursor(t *testing.T) {
	f := newPagedFixture(t)
	for range 3 {
		f.start(t, "big", map[string]any{"name": "单"})
	}
	first, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := first["nextCursor"].(string)
	if len(pageIDs(t, first, "taskId")) != 2 || first["hasMore"] != true || cur == "" {
		t.Fatalf("第一页 = %+v", first)
	}
	second, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"limit":2,"cursor":"`+cur+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(pageIDs(t, second, "taskId")) != 1 || second["hasMore"] != false || second["nextCursor"] != nil {
		t.Fatalf("第二页 = %+v", second)
	}
	seen := map[string]bool{}
	for _, id := range append(pageIDs(t, first, "taskId"), pageIDs(t, second, "taskId")...) {
		if seen[id] {
			t.Fatalf("重复的任务 %s", id)
		}
		seen[id] = true
	}
	// 游标与过滤条件绑定。
	if _, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"objectId":"obj_opp","cursor":"`+cur+`"}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("过滤条件不一致的游标: %v", err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"cursor":"bad"}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("无效游标: %v", err)
	}
}

// list_instances 游标分页与按记录过滤。
func TestApprovalListInstancesCursorAndRecordFilter(t *testing.T) {
	f := newPagedFixture(t)
	var recs []uuid.UUID
	for range 3 {
		_, rec := f.start(t, "big", map[string]any{"name": "单"})
		recs = append(recs, rec)
	}
	first, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.initiator), `{"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := first["nextCursor"].(string)
	if len(pageIDs(t, first, "id")) != 2 || first["hasMore"] != true || cur == "" {
		t.Fatalf("第一页 = %+v", first)
	}
	second, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.initiator), `{"limit":2,"cursor":"`+cur+`"}`)
	if err != nil || len(pageIDs(t, second, "id")) != 1 || second["hasMore"] != false {
		t.Fatalf("第二页 = %+v %v", second, err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.initiator), `{"role":"involved","cursor":"`+cur+`"}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("角色不一致的游标: %v", err)
	}

	byRec, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.a1), `{"role":"involved","objectId":"obj_opp","recordId":"`+recs[1].String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	items := byRec["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["recordId"] != recs[1].String() {
		t.Fatalf("按记录过滤 = %+v", byRec)
	}
	if l, _ := callCap(t, f.e, f.app, "approval.list_instances", p(f.initiator), `{"objectId":"obj_other"}`); len(l["items"].([]any)) != 0 {
		t.Fatalf("按对象过滤 = %+v", l)
	}
	if _, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.initiator), `{"recordId":"`+recs[0].String()+`"}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("recordId 需要 objectId: %v", err)
	}
}

// approval.get 返回审批定义的步骤（名称、标题、mode、审批人描述、状态）与当前步骤；任务带 decidedAt。
func TestApprovalGetStepsAndDecidedAt(t *testing.T) {
	f := newPagedFixture(t)
	id, _ := f.start(t, "big", map[string]any{"name": "单"})
	g, err := callCap(t, f.e, f.app, "approval.get", p(f.initiator), `{"id":"`+id.String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if g["instance"].(map[string]any)["currentStep"] != "finance" {
		t.Fatalf("当前步骤 = %+v", g["instance"])
	}
	steps := g["steps"].([]any)
	if len(steps) != 2 {
		t.Fatalf("步骤 = %+v", steps)
	}
	s0, s1 := steps[0].(map[string]any), steps[1].(map[string]any)
	if s0["name"] != "finance" || s0["title"] != "财务" || s0["mode"] != "any" || s0["status"] != "active" {
		t.Fatalf("步骤 1 = %+v", s0)
	}
	a0 := s0["assignees"].([]any)[0].(map[string]any)
	if a0["kind"] != "role" || a0["value"] != "finance" {
		t.Fatalf("审批人 = %+v", a0)
	}
	if s1["name"] != "vp" || s1["mode"] != "single" || s1["status"] != "pending" || s1["conditional"] != true {
		t.Fatalf("步骤 2 = %+v", s1)
	}
	if a := s1["assignees"].([]any)[0].(map[string]any); a["kind"] != "user" || a["value"] != "00000000-0000-7000-8000-0000000000aa" {
		t.Fatalf("审批人 = %+v", a)
	}
	for _, tk := range g["tasks"].([]any) {
		if _, ok := tk.(map[string]any)["decidedAt"]; !ok {
			t.Fatalf("任务应含 decidedAt（未决定为 null）: %+v", tk)
		}
	}

	var taskID string
	for _, tk := range f.tasks(t, id) {
		if tk.Assignee == f.a1 {
			taskID = tk.ID.String()
		}
	}
	if _, err := callCap(t, f.e, f.app, "approval.decide", p(f.a1), `{"taskId":"`+taskID+`","decision":"approve"}`); err != nil {
		t.Fatal(err)
	}
	g, err = callCap(t, f.e, f.app, "approval.get", p(f.initiator), `{"id":"`+id.String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	steps = g["steps"].([]any)
	if steps[0].(map[string]any)["status"] != "done" || steps[1].(map[string]any)["status"] != "skipped" {
		t.Fatalf("通过后的步骤 = %+v", steps)
	}
	for _, tk := range g["tasks"].([]any) {
		m := tk.(map[string]any)
		if m["taskId"] == taskID && m["decidedAt"] == nil {
			t.Fatalf("已决定的任务应有 decidedAt: %+v", m)
		}
	}
}

// 步骤状态（纯函数）：驳回、挂起、加签的临时步骤。
func TestApprovalStepStatus(t *testing.T) {
	def := &ApprovalDef{Steps: []ApprovalStepDef{{Name: "a"}, {Name: "b"}, {Name: "c"}}}
	cur := func(s string) *string { return &s }
	row := &approvalRow{Status: ApprovalRejected, CurrentStep: cur("b")}
	tasks := []*taskRow{{Step: "a", Status: TaskApproved}, {Step: "b", Status: TaskRejected}}
	got := approvalSteps(def, row, tasks)
	want := []string{"done", "rejected", "pending"}
	for i, s := range got {
		if s["status"] != want[i] {
			t.Fatalf("驳回: %v", got)
		}
	}
	row = &approvalRow{Status: ApprovalSuspended, CurrentStep: cur("b")}
	got = approvalSteps(def, row, []*taskRow{{Step: "a", Status: TaskApproved}})
	if got[1]["status"] != "active" || got[2]["status"] != "pending" {
		t.Fatalf("挂起: %v", got)
	}
	row = &approvalRow{Status: ApprovalRunning, CurrentStep: cur("x"), Purpose: approvalPurpose{Inserted: []insertedStep{{After: "a",
		Step: ApprovalStepDef{Name: "x", Title: "加签", Mode: "all", Assignees: []AssigneeSpec{{User: "u1"}}}}}}}
	got = approvalSteps(def, row, []*taskRow{{Step: "a", Status: TaskApproved}, {Step: "x", Status: TaskPending}})
	if len(got) != 4 || got[1]["name"] != "x" || got[1]["inserted"] != true || got[1]["status"] != "active" || got[0]["status"] != "done" {
		t.Fatalf("加签: %v", got)
	}
}
