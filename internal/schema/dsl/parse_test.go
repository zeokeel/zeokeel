package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleApp = `# 应用
apiVersion: zeokeel.com/v1
kind: Application
metadata:
  name: crm
  title: 客户关系管理
spec:
  timezone: Asia/Shanghai
  mcp:
    stage: off
---
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: opportunity
  title: 商机
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name:
        type: string
        title: 商机名称   # 注释
        maxLength: 200
      amount: {type: string, title: 金额, x-zeokeel-type: money, default: 0.10}
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-ref: {object: customer}
`

func TestParseMultiDoc(t *testing.T) {
	docs, ds := Parse([]byte(sampleApp))
	if len(ds) != 0 {
		t.Fatalf("diags: %v", ds)
	}
	if len(docs) != 2 {
		t.Fatalf("docs = %d", len(docs))
	}
	app, ok := docs[0].Resource.(*Application)
	if !ok {
		t.Fatalf("doc0 = %T", docs[0].Resource)
	}
	if app.Metadata.Name != "crm" || app.Spec.MCP.Stage != "off" || app.Spec.Timezone != "Asia/Shanghai" {
		t.Fatalf("app = %+v", app)
	}
	if docs[0].Kind() != KindApplication || docs[0].Name() != "crm" {
		t.Fatal("Kind/Name")
	}
	obj := docs[1].Resource.(*Object)
	if got := strings.Join(obj.Spec.Schema.Properties.Names(), ","); got != "name,amount,customer" {
		t.Fatalf("字段顺序 = %s", got)
	}
	if obj.Field("amount").Default != json.Number("0.10") {
		t.Fatalf("数字字面量应保留原文: %#v", obj.Field("amount").Default)
	}
	if !strings.HasPrefix(docs[1].Source, "apiVersion: zeokeel.com/v1\nkind: Object") {
		t.Fatalf("Source = %q", docs[1].Source[:40])
	}
	if !strings.Contains(docs[1].Source, "# 注释") {
		t.Fatal("原始文本应保留注释")
	}
	if docs[1].StartLine != 12 {
		t.Fatalf("StartLine = %d", docs[1].StartLine)
	}
	// JSON 保持键顺序
	if !strings.Contains(string(docs[1].JSON), `"properties":{"name":`) {
		t.Fatalf("JSON = %s", docs[1].JSON)
	}
}

func TestParsePositions(t *testing.T) {
	docs, _ := Parse([]byte(sampleApp))
	cases := []struct {
		doc       int
		ptr       string
		line, col int
	}{
		{0, "", 2, 1},
		{0, "/spec/mcp/stage", 10, 5},
		{1, "/spec/schema/properties/name/maxLength", 26, 9},
		{1, "/spec/schema/required/0", 21, 16},
		{1, "/spec/schema/properties/amount/x-zeokeel-type", 27, 41},
		{1, "/spec/schema/properties/name/nonexistent", 23, 7}, // 退回到最近的祖先
	}
	for _, c := range cases {
		p := docs[c.doc].Pos(c.ptr)
		if p.Line != c.line || p.Column != c.col {
			t.Errorf("doc%d %q = %d:%d; want %d:%d", c.doc, c.ptr, p.Line, p.Column, c.line, c.col)
		}
	}
}

func TestParseSyntaxError(t *testing.T) {
	src := "apiVersion: zeokeel.com/v1\nkind: Object\nmetadata:\n  name: [a\n---\nkind: X\n"
	docs, ds := Parse([]byte(src))
	if !ds.HasErrors() || ds[0].Step != 1 || ds[0].Code != CodeSyntax || ds[0].Line == 0 {
		t.Fatalf("ds = %+v", ds)
	}
	_ = docs
}

func TestParseDuplicateKey(t *testing.T) {
	_, ds := Parse([]byte("apiVersion: a.b/v1\nkind: Object\nkind: Role\n"))
	if !ds.HasErrors() || ds[0].Line != 3 {
		t.Fatalf("ds = %+v", ds)
	}
}

func TestParseJSONInput(t *testing.T) {
	src := `{"apiVersion":"zeokeel.com/v1","kind":"Role","metadata":{"name":"sales","title":"销售"},"spec":{"permissions":[{"objects":["a"],"actions":["read"]}]}}`
	docs, ds := Parse([]byte(src))
	if len(ds) != 0 || len(docs) != 1 {
		t.Fatalf("%v %d", ds, len(docs))
	}
	r := docs[0].Resource.(*Role)
	if r.Spec.Permissions[0].Actions[0] != "read" {
		t.Fatal("Role")
	}
}

