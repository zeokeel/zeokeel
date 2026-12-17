package federation

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 一次性密钥输入（第 10.1.1 节）：clientSecret、apiKey 声明为 SecretInput，审计中为 "***"。
func TestFederationSecretInput(t *testing.T) {
	svc, err := New(Deps{DB: nilBeginner{}, HTTP: testDoer(t), Cipher: nopCipher{}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"platform.federation.register":    {"clientSecret", "apiKey"},
		"platform.federation.update":      {"clientSecret", "apiKey"},
		"platform.federation.set_api_key": {"apiKey"},
	}
	for _, sp := range svc.Specs() {
		if w, ok := want[sp.ID]; ok && !slices.Equal(sp.SecretInput, w) {
			t.Errorf("%s 的 SecretInput = %v，want %v", sp.ID, sp.SecretInput, w)
		}
	}
	c := &contract.Call{Args: json.RawMessage(`{"id":"x","token2":"plain"}`), SecretInput: []string{"token2"}}
	if got := string(store.AuditArgs(c)); strings.Contains(got, "plain") {
		t.Fatalf("审计参数: %s", got)
	}
}
