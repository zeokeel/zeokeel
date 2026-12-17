package platform

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeHandover 是内存中的 RecordHandover：每个应用 from 名下的记录数、待办、分享。
type fakeHandover struct {
	mu      sync.Mutex
	records map[string]int // app → from 名下剩余记录
	tasks   map[string]int
	shares  map[string]int
	fail    map[string]bool
	batches []int
	moves   []string // "app:task:from>to:reason"
}

func newFakeHandover() *fakeHandover {
	return &fakeHandover{records: map[string]int{}, tasks: map[string]int{}, shares: map[string]int{}, fail: map[string]bool{}}
}

func (f *fakeHandover) Counts(_ context.Context, app string, _ uuid.UUID) (HandoverCounts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return HandoverCounts{Records: f.records[app], Tasks: f.tasks[app], Shares: f.shares[app]}, nil
}

func (f *fakeHandover) TransferOwnership(_ context.Context, app string, _, _ uuid.UUID, batch int) (int, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail[app] {
		return 0, false, errors.New("数据库不可用")
	}
	n := min(batch, f.records[app])
	f.records[app] -= n
	f.batches = append(f.batches, n)
	return n, f.records[app] == 0, nil
}

func (f *fakeHandover) TransferTasks(_ context.Context, app string, from, to uuid.UUID, reason string) (int, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.tasks[app]
	f.tasks[app] = 0
	f.moves = append(f.moves, app+":task:"+from.String()+">"+to.String()+":"+reason)
	return n, nil, nil
}

func (f *fakeHandover) TransferShares(_ context.Context, app string, _, _ uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.shares[app]
	f.shares[app] = 0
	return n, nil
}

func (f *fakeHandover) TransferRoleBindings(context.Context, string, uuid.UUID, uuid.UUID) (int, error) {
	return 1, nil
}

func (f *fakeHandover) StaticAssigneeRefs(_ context.Context, app string, _ uuid.UUID) ([]string, error) {
	return []string{"审批 报销审批 第 1 步写死了此人"}, nil
}

func decodeInto(t *testing.T, v any, out any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
}