func TestParseAliasesAndEmptyDocs(t *testing.T) {
	src := "---\n# 只有注释\n---\napiVersion: zeokeel.com/v1\nkind: Role\nmetadata: &m\n  name: sales\n  title: 销售\nspec:\n  members: {departments: [], groups: []}\n"
	docs, ds := Parse([]byte(src))
	if len(ds) != 0 || len(docs) != 1 {
		t.Fatalf("%v %d", ds, len(docs))
	}
	if docs[0].Index != 0 || docs[0].StartLine != 4 {
		t.Fatalf("index=%d start=%d", docs[0].Index, docs[0].StartLine)
	}
}

func TestParseUnknownKind(t *testing.T) {
	docs, ds := Parse([]byte("apiVersion: zeokeel.com/v1\nkind: Foo\nmetadata: {name: x, title: y}\n"))
	if len(ds) != 0 || docs[0].Resource != nil || docs[0].Kind() != "Foo" {
		t.Fatalf("未知 kind 应留给第 2 步报错: %v %v", ds, docs[0].Resource)
	}
}

func TestParseNonMappingRoot(t *testing.T) {
	docs, ds := Parse([]byte("- a\n- b\n"))
	if len(ds) != 0 || docs[0].Resource != nil {
		t.Fatalf("%v", ds)
	}
}

func TestParseBlockScalar(t *testing.T) {
	docs, _ := Parse([]byte("kind: Script\nspec:\n  source: |\n    a\n    b\n  x: >-\n    c\n    d\n"))
	if string(docs[0].JSON) != `{"kind":"Script","spec":{"source":"a\nb\n","x":"c d"}}` {
		t.Fatalf("%s", docs[0].JSON)
	}
}

func TestParseMergeAndErrors(t *testing.T) {
	docs, ds := Parse([]byte("base: &b {x: 1, y: 2}\nm:\n  <<: *b\n  y: 3\n"))
	if len(ds) != 0 || string(docs[0].JSON) != `{"base":{"x":1,"y":2},"m":{"y":3,"x":1}}` {
		t.Fatalf("%v %s", ds, docs[0].JSON)
	}
	for src, msg := range map[string]string{
		"a: .inf\n":               "不支持的数值",
		"a: *nope\n":              "",
		"m:\n  <<: 1\n":           "合并键",
		"? [a, b]\n: 1\n":         "",
		"a: 1\nb: [1, 2]\na: 2\n": "",
	} {
		_, ds := Parse([]byte(src))
		if !ds.HasErrors() || !strings.Contains(ds.Error(), msg) {
			t.Errorf("%q: %v", src, ds)
		}
	}
}

func TestPropertiesJSONRoundTrip(t *testing.T) {
	var ps Properties
	if err := json.Unmarshal([]byte(`{"b":{"type":"string"},"a":{"type":"integer"}}`), &ps); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(ps)
	if err != nil || string(b) != `{"b":{"type":"string"},"a":{"type":"integer"}}` {
		t.Fatalf("%s %v", b, err)
	}
	if err := json.Unmarshal([]byte(`[1]`), &ps); err == nil {
		t.Fatal("非对象应报错")
	}
}

func TestViewColumnJSON(t *testing.T) {
	var cs []ViewColumn
	if err := json.Unmarshal([]byte(`["a", {"field": "b", "width": 120}]`), &cs); err != nil {
		t.Fatal(err)
	}
	if cs[0].Field != "a" || cs[1].Field != "b" || *cs[1].Width != 120 {
		t.Fatal(cs)
	}
	if err := json.Unmarshal([]byte(`[1]`), &cs); err == nil {
		t.Fatal("非法列")
	}
}

// 单独的回车符（CR，不是 CRLF 的一部分）：YAML 把它当换行，平台按 LF 计算位置会错位（模糊测试发现 AssignIDs 越界），
// 直接报语法错误；CRLF 照常解析。
func TestParseRejectsBareCR(t *testing.T) {
	docs, ds := Parse([]byte("kind: Role\rmetadata: {0}"))
	if len(docs) != 0 || !ds.HasErrors() {
		t.Fatalf("应报错：docs=%d diags=%v", len(docs), ds)
	}
	d := ds.Errors()[0]
	if d.Code != CodeSyntax || d.Line != 1 || d.Column != 11 || !strings.Contains(d.Message, "回车") {
		t.Fatalf("诊断 = %+v", d)
	}
	if _, _, ds := AssignIDs([]byte("kind: Role\rmetadata: {0}")); !ds.HasErrors() {
		t.Fatal("AssignIDs 应返回诊断而不是崩溃")
	}
	if _, ds := Parse([]byte("kind: Role\r\nmetadata:\r\n  name: r\r\n")); ds.HasErrors() {
		t.Fatalf("CRLF 应能解析：%v", ds)
	}
}
