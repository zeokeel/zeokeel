package query

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// crossAppEnv 给 opportunity 加一个跨应用引用 hr_customer → hr.customer（与本应用的 customer 同名，验证不会误用本地对象）。
func crossAppEnv() *Env {
	env := testEnv()
	o := env.App.Object("opportunity")
	o.Fields = append(o.Fields, &model.Field{ID: "fld_hrc", Name: "hr_customer", Type: model.TypeRef,
		Ref: &model.Ref{Object: "customer", App: "hr"}})
	return env
}

// 跨应用引用的 expand 不 JOIN 本应用的表，由调用方通过目标应用的 get 能力展开（第 5.5.3 节）。
func TestCrossAppExpandIsDeferred(t *testing.T) {
	env := crossAppEnv()
	p, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"),
		&Request{Fields: []string{"hr_customer"}, Expand: []string{"hr_customer"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.SQL, "JOIN") || strings.Contains(p.SQL, "__title") {
		t.Fatalf("跨应用 expand 不应 JOIN：%s", p.SQL)
	}
	cs := p.CrossAppExpand()
	if len(cs) != 1 || cs[0].Name != "hr_customer" || cs[0].Ref.App != "hr" {
		t.Fatalf("CrossAppExpand = %+v", cs)
	}
	page, err := p.decodeRows([][]any{{[]byte(`"01900000-0000-7000-8000-000000000001"`), []byte(`1`), []byte(`"01900000-0000-7000-8000-0000000000e1"`)}})
	if err != nil {
		t.Fatal(err)
	}
	if v := page.Items[0]["hr_customer"]; v != "01900000-0000-7000-8000-0000000000e1" {
		t.Fatalf("解码后保留目标 ID：%#v", v)
	}
	g, err := CompileGet(context.Background(), env, env.App.Object("opportunity"),
		&GetRequest{ID: "01900000-0000-7000-8000-000000000001", Expand: []string{"hr_customer", "customer"}})
	if err != nil {
		t.Fatal(err)
	}
	if cs := g.CrossAppExpand(); len(cs) != 1 || cs[0].Name != "hr_customer" {
		t.Fatalf("get CrossAppExpand = %+v", cs)
	}
}

// <跨应用 ref>.<目标字段> 过滤不支持（目标在其他应用，第 7.2.1 节的 EXISTS 只适用于同应用）。
func TestCrossAppRefPathFilterRejected(t *testing.T) {
	env := crossAppEnv()
	_, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"),
		&Request{Filter: &Filter{Field: "hr_customer.name", Op: "eq", Value: json.RawMessage(`"x"`)}})
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeInvalidInput || !strings.Contains(ce.Message, "跨应用") {
		t.Fatalf("err = %v", err)
	}
	// 按 ID 过滤照常可用
	if _, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"),
		&Request{Filter: &Filter{Field: "hr_customer", Op: "eq", Value: json.RawMessage(`"01900000-0000-7000-8000-0000000000e1"`)}}); err != nil {
		t.Fatal(err)
	}
}

// 按跨应用 ref 分组：不 JOIN，值为 {id, title: null}。
func TestCrossAppRefGroupBy(t *testing.T) {
	env := crossAppEnv()
	p, err := CompileAggregate(context.Background(), env, env.App.Object("opportunity"),
		&AggRequest{GroupBy: []GroupBy{{Field: "hr_customer"}}, Metrics: []Metric{{Fn: "count", As: "n"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.SQL, "JOIN") {
		t.Fatalf("不应 JOIN：%s", p.SQL)
	}
	out, err := p.decodeRows([][]any{{[]byte(`"01900000-0000-7000-8000-0000000000e1"`), []byte(`2`)}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if want := `{"items":[{"hr_customer":{"id":"01900000-0000-7000-8000-0000000000e1","title":null},"n":2}]}`; string(b) != want {
		t.Fatalf("got %s", b)
	}
}
