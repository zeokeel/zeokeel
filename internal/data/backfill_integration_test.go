package data

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// 第 6.11.1 节第 4 条：字段处于 backfilling 时，get 对 _calc_rev 落后的行现场计算公式后返回。
func TestGetComputesBackfillingFormulas(t *testing.T) {
	e := newTestEnv(t)
	deal := e.app.Object("deal")
	id := e.seed(t, "deal", salesA, rec{"name": "x", "stage": "lead"}).String() // 直接插入：plain 为 NULL、_calc_rev = 0
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id+`"}`); got["plain"] != nil {
		t.Fatalf("未回填时返回存储值: %v", got)
	}
	deal.CalcRev = 1
	deal.Field("plain").Backfilling = true
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id+`"}`); got["plain"] != "x!" {
		t.Fatalf("现场计算: %v", got)
	}
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id+`","fields":["name"]}`); len(got) != 0 && got["plain"] != nil {
		t.Fatalf("未请求的字段不返回: %v", got)
	}
	e.svc.d.Decider = fakeDecider{readDeny: []string{"plain"}}
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id+`"}`); got["plain"] != nil {
		t.Fatalf("不可读字段不返回: %v", got)
	}
	e.svc.d.Decider = fakeDecider{}
	// _calc_rev 已是新版本的行不重算
	e.exec(t, `UPDATE app_`+e.key+`.deal SET _calc_rev = 1, plain = 'stored' WHERE id = '`+id+`'`)
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id+`"}`); got["plain"] != "stored" {
		t.Fatalf("%v", got)
	}
}

func (e *testEnv) exec(t *testing.T, sqlText string) {
	t.Helper()
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sqlText)
		return err
	})
}

// 第 6.11.1 节第 4 条：处于 backfilling 的汇总字段，get 对 _calc_rev 落后的行现场计算（系统上下文：
// 不可见的子记录同样计入，软删除的不计入），依赖它的公式随之重算。
func TestGetComputesBackfillingRollups(t *testing.T) {
	e := newTestEnv(t)
	deal := e.app.Object("deal")
	id := e.seed(t, "deal", salesA, rec{"name": "x", "stage": "lead"})
	e.seed(t, "deal_line", salesA, rec{"deal": id, "subtotal": "10.00"})
	e.seed(t, "deal_line", salesB, rec{"deal": id, "subtotal": "5.50"})
	e.seed(t, "deal_line", salesA, rec{"deal": id, "subtotal": "100.00", "deleted_at": time.Now()})
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id.String()+`"}`); got["lines_total"] != "0.00" {
		t.Fatalf("未回填时返回存储值: %v", got["lines_total"])
	}
	deal.CalcRev = 1
	deal.Field("lines_total").Backfilling = true
	deal.Field("lines_count").Backfilling = true
	got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id.String()+`"}`)
	if got["lines_total"] != "15.50" || got["lines_count"] != float64(2) || got["grand"] != "31.00" {
		t.Fatalf("现场汇总: %v", got)
	}
	// 只请求部分字段
	got = e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id.String()+`","fields":["name","lines_count"]}`)
	if _, ok := got["lines_total"]; ok || got["lines_count"] != float64(2) {
		t.Fatalf("只返回请求的字段: %v", got)
	}
	// 带过滤条件（x-zeokeel-rollup.filter，第 8.6 节汇总过滤子集）
	deal.Field("lines_total").Rollup.Filter = "child.subtotal > 6.0"
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id.String()+`"}`); got["lines_total"] != "10.00" || got["grand"] != "20.00" {
		t.Fatalf("带过滤的现场汇总: %v", got)
	}
	// 读事务在现场计算后恢复了用户会话：后续查询仍按用户的行级范围
	if q := items(e.mustInvoke(t, salesB, "deal", "query", `{}`)); len(q) != 0 {
		t.Fatalf("salesB 不应看到 salesA 的交易: %v", q)
	}
	// _calc_rev 已是新版本的行不重算
	e.exec(t, `UPDATE app_`+e.key+`.deal SET _calc_rev = 1 WHERE id = '`+id.String()+`'`)
	if got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id.String()+`"}`); got["lines_total"] != "0.00" {
		t.Fatalf("%v", got)
	}
}
