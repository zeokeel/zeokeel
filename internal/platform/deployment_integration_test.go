package platform

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// platform.deployment.info：任何登录用户可读本部署的环境标识（顶栏显示）；未设置时为空串。
func TestDeploymentInfo(t *testing.T) {
	e := newTestEnv(t)
	u := principal(e.seedUser(t, uniq("depu")))
	r := e.mustInvoke(t, u, "platform.deployment.info", nil)
	if r["envLabel"] != "" || r["envColor"] != "" {
		t.Fatalf("未设置时应为空: %v", r)
	}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := store.PutSetting(ctx, tx, SettingEnvLabel, "测试环境", e.admin.UserID.String(), time.Now()); err != nil {
			return err
		}
		return store.PutSetting(ctx, tx, SettingEnvColor, "orange", e.admin.UserID.String(), time.Now())
	})
	r = e.mustInvoke(t, u, "platform.deployment.info", nil)
	if r["envLabel"] != "测试环境" || r["envColor"] != "orange" {
		t.Fatalf("环境标识 = %v", r)
	}
	if RequirementFor("platform.deployment.info") != RequireLoggedIn {
		t.Fatal("任何登录用户都能读取环境标识")
	}
}

// platform.deployment.info 的 publicUrl（ADR-105）：返回 server.public_url（去掉末尾斜杠），
// 控制台据此拼出 MCP 接入地址；未注入时为空串（界面退回当前页面的 origin）。
func TestDeploymentInfoPublicURL(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) { d.PublicURL = "https://paas.example.com/" })
	u := principal(e.seedUser(t, uniq("depp")))
	r := e.mustInvoke(t, u, "platform.deployment.info", nil)
	if r["publicUrl"] != "https://paas.example.com" {
		t.Fatalf("publicUrl = %v", r["publicUrl"])
	}
	e2 := newTestEnv(t)
	r = e2.mustInvoke(t, principal(e2.seedUser(t, uniq("depq"))), "platform.deployment.info", nil)
	if r["publicUrl"] != "" {
		t.Fatalf("未注入时 publicUrl 应为空串: %v", r["publicUrl"])
	}
}
