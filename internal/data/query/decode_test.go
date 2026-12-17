package query

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

func TestDecodeRowsValuesVisibilityExpandTruncate(t *testing.T) {
	env := testEnv()
	p, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"),
		&Request{Fields: []string{"total", "secret", "customer", "note", "score"}, Expand: []string{"customer"}, Limit: 1,
			Sort: []SortItem{{Field: "total", Dir: "desc"}}})
	if err != nil {
		t.Fatal(err)
	}
	// 列：id, row_version, total, secret, secret.__visible, customer, customer.__title, customer.__ok, note, score, __k1
	long := strings.Repeat("长", 501)
	row := func(id string, vis bool, ok bool) []any {
		return []any{[]byte(`"` + id + `"`), []byte(`3`), []byte(`100000.50`), []byte(`"s"`), vis,
			[]byte(`"01900000-0000-7000-8000-0000000000c1"`), []byte(`"某客户"`), ok, []byte(`"` + long + `"`), nil, []byte(`100000.50`)}
	}
	page, err := p.decodeRows([][]any{row("01900000-0000-7000-8000-000000000001", true, true), row("01900000-0000-7000-8000-000000000002", false, false)})
	if err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("%+v", page)
	}
	b, _ := json.Marshal(page.Items[0])
	want := `{"_truncated":["note"],"customer":{"id":"01900000-0000-7000-8000-0000000000c1","title":"某客户"},"id":"01900000-0000-7000-8000-000000000001","note":"` +
		strings.Repeat("长", 500) + `","row_version":3,"secret":"s","total":"100000.50"}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	// 游标可被下一次请求接受
	next := page.NextCursor
	if _, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"),
		&Request{Sort: []SortItem{{Field: "total", Dir: "desc"}}, Cursor: &next}); err != nil {
		t.Fatal(err)
	}
	c, err := decodeCursor(fakeSigner{}, next, p.digest, 1)
	if err != nil || string(c.Values[0]) != `100000.50` || c.ID != "01900000-0000-7000-8000-000000000001" {
		t.Fatalf("%+v %v", c, err)
	}
	// 不可读字段省略、expand 不可读目标
	page, err = p.decodeRows([][]any{row("01900000-0000-7000-8000-000000000002", false, false)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(page.Items[0])
	if strings.Contains(string(b), `"secret"`) || !strings.Contains(string(b), `"customer":{"_forbidden":true,"id":"01900000-0000-7000-8000-0000000000c1"}`) {
		t.Fatal(string(b))
	}
	if page.HasMore || page.NextCursor != "" {
		t.Fatal("没有更多")
	}
}

func TestDecodeGetNoTruncate(t *testing.T) {
	env := testEnv()
	p, err := CompileGet(context.Background(), env, env.App.Object("opportunity"), &GetRequest{ID: "01900000-0000-7000-8000-000000000001", Fields: []string{"note"}})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", 600)
	page, err := p.decodeRows([][]any{{[]byte(`"01900000-0000-7000-8000-000000000001"`), []byte(`1`), []byte(`"` + long + `"`)}})
	if err != nil {
		t.Fatal(err)
	}
	if page.Items[0]["note"] != long || page.Items[0]["_truncated"] != nil {
		t.Fatal(page.Items[0])
	}
}

// 目标可读但标题不可读或为空时省略 title（第 10.4.4 节）。
func TestDecodeExpandTitleOmittedWhenNull(t *testing.T) {
	env := testEnv()
	p, err := CompileGet(context.Background(), env, env.App.Object("opportunity"),
		&GetRequest{ID: "01900000-0000-7000-8000-000000000001", Fields: []string{"customer"}, Expand: []string{"customer"}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := p.decodeRows([][]any{{[]byte(`"01900000-0000-7000-8000-000000000001"`), []byte(`1`),
		[]byte(`"01900000-0000-7000-8000-0000000000c1"`), nil, true}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(page.Items[0]["customer"])
	if string(b) != `{"id":"01900000-0000-7000-8000-0000000000c1"}` {
		t.Fatal(string(b))
	}
}

// 第 5.5.4 节：由 JSON Schema type: number 推断的 decimal（JSONNumber）以数字表示；显式 decimal / money 为十进制字符串。
func TestJSONReprInferredNumber(t *testing.T) {
	n := json.Number("100.5")
	if got := jsonRepr(&model.Field{Type: model.TypeDecimal}, n); got != "100.5" {
		t.Fatalf("显式 decimal 应为字符串：%#v", got)
	}
	if got := jsonRepr(&model.Field{Type: model.TypeDecimal, JSONNumber: true}, n); got != n {
		t.Fatalf("type: number 推断的 decimal 应保持数字：%#v", got)
	}
}

// 过滤值：type: number 推断的 decimal 接受数字（与其 JSON 表示一致），显式 decimal 仍只接受十进制字符串。
func TestScalarInferredNumber(t *testing.T) {
	c := &compiler{}
	if v, err := c.scalar(&model.Field{Name: "amount", Type: model.TypeDecimal, JSONNumber: true}, model.TypeDecimal, json.Number("1.5")); err != nil || v != "1.5" {
		t.Fatalf("数字过滤值：%v %v", v, err)
	}
	if _, err := c.scalar(&model.Field{Name: "amount", Type: model.TypeDecimal}, model.TypeDecimal, json.Number("1.5")); err == nil {
		t.Fatal("显式 decimal 不接受数字")
	}
}
