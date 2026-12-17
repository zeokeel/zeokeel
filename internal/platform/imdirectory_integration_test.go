package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func imCrypto(d *Deps) {
	encrypter(d)
	d.DecryptSecret = func(s string) (string, error) { return s[strings.LastIndex(s, ":n:")+3:], nil }
}

// ADR-083 / 084：IM 类型的 IdP 创建、密钥规范化、同步凭据、im_user_id 写入与工作通知目标。
func TestIMIdPCredentialsAndTargets(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t, imCrypto)
	e.resetIdPSync(t)
	ctx := context.Background()
	created := e.mustInvoke(t, e.admin, "platform.idp.create", map[string]any{
		"kind": "wecom", "name": uniq("企业微信"), "secret": `{"app":"fake-app","contact":"fake-contact"}`,
		"config": map[string]any{"clientId": "ww-corp", "agentId": "1000002", "messaging": true},
		"sync":   map[string]any{"provider": "wecom", "enabled": true, "handoverTo": "manager"},
	})
	id := uuid.MustParse(created["id"].(string))
	cfg := created["config"].(map[string]any)
	if cfg["qrLogin"] != true || cfg["inAppLogin"] != true || created["kind"] != "wecom" {
		t.Fatalf("create: %v", created)
	}
	cred, err := e.svc.IdPCredentials(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if cred.Secret != "fake-contact" || cred.Sync.CorpID != "ww-corp" || cred.ClientID != "ww-corp" || cred.Sync.HandoverTo != "manager" {
		t.Fatalf("同步凭据应使用通讯录 Secret、corpId 取 clientId: %+v", cred)
	}
	// 纯文本密钥规范化为 {"app": …}
	e.mustInvoke(t, e.admin, "platform.idp.update", map[string]any{"id": id.String(), "secret": "plain-app"})
	if n := e.count(t, `SELECT count(*) FROM platform.idp WHERE id = $1 AND secret = 'v1:dek_idp:n:{"app":"plain-app"}'`, id); n != 1 {
		t.Fatal("IM 密钥应规范化为 JSON 后加密保存")
	}
	if _, err := e.invoke(t, e.admin, "platform.idp.update", map[string]any{"id": id.String(), "secret": `{"contact":"x"}`}); err == nil {
		t.Fatal("缺应用 Secret 应拒绝")
	}

	u1, u2, u3 := e.seedUser(t, uniq("im")), e.seedUser(t, uniq("im")), e.seedUser(t, uniq("im"))
	e.exec(t, `INSERT INTO platform.user_identity (idp_id, subject, user_id) VALUES ($1, 'S1', $2), ($1, 'S2', $3), ($1, 'S3', $4)`, id, u1, u2, u3)
	n, err := e.svc.SyncSetIMUserIDs(ctx, id, map[string]string{"S1": "zhangsan", "S2": "lisi", "nobody": "x"})
	if err != nil || n != 2 {
		t.Fatalf("写入 im_user_id: %d %v", n, err)
	}
	if n, _ := e.svc.SyncSetIMUserIDs(ctx, id, map[string]string{"S1": "zhangsan"}); n != 0 {
		t.Fatal("没有变化时不应更新")
	}
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, u2)

	ts, err := e.svc.IMTargets(ctx, []uuid.UUID{u1, u2, u3})
	if err != nil {
		t.Fatal(err)
	}
	var mine *IMTarget
	for i := range ts {
		if ts[i].IdPID == id {
			mine = &ts[i]
		}
	}
	if mine == nil {
		t.Fatalf("应返回开启工作通知的 IdP: %+v", ts)
	}
	if mine.Kind != "wecom" || mine.ClientID != "ww-corp" || mine.AgentID != "1000002" || mine.Secret != "plain-app" {
		t.Fatalf("目标: %+v", mine)
	}
	if len(mine.Users) != 1 || mine.Users[u1] != "zhangsan" {
		t.Fatalf("只含在职且有 im_user_id 的用户: %v", mine.Users)
	}
	if strings.Join(mine.Kinds, ",") != "approval,mention,agent_waiting" { // 助理在等你跟随审批推送（ADR-244）
		t.Fatalf("默认类别: %v", mine.Kinds)
	}

	// 关闭工作通知后不再返回
	e.mustInvoke(t, e.admin, "platform.idp.update", map[string]any{"id": id.String(),
		"config": map[string]any{"clientId": "ww-corp", "agentId": "1000002"}})
	ts, _ = e.svc.IMTargets(ctx, []uuid.UUID{u1})
	for _, x := range ts {
		if x.IdPID == id {
			t.Fatal("未开启 messaging 的 IdP 不应返回")
		}
	}
}