// ADR-076：交接 1200 条记录按 500 条分批、待办与分享转移、报告与审计、重跑幂等、失败可重试。
func TestHandoverJob(t *testing.T) {
	fh := newFakeHandover()
	e := newTestEnv(t, func(d *Deps) { d.Handover = fh })
	from, to := e.seedUser(t, uniq("ho_from")), e.seedUser(t, uniq("ho_to"))
	app1, app2 := e.newAppWithSysTables(t), e.newAppWithSysTables(t)
	fh.records[app1], fh.tasks[app1], fh.shares[app1] = 1200, 3, 2
	fh.records[app2] = 10
	fh.fail[app2] = true
	apps := []string{app1, app2}

	// 预览
	res, err := e.invoke(t, e.admin, "platform.handover.preview", map[string]any{"userId": from, "apps": apps})
	if err != nil {
		t.Fatal(err)
	}
	var pv struct {
		Apps []struct {
			App        string   `json:"app"`
			Records    int      `json:"records"`
			Tasks      int      `json:"tasks"`
			StaticRefs []string `json:"staticRefs"`
		} `json:"apps"`
	}
	decodeInto(t, res.Value, &pv)
	if len(pv.Apps) != 2 || pv.Apps[0].Records+pv.Apps[1].Records != 1210 || len(pv.Apps[0].StaticRefs) != 1 {
		t.Fatalf("预览 %+v", pv)
	}

	// 校验
	_, err = e.invoke(t, e.admin, "platform.user.handover", map[string]any{"userId": from, "toUserId": from})
	wantCode(t, err, contract.CodeValidationFailed)
	off := e.seedUser(t, uniq("ho_off"))
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, off)
	_, err = e.invoke(t, e.admin, "platform.user.handover", map[string]any{"userId": from, "toUserId": off})
	wantCode(t, err, contract.CodeValidationFailed)

	res, err = e.invoke(t, e.admin, "platform.user.handover", map[string]any{"userId": from, "toUserId": to, "apps": apps,
		"scope": map[string]any{"roleBindings": true}})
	if err != nil {
		t.Fatal(err)
	}
	out := mustJSON(t, res.Value)
	hid, jobID := uuid.MustParse(out["id"].(string)), uuid.MustParse(out["jobId"].(string))
	if e.count(t, `SELECT count(*) FROM platform.job WHERE id = $1 AND kind = 'platform.handover' AND status = 'queued'`, jobID) != 1 {
		t.Fatal("未入队交接任务")
	}
	// 进行中时不能再次发起
	_, err = e.invoke(t, e.admin, "platform.user.handover", map[string]any{"userId": from, "toUserId": to, "apps": apps})
	wantCode(t, err, contract.CodeConflict)

	payload := json.RawMessage(`{"handoverId":"` + hid.String() + `"}`)
	if _, err := e.svc.HandleHandoverJob(context.Background(), payload); err == nil {
		t.Fatal("有应用失败时应返回错误（任务重试）")
	}
	if len(fh.batches) < 3 || fh.batches[0] != 500 || fh.batches[1] != 500 || fh.batches[2] != 200 {
		t.Fatalf("分批 %v", fh.batches)
	}
	get := func() *handoverOut {
		res, err := e.invoke(t, e.admin, "platform.handover.get", map[string]any{"id": hid})
		if err != nil {
			t.Fatal(err)
		}
		var h handoverOut
		decodeInto(t, res.Value, &h)
		return &h
	}
	h := get()
	if h.Status != HandoverFailed || h.FinishedAt == nil || h.Report == nil || len(h.Report.Apps) != 2 {
		t.Fatalf("交接 %+v", h)
	}
	a1, a2 := h.Report.Apps[0], h.Report.Apps[1]
	if a1.App != app1 {
		a1, a2 = a2, a1
	}
	if a1.Status != HandoverSucceeded || a1.Records != (HandoverMoved{Moved: 1200, Total: 1200}) || a1.Tasks != 3 || a1.Shares != 2 ||
		a1.RoleBindings != 1 || len(a1.StaticRefs) != 1 {
		t.Fatalf("应用 1 报告 %+v", a1)
	}
	if a2.Status != HandoverFailed || a2.Error == "" {
		t.Fatalf("应用 2 报告 %+v", a2)
	}
	if !h.Scope.Owner || !h.Scope.Tasks || !h.Scope.Shares || !h.Scope.RoleBindings {
		t.Fatalf("省略的范围应取默认值 %+v", h.Scope)
	}
	if e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.user.handover' AND args->>'handoverId' = $1`, hid.String()) != 2 {
		t.Fatal("每个应用一条审计")
	}

	// 队列重试用尽后任务为 failed：界面以 platform.job.retry 重新排队原任务（第 12.3.8 节）
	e.exec(t, `UPDATE platform.job SET status = 'failed', attempts = max_attempts, finished_at = now() WHERE id = $1`, jobID)
	if r := e.mustInvoke(t, e.admin, "platform.job.retry", map[string]any{"id": jobID}); r["status"] != "queued" {
		t.Fatalf("重试交接任务 %v", r)
	}

	// 修复后重试：已成功的应用不再执行，失败的应用补做
	fh.fail[app2] = false
	moves := len(fh.moves)
	if _, err := e.svc.HandleHandoverJob(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	h = get()
	if h.Status != HandoverSucceeded || len(fh.moves) != moves+1 {
		t.Fatalf("重试后 %+v / %v", h, fh.moves)
	}
	res, err = e.invoke(t, e.admin, "platform.handover.list", map[string]any{"userId": from})
	if err != nil {
		t.Fatal(err)
	}
	if items := mustJSON(t, res.Value)["items"].([]any); len(items) != 1 {
		t.Fatalf("列表 %v", items)
	}

	// 非管理员不能读取（registry 第 ⑤ 步按 authz 表；这里检查默认只有平台管理员）
	if r := RequirementFor("platform.user.handover"); r != RequirePlatformAdmin {
		t.Fatalf("platform.user.handover 授权 = %v", r)
	}
}

