package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 5.9 节：动作执行体的输入、身份、幂等键、链深度与输出校验。
func TestActionScriptContextAndInputs(t *testing.T) {
	te := newTestEnv(t)
	te.caps[te.app+".x.get"] = [2]bool{true, false}
	te.publish(t, 1,
		actionResource("obj", "act_o", `{"object":"opp","kind":"mutation","run":{"script":"echo"}}`),
		actionResource("appl", "act_a", `{"kind":"query","run":{"script":"echo"}}`),
		actionResource("ghost", "act_g", `{"kind":"query","run":{"script":"nope"}}`),
		scriptResource("echo", "scr_e", `async function main(ctx, input) {
		  await ctx.call("`+te.app+`.x.get", {});
		  return {input: input, record: ctx.record === undefined ? null : ctx.record, user: ctx.user.id, now: ctx.now};
		}`))
	caller := &contract.Principal{UserID: uuid.New(), ClientID: "mcp-c", Channel: contract.ChannelMCP, Scopes: []string{"x"}}
	rec := uuid.NewString()
	ctx := contract.WithChainDepth(context.Background(), 2)
	res, err := te.e.RunAction(ctx, te.app, "obj", &contract.Call{CapabilityID: te.app + ".opp.obj", Principal: caller,
		Args: json.RawMessage(`{"id":"` + rec + `","a":1,"idempotency_key":"k"}`), IdempotencyKey: "k", RequestID: "r"})
	if err != nil {
		t.Fatal(err)
	}
	v := res.Value.(map[string]any)
	in := v["input"].(map[string]any)
	if _, ok := in["id"]; ok || in["a"] != 1.0 || in["idempotency_key"] != nil {
		t.Fatalf("对象级动作的脚本输入不含 id 与 idempotency_key: %v", in)
	}
	if v["record"].(map[string]any)["id"] != rec || v["user"] != caller.UserID.String() || v["now"] == "" {
		t.Fatalf("%v", v)
	}
	c := te.inv.Calls()[0]
	if c.P.UserID != caller.UserID || c.P.ClientID != "mcp-c" || c.P.Channel != contract.ChannelWorkflow || c.P.App != te.app {
		t.Fatalf("内部调用以调用者身份、ChannelWorkflow 执行: %+v", c.P)
	}
	if c.Args["idempotency_key"] != nil {
		t.Fatal("query 能力调用不带幂等键")
	}
	if contract.ChainDepth(c.Ctx) != 3 {
		t.Fatalf("内部调用的链深度 = 外层 + 1，得到 %d", contract.ChainDepth(c.Ctx))
	}
	res, err = te.e.RunAction(context.Background(), te.app, "appl", &contract.Call{CapabilityID: te.app + ".appl", Principal: caller,
		Args: json.RawMessage(`{"id":"keep"}`), RequestID: "r2"})
	if err != nil {
		t.Fatal(err)
	}
	if v := res.Value.(map[string]any); v["record"] != nil || v["input"].(map[string]any)["id"] != "keep" {
		t.Fatalf("应用级动作没有 ctx.record，输入原样: %v", v)
	}
	if _, err := te.e.RunAction(context.Background(), te.app, "missing", &contract.Call{Principal: caller}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	if _, err := te.e.RunAction(context.Background(), te.app, "ghost", &contract.Call{Principal: caller}); contract.AsError(err).Code != contract.CodeInternal {
		t.Fatalf("%v", err)
	}
}

func TestOuterCallIDWithoutKeyIsRequestID(t *testing.T) {
	c := &contract.Call{CapabilityID: "crm.x", Principal: &contract.Principal{UserID: uuid.New()}, RequestID: "req-9"}
	if OuterCallID(c) != "req-9" {
		t.Fatal(OuterCallID(c))
	}
	if innerKey("o", 1) == innerKey("o", 2) || len(innerKey("o", 1)) != 64 {
		t.Fatal("内部键按序号区分，hex sha256")
	}
}

// 第 5.9.1 节：Action.spec.output 给出时，返回值必须符合它，否则返回 internal。
func TestActionOutputValidated(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1,
		actionResource("good", "act_g", `{"kind":"query","output":{"type":"object","properties":{"n":{"type":"number"}},"required":["n"]},"run":{"script":"s"}}`),
		actionResource("bad", "act_b", `{"kind":"query","output":{"type":"object","properties":{"n":{"type":"number"}},"required":["n"]},"run":{"script":"t"}}`),
		actionResource("wbad", "act_w", `{"kind":"query","output":{"type":"object","required":["n"]},"run":{"workflow":"w"}}`),
		scriptResource("s", "scr_s", `function main(ctx, input) { return {n: 1}; }`),
		scriptResource("t", "scr_t", `function main(ctx, input) { return {n: "x"}; }`),
		wfResource("w", "flw_w", flowSpec(te.app, "", `[{"s": {"set": {"m": 1}}}]`)))
	caller := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelUI}
	if _, err := te.e.RunAction(context.Background(), te.app, "good", &contract.Call{Principal: caller, RequestID: "1"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"bad", "wbad"} {
		if _, err := te.e.RunAction(context.Background(), te.app, a, &contract.Call{Principal: caller, RequestID: "2" + a}); contract.AsError(err).Code != contract.CodeInternal {
			t.Fatalf("%s: %v", a, err)
		}
	}
}

// run.workflow：流程输入为动作参数，对象级动作另含 id。
func TestActionWorkflowInputHasID(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1,
		actionResource("o", "act_o", `{"object":"opp","kind":"query","run":{"workflow":"w"}}`),
		wfResource("w", "flw_w", flowSpec(te.app, "", `[{"s": {"set": {"id": "${ input.id }", "a": "${ input.a }"}}}]`)))
	caller := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelUI}
	res, err := te.e.RunAction(context.Background(), te.app, "o", &contract.Call{Principal: caller, Args: json.RawMessage(`{"id":"r1","a":2}`), RequestID: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if v := res.Value.(map[string]any); v["id"] != "r1" || v["a"] != 2.0 {
		t.Fatal(v)
	}
}
