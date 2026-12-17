package platform

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func (e *testEnv) seedJob(t *testing.T, by uuid.UUID, status, uniqueKey string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	var uk *string
	if uniqueKey != "" {
		uk = &uniqueKey
	}
	e.exec(t, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, attempts, max_attempts, status, last_error, unique_key, created_by, created_at, progress, finished_at)
VALUES ($1, 'import', 'data.import', 'crm', '{}', now(), 10, 10, $2, CASE WHEN $2 = 'failed' THEN '超时' END, $3, $4, now(), '{"done":3,"total":10}', CASE WHEN $2 IN ('succeeded','failed','cancelled') THEN now() END)`, id, status, uk, by)
	return id
}

func TestJobListGetOwnership(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("ju"))
	other := e.seedUser(t, uniq("ju"))
	mine := e.seedJob(t, u, "running", "")
	theirs := e.seedJob(t, other, "queued", "")

	l := e.mustInvoke(t, principal(u), "platform.job.list", nil)
	items := l["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != mine.String() {
		t.Fatalf("只列出本人的任务: %v", l)
	}
	j := e.mustInvoke(t, principal(u), "platform.job.get", map[string]any{"id": mine})
	if j["status"] != "running" || j["app"] != "crm" || j["progress"].(map[string]any)["total"] != float64(10) {
		t.Fatalf("get: %v", j)
	}
	_, err := e.invoke(t, principal(u), "platform.job.get", map[string]any{"id": theirs})
	wantCode(t, err, contract.CodeNotFound)
	// 平台管理员看到全部，可按创建人与状态过滤
	if a := e.mustInvoke(t, e.admin, "platform.job.list", map[string]any{"createdBy": other, "status": "queued"}); len(a["items"].([]any)) != 1 {
		t.Fatalf("admin list: %v", a)
	}
	e.mustInvoke(t, e.admin, "platform.job.get", map[string]any{"id": theirs})
	// 分页
	for range 2 {
		e.seedJob(t, u, "succeeded", "")
	}
	p1 := e.mustInvoke(t, principal(u), "platform.job.list", map[string]any{"limit": 2})
	if len(p1["items"].([]any)) != 2 || p1["nextCursor"] == nil {
		t.Fatalf("第一页: %v", p1)
	}
	p2 := e.mustInvoke(t, principal(u), "platform.job.list", map[string]any{"limit": 2, "cursor": p1["nextCursor"]})
	if len(p2["items"].([]any)) != 1 || p2["nextCursor"] != nil {
		t.Fatalf("第二页: %v", p2)
	}
}

func TestJobCancelRetry(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("jc"))
	p := principal(u)
	running := e.seedJob(t, u, "running", "")
	if r := e.mustInvoke(t, p, "platform.job.cancel", map[string]any{"id": running}); r["status"] != "cancelled" {
		t.Fatalf("cancel: %v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE id = $1 AND status = 'cancelled' AND finished_at IS NOT NULL`, running); n != 1 {
		t.Fatal("running 的任务置为 cancelled（处理器续约失败后停止）")
	}
	_, err := e.invoke(t, p, "platform.job.cancel", map[string]any{"id": running})
	wantCode(t, err, contract.CodeConflict)

	failed := e.seedJob(t, u, "failed", uniq("uk"))
	if r := e.mustInvoke(t, p, "platform.job.retry", map[string]any{"id": failed}); r["status"] != "queued" {
		t.Fatalf("retry: %v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE id = $1 AND status = 'queued' AND attempts = 0 AND finished_at IS NULL AND locked_by IS NULL`, failed); n != 1 {
		t.Fatal("重试应重置为 queued")
	}
	_, err = e.invoke(t, p, "platform.job.retry", map[string]any{"id": failed})
	wantCode(t, err, contract.CodeConflict)
	// 相同 unique_key 的任务已在排队时不能重试
	key := uniq("uk")
	dup := e.seedJob(t, u, "failed", key)
	e.seedJob(t, u, "queued", key)
	_, err = e.invoke(t, p, "platform.job.retry", map[string]any{"id": dup})
	wantCode(t, err, contract.CodeConflict)
	// 他人的任务：not_found；平台管理员可以操作
	other := e.seedJob(t, e.seedUser(t, uniq("jc")), "queued", "")
	_, err = e.invoke(t, p, "platform.job.cancel", map[string]any{"id": other})
	wantCode(t, err, contract.CodeNotFound)
	e.mustInvoke(t, e.admin, "platform.job.cancel", map[string]any{"id": other})
}

// excludeMaintenance：排除 system 账户提交到 maintenance 队列的定时维护任务（system.task 每分钟一条，会淹没列表）。
func TestJobListExcludeMaintenance(t *testing.T) {
	e := newTestEnv(t)
	app := uniq("jm")
	sys := contract.SystemUserID
	maint := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, created_by, created_at)
VALUES ($1, 'maintenance', 'system.task', $2, '{}', now(), 'succeeded', $3, now())`, maint, app, sys)
	sysOther := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, created_by, created_at)
VALUES ($1, 'default', 'search.index', $2, '{}', now(), 'failed', $3, now())`, sysOther, app, sys)
	userMaint := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, created_by, created_at)
VALUES ($1, 'maintenance', 'app.delete', $2, '{}', now(), 'succeeded', $3, now())`, userMaint, app, e.admin.UserID)
	ids := func(args map[string]any) map[string]bool {
		l := e.mustInvoke(t, e.admin, "platform.job.list", args)
		got := map[string]bool{}
		for _, it := range l["items"].([]any) {
			got[it.(map[string]any)["id"].(string)] = true
		}
		return got
	}
	all := ids(map[string]any{"app": app})
	if !all[maint.String()] || !all[sysOther.String()] || !all[userMaint.String()] {
		t.Fatalf("默认列出全部: %v", all)
	}
	got := ids(map[string]any{"app": app, "excludeMaintenance": true})
	if got[maint.String()] || !got[sysOther.String()] || !got[userMaint.String()] {
		t.Fatalf("只排除系统维护任务: %v", got)
	}
}
