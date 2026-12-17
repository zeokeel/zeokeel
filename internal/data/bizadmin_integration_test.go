package data

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 业务管理员（第 8.3.1 节，ADR-240）：经 RLS 读全部行（会话变量额外含 rol_admin），写入管道不给写权限；
// 可以删除他人的评论；流转 roles 不豁免。
func TestBizAdminReadsAllButCannotWrite(t *testing.T) {
	e := newTestEnv(t)
	a := e.seed(t, "opportunity", salesA, rec{"name": "A", "secret": "s"})
	e.seed(t, "opportunity", salesB, rec{"name": "B", "secret": "s"})
	got := items(e.mustInvoke(t, bizAdmin, "opportunity", "query", `{"limit":200}`))
	if len(got) != 2 || got[0]["secret"] != "s" {
		t.Fatalf("业务管理员应读到全部行与字段：%v", got)
	}
	if _, err := e.invoke(t, bizAdmin, "opportunity", "get", `{"id":"`+a.String()+`"}`); err != nil {
		t.Fatal(err)
	}
	_, err := e.invoke(t, bizAdmin, "opportunity", "update", `{"id":"`+a.String()+`","row_version":1,"name":"x"}`)
	if codeOf(err) != contract.CodeForbidden {
		t.Fatalf("业务管理员不能修改：%v", err)
	}
	if _, err := e.invoke(t, bizAdmin, "opportunity", "delete", `{"id":"`+a.String()+`","row_version":1}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("业务管理员不能删除：%v", err)
	}
	if r := e.row(t, "opportunity", a); r["name"] != "A" || r["deleted_at"] != nil {
		t.Fatalf("%v", r)
	}
}

func TestBizAdminDeletesOthersComment(t *testing.T) {
	e := newTestEnv(t)
	d := e.seed(t, "deal", salesA, rec{"name": "c", "stage": "lead"}).String()
	m, err := e.appCall(t, salesA, "comment.create", `{"object":"deal","record_id":"`+d+`","body":"hi"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.appCall(t, salesB, "comment.delete", `{"id":"`+m["id"].(string)+`"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("其他业务用户不能删除：%v", err)
	}
	if _, err := e.appCall(t, bizAdmin, "comment.delete", `{"id":"`+m["id"].(string)+`"}`); err != nil {
		t.Fatalf("业务管理员可以删除他人评论：%v", err)
	}
}
