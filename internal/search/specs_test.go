package search

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

func TestSearchSpecShape(t *testing.T) {
	sp := (&Service{}).Spec("crm")
	if sp.ID != "crm.search" || sp.Scope != contract.ScopeApp || sp.App != "crm" || sp.Kind != contract.KindQuery ||
		sp.Tier != contract.TierCore || sp.Risk != contract.RiskLow || sp.Confirm != contract.ConfirmNone ||
		!sp.Expose.MCP || !sp.Expose.UI || sp.Handler == nil || sp.Title == "" || sp.Description == "" {
		t.Fatalf("%+v", sp)
	}
	in := contracttest.CompileSchemaT(t, sp.ID+"/input", sp.Input)
	contracttest.CompileSchemaT(t, sp.ID+"/output", sp.Output)
	for _, ex := range sp.Examples {
		if err := contracttest.ValidateJSON(in, ex.Input); err != nil {
			t.Errorf("示例: %v", err)
		}
	}
	for _, bad := range []string{`{}`, `{"query":""}`, `{"query":"a","limit":51}`, `{"query":"a","x":1}`} {
		var v any
		json.Unmarshal([]byte(bad), &v)
		if contracttest.ValidateValue(in, v) == nil {
			t.Errorf("应拒绝 %s", bad)
		}
	}
}

func TestSearchSpecHandler(t *testing.T) {
	f := newFixture(t)
	r1, _, _, _ := f.seed(t)
	sp := f.svc.Spec(f.app)
	res, err := sp.Handler(context.Background(), &contract.Call{CapabilityID: sp.ID, Principal: f.principal(f.alice), Args: json.RawMessage(`{"query":"采购合同","limit":5}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := contracttest.ValidateValue(contracttest.CompileSchemaT(t, sp.ID+"/output", sp.Output), res.Value); err != nil {
		t.Fatalf("输出不符合 outputSchema: %v", err)
	}
	out := res.Value.(*Result)
	if len(out.Results) != 1 || out.Results[0].ID != r1 {
		t.Fatalf("%+v", out)
	}
	if _, err := sp.Handler(context.Background(), &contract.Call{Principal: f.principal(f.alice), Args: json.RawMessage(`[`)}); err == nil {
		t.Fatal("非法参数应报错")
	}
}
