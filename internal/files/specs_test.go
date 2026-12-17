package files

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

func TestSpecsShape(t *testing.T) {
	specs := (&Service{}).Specs("crm")
	want := map[string]struct {
		kind contract.Kind
		tier contract.Tier
	}{
		"crm.file.upload":       {contract.KindMutation, contract.TierCore},
		"crm.file.get":          {contract.KindQuery, contract.TierCore},
		"crm.file.extract_text": {contract.KindQuery, contract.TierCore},
	}
	if len(specs) != len(want) {
		t.Fatalf("能力数 %d", len(specs))
	}
	for _, sp := range specs {
		w, ok := want[sp.ID]
		if !ok {
			t.Fatalf("多余的能力 %s", sp.ID)
		}
		if sp.Kind != w.kind || sp.Tier != w.tier || sp.Scope != contract.ScopeApp || sp.App != "crm" ||
			sp.Risk != contract.RiskLow || sp.Confirm != contract.ConfirmNone || sp.Handler == nil || sp.Title == "" || sp.Description == "" {
			t.Errorf("%s: %+v", sp.ID, sp)
		}
		if !sp.Expose.MCP || !sp.Expose.UI {
			t.Errorf("%s 应同时暴露给 MCP 与界面", sp.ID)
		}
		in := contracttest.CompileSchemaT(t, sp.ID+"/input", sp.Input)
		contracttest.CompileSchemaT(t, sp.ID+"/output", sp.Output)
		if len(sp.Examples) == 0 {
			t.Errorf("%s 缺少示例", sp.ID)
		}
		for _, ex := range sp.Examples {
			if err := contracttest.ValidateJSON(in, ex.Input); err != nil {
				t.Errorf("%s 示例不符合 inputSchema: %v", sp.ID, err)
			}
		}
	}
}

func specByID(specs []contract.CapabilitySpec, id string) contract.CapabilitySpec {
	for _, s := range specs {
		if s.ID == id {
			return s
		}
	}
	return contract.CapabilitySpec{}
}

func TestSpecHandlers(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	specs := f.svc.Specs(f.app)
	call := func(id string, args any) (*contract.Result, error) {
		b, _ := json.Marshal(args)
		return specByID(specs, id).Handler(ctx, &contract.Call{CapabilityID: id, Principal: f.principal(f.user), Args: b})
	}
	body := []byte("能力上传")
	res, err := call(f.app+".file.upload", map[string]any{"object": "contract", "field": "scan", "name": "a.txt", "size": len(body), "mime": "text/plain",
		"contentBase64": "6IO95Yqb5LiK5Lyg"})
	if err != nil {
		t.Fatal(err)
	}
	up := res.Value.(*UploadResult)
	out := contracttest.CompileSchemaT(t, "file.upload/output", specByID(specs, f.app+".file.upload").Output)
	if err := contracttest.ValidateValue(out, res.Value); err != nil {
		t.Errorf("upload 输出不符合 outputSchema: %v", err)
	}
	res, err = call(f.app+".file.get", map[string]any{"fileId": up.FileID})
	if err != nil {
		t.Fatal(err)
	}
	if err := contracttest.ValidateValue(
		contracttest.CompileSchemaT(t, "file.get/output", specByID(specs, f.app+".file.get").Output), res.Value); err != nil {
		t.Errorf("get 输出不符合 outputSchema: %v", err)
	}
	if err := f.svc.RunExtraction(ctx, f.app, up.FileID); err != nil {
		t.Fatal(err)
	}
	res, err = call(f.app+".file.extract_text", map[string]any{"fileId": up.FileID})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Value.(*TextResult); r.Text != string(body) {
		t.Fatalf("%+v", r)
	}
	if err := contracttest.ValidateValue(
		contracttest.CompileSchemaT(t, "file.extract_text/output", specByID(specs, f.app+".file.extract_text").Output), res.Value); err != nil {
		t.Errorf("extract_text 输出: %v", err)
	}
	if _, err := call(f.app+".file.get", map[string]any{"fileId": "bad"}); codeOf(err) != contract.CodeInvalidInput {
		t.Errorf("非法参数: %v", err)
	}
}

// 所有 mutation 必须声明 Idempotent（第 10.7 节；registry 拒绝未声明的 mutation）。
func TestUploadIsIdempotent(t *testing.T) {
	for _, sp := range (&Service{}).Specs("crm") {
		if sp.Kind == contract.KindMutation && !sp.Idempotent {
			t.Errorf("%s 是 mutation，必须 Idempotent = true", sp.ID)
		}
		if sp.Idempotent {
			var sch struct {
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			}
			if err := json.Unmarshal(sp.Input, &sch); err != nil {
				t.Fatal(err)
			}
			if _, ok := sch.Properties["idempotency_key"]; !ok {
				t.Errorf("%s 的 inputSchema 必须声明可选的 idempotency_key", sp.ID)
			}
			for _, r := range sch.Required {
				if r == "idempotency_key" {
					t.Errorf("%s 的 idempotency_key 必须可选", sp.ID)
				}
			}
		}
	}
}