// ADR-076：组织同步离职人员：有上级时自动交接给上级；否则通知平台管理员。
func TestSyncDeparted(t *testing.T) {
	fh := newFakeHandover()
	e := newTestEnv(t, func(d *Deps) { d.Handover = fh })
	boss, a, b := e.seedUser(t, uniq("sd_boss")), e.seedUser(t, uniq("sd_a")), e.seedUser(t, uniq("sd_b"))
	admins := e.count(t, `SELECT count(*) FROM platform.role_binding rb JOIN platform.users u ON u.id = rb.subject_id
 WHERE rb.role = 'platform_admin' AND rb.subject_type = 'user' AND u.status = 'active'`)
	before := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = '人员离职待交接：sd_b' AND link = '{"page":"admin_handover"}'::jsonb`)
	out, err := e.svc.SyncDeparted(context.Background(), uuid.New(), []DepartedUser{
		{UserID: a, Username: "sd_a", ManagerID: &boss},
		{UserID: b, Username: "sd_b"},
	}, HandoverToManager)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].HandoverID == nil || out[1].HandoverID != nil {
		t.Fatalf("结果 %+v", out)
	}
	if e.count(t, `SELECT count(*) FROM platform.handover WHERE id = $1 AND from_user = $2 AND to_user = $3 AND created_by = $4 AND status = 'queued'`,
		*out[0].HandoverID, a, boss, contract.SystemUserID) != 1 {
		t.Fatal("未创建交接")
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = '人员离职待交接：sd_b' AND link = '{"page":"admin_handover"}'::jsonb`); got-before != admins || admins == 0 {
		t.Fatalf("通知 %d，平台管理员 %d", got-before, admins)
	}
	// 再次同步到同一人：已有进行中的交接时跳过，不报错
	out, err = e.svc.SyncDeparted(context.Background(), uuid.New(), []DepartedUser{{UserID: a, Username: "sd_a", ManagerID: &boss}}, HandoverToManager)
	if err != nil || out[0].HandoverID != nil {
		t.Fatalf("重复 %+v %v", out, err)
	}
}

// seedLifecycleExamples 准备交接与委托示例数据（契约测试，可重复运行）。
func (e *testEnv) seedLifecycleExamples(t *testing.T) {
	t.Helper()
	admin, zhao, zhang := uuid.MustParse(exAdminUser), uuid.MustParse(exUserZhao), uuid.MustParse(exUserZhang)
	e.exec(t, `DELETE FROM platform.handover WHERE from_user = $1 AND id <> $2`, zhao, uuid.MustParse(exHandover))
	e.exec(t, `INSERT INTO platform.handover (id, from_user, to_user, scope, status, report, created_by, created_at, finished_at)
VALUES ($1, $2, $3, '{"owner":true,"tasks":true,"shares":true,"roleBindings":false}', 'succeeded',
 '{"apps":[{"app":"crm","title":"客户管理","status":"succeeded","records":{"moved":12,"total":12},"tasks":1,"shares":0,"roleBindings":0,"staticRefs":[]}]}', $4, now(), now())
ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status`, uuid.MustParse(exHandover), zhao, zhang, admin)
	e.exec(t, `DELETE FROM platform.approval_delegate WHERE user_id = $1`, admin)
	e.exec(t, `INSERT INTO platform.approval_delegate (id, user_id, delegate_id, starts_at, ends_at, reason, created_by, created_at) VALUES
 ($1, $3, $4, now() - interval '1 hour', now() + interval '1 day', '出差', $3, now()),
 ($2, $3, $4, '2031-01-01T00:00:00Z', '2031-01-08T00:00:00Z', '年假', $3, now())`,
		uuid.MustParse(exDelegate), uuid.MustParse(exDelegate2), admin, zhang)
}
