package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 审计参数：Call.SecretInput 列出的参数替换为 "***"（第 10.8 节），其余按敏感键规则脱敏。
func TestAuditArgsMasksSecretInput(t *testing.T) {
	c := &contract.Call{Args: json.RawMessage(`{"name":"k","value":"s3cret","password":"p"}`), SecretInput: []string{"value"}}
	got := string(store.AuditArgs(c))
	if strings.Contains(got, "s3cret") || strings.Contains(got, `"p"`) || !strings.Contains(got, `"name":"k"`) {
		t.Fatalf("审计参数: %s", got)
	}
}

// 一次性输入的能力声明 SecretInput（第 10.1.1 节）。
func TestSecretInputDeclarations(t *testing.T) {
	s, _ := New(Deps{DB: noDB{}})
	want := map[string][]string{
		"platform.idp.create": {"secret"}, "platform.idp.update": {"secret"},
		"platform.user.create": {"password"}, "platform.user.reset_password": {"password"},
	}
	for id, fields := range want {
		sp, ok := s.Spec(id)
		if !ok || !slicesEqual(sp.SecretInput, fields) {
			t.Fatalf("%s 的 SecretInput = %v，want %v", id, sp.SecretInput, fields)
		}
	}
	sec := NewAppSecrets(AppSecretsOptions{}).Specs("crm")
	for _, sp := range sec {
		if sp.ID == "crm.secret.set" && !slicesEqual(sp.SecretInput, []string{"value"}) {
			t.Fatalf("secret.set 的 SecretInput: %v", sp.SecretInput)
		}
	}
}

func TestConfirmationViewMasksSealedArgs(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	c := newConfirmation(e.admin.UserID, contract.ClientWebConsole, "platform.idp.create", `{"name":"AD","secret":"`+SealedArgPrefix+`v1:dek:n:x"}`)
	if err := e.svc.CreateConfirmation(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	out := e.mustInvoke(t, e.admin, "platform.confirmation.view", map[string]any{"id": c.ID.String()})
	args := out["args"].(map[string]any)
	if args["secret"] != "***" || args["name"] != "AD" {
		t.Fatalf("确认页不展示密文: %v", args)
	}
}
