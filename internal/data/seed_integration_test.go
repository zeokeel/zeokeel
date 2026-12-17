package data

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// SeedWriter（第 6.20.5 节第 3 条）：经写入管道以系统上下文写入，created_by / owner_id 为调用者；
// runAutomations = false 时不写 outbox；校验失败返回 contract.Error（生成器据此换值重试）。
func TestSeedWriter(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	w := e.svc.SeedWriter(e.app, salesA, false)

	cust, err := w.Create(ctx, "customer", map[string]any{"name": "华东机械", "level": "A"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.Create(ctx, "opportunity", map[string]any{"name": "年度采购", "total": "1200.50", "customer": cust.String()})
	if err != nil {
		t.Fatal(err)
	}
	r := e.row(t, "opportunity", id)
	if r["created_by"] != salesA.String() || r["owner_id"] != salesA.String() {
		t.Fatalf("created_by / owner_id 应为调用者：%v", r)
	}
	if r["code"] == nil || r["double"] != 2401.0 {
		t.Fatalf("自动编号与公式应由写入管道生成：%v", r)
	}
	if n := e.countSys(t, "outbox", "true"); n != 0 {
		t.Fatalf("runAutomations = false 时不应写 outbox：%d", n)
	}
	if n := e.countSys(t, "audit", "capability_id = $1", e.key+".opportunity.create"); n != 1 {
		t.Fatalf("应写审计：%d", n)
	}

	// 校验规则失败 → contract.Error（validation_failed），不写入。
	_, err = w.Create(ctx, "opportunity", map[string]any{"name": "负数", "total": "-1"})
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeValidationFailed {
		t.Fatalf("%v", err)
	}
	// 未知字段 → contract.Error。
	_, err = w.Create(ctx, "opportunity", map[string]any{"name": "x", "nope": 1})
	if !errors.As(err, &ce) {
		t.Fatalf("%v", err)
	}
	if _, err := w.Create(ctx, "nope", map[string]any{}); !errors.As(err, &ce) || ce.Code != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}

	// Update 回填引用，不写 outbox。
	if err := w.Update(ctx, "opportunity", id, map[string]any{"note": "回填"}); err != nil {
		t.Fatal(err)
	}
	if r := e.row(t, "opportunity", id); r["note"] != "回填" || r["row_version"] != 2.0 {
		t.Fatalf("%v", r)
	}
	if n := e.countSys(t, "outbox", "true"); n != 0 {
		t.Fatalf("%d", n)
	}

	ids, err := w.IDs(ctx, "opportunity", 10)
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("%v %v", ids, err)
	}

	// runAutomations = true：照常产生事件。
	w2 := e.svc.SeedWriter(e.app, salesA, true)
	if _, err := w2.Create(ctx, "customer", map[string]any{"name": "北方贸易"}); err != nil {
		t.Fatal(err)
	}
	evs := e.sysRows(t, `SELECT event FROM SYS.outbox`)
	if len(evs) != 1 {
		t.Fatalf("%v", evs)
	}
	b, _ := json.Marshal(evs[0])
	var ev struct {
		Data struct {
			Actor struct{ ID string } `json:"actor"`
		} `json:"data"`
	}
	_ = json.Unmarshal(b, &ev)
	if ev.Data.Actor.ID != salesA.String() {
		t.Fatalf("%s", b)
	}
}
