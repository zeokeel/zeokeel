package data

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// ADR-091：SLA 写回字段以系统身份写入（跳过字段可写性），走公式、历史（action sla）与 record.updated 事件；
// ADR-101：同汇总字段（第 7.7 节），不递增 row_version、不更新 updated_at——平台计算的只读字段变化不让用户与流程的乐观锁失效。
func TestSetSLAFields(t *testing.T) {
	e := newTestEnv(t)
	owner := uuid.Must(uuid.NewV7())
	id := e.seed(t, "opportunity", owner, rec{"name": "工单", "total": "10.00"})
	ctx := context.Background()
	before := e.appRows(t, `SELECT jsonb_build_object('u', updated_at::text) FROM APP.opportunity WHERE id = $1`, id)
	if err := e.svc.SetSLAFields(ctx, e.app, "opportunity", id, map[string]any{"note": "breached", "close_date": "2026-12-31"}); err != nil {
		t.Fatal(err)
	}
	got := e.appRows(t, `SELECT jsonb_build_object('note', note, 'd', close_date::text, 'row_version', row_version, 'u', updated_at::text) FROM APP.opportunity WHERE id = $1`, id)
	if got[0]["note"] != "breached" || got[0]["d"] != "2026-12-31" || got[0]["row_version"] != float64(1) || got[0]["u"] != before[0]["u"] {
		t.Fatalf("写回：%v", got)
	}
	if n := e.countRows(t, `SELECT count(*) FROM SYS.record_history WHERE record_id = $1 AND action = 'sla'`, id); n != 1 {
		t.Fatalf("应写一条 action=sla 的历史：%d", n)
	}
	if n := e.countRows(t, `SELECT count(*) FROM SYS.outbox WHERE event->>'type' LIKE '%.record.updated' AND event->'data'->'record'->>'id' = $1`, id.String()); n != 1 {
		t.Fatalf("应发出 record.updated：%d", n)
	}
	// 值未变化时不写
	if err := e.svc.SetSLAFields(ctx, e.app, "opportunity", id, map[string]any{"note": "breached"}); err != nil {
		t.Fatal(err)
	}
	if n := e.countRows(t, `SELECT count(*) FROM SYS.record_history WHERE record_id = $1`, id); n != 1 {
		t.Fatalf("未变化不应再写历史：%d", n)
	}
	// 记录已删除：忽略
	deleted := e.seed(t, "opportunity", owner, rec{"name": "已删", "deleted_at": "2026-01-01T00:00:00Z", "deleted_by": owner})
	if err := e.svc.SetSLAFields(ctx, e.app, "opportunity", deleted, map[string]any{"note": "x"}); err != nil {
		t.Fatalf("已删除的记录应忽略：%v", err)
	}
	if err := e.svc.SetSLAFields(ctx, e.app, "nope", id, map[string]any{"note": "x"}); err == nil {
		t.Fatal("对象不存在应报错")
	}
}
