package data

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestShareVisibility(t *testing.T) {
	e := newTestEnv(t)
	d := e.seed(t, "deal", salesA, rec{"name": "共享", "stage": "lead"}).String()
	get := `{"id":"` + d + `"}`
	if _, err := e.invoke(t, salesB, "deal", "get", get); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("共享前不可见: %v", err)
	}
	// salesB 不能共享别人的记录（不可读：404）
	if _, err := e.invoke(t, salesB, "deal", "share", `{"id":"`+d+`","subject_type":"user","subject_id":"`+salesB.String()+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	e.mustInvoke(t, salesA, "deal", "share", `{"id":"`+d+`","subject_type":"user","subject_id":"`+salesB.String()+`","level":"read"}`)
	if r := e.mustInvoke(t, salesB, "deal", "get", get); r["name"] != "共享" {
		t.Fatalf("%v", r)
	}
	if got := items(e.mustInvoke(t, salesB, "deal", "query", `{}`)); len(got) != 1 {
		t.Fatalf("query: %v", got)
	}
	// read 级共享不能修改
	if _, err := e.invoke(t, salesB, "deal", "update", `{"id":"`+d+`","row_version":1,"name":"改"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("read 共享修改: %v", err)
	}
	// 被共享者不能再次共享（没有通过角色条目获得的 update）
	if _, err := e.invoke(t, salesB, "deal", "share", `{"id":"`+d+`","subject_type":"user","subject_id":"`+adminUser.String()+`"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("再次共享: %v", err)
	}
	if _, err := e.invoke(t, salesB, "deal", "shares", get); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("shares: %v", err)
	}
	// 升级为 edit：可以 update，不能 delete、流转
	e.mustInvoke(t, salesA, "deal", "share", `{"id":"`+d+`","subject_type":"user","subject_id":"`+salesB.String()+`","level":"edit"}`)
	e.mustInvoke(t, salesB, "deal", "update", `{"id":"`+d+`","row_version":1,"name":"改"}`)
	if _, err := e.invoke(t, salesB, "deal", "delete", `{"id":"`+d+`","row_version":2}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("edit 共享删除: %v", err)
	}
	if _, err := e.invoke(t, salesB, "deal", "lose", `{"id":"`+d+`","row_version":2,"lost_reason":"x"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("edit 共享流转: %v", err)
	}
	sh := e.mustInvoke(t, salesA, "deal", "shares", get)
	list := sh["items"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["level"] != "edit" || list[0].(map[string]any)["subject_id"] != salesB.String() {
		t.Fatalf("shares: %v", sh)
	}
	// 过期的共享等同于不存在
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`_sys.record_share SET expires_at = now() - interval '1 minute'`)
		return err
	})
	if _, err := e.invoke(t, salesB, "deal", "get", get); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("过期: %v", err)
	}
	e.mustInvoke(t, salesA, "deal", "share", `{"id":"`+d+`","subject_type":"user","subject_id":"`+salesB.String()+`","expires_at":"2099-01-01T00:00:00Z"}`)
	e.mustInvoke(t, salesB, "deal", "get", get)
	e.mustInvoke(t, salesA, "deal", "unshare", `{"id":"`+d+`","subject_type":"user","subject_id":"`+salesB.String()+`"}`)
	if _, err := e.invoke(t, salesB, "deal", "get", get); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("取消共享: %v", err)
	}
	if n := len(e.sysRows(t, `SELECT to_jsonb(a) FROM SYS.audit a WHERE capability_id = $1`, e.key+".deal.share")); n != 3 {
		t.Fatalf("审计: %d", n)
	}
}

// 被共享者对该对象没有任何读条目时，共享不生效（记录仍保存，返回提示）。
func TestShareIneffectiveWarning(t *testing.T) {
	e := newTestEnv(t)
	e.svc.d.Decider = fakeDecider{noRead: map[string]bool{salesB.String(): true}}
	d := e.seed(t, "deal", salesA, rec{"name": "x", "stage": "lead"}).String()
	res := e.mustInvoke(t, salesA, "deal", "share", `{"id":"`+d+`","subject_type":"user","subject_id":"`+salesB.String()+`"}`)
	w, _ := res["warnings"].([]any)
	if len(w) != 1 || w[0].(map[string]any)["code"] != "share_ineffective" {
		t.Fatalf("%v", res)
	}
	if n := len(e.sysRows(t, `SELECT to_jsonb(s) FROM SYS.record_share s`)); n != 1 {
		t.Fatal(n)
	}
}

func TestHistoryCapability(t *testing.T) {
	e := newTestEnv(t)
	id := e.mustInvoke(t, salesA, "opportunity", "create", `{"name":"h"}`)["id"].(string)
	e.mustInvoke(t, adminUser, "opportunity", "update", `{"id":"`+id+`","row_version":1,"secret":"s1"}`)
	e.mustInvoke(t, salesA, "opportunity", "update", `{"id":"`+id+`","row_version":2,"name":"h2","total":"3.00"}`)
	e.mustInvoke(t, salesA, "opportunity", "update", `{"id":"`+id+`","row_version":3,"name":"h3"}`)
	res := e.mustInvoke(t, salesA, "opportunity", "history", `{"id":"`+id+`","limit":2}`)
	list := res["items"].([]any)
	if len(list) != 2 || res["hasMore"] != true || res["nextCursor"] == nil {
		t.Fatalf("%v", res)
	}
	first := list[0].(map[string]any)
	ch := first["changes"].(map[string]any)
	if first["action"] != "update" || first["actor_id"] != salesA.String() || len(ch) != 1 || ch["name"] == nil {
		t.Fatalf("%v", first)
	}
	more := e.mustInvoke(t, salesA, "opportunity", "history", `{"id":"`+id+`","cursor":"`+res["nextCursor"].(string)+`"}`)
	last := more["items"].([]any)
	if len(last) != 2 || more["hasMore"] != false {
		t.Fatalf("%v", more)
	}
	// 不可读字段（secret 对 sales 被 deny）的变更不返回
	if ch := last[0].(map[string]any)["changes"].(map[string]any); len(ch) != 0 {
		t.Fatalf("不可读字段: %v", last)
	}
	if a := e.mustInvoke(t, adminUser, "opportunity", "history", `{"id":"`+id+`"}`)["items"].([]any); a[2].(map[string]any)["changes"].(map[string]any)["secret"] == nil {
		t.Fatalf("admin: %v", a)
	}
	// 不可读的记录：404
	if _, err := e.invoke(t, salesB, "opportunity", "history", `{"id":"`+id+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	// 没有 history 权限：403
	e.svc.d.Decider = fakeDecider{noExtra: map[string]bool{"history": true}}
	if _, err := e.invoke(t, salesA, "opportunity", "history", `{"id":"`+id+`"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
}
