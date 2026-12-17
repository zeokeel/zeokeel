package schema

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

func TestVersionSummary(t *testing.T) {
	prev := json.RawMessage(`{"resources":[{"kind":"Object","metadata":{"name":"asset","id":"obj1"},"spec":{"a":1}},
		{"kind":"Form","metadata":{"name":"f","id":"frm1"},"spec":{}}]}`)
	cur := json.RawMessage(`{"resources":[{"kind":"Object","metadata":{"name":"asset","id":"obj1"},"spec":{"a":2}},
		{"kind":"Form","metadata":{"name":"f","id":"frm1"},"spec":{}},
		{"kind":"View","metadata":{"name":"v","id":"viw1"},"spec":{}}]}`)
	pj, err := json.Marshal(plan.Plan{Ops: []diff.Op{{Kind: diff.AddColumn, FieldID: "fld1", Table: "asset", Column: "grade"}},
		Blocked: []string{"历史计划中的阻止项不应出现在摘要中"}})
	if err != nil {
		t.Fatal(err)
	}
	got := versionSummary(prev, cur, pj)
	want := "本次发布：新增 1 个字段、新增 1 个视图，不影响已有数据。"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// 首个版本：没有上一版本；迁移计划缺失或无法解析时只按资源差异计数
	got = versionSummary(nil, cur, json.RawMessage(`not json`))
	want = "本次发布：新增 1 个对象、新增 1 个表单、新增 1 个视图，不影响已有数据。"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
