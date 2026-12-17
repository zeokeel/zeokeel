package platform

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 登录设备（ADR-292）：本人查看与下线会话、退出其他所有设备；管理员按会话下线。
func TestMeSessions(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("sess"))
	other := e.seedUser(t, uniq("sess"))
	ins := func(hash string, user uuid.UUID, ua, ip string, lastSeen time.Time, expires time.Time) {
		e.exec(t, `INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at, ip, user_agent)
VALUES ($1, $2, $3, '{pwd,totp}', $3, $4, $5, nullif($6, '')::inet, $7)`, hash, user, lastSeen.Add(-time.Hour), lastSeen, expires, ip, ua)
	}
	now := time.Now()
	cur, laptop, phone := uniq("h-cur-"), uniq("h-lap-"), uniq("h-ph-")
	ins(cur, u, "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0", "10.1.2.3", now, now.Add(time.Hour))
	ins(laptop, u, "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15", "203.0.113.9", now.Add(-2*time.Hour), now.Add(time.Hour))
	ins(phone, u, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 wxwork/4.1.0", "", now.Add(-time.Minute), now.Add(time.Hour))
	ins(uniq("h-old-"), u, "curl/8", "10.0.0.1", now.Add(-3*time.Hour), now.Add(-time.Minute)) // 已过期：不列出
	otherHash := uniq("h-oth-")
	ins(otherHash, other, "Mozilla/5.0 (X11; Linux x86_64) Firefox/120.0", "10.0.0.2", now, now.Add(time.Hour))

	p := principal(u)
	p.SessionHash = cur
	res := e.mustInvoke(t, p, "platform.me.session.list", nil)
	items := res["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("应列出 3 个未过期会话: %v", items)
	}
	first := items[0].(map[string]any)
	if first["current"] != true || first["browser"] != "Edge" || first["os"] != "Windows" || first["deviceType"] != "desktop" || first["ipKind"] != "private" {
		t.Fatalf("当前设备应排第一并解析出 Edge · Windows: %v", first)
	}
	if first["id"] == cur || len(first["id"].(string)) != 24 {
		t.Fatalf("对外句柄不能是 id_hash: %v", first["id"])
	}
	second := items[1].(map[string]any)
	if second["browser"] != "企业微信" || second["os"] != "iOS" || second["deviceType"] != "mobile" || second["ipKind"] != "unknown" {
		t.Fatalf("其余按最近活动倒序，企业微信 · iOS: %v", second)
	}
	third := items[2].(map[string]any)
	if third["browser"] != "Safari" || third["os"] != "macOS" || third["ipKind"] != "public" || third["current"] != false {
		t.Fatalf("Safari · macOS 公网: %v", third)
	}

	// 当前会话不能下线；他人的会话按不存在处理
	_, err := e.invoke(t, p, "platform.me.session.revoke", map[string]any{"id": first["id"]})
	wantCode(t, err, contract.CodeValidationFailed)
	if r := e.mustInvoke(t, p, "platform.me.session.revoke", map[string]any{"id": sessionHandle(otherHash)}); r["revoked"] != false ||
		e.count(t, `SELECT count(*) FROM platform.web_session WHERE id_hash = $1`, otherHash) != 1 {
		t.Fatalf("他人的会话按已下线处理且不受影响: %v", r)
	}

	l := e.listen(t)
	r := e.mustInvoke(t, p, "platform.me.session.revoke", map[string]any{"id": third["id"]})
	if r["revoked"] != true {
		t.Fatalf("revoke: %v", r)
	}
	if e.count(t, `SELECT count(*) FROM platform.web_session WHERE id_hash = $1`, laptop) != 0 {
		t.Fatal("应删除该会话")
	}
	evs := eventsOf(l.drain(t), store.EventAuthRevoked)
	if len(evs) == 0 || evs[0].User != u.String() {
		t.Fatalf("应发 auth_revoked 使各实例缓存失效: %v", evs)
	}

	r = e.mustInvoke(t, p, "platform.me.session.revoke_others", nil)
	if r["revoked"] != float64(2) { // phone + 已过期的那条
		t.Fatalf("revoke_others: %v", r)
	}
	if e.count(t, `SELECT count(*) FROM platform.web_session WHERE user_id = $1`, u) != 1 ||
		e.count(t, `SELECT count(*) FROM platform.web_session WHERE id_hash = $1`, cur) != 1 {
		t.Fatal("只保留当前会话")
	}
	if e.count(t, `SELECT count(*) FROM platform.web_session WHERE user_id = $1`, other) != 1 {
		t.Fatal("不能影响他人")
	}

	// 没有当前会话（非界面通道构造）时 revoke_others 拒绝，避免把自己也踢下线
	_, err = e.invoke(t, principal(u), "platform.me.session.revoke_others", nil)
	wantCode(t, err, contract.CodeValidationFailed)

	// 管理员：查看与按会话下线
	res = e.mustInvoke(t, e.admin, "platform.user.session.list", map[string]any{"userId": other.String()})
	items = res["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["browser"] != "Firefox" || items[0].(map[string]any)["os"] != "Linux" {
		t.Fatalf("admin list: %v", items)
	}
	if _, ok := items[0].(map[string]any)["current"]; ok {
		t.Fatal("管理员视图不带 current")
	}
	r = e.mustInvoke(t, e.admin, "platform.user.session.revoke", map[string]any{"userId": other.String(), "id": items[0].(map[string]any)["id"]})
	if r["revoked"] != true || e.count(t, `SELECT count(*) FROM platform.web_session WHERE user_id = $1`, other) != 0 {
		t.Fatalf("admin revoke: %v", r)
	}
	_, err = e.invoke(t, e.admin, "platform.user.session.list", map[string]any{"userId": contract.SystemUserID.String()})
	wantCode(t, err, contract.CodeInvalidInput)

	for _, id := range []string{"platform.me.session.list", "platform.me.session.revoke", "platform.me.session.revoke_others"} {
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 应为登录用户", id)
		}
	}
	for _, id := range []string{"platform.user.session.list", "platform.user.session.revoke"} {
		if RequirementFor(id) != RequireAdminOrOrgAdmin {
			t.Errorf("%s 应为管理员或分级管理员", id)
		}
	}
	ap := *e.admin
	ap.SessionHash = uniq("h-admin-")
	for _, id := range []string{"platform.me.session.list", "platform.me.session.revoke", "platform.me.session.revoke_others",
		"platform.user.session.list", "platform.user.session.revoke"} {
		sp, _ := e.svc.Spec(id)
		checkExamples(t, sp, &ap)
	}
}
