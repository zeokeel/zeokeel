package data

import (
	"context"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 5.7.2、11.4.3 节：由流程发起的调用（ctx 中带链深度）产生的事件带 zeokeeldepth；用户直接操作的不带（视为 0）。
func TestEventsCarryChainDepth(t *testing.T) {
	e := newTestEnv(t)
	if _, err := e.invokeCtx(contract.WithChainDepth(context.Background(), 2), t, salesA, "opportunity", "create", `{"name":"流程建的"}`); err != nil {
		t.Fatal(err)
	}
	e.mustInvoke(t, salesA, "opportunity", "create", `{"name":"用户建的"}`)
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.record.created' ORDER BY id`)
	if len(ev) != 2 || ev[0]["zeokeeldepth"] != 2.0 {
		t.Fatalf("流程事件: %v", ev)
	}
	if _, ok := ev[1]["zeokeeldepth"]; ok {
		t.Fatalf("用户事件不带深度: %v", ev[1])
	}
}
