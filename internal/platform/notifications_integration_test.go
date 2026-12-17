package platform

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeAppInfo struct {
	stage  map[string]string
	decide map[string]contract.ConfirmPolicy
	roles  map[string]string // "<app>/<name>" → role ID
}

func (f *fakeAppInfo) MCPSettings(app string) (string, contract.ConfirmPolicy, bool) {
	st, ok := f.stage[app]
	return st, f.decide[app], ok
}

func (f *fakeAppInfo) RoleID(app, name string) (string, bool) {
	id, ok := f.roles[app+"/"+name]
	return id, ok
}

func (e *testEnv) seedNotification(t *testing.T, user uuid.UUID, title string, read bool, at time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	var readAt *time.Time
	if read {
		readAt = &at
	}
	e.exec(t, `INSERT INTO platform.notification (id, user_id, app_key, kind, title, link, read_at, created_at)
VALUES ($1, $2, 'crm', 'approval', $3, '{"app":"crm","object":"opportunity","id":"x"}', $4, $5)`, id, user, title, readAt, at)
	return id
}

func TestNotificationListAndMarkRead(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("nu"))
	other := e.seedUser(t, uniq("no"))
	base := time.Now().Add(-time.Hour)
	var ids []uuid.UUID
	for i := range 5 {
		ids = append(ids, e.seedNotification(t, u, "通知"+string(rune('A'+i)), i == 0, base.Add(time.Duration(i)*time.Minute)))
	}
	theirs := e.seedNotification(t, other, "别人的", false, base)
	p := principal(u)

	res := e.mustInvoke(t, p, "platform.notification.list", map[string]any{"limit": 3})
	items := res["items"].([]any)
	if len(items) != 3 || items[0].(map[string]any)["title"] != "通知E" || res["unreadCount"] != float64(4) || res["nextCursor"] == nil {
		t.Fatalf("list: %v", res)
	}
	res = e.mustInvoke(t, p, "platform.notification.list", map[string]any{"limit": 3, "cursor": res["nextCursor"]})
	if items := res["items"].([]any); len(items) != 2 || items[1].(map[string]any)["title"] != "通知A" || res["nextCursor"] != nil {
		t.Fatalf("第二页: %v", res)
	}
	res = e.mustInvoke(t, p, "platform.notification.list", map[string]any{"unreadOnly": true})
	if len(res["items"].([]any)) != 4 {
		t.Fatalf("未读: %v", res)
	}

	// 只能标记自己的通知
	r := e.mustInvoke(t, p, "platform.notification.mark_read", map[string]any{"ids": []string{ids[1].String(), theirs.String()}})
	if r["updated"] != float64(1) {
		t.Fatalf("mark_read: %v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE id = $1 AND read_at IS NULL`, theirs); n != 1 {
		t.Fatal("不应标记他人的通知")
	}
	r = e.mustInvoke(t, p, "platform.notification.mark_read", map[string]any{"all": true})
	if r["updated"] != float64(3) {
		t.Fatalf("全部已读: %v", r)
	}
	_, err := e.invoke(t, p, "platform.notification.mark_read", map[string]any{})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestNotificationSend(t *testing.T) {
	info := &fakeAppInfo{roles: map[string]string{}}
	e := newTestEnv(t, func(d *Deps) { d.Apps = info })
	app := e.newAppWithSysTables(t)
	info.roles[app+"/finance"] = "rol_finance"
	parent := e.seedDept(t, uniq("财务"), nil)
	child := e.seedDept(t, uniq("会计"), &parent)
	direct, inGroup, inSubDept, disabled := e.seedUser(t, uniq("s")), e.seedUser(t, uniq("s")), e.seedUser(t, uniq("s")), e.seedUser(t, uniq("s"))
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, disabled)
	g := e.seedGroup(t, uniq("g"), inGroup, direct)
	e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, inSubDept, child)
	e.bindAppRole(t, app, "rol_finance", "user", direct, false)
	e.bindAppRole(t, app, "rol_finance", "user", disabled, false)
	e.bindAppRole(t, app, "rol_finance", "group", g, false)
	e.bindAppRole(t, app, "rol_finance", "department", parent, true)

	res := e.mustInvoke(t, e.admin, "platform.notification.send", map[string]any{
		"toRole": app + "/finance", "toUsers": []string{direct.String()}, "title": "请审核报销单", "body": "金额 1200 元",
		"link": map[string]any{"app": app, "object": "expense", "id": "r1"},
	})
	if res["sent"] != float64(3) {
		t.Fatalf("send: %v", res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = '请审核报销单' AND kind = 'system' AND app_key = $1`, app); n != 3 {
		t.Fatalf("通知行数 = %d", n)
	}
	// 未知角色
	_, err := e.invoke(t, e.admin, "platform.notification.send", map[string]any{"toRole": app + "/nobody", "title": "x"})
	wantCode(t, err, contract.CodeValidationFailed)
	// 至少一个收件方
	_, err = e.invoke(t, e.admin, "platform.notification.send", map[string]any{"title": "x"})
	wantCode(t, err, contract.CodeInvalidInput)

	// 流程以 system 调用：toRole 与 link.app 只能是本应用
	wf := &contract.Principal{UserID: contract.SystemUserID, ClientID: "workflow:wf1", Channel: contract.ChannelWorkflow, App: app}
	res = e.mustInvoke(t, wf, "platform.notification.send", map[string]any{"toUsers": []string{direct.String()}, "title": "自动提醒"})
	if res["sent"] != float64(1) {
		t.Fatalf("workflow send: %v", res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = '自动提醒' AND kind = 'automation' AND app_key = $1`, app); n != 1 {
		t.Fatal("流程发送的通知应为 automation，app_key 为流程所属应用")
	}
	_, err = e.invoke(t, wf, "platform.notification.send", map[string]any{"toRole": "other/finance", "title": "x"})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, wf, "platform.notification.send", map[string]any{"toUsers": []string{direct.String()}, "title": "x",
		"link": map[string]any{"app": "other", "object": "o", "id": "1"}})
	wantCode(t, err, contract.CodeForbidden)
}

