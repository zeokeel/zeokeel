package data

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func (e *testEnv) appCall(t *testing.T, u interface{ String() string }, id, args string) (map[string]any, error) {
	t.Helper()
	specs, err := e.svc.AppCapabilities(e.app)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		if s.ID != e.key+"."+id {
			continue
		}
		in, err := compileSchema(s.ID+"/in", s.Input)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateJSON(in, []byte(args)); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, err.Error())
		}
		uid := principal(adminUser)
		uid.UserID = uuidOf(u.String())
		res, err := s.Handler(context.Background(), normalizedCall(uid, s.ID, []byte(args)))
		if err != nil {
			return nil, err
		}
		b, _ := jsonMarshal(res.Value)
		out, err := compileSchema(s.ID+"/out", s.Output)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateJSON(out, b); err != nil {
			t.Fatalf("%s 输出不符合 outputSchema: %v（%s）", s.ID, err, b)
		}
		var m map[string]any
		_ = jsonUnmarshal(b, &m)
		return m, nil
	}
	t.Fatalf("能力 %s 不存在", id)
	return nil, nil
}

func TestComments(t *testing.T) {
	e := newTestEnv(t)
	d := e.seed(t, "deal", salesA, rec{"name": "c", "stage": "lead"}).String()
	other := e.seed(t, "deal", salesB, rec{"name": "o", "stage": "lead"}).String()
	mustApp := func(u interface{ String() string }, id, args string) map[string]any {
		t.Helper()
		m, err := e.appCall(t, u, id, args)
		if err != nil {
			t.Fatalf("%s %s: %v", id, args, err)
		}
		return m
	}
	c1 := mustApp(salesA, "comment.create", `{"object":"deal","record_id":"`+d+`","body":"请 @admin @B 看看","mentions":["`+adminUser.String()+`","`+salesB.String()+`"]}`)["id"].(string)
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.comment.created'`)
	if len(ev) != 1 {
		t.Fatalf("%v", ev)
	}
	data := ev[0]["data"].(map[string]any)
	if m := data["mentions"].([]any); len(m) != 1 || m[0] != adminUser.String() || ev[0]["subject"] != e.key+"/deal" {
		t.Fatalf("只通知可读的被提及用户: %v", ev[0])
	}
	// 回复（一层）
	r1 := mustApp(salesA, "comment.create", `{"object":"deal","record_id":"`+d+`","body":"回复","parent_id":"`+c1+`"}`)["id"].(string)
	if _, err := e.appCall(t, salesA, "comment.create", `{"object":"deal","record_id":"`+d+`","body":"再回复","parent_id":"`+r1+`"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("只允许一层回复: %v", err)
	}
	// 不可读的记录
	if _, err := e.appCall(t, salesA, "comment.create", `{"object":"deal","record_id":"`+other+`","body":"x"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	if _, err := e.appCall(t, salesB, "comment.list", `{"object":"deal","record_id":"`+d+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	if _, err := e.appCall(t, salesA, "comment.create", `{"object":"deal","record_id":"`+d+`","body":"`+strings.Repeat("长", 10001)+`"}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("长度: %v", err)
	}
	// 删除：只有作者或 admin
	if _, err := e.appCall(t, salesB, "comment.delete", `{"id":"`+c1+`"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
	mustApp(salesA, "comment.delete", `{"id":"`+c1+`"}`)
	mustApp(adminUser, "comment.delete", `{"id":"`+r1+`"}`)
	list := mustApp(salesA, "comment.list", `{"object":"deal","record_id":"`+d+`"}`)["items"].([]any)
	if len(list) != 2 {
		t.Fatalf("%v", list)
	}
	first := list[0].(map[string]any)
	if first["deleted"] != true || first["body"] != "评论已删除" || first["id"] != c1 {
		t.Fatalf("%v", first)
	}
	if list[1].(map[string]any)["parent_id"] != c1 {
		t.Fatalf("%v", list[1])
	}
}
