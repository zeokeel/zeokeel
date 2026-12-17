package platform

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// platform.user.lookup：任何已登录用户按 ID 批量取显示名（只返回 id、displayName、status），不存在的 ID 跳过。
func TestUserLookup(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	a := e.seedUser(t, uniq("lka"))
	b := e.seedUser(t, uniq("lkb"))
	e.exec(t, `UPDATE platform.users SET status = 'disabled', display_name = '离职员工', email = $2 WHERE id = $1`, b, uniq("x")+"@example.com")
	caller := e.seedUser(t, uniq("lkc")) // 普通用户
	missing := uuid.Must(uuid.NewV7())
	out := e.mustInvoke(t, principal(caller), "platform.user.lookup", map[string]any{"ids": []string{b.String(), missing.String(), a.String(), b.String()}})
	items := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("应返回 2 项（去重、跳过不存在的 ID）: %v", items)
	}
	first := items[0].(map[string]any)
	if first["id"] != b.String() || first["displayName"] != "离职员工" || first["status"] != "disabled" {
		t.Fatalf("按输入顺序返回且带状态: %v", first)
	}
	if len(first) != 3 {
		t.Fatalf("只返回 id、displayName、status: %v", first)
	}
	if items[1].(map[string]any)["id"] != a.String() {
		t.Fatalf("第二项: %v", items[1])
	}
}

func TestUserLookupLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	ids := make([]string, 201)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7()).String()
	}
	if _, err := e.invoke(t, e.admin, "platform.user.lookup", map[string]any{"ids": ids}); err == nil || !strings.Contains(err.Error(), "inputSchema") {
		t.Fatalf("超过 200 个应被 inputSchema 拒绝: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.user.lookup", map[string]any{"ids": []string{}}); err == nil {
		t.Fatal("空列表应被拒绝")
	}
	sp, _ := e.svc.Spec("platform.user.lookup")
	if sp.Kind != contract.KindQuery || sp.Risk != contract.RiskLow {
		t.Fatalf("query / low: %+v", sp)
	}
}