// 平台公告（ADR-123）：toDepartments 含下级部门的成员，toAll 为全部在职员工（不含服务账号与 system）；流程不能使用。
func TestNotificationSendDepartmentsAndAll(t *testing.T) {
	e := newTestEnv(t)
	parent := e.seedDept(t, uniq("总部"), nil)
	child := e.seedDept(t, uniq("分部"), &parent)
	inParent, inChild, off, outsider := e.seedUser(t, uniq("b")), e.seedUser(t, uniq("b")), e.seedUser(t, uniq("b")), e.seedUser(t, uniq("b"))
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, off)
	for u, d := range map[uuid.UUID]uuid.UUID{inParent: parent, inChild: child, off: parent} {
		e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, u, d)
	}
	title := uniq("部门公告")
	res := e.mustInvoke(t, e.admin, "platform.notification.send", map[string]any{"toDepartments": []string{parent.String()}, "title": title})
	if res["sent"] != float64(2) {
		t.Fatalf("按部门发送: %v", res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = $1 AND user_id = ANY($2)`, title, []uuid.UUID{inParent, inChild}); n != 2 {
		t.Fatalf("部门及下级部门成员应收到，实际 %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = $1 AND user_id = ANY($2)`, title, []uuid.UUID{off, outsider}); n != 0 {
		t.Fatal("停用用户与部门外用户不应收到")
	}
	// 部门与指定人合并去重
	res = e.mustInvoke(t, e.admin, "platform.notification.send", map[string]any{"toDepartments": []string{child.String()}, "toUsers": []string{inChild.String(), outsider.String()}, "title": uniq("合并")})
	if res["sent"] != float64(2) {
		t.Fatalf("合并去重: %v", res)
	}
	_, err := e.invoke(t, e.admin, "platform.notification.send", map[string]any{"toDepartments": []string{uuid.Must(uuid.NewV7()).String()}, "title": "x"})
	wantCode(t, err, contract.CodeValidationFailed)

	// 全员
	all := uniq("全员公告")
	res = e.mustInvoke(t, e.admin, "platform.notification.send", map[string]any{"toAll": true, "title": all})
	want := e.count(t, `SELECT count(*) FROM platform.users WHERE status = 'active' AND NOT is_service AND id <> $1`, contract.SystemUserID)
	if res["sent"] != float64(want) || want < 3 {
		t.Fatalf("全员: sent=%v want=%d", res["sent"], want)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE title = $1 AND user_id = $2`, all, off); n != 0 {
		t.Fatal("停用用户不应收到全员公告")
	}

	// 流程不能按部门或全员发送
	wf := &contract.Principal{UserID: contract.SystemUserID, ClientID: "workflow:wf1", Channel: contract.ChannelWorkflow, App: "crm"}
	_, err = e.invoke(t, wf, "platform.notification.send", map[string]any{"toAll": true, "title": "x"})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, wf, "platform.notification.send", map[string]any{"toDepartments": []string{parent.String()}, "title": "x"})
	wantCode(t, err, contract.CodeForbidden)
}
