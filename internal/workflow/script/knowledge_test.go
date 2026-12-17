package script

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"
)

// ctx API 说明与运行时实际提供的成员一致（第 5.9.2 节）：新增成员而说明未更新时测试失败。
func TestCtxMembersMatchRuntime(t *testing.T) {
	res := runOK(t, Request{Source: `function main(ctx) { return Object.keys(ctx); }`, RecordID: "r1",
		User: User{ID: "u", PrimaryDepartment: "d"}})
	var got []string
	if err := json.Unmarshal(res.Output, &got); err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	var want []string
	for _, m := range CtxMembers {
		want = append(want, m.Name)
	}
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("ctx 成员 %v，说明 %v", got, want)
	}
}

func TestKnowledgeTextCoversCtx(t *testing.T) {
	txt := KnowledgeText()
	for _, m := range CtxMembers {
		if !strings.Contains(txt, m.Usage) {
			t.Errorf("缺少 %s", m.Usage)
		}
	}
	for _, s := range []string{"main(ctx, input)", "100", "10000", "require"} {
		if !strings.Contains(txt, s) {
			t.Errorf("缺少 %q", s)
		}
	}
}
