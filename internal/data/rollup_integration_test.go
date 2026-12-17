package data

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/run"
)

func (e *testEnv) recalcs(t *testing.T, id uuid.UUID) []map[string]any {
	t.Helper()
	return e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1 AND action = 'recalc' ORDER BY at, id`, id)
}

func TestRollupRecalculation(t *testing.T) {
	e := newTestEnv(t)
	cust := e.seed(t, "customer", salesB, rec{"name": "不可见客户"}) // 对 salesA 不可见
	d1 := e.seed(t, "deal", salesA, rec{"name": "d1", "stage": "lead", "customer": cust})
	d2 := e.seed(t, "deal", salesA, rec{"name": "d2", "stage": "lead"})
	before := e.row(t, "deal", d1)

	l1 := e.mustInvoke(t, salesA, "deal_line", "create", `{"label":"a","deal":"`+d1.String()+`","subtotal":"10.00"}`)["id"].(string)
	r := e.row(t, "deal", d1)
	if r["lines_total"] != 10.0 || r["lines_count"] != 1.0 || r["grand"] != 20.0 {
		t.Fatalf("汇总: %v", r)
	}
	if r["row_version"] != before["row_version"] || r["updated_at"] != before["updated_at"] {
		t.Fatalf("汇总不递增 row_version、不更新 updated_at: %v", r)
	}
	if c := e.row(t, "customer", cust); c["deal_total"] != 10.0 {
		t.Fatalf("向上一层汇总: %v", c)
	}
	h := e.recalcs(t, d1)
	if len(h) != 1 || h[0]["actor_id"] != salesA.String() {
		t.Fatalf("recalc 历史: %v", h)
	}
	deal := e.app.Object("deal")
	ch := h[0]["changes"].(map[string]any)
	if len(ch) != 3 || ch[deal.Field("lines_total").ID] == nil || ch[deal.Field("lines_count").ID] == nil || ch[deal.Field("grand").ID] == nil {
		t.Fatalf("changes 只含汇总与重算的公式: %v", ch)
	}
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.record.updated' AND event->>'subject' = $1`, e.key+"/deal")
	if len(ev) != 1 || fmt.Sprint(ev[0]["data"].(map[string]any)["changes"].(map[string]any)["grand"]) != "[<nil> 20.00]" {
		t.Fatalf("事件: %v", ev)
	}
	if len(e.recalcs(t, cust)) != 1 {
		t.Fatal("客户的 recalc 历史")
	}

	e.mustInvoke(t, salesA, "deal_line", "create", `{"label":"b","deal":"`+d1.String()+`","subtotal":"5.50"}`)
	if r := e.row(t, "deal", d1); r["lines_total"] != 15.5 || r["lines_count"] != 2.0 || r["grand"] != 31.0 {
		t.Fatalf("%v", r)
	}
	// 不涉及汇总字段的修改不触发重算
	e.mustInvoke(t, salesA, "deal_line", "update", `{"id":"`+l1+`","row_version":1,"label":"a2"}`)
	if n := len(e.recalcs(t, d1)); n != 2 {
		t.Fatalf("无关修改不应重算: %d", n)
	}
	// 被汇总字段变化
	e.mustInvoke(t, salesA, "deal_line", "update", `{"id":"`+l1+`","row_version":2,"subtotal":"1.00"}`)
	if r := e.row(t, "deal", d1); r["lines_total"] != 6.5 {
		t.Fatalf("%v", r)
	}
	// 换父记录：新旧父记录都重算
	e.mustInvoke(t, salesA, "deal_line", "update", `{"id":"`+l1+`","row_version":3,"deal":"`+d2.String()+`"}`)
	if r1, r2 := e.row(t, "deal", d1), e.row(t, "deal", d2); r1["lines_total"] != 5.5 || r2["lines_total"] != 1.0 || r2["lines_count"] != 1.0 {
		t.Fatalf("%v %v", r1, r2)
	}
	// 删除、恢复
	e.mustInvoke(t, salesA, "deal_line", "delete", `{"id":"`+l1+`","row_version":4}`)
	if r := e.row(t, "deal", d2); r["lines_total"] != 0.0 || r["lines_count"] != 0.0 {
		t.Fatalf("删除: %v", r)
	}
	e.mustInvoke(t, salesA, "deal_line", "restore", `{"id":"`+l1+`"}`)
	if r := e.row(t, "deal", d2); r["lines_total"] != 1.0 {
		t.Fatalf("恢复: %v", r)
	}
	// 级联删除父记录：子记录随之删除
	e.mustInvoke(t, salesA, "deal", "delete", `{"id":"`+d2.String()+`","row_version":1}`)
	if r := e.row(t, "deal_line", l1); r["deleted_at"] == nil {
		t.Fatalf("级联: %v", r)
	}
}

// 并发写入同一父记录的子记录：汇总函数在父记录行上串行化，结果正确。
func TestRollupConcurrent(t *testing.T) {
	e := newTestEnv(t)
	d := e.seed(t, "deal", salesA, rec{"name": "并发", "stage": "lead"})
	spec := e.specOf(t, "deal_line", "create")
	g, ctx := run.WithContext(context.Background())
	for i := 0; i < 8; i++ {
		g.Go(fmt.Sprintf("line-%d", i), func(context.Context) error {
			_, err := spec.Handler(ctx, normalizedCall(principal(salesA), spec.ID, []byte(fmt.Sprintf(`{"deal":"%s","subtotal":"%d.25"}`, d, i))))
			return err
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	// 0.25×8 + (0+…+7) = 30
	if r := e.row(t, "deal", d); r["lines_count"] != 8.0 || r["lines_total"] != 30.0 || r["grand"] != 60.0 {
		t.Fatalf("%v", r)
	}
}
