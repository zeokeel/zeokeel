package data

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func items(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, it := range m["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

func TestQueryRowLevelAndFieldPermissions(t *testing.T) {
	e := newTestEnv(t)
	for i := 0; i < 3; i++ {
		e.seed(t, "opportunity", salesA, rec{"name": fmt.Sprintf("A%d", i), "secret": "s", "total": "10.50"})
	}
	for i := 0; i < 2; i++ {
		e.seed(t, "opportunity", salesB, rec{"name": fmt.Sprintf("B%d", i), "secret": "s"})
	}
	got := items(e.mustInvoke(t, salesA, "opportunity", "query", `{}`))
	if len(got) != 3 {
		t.Fatalf("salesA 只能看到自己的 3 条: %v", got)
	}
	for _, it := range got {
		if _, ok := it["secret"]; ok {
			t.Fatal("secret 对 salesA 不可读，应省略")
		}
		if it["total"] != "10.50" || it["row_version"] != float64(1) {
			t.Fatalf("JSON 表示: %v", it)
		}
	}
	all := items(e.mustInvoke(t, adminUser, "opportunity", "query", `{"limit":200}`))
	if len(all) != 5 || all[0]["secret"] != "s" {
		t.Fatalf("admin: %v", all)
	}
	_, err := e.invoke(t, salesA, "opportunity", "query", `{"filter":{"field":"secret","op":"eq","value":"s"}}`)
	if codeOf(err) != contract.CodeForbidden {
		t.Fatalf("按不可读字段过滤: %v", err)
	}
	// 共享：salesB 的一条记录共享给 salesA 后可见（第 8.9 节）
	var shared uuid.UUID
	e.migrator(t, func(ctx context.Context, tx pgxTx) error {
		return tx.QueryRow(ctx, `SELECT id FROM app_`+e.key+`.opportunity WHERE name = 'B0'`).Scan(&shared)
	})
	e.migrator(t, func(ctx context.Context, tx pgxTx) error {
		_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`_sys.record_share VALUES ($1, $2, 'user', $3, 'read', $4, NULL, now())`,
			e.app.Object("opportunity").ID, shared, salesA, salesB)
		return err
	})
	if got := items(e.mustInvoke(t, salesA, "opportunity", "query", `{}`)); len(got) != 4 {
		t.Fatalf("共享后应看到 4 条: %d", len(got))
	}
}

func TestQueryFilterExpandAndCrossObject(t *testing.T) {
	e := newTestEnv(t)
	ca := e.seed(t, "customer", salesA, rec{"name": "华东客户", "level": "A"})
	cb := e.seed(t, "customer", salesB, rec{"name": "华南客户", "level": "A"})
	e.seed(t, "opportunity", salesA, rec{"name": "大单", "customer": ca, "stage": "won", "total": "300.00"})
	e.seed(t, "opportunity", salesA, rec{"name": "小单 50%", "customer": cb, "stage": "quoting", "total": "5.00"})
	e.seed(t, "opportunity", salesA, rec{"name": "无客户", "stage": "lost"})
	got := items(e.mustInvoke(t, salesA, "opportunity", "query",
		`{"filter":{"field":"customer.level","op":"eq","value":"A"},"expand":["customer"],"sort":[{"field":"total","dir":"desc"}]}`))
	// cb 属于 salesB，对 salesA 不可读：跨对象过滤视为不匹配
	if len(got) != 1 || got[0]["name"] != "大单" {
		t.Fatalf("%v", got)
	}
	c := got[0]["customer"].(map[string]any)
	if c["id"] != ca.String() || c["title"] != "华东客户" {
		t.Fatalf("expand: %v", c)
	}
	got = items(e.mustInvoke(t, salesA, "opportunity", "query", `{"expand":["customer"],"filter":{"field":"name","op":"contains","value":"50%"}}`))
	if len(got) != 1 {
		t.Fatalf("contains: %v", got)
	}
	c = got[0]["customer"].(map[string]any)
	if _, hasTitle := c["title"]; c["_forbidden"] != true || hasTitle {
		t.Fatalf("不可读目标: %v", c)
	}
	got = items(e.mustInvoke(t, salesA, "opportunity", "query",
		`{"filter":{"or":[{"field":"stage","op":"in","value":["won","lost"]},{"field":"total","op":"lt","value":"10"}]},"sort":[{"field":"name"}],"fields":["name"]}`))
	if len(got) != 3 || got[0]["name"] != "大单" || len(got[0]) != 3 {
		t.Fatalf("%v", got)
	}
	got = items(e.mustInvoke(t, salesA, "opportunity", "query", `{"filter":{"field":"customer","op":"is_null","value":true}}`))
	if len(got) != 1 || got[0]["name"] != "无客户" {
		t.Fatalf("%v", got)
	}
	got = items(e.mustInvoke(t, salesA, "opportunity", "query", `{"filter":{"field":"created_at","op":"relative_date","value":"today"}}`))
	if len(got) != 3 {
		t.Fatalf("relative_date today: %v", got)
	}
}

func TestQueryPaginationStable(t *testing.T) {
	e := newTestEnv(t)
	totals := []any{"5.00", nil, "5.00", "7.00", nil, "1.00", "7.00", "5.00"}
	dates := []any{"2026-12-01", nil, "2026-11-01", nil}
	for i := 0; i < 25; i++ {
		e.seed(t, "opportunity", salesA, rec{"name": fmt.Sprintf("n%02d", i), "total": totals[i%len(totals)], "close_date": dates[i%len(dates)]})
	}
	for _, sort := range []string{
		`[{"field":"total","dir":"desc"},{"field":"close_date","dir":"asc"}]`,
		`[{"field":"close_date","dir":"desc"},{"field":"total"}]`,
		`[{"field":"updated_at","dir":"desc"}]`,
		`[]`,
	} {
		full := items(e.mustInvoke(t, salesA, "opportunity", "query", `{"sort":`+sort+`,"limit":200,"fields":["name"]}`))
		if len(full) != 25 {
			t.Fatalf("full %d", len(full))
		}
		var paged []string
		cursor := ""
		for page := 0; page < 20; page++ {
			args := `{"sort":` + sort + `,"limit":4,"fields":["name"]`
			if cursor != "" {
				args += `,"cursor":"` + cursor + `"`
			}
			res := e.mustInvoke(t, salesA, "opportunity", "query", args+"}")
			for _, it := range items(res) {
				paged = append(paged, it["id"].(string))
			}
			if res["hasMore"] != true {
				break
			}
			cursor = res["nextCursor"].(string)
		}
		var want []string
		for _, it := range full {
			want = append(want, it["id"].(string))
		}
		if !slices.Equal(paged, want) {
			t.Fatalf("排序 %s：分页结果与一次查询不一致\n paged %v\n full  %v", sort, paged, want)
		}
	}
	// 游标与排序不一致
	res := e.mustInvoke(t, salesA, "opportunity", "query", `{"sort":[{"field":"total"}],"limit":2}`)
	_, err := e.invoke(t, salesA, "opportunity", "query", `{"sort":[{"field":"name"}],"limit":2,"cursor":"`+res["nextCursor"].(string)+`"}`)
	if codeOf(err) != contract.CodeInvalidInput {
		t.Fatal(err)
	}
}

func TestAggregateIntegration(t *testing.T) {
	e := newTestEnv(t)
	e.seed(t, "opportunity", salesA, rec{"name": "a", "stage": "won", "total": "100.10", "score": 1})
	e.seed(t, "opportunity", salesA, rec{"name": "b", "stage": "won", "total": "0.20", "score": 2})
	e.seed(t, "opportunity", salesA, rec{"name": "c", "stage": "lost", "total": "3.00", "score": 4})
	e.seed(t, "opportunity", salesB, rec{"name": "d", "stage": "won", "total": "1000.00"})
	res := e.mustInvoke(t, salesA, "opportunity", "aggregate",
		`{"groupBy":["stage"],"metrics":[{"fn":"count","as":"n"},{"fn":"sum","field":"total","as":"amount"},{"fn":"avg","field":"score","as":"avg_score"},{"fn":"max","field":"total","as":"top"}],"sort":[{"field":"amount","dir":"desc"}]}`)
	got := items(res)
	if len(got) != 2 || got[0]["stage"] != "won" || got[0]["n"] != float64(2) || got[0]["amount"] != "100.30" || got[0]["top"] != "100.10" {
		t.Fatalf("%v", got)
	}
	if got[0]["avg_score"] != "1.5000000000000000" {
		t.Fatalf("avg: %v", got[0]["avg_score"])
	}
	res = e.mustInvoke(t, adminUser, "opportunity", "aggregate", `{"metrics":[{"fn":"count","as":"n"},{"fn":"count_distinct","field":"owner_id","as":"owners"}],"having":{"field":"n","op":"gte","value":4}}`)
	if got := items(res); len(got) != 1 || got[0]["n"] != float64(4) || got[0]["owners"] != float64(2) {
		t.Fatalf("%v", got)
	}
	res = e.mustInvoke(t, salesA, "opportunity", "aggregate", `{"groupBy":[{"field":"created_at","trunc":"month"}],"metrics":[{"fn":"count","as":"n"}]}`)
	if got := items(res); len(got) != 1 || got[0]["n"] != float64(3) {
		t.Fatalf("%v", got)
	}
	_, err := e.invoke(t, salesA, "opportunity", "aggregate", `{"metrics":[{"fn":"max","field":"secret","as":"x"}]}`)
	if codeOf(err) != contract.CodeForbidden {
		t.Fatal(err)
	}
}

func TestGetIntegration(t *testing.T) {
	e := newTestEnv(t)
	long := ""
	for i := 0; i < 600; i++ {
		long += "字"
	}
	mine := e.seed(t, "opportunity", salesA, rec{"name": "mine", "note": long})
	other := e.seed(t, "opportunity", salesB, rec{"name": "other"})
	got := e.mustInvoke(t, salesA, "opportunity", "get", `{"id":"`+mine.String()+`"}`)
	if got["note"] != long || got["name"] != "mine" {
		t.Fatalf("get 不截断: %v", got["name"])
	}
	list := items(e.mustInvoke(t, salesA, "opportunity", "query", `{}`))
	if len([]rune(list[0]["note"].(string))) != 500 || list[0]["_truncated"] == nil {
		t.Fatal("列表截断")
	}
	if _, err := e.invoke(t, salesA, "opportunity", "get", `{"id":"`+other.String()+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("不可读记录: %v", err)
	}
	if _, err := e.invoke(t, salesA, "opportunity", "get", `{"id":"`+uuid.NewString()+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("不存在: %v", err)
	}
}

func TestReadContractExamples(t *testing.T) {
	e := newTestEnv(t)
	e.seed(t, "opportunity", adminUser, rec{"id": uuid.MustParse(ExampleRecordID), "name": "示例"})
	for _, v := range []string{"query", "get", "aggregate"} {
		checkExamples(context.Background(), t, e.spec(t, v), principal(adminUser))
	}
}
