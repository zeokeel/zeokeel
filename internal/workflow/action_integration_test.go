package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func actionResource(name, id, spec string) string {
	return `{"apiVersion":"paas.example.com/v1","kind":"Action","metadata":{"name":"` + name + `","id":"` + id + `"},"spec":` + spec + `}`
}

func scriptResource(name, id, src string) string {
	b, _ := json.Marshal(src)
	return `{"apiVersion":"paas.example.com/v1","kind":"Script","metadata":{"name":"` + name + `","id":"` + id + `"},"spec":{"language":"javascript","source":` + string(b) + `}}`
}

func TestActionScriptInnerCalls(t *testing.T) {
	te := newTestEnv(t)
	te.caps[te.app+".opp.get"] = [2]bool{true, false}
	te.caps[te.app+".opp.update"] = [2]bool{false, true}
	te.publish(t, 1,
		actionResource("bump", "act_b", `{"object":"opp","kind":"mutation","run":{"script":"bump"}}`),
		actionResource("peek", "act_p", `{"object":"opp","kind":"query","run":{"script":"bump"}}`),
		scriptResource("bump", "scr_b", `async function main(ctx, input) {
		  const o = await ctx.call("`+te.app+`.opp.get", {id: ctx.record.id});
		  await ctx.call("`+te.app+`.opp.update", {id: ctx.record.id, n: input.n});
		  ctx.log("done");
		  return {ok: true, got: o.id};
		}`))
	caller := &contract.Principal{UserID: uuid.New(), ClientID: "web-console", Channel: contract.ChannelUI}
	rec := uuid.New()
	call := &contract.Call{CapabilityID: te.app + ".opp.bump", Principal: caller, Args: json.RawMessage(`{"id":"` + rec.String() + `","n":3}`),
		IdempotencyKey: "k1", RequestID: "req-1"}
	res, err := te.e.RunAction(context.Background(), te.app, "bump", call)
	if err != nil {
		t.Fatal(err)
	}
	if v := res.Value.(map[string]any); v["ok"] != true || v["got"] != "r1" {
		t.Fatalf("%+v", v)
	}
	calls := te.inv.Calls()
	if len(calls) != 2 || calls[0].P.Channel != contract.ChannelWorkflow || calls[0].P.UserID != caller.UserID || calls[0].Args["idempotency_key"] != nil {
		t.Fatalf("%+v", calls)
	}
	outer := OuterCallID(call)
	if calls[1].Args["idempotency_key"] != innerKey(outer, 2) || calls[1].Args["n"] != 3.0 {
		t.Fatalf("内部 mutation 幂等键 = sha256(外层调用 ID:序号): %+v", calls[1].Args)
	}
	if outer != OuterCallID(&contract.Call{CapabilityID: call.CapabilityID, Principal: caller, IdempotencyKey: "k1", RequestID: "other"}) {
		t.Fatal("带幂等键时外层调用 ID 与请求 ID 无关")
	}
	// query 动作只能调用 query 能力
	_, err = te.e.RunAction(context.Background(), te.app, "peek", &contract.Call{CapabilityID: te.app + ".opp.peek", Principal: caller,
		Args: json.RawMessage(`{"id":"` + rec.String() + `","n":1}`), RequestID: "req-2"})
	if contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
}

func TestActionWorkflowQueryOnly(t *testing.T) {
	te := newTestEnv(t)
	te.caps[te.app+".x.update"] = [2]bool{false, true}
	te.publish(t, 1,
		actionResource("calc", "act_c", `{"kind":"query","run":{"workflow":"calc"}}`),
		actionResource("save", "act_s", `{"kind":"mutation","run":{"workflow":"calc"}}`),
		wfResource("calc", "flw_c", flowSpec(te.app, "", `[{"c": {"call": "zeokeel", "with": {"capability": "`+te.app+`.x.update", "args": {"v": "${ input.v }"}}}}, {"s": {"set": {"r": "${ input.v }"}}}]`)))
	caller := &contract.Principal{UserID: uuid.New(), ClientID: "mcp-x", Channel: contract.ChannelMCP}
	_, err := te.e.RunAction(context.Background(), te.app, "calc", &contract.Call{CapabilityID: te.app + ".calc", Principal: caller, Args: json.RawMessage(`{"v":1}`), RequestID: "a"})
	if contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("query 动作调用 mutation 应 forbidden: %v", err)
	}
	res, err := te.e.RunAction(context.Background(), te.app, "save", &contract.Call{CapabilityID: te.app + ".save", Principal: caller, Args: json.RawMessage(`{"v":2}`), RequestID: "b"})
	if err != nil || res.Value.(map[string]any)["r"] != 2.0 {
		t.Fatal(res, err)
	}
}
