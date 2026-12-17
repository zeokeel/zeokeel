package federation

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// 未授权的外部工具：错误带 "去授权" 直达地址，助理与界面据此给员工链接（第 10.14.4 节、12.11.5 节，ADR-236）。
func TestNeedConnectGivesConnectLink(t *testing.T) {
	id := uuid.MustParse("0193aaaa-0000-7000-8000-000000000001")
	for _, typ := range []string{AuthOAuth2, AuthAPIKey} {
		e := needConnect(serverRef{ID: id, Title: "Jira", Auth: AuthConfig{Type: typ, Per: PerUser}})
		want := "/me/connections?connect=" + id.String()
		if e.Details["connectUrl"] != want {
			t.Fatalf("%s：connectUrl = %v，应为 %s", typ, e.Details["connectUrl"], want)
		}
		if e.Details["serverTitle"] != "Jira" || e.Details["serverId"] != id.String() {
			t.Fatalf("%s：details = %v", typ, e.Details)
		}
		if !strings.Contains(e.Hint, want) {
			t.Fatalf("%s：hint 应包含直达地址：%s", typ, e.Hint)
		}
	}
}
