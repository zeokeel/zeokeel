package query

import (
	"strings"
	"testing"
)

// TestQueryRecentlyDeletedByMe：站点 "最近删除"（ADR-116）的查询——includeDeleted、按系统列 deleted_at / deleted_by
// 过滤（$me）、按 deleted_at 倒序——能编译，且 deleted_by 的 $me 绑定为当前用户。
func TestQueryRecentlyDeletedByMe(t *testing.T) {
	p, err := compileQueryJSON(t, `{"fields":["id","name","deleted_at"],"includeDeleted":true,`+
		`"filter":{"and":[{"field":"deleted_at","op":"is_null","value":false},{"field":"deleted_by","op":"eq","value":"$me"}]},`+
		`"sort":[{"field":"deleted_at","dir":"desc"}],"limit":50}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`t."deleted_at" IS NOT NULL`, `t."deleted_by" = $`, `ORDER BY t."deleted_at" DESC`} {
		if !strings.Contains(p.SQL, s) {
			t.Fatalf("缺少 %s：%s", s, p.SQL)
		}
	}
	if strings.Contains(p.SQL, `t."deleted_at" IS NULL AND`) {
		t.Fatalf("includeDeleted 时不应只查未删除的记录：%s", p.SQL)
	}
	found := false
	for _, a := range p.Args {
		if a == testUser {
			found = true
		}
	}
	if !found {
		t.Fatalf("$me 未绑定为当前用户：%#v", p.Args)
	}
}
