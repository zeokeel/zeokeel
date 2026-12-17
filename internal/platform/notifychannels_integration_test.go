package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 通知渠道（企业微信、钉钉、飞书机器人，第 1 章、第 15.1.2 节）：设置 notify.channels，加签密钥加密保存。
func TestNotifyChannels(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(purpose, plain string) (string, error) { return "v1:dek_" + purpose + ":n:" + plain, nil }
		d.DecryptSecret = func(c string) (string, error) { return c[strings.LastIndex(c, ":")+1:], nil }
	})
	e.isolateSettings(t, SettingNotifyChannels)
	ctx := context.Background()
	// 未配置时为空
	if chs, err := e.svc.NotifyChannels(ctx); err != nil || len(chs) != 0 {
		t.Fatalf("未配置: %v %v", chs, err)
	}
	bad := []any{
		map[string]any{"name": "x"},
		[]any{map[string]any{"name": "", "type": "wecom", "url": "https://qyapi.example.com/x"}},
		[]any{map[string]any{"name": "a", "type": "slack", "url": "https://x.example.com"}},
		[]any{map[string]any{"name": "a", "type": "wecom", "url": "ftp://x"}},
		[]any{map[string]any{"name": "a", "type": "wecom", "url": "https://x.example.com", "kinds": []string{"other"}}},
		[]any{map[string]any{"name": "a", "type": "wecom", "url": "https://x.example.com"}, map[string]any{"name": "a", "type": "feishu", "url": "https://y.example.com"}},
	}
	for _, v := range bad {
		_, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingNotifyChannels, "value": v})
		wantCode(t, err, contract.CodeValidationFailed)
	}
	val := []any{
		map[string]any{"name": "销售群", "type": "dingtalk", "url": "https://oapi.example.com/robot/send?access_token=t", "secret": "SEC123", "kinds": []string{"approval"}},
		map[string]any{"name": "运维群", "type": "wecom", "url": "https://qyapi.example.com/webhook/send?key=k"},
	}
	res := e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingNotifyChannels, "value": val})
	if b := mustJSONText(t, res); strings.Contains(b, "SEC123") {
		t.Fatalf("响应泄露密钥: %s", b)
	}
	var stored, audit string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT value::text FROM platform.setting WHERE key = $1`, SettingNotifyChannels).Scan(&stored); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT args::text FROM platform.audit WHERE capability_id = 'platform.settings.update' AND args->>'key' = $1`, SettingNotifyChannels).Scan(&audit)
	})
	if !strings.Contains(stored, "v1:dek_notify_channel:") || strings.Contains(audit, "SEC123") {
		t.Fatalf("stored=%s audit=%s", stored, audit)
	}
	got := e.mustInvoke(t, e.admin, "platform.settings.get", map[string]any{"keys": []string{SettingNotifyChannels}})
	if b := mustJSONText(t, got); strings.Contains(b, "SEC123") || strings.Contains(b, "v1:dek") || !strings.Contains(b, `"secret":"***"`) {
		t.Fatalf("读取: %s", b)
	}
	chs, err := e.svc.NotifyChannels(ctx)
	if err != nil || len(chs) != 2 || chs[0].Name != "销售群" || chs[0].Secret != "SEC123" || chs[0].Kinds[0] != "approval" || chs[1].Secret != "" {
		t.Fatalf("NotifyChannels = %+v %v", chs, err)
	}
	// 回写 *** 时保留原密钥（界面编辑其他字段）
	val[0].(map[string]any)["secret"] = "***"
	val[0].(map[string]any)["url"] = "https://oapi.example.com/robot/send?access_token=t2"
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingNotifyChannels, "value": val})
	if chs, _ = e.svc.NotifyChannels(ctx); chs[0].Secret != "SEC123" || !strings.HasSuffix(chs[0].URL, "t2") {
		t.Fatalf("保留密钥: %+v", chs)
	}
}

type fakePusher struct{ got []SentNotification }

func (f *fakePusher) PushToChannels(_ context.Context, _ pgx.Tx, n SentNotification) error {
	f.got = append(f.got, n)
	return nil
}

// platform.notification.send（流程 notify 动作）写入站内信后，同一事务中按渠道推送一次。
func TestNotificationSendPushesChannels(t *testing.T) {
	push := &fakePusher{}
	e := newTestEnv(t, func(d *Deps) { d.Channels = push })
	u1, u2 := e.seedUser(t, uniq("cp")), e.seedUser(t, uniq("cp"))
	e.mustInvoke(t, e.admin, "platform.notification.send", map[string]any{"toUsers": []string{u1.String(), u2.String()}, "title": "渠道推送", "body": "正文"})
	if len(push.got) != 1 || push.got[0].Title != "渠道推送" || push.got[0].Body != "正文" || push.got[0].Kind != "system" || push.got[0].ID == "" {
		t.Fatalf("推送 = %+v", push.got)
	}
	// 没有活跃收件人时不推送
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = ANY($1)`, []any{u1, u2})
	e.mustInvoke(t, e.admin, "platform.notification.send", map[string]any{"toUsers": []string{u1.String()}, "title": "无人"})
	if len(push.got) != 1 {
		t.Fatalf("无收件人仍推送: %+v", push.got)
	}
}

// 第 6.20.4 节：测试环境流程发送的通知 env = test、标题带 "【测试版】"、链接带 env，不推送渠道。
func TestNotificationSendTestEnv(t *testing.T) {
	push := &fakePusher{}
	e := newTestEnv(t, func(d *Deps) { d.Channels = push })
	u := e.seedUser(t, uniq("te"))
	p := &contract.Principal{UserID: contract.SystemUserID, Channel: contract.ChannelWorkflow, ClientID: "workflow:flw_1", App: "crm", Env: contract.EnvTest}
	e.mustInvoke(t, p, "platform.notification.send", map[string]any{"toUsers": []string{u.String()}, "title": "提醒",
		"link": map[string]any{"app": "crm", "object": "lead", "id": "00000000-0000-0000-0000-000000000001"}})
	if len(push.got) != 0 {
		t.Fatalf("测试环境不推送渠道：%+v", push.got)
	}
	var title, env, app string
	var link map[string]any
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT title, env, app_key, link FROM platform.notification WHERE user_id = $1`, u).Scan(&title, &env, &app, &link)
	})
	if title != "【测试版】提醒" || env != "test" || app != "crm" || link["env"] != "test" {
		t.Fatalf("%q %q %q %v", title, env, app, link)
	}
}
