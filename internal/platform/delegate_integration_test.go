package platform

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ADR-075：审批委托的设置、重叠检查、权限、撤销与转交已有待办。
func TestDelegateLifecycle(t *testing.T) {
	fh := newFakeHandover()
	e := newTestEnv(t)
	e.svc.d.Handover = fh
	me, bob, carol := e.seedUser(t, uniq("dg_me")), e.seedUser(t, uniq("dg_bob")), e.seedUser(t, uniq("dg_carol"))
	pm, pb := principal(me), principal(bob)
	now := time.Now()
	set := func(p *contract.Principal, args map[string]any) (map[string]any, error) {
		res, err := e.invoke(t, p, "platform.delegate.set", args)
		if err != nil {
			return nil, err
		}
		return mustJSON(t, res.Value), nil
	}
	out, err := set(pm, map[string]any{"delegateId": bob, "startsAt": now.Add(-time.Hour), "endsAt": now.Add(48 * time.Hour), "reason": "休假"})
	if err != nil {
		t.Fatal(err)
	}
	active := uuid.MustParse(out["id"].(string))
	if out["warning"] != nil {
		t.Fatalf("不应有提示 %v", out)
	}
	// 重叠
	_, err = set(pm, map[string]any{"delegateId": carol, "startsAt": now.Add(24 * time.Hour), "endsAt": now.Add(72 * time.Hour)})
	wantCode(t, err, contract.CodeConflict)
	// 无效
	_, err = set(pm, map[string]any{"delegateId": me, "startsAt": now.Add(100 * time.Hour), "endsAt": now.Add(120 * time.Hour)})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = set(pm, map[string]any{"delegateId": carol, "startsAt": now.Add(120 * time.Hour), "endsAt": now.Add(100 * time.Hour)})
	wantCode(t, err, contract.CodeValidationFailed)
	// 不能为他人设置
	_, err = set(pb, map[string]any{"userId": me, "delegateId": carol, "startsAt": now.Add(100 * time.Hour), "endsAt": now.Add(120 * time.Hour)})
	wantCode(t, err, contract.CodeForbidden)
	// 受托人也有委托：提示不传递
	if _, err := set(pb, map[string]any{"delegateId": carol, "startsAt": now, "endsAt": now.Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	app := e.newAppWithSysTables(t)
	out, err = set(e.admin, map[string]any{"userId": me, "delegateId": bob, "startsAt": now.Add(100 * time.Hour), "endsAt": now.Add(120 * time.Hour), "apps": []string{app}})
	if err != nil {
		t.Fatal(err)
	}
	future := uuid.MustParse(out["id"].(string))
	if out["warning"] != nil {
		t.Fatalf("受托人此期间无委托，不应提示: %v", out)
	}
	out, err = set(e.admin, map[string]any{"userId": carol, "delegateId": bob, "startsAt": now, "endsAt": now.Add(time.Hour)})
	if err != nil || out["warning"] == nil {
		t.Fatalf("受托人同期也有委托应提示: %v %v", out, err)
	}

	res, err := e.invoke(t, pm, "platform.delegate.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	if items := mustJSON(t, res.Value)["items"].([]any); len(items) != 2 {
		t.Fatalf("列表 %v", items)
	}
	res, err = e.invoke(t, pb, "platform.delegate.list", map[string]any{"asDelegate": true})
	if err != nil {
		t.Fatal(err)
	}
	if items := mustJSON(t, res.Value)["items"].([]any); len(items) != 3 {
		t.Fatalf("委托给 bob 的 %v", items)
	}
	_, err = e.invoke(t, pb, "platform.delegate.list", map[string]any{"userId": me})
	wantCode(t, err, contract.CodeForbidden)

	// 转交已有待办：只针对生效中的委托
	fh.tasks[app] = 2
	_, err = e.invoke(t, pm, "platform.delegate.apply", map[string]any{"id": future})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invoke(t, pb, "platform.delegate.apply", map[string]any{"id": active})
	wantCode(t, err, contract.CodeNotFound)

	// 撤销：未开始的删除，进行中的立即结束
	if _, err := e.invoke(t, pm, "platform.delegate.revoke", map[string]any{"id": future}); err != nil {
		t.Fatal(err)
	}
	if e.count(t, `SELECT count(*) FROM platform.approval_delegate WHERE id = $1`, future) != 0 {
		t.Fatal("未开始的委托应删除")
	}
	if _, err := e.invoke(t, pm, "platform.delegate.revoke", map[string]any{"id": active}); err != nil {
		t.Fatal(err)
	}
	if e.count(t, `SELECT count(*) FROM platform.approval_delegate WHERE id = $1 AND ends_at <= now()`, active) != 1 {
		t.Fatal("进行中的委托应立即结束")
	}
}

func TestDelegateApply(t *testing.T) {
	fh := newFakeHandover()
	e := newTestEnv(t)
	e.svc.d.Handover = fh
	me, bob := e.seedUser(t, uniq("da_me")), e.seedUser(t, uniq("da_bob"))
	app := e.newAppWithSysTables(t)
	fh.tasks[app] = 2
	now := time.Now()
	res, err := e.invoke(t, principal(me), "platform.delegate.set", map[string]any{"delegateId": bob, "startsAt": now.Add(-time.Minute),
		"endsAt": now.Add(time.Hour), "apps": []string{app}})
	if err != nil {
		t.Fatal(err)
	}
	id := mustJSON(t, res.Value)["id"]
	res, err = e.invoke(t, principal(me), "platform.delegate.apply", map[string]any{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	if mustJSON(t, res.Value)["moved"].(float64) != 2 || len(fh.moves) != 1 ||
		fh.moves[0] != app+":task:"+me.String()+">"+bob.String()+":"+delegateTaskReason {
		t.Fatalf("转交 %v / %v", res.Value, fh.moves)
	}
}
