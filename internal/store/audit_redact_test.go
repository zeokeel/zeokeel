package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计脱敏：platform 与 federation 原有敏感键清单的并集都必须脱敏（此前两处互缺，存在漏项）。
func TestRedactJSONSensitiveKeysUnion(t *testing.T) {
	raw := json.RawMessage(`{
		"name":"k",
		"password":"p1","new_password":"p2","newpassword":"p3","totp_secret":"p4",
		"secret":"s1","client_secret":"s2","clientsecret":"s3","api_key":"k1","apikey":"k2",
		"token":"t1","access_token":"t2","refresh_token":"t3","code":"c1","authorization":"a1",
		"nested":{"Password":"np","token":"nt","ok":"keep"},
		"list":[{"secret":"ls","keep":1}],
		"note":"保留"
	}`)
	got := string(RedactJSON(raw))
	for _, leaked := range []string{"p1", "p2", "p3", "p4", "s1", "s2", "s3", "k1", "k2", "t1", "t2", "t3", "c1", "a1", "np", "nt", "ls"} {
		if strings.Contains(got, `"`+leaked+`"`) {
			t.Fatalf("敏感值 %q 未脱敏: %s", leaked, got)
		}
	}
	for _, kept := range []string{`"name":"k"`, `"note":"保留"`, `"ok":"keep"`, `"keep":1`} {
		if !strings.Contains(got, kept) {
			t.Fatalf("非敏感字段 %s 被误删/改写: %s", kept, got)
		}
	}
	if got := string(RedactJSON(json.RawMessage(`{"PASSWORD":"x"}`))); strings.Contains(got, `"x"`) {
		t.Fatalf("大写敏感键未脱敏: %s", got)
	}
}

func TestRedactJSONEdgeCases(t *testing.T) {
	if got := string(RedactJSON(nil)); got != `{}` {
		t.Fatalf("空参数应返回 {}，got %s", got)
	}
	if got := string(RedactJSON(json.RawMessage(`{bad`))); got != `"***"` {
		t.Fatalf("非法 JSON 不应把原文写入审计，got %s", got)
	}
	if got := string(RedactJSON(json.RawMessage(`{"a":1}`))); got != `{"a":1}` {
		t.Fatalf("普通参数应原样保留，got %s", got)
	}
}

func TestAuditArgsMasksSecretInput(t *testing.T) {
	c := &contract.Call{Args: json.RawMessage(`{"name":"k","value":"s3cret","password":"p"}`), SecretInput: []string{"value"}}
	got := string(AuditArgs(c))
	if strings.Contains(got, "s3cret") || strings.Contains(got, `"p"`) || !strings.Contains(got, `"name":"k"`) {
		t.Fatalf("审计参数: %s", got)
	}
	c2 := &contract.Call{Args: json.RawMessage(`{"a":"1"}`), SecretInput: []string{"missing"}}
	if got := string(AuditArgs(c2)); got != `{"a":"1"}` {
		t.Fatalf("AuditArgs 不应改写普通参数: %s", got)
	}
}
