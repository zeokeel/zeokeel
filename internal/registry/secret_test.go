package registry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const secretOutput = `{"type":"object","properties":{"id":{"type":"string"},"password":{"type":"string"}},"required":["id"]}`

func secretSpec(replayed bool) contract.CapabilitySpec {
	s := mutationSpec("crm", "crm.bi.credentials.reset", contract.VerbOther)
	s.Output = json.RawMessage(secretOutput)
	s.Examples = []contract.Example{{Title: "示例", Input: json.RawMessage(`{"name":"甲"}`)}}
	s.SecretOutput = []string{"password"}
	s.Risk = contract.RiskLow
	s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"id": "r1", "password": "p@ss"}, Replayed: replayed}, nil
	}
	return s
}

func TestBuildSecretOutputMustBeOutputProperty(t *testing.T) {
	s := secretSpec(false)
	c, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.SecretOutput) != 1 || c.SecretOutput[0] != "password" {
		t.Fatalf("SecretOutput = %v", c.SecretOutput)
	}
	s.SecretOutput = []string{"nope"}
	if _, err := Build(s); err == nil || !strings.Contains(err.Error(), "SecretOutput") {
		t.Fatalf("不在 outputSchema 顶层属性中的 SecretOutput 应拒绝：%v", err)
	}
}

func TestSecretOutputFirstCallReturnsSecret(t *testing.T) {
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{secretSpec(false)}})
	res, err := e.reg.Invoke(ctx, uiP(), "crm.bi.credentials.reset", json.RawMessage(`{"name":"甲"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Value.(map[string]any)["password"] != "p@ss" {
		t.Fatalf("首次结果返回密钥：%+v", res)
	}
}

func TestSecretOutputRedactedOnReplay(t *testing.T) {
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{secretSpec(true)}})
	res, err := e.reg.Invoke(ctx, uiP(), "crm.bi.credentials.reset", json.RawMessage(`{"name":"甲","idempotency_key":"k"}`))
	if err != nil {
		t.Fatal(err)
	}
	v := res.Value.(map[string]any)
	if v["password"] != SecretMask || v["id"] != "r1" {
		t.Fatalf("重放结果中的密钥应替换为 ***：%+v", v)
	}
	if !strings.Contains(res.Text, "只返回一次") || res.Meta["secretOmitted"] == nil {
		t.Fatalf("重放提示：%q %v", res.Text, res.Meta)
	}
}

func TestSecretOutputRedactedOnConfirmedReplay(t *testing.T) {
	s := secretSpec(false)
	s.Risk, s.Confirm = contract.RiskHigh, contract.ConfirmHuman
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{s}})
	args := json.RawMessage(`{"name":"甲","idempotency_key":"k1"}`)
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.bi.credentials.reset", args)), contract.CodeConfirmationRequired)
	// 即使确认结果意外保存了密钥，重放也不得返回。
	e.store.setConfStatus(confirmID(t, ce), ConfirmationExecuted, `{"id":"r1","password":"leaked"}`)
	res, err := e.reg.Invoke(ctx, uiP(), "crm.bi.credentials.reset", args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Value.(map[string]any)["password"] != SecretMask || !strings.Contains(res.Text, "只返回一次") {
		t.Fatalf("res = %+v", res)
	}
}

func TestRedactSecretsNonObject(t *testing.T) {
	if v := RedactSecrets([]any{1}, []string{"password"}); v.([]any)[0] != 1 {
		t.Fatal("非对象原样返回")
	}
	type out struct {
		ID     string `json:"id"`
		Secret string `json:"clientSecret,omitempty"`
	}
	v := RedactSecrets(&out{ID: "a", Secret: "s"}, []string{"clientSecret"}).(map[string]any)
	if v["clientSecret"] != SecretMask || v["id"] != "a" {
		t.Fatalf("结构体结果：%v", v)
	}
	v = RedactSecrets(&out{ID: "a"}, []string{"clientSecret"}).(map[string]any)
	if _, ok := v["clientSecret"]; ok {
		t.Fatal("不存在的字段不补出")
	}
}
