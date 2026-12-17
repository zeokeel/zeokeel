package platform

import (
	"slices"
	"testing"
)

// 返回一次性密钥的平台能力声明 SecretOutput（第 10.1.1 节）。
func TestSecretOutputDeclared(t *testing.T) {
	s := &Service{d: Deps{}}
	want := map[string][]string{"platform.oauth.client.create": {"clientSecret"},
		"platform.token.create": {"token"}, "platform.token.service.create": {"token"},
		"platform.browser.session.start": {"token"}}
	for _, sp := range s.Specs() {
		if w, ok := want[sp.ID]; ok {
			if !slices.Equal(sp.SecretOutput, w) {
				t.Errorf("%s SecretOutput = %v", sp.ID, sp.SecretOutput)
			}
			delete(want, sp.ID)
		} else if len(sp.SecretOutput) > 0 {
			t.Errorf("%s 不应声明 SecretOutput", sp.ID)
		}
	}
	if len(want) != 0 {
		t.Errorf("缺少能力：%v", want)
	}
}
