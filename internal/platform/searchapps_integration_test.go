package platform

import (
	"context"
	"slices"
	"testing"
)

// 全局搜索的范围：只含用户在正式版中有角色的已上线 active 应用（ADR-094）。
func TestProdAppsOf(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("sa"))
	a1, a2, a3, a4 := uniq("sa"), uniq("sb"), uniq("sc"), uniq("sd")
	for _, k := range []string{a1, a2, a3, a4} {
		e.createNamedApp(t, k)
	}
	e.bindAppRole(t, a1, "rol_admin", "user", u, false)
	e.bindAppRole(t, a2, "rol_admin", "user", u, false)
	e.bindAppRole(t, a4, "rol_admin", "user", u, false)
	e.exec(t, `UPDATE platform.app SET status = 'disabled' WHERE key = $1`, a4)
	apps, err := e.svc.ProdAppsOf(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, a := range apps {
		keys = append(keys, a.Key)
	}
	if !slices.Contains(keys, a1) || !slices.Contains(keys, a2) || slices.Contains(keys, a3) || slices.Contains(keys, a4) {
		t.Fatalf("范围: %v", keys)
	}
}
