package registry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeSealer 模拟以平台 DEK 加密冻结参数中的一次性输入（生产为 crypto.Keyring + dek_platform_secrets）。
type fakeSealer struct{}

func (fakeSealer) Seal(p string) (string, error) { return "v1:k:n:" + reverse(p), nil }
func (fakeSealer) Open(c string) (string, error) {
	return reverse(strings.TrimPrefix(c, "v1:k:n:")), nil
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

func secretInputSpec() contract.CapabilitySpec {
	s := platformSpec("platform.secret.put", contract.KindMutation, contract.RiskHigh)
	s.Confirm = contract.ConfirmHuman
	s.SecretInput = []string{"amount"}
	return s
}

func TestBuildChecksSecretInput(t *testing.T) {
	s := secretInputSpec()
	s.SecretInput = []string{"nope"}
	if _, err := Build(s); err == nil || !strings.Contains(err.Error(), "SecretInput") {
		t.Fatalf("SecretInput 字段必须是 inputSchema 的顶层属性: %v", err)
	}
	s = secretInputSpec()
	s.Confirm = contract.ConfirmApproval
	if _, err := Build(s); err == nil || !strings.Contains(err.Error(), "SecretInput") {
		t.Fatalf("审批型确认的能力不能声明 SecretInput（冻结参数进入审批实例）: %v", err)
	}
	c := mustBuild(t, secretInputSpec())
	if len(c.SecretInput) != 1 || c.SecretInput[0] != "amount" {
		t.Fatalf("SecretInput: %v", c.SecretInput)
	}
}

func newSecretEnv(t *testing.T, sealer Sealer) *env {
	t.Helper()
	e := newEnv(t, []contract.CapabilitySpec{secretInputSpec()})
	e.reg.deps.Sealer = sealer
	return e
}

// 待确认记录中一次性输入加密保存，确认执行时解密后交给 handler（第 10.6.3 节）。
func TestSecretInputSealedInConfirmation(t *testing.T) {
	e := newSecretEnv(t, fakeSealer{})
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.secret.put", json.RawMessage(`{"name":"k","amount":"12345"}`))), contract.CodeConfirmationRequired)
	conf := e.store.confs[confirmID(t, ce)]
	if strings.Contains(string(conf.Args), "12345") {
		t.Fatalf("冻结参数不得含明文: %s", conf.Args)
	}
	var frozen map[string]any
	_ = json.Unmarshal(conf.Args, &frozen)
	if frozen["amount"] != SealedPrefix+`v1:k:n:"54321"` || frozen["name"] != "k" {
		t.Fatalf("冻结参数: %s", conf.Args)
	}
	res, err := e.reg.InvokeConfirmed(ctx, uiP(), "platform.secret.put", conf.Args, conf.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	got := e.handled[len(e.handled)-1]
	if !strings.Contains(string(got.Args), `"amount":"12345"`) {
		t.Fatalf("确认执行时应解密: %s", got.Args)
	}
	if len(got.SecretInput) != 1 || got.SecretInput[0] != "amount" {
		t.Fatalf("Call.SecretInput 供领域包审计脱敏: %v", got.SecretInput)
	}
	if got.ArgsHash != conf.ArgsHash {
		t.Fatal("解密后的参数哈希应与冻结时一致（幂等）")
	}
}

func TestSecretInputWithoutSealer(t *testing.T) {
	e := newSecretEnv(t, nil)
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.secret.put", json.RawMessage(`{"name":"k","amount":"1"}`))), contract.CodeUnavailable)
	if len(e.store.confs) != 0 {
		t.Fatal("不能加密时不创建确认")
	}
}

// 不需要确认时直接执行，Call.SecretInput 同样带上；冻结参数中伪造的密文不会被解密（只在确认执行时解密）。
func TestSecretInputDirectCall(t *testing.T) {
	s := secretInputSpec()
	s.Confirm = contract.ConfirmNone
	s.Risk = contract.RiskMedium
	e := newEnv(t, []contract.CapabilitySpec{s})
	e.reg.deps.Sealer = fakeSealer{}
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.secret.put", json.RawMessage(`{"name":"k","amount":"`+SealedPrefix+`v1:k:n:1"}`)); err == nil {
		t.Fatal("pattern 校验应拒绝（普通调用不解密）")
	}
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.secret.put", json.RawMessage(`{"name":"k","amount":"7"}`)); err != nil {
		t.Fatal(err)
	}
	if got := e.handled[len(e.handled)-1]; len(got.SecretInput) != 1 {
		t.Fatalf("SecretInput: %v", got.SecretInput)
	}
}

var _ = context.Background
