package platform

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const testMPAESKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

// 网页嵌入（第 23.6.3.2 节，ADR-409）：启用时生成访问密钥，可以重置；按密钥找到机器人；停用或密钥失效时找不到可用的渠道。
func TestBotEmbedKeyLifecycle(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	e.svc.d.PublicURL = "https://ai.example.com/"
	id := f.createBot(t, map[string]any{"greeting": "你好，我是人事小助手", "audience": "external"})

	got := e.mustInvoke(t, e.admin, "platform.bot.embed.get", map[string]any{"botId": id})
	if got["key"] != "" || got["enabled"] != false || got["url"] != "" {
		t.Fatalf("还没启用网页渠道时没有访问密钥: %v", got)
	}
	ch := e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "web", "enabled": true})
	if ch["status"] != "connected" {
		t.Fatalf("网页渠道启用即可用: %v", ch)
	}
	got = e.mustInvoke(t, e.admin, "platform.bot.embed.get", map[string]any{"botId": id})
	key, _ := got["key"].(string)
	if !botEmbedKeyOK(key) || got["enabled"] != true || got["botEnabled"] != true {
		t.Fatalf("启用后应有访问密钥: %v", got)
	}
	if got["path"] != "/bot/web/"+key || got["url"] != "https://ai.example.com/bot/web/"+key ||
		!strings.Contains(got["iframe"].(string), `src="https://ai.example.com/bot/web/`+key+`"`) {
		t.Fatalf("嵌入链接与代码: %v", got)
	}
	// 重新保存（停用再启用）不换密钥
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "web", "enabled": false})
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "web", "enabled": true})
	if again := e.mustInvoke(t, e.admin, "platform.bot.embed.get", map[string]any{"botId": id}); again["key"] != key {
		t.Fatalf("保存渠道不应更换密钥: %v", again)
	}

	target, err := e.svc.BotWebByKey(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if target.BotID != id || !target.Available() || target.Greeting != "你好，我是人事小助手" || target.Audience != "external" {
		t.Fatalf("按密钥找到的机器人: %+v", target)
	}

	// 重置：旧密钥立即失效
	reset := e.mustInvoke(t, e.admin, "platform.bot.embed.reset", map[string]any{"botId": id})
	newKey, _ := reset["key"].(string)
	if newKey == key || !botEmbedKeyOK(newKey) {
		t.Fatalf("重置后应是新密钥: %v", reset)
	}
	if _, err := e.svc.BotWebByKey(t.Context(), key); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("旧密钥应失效: %v", err)
	}
	if _, err := e.svc.BotWebByKey(t.Context(), "not-a-key"); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("非法密钥: %v", err)
	}

	// 停用渠道、停用机器人：仍能找到（用来给访客友好提示），但不可用
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "web", "enabled": false})
	if tg, err := e.svc.BotWebByKey(t.Context(), newKey); err != nil || tg.Available() || tg.ChannelEnabled {
		t.Fatalf("渠道停用后: %+v %v", tg, err)
	}
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "web", "enabled": true})
	e.mustInvoke(t, e.admin, "platform.bot.update", map[string]any{"id": id, "enabled": false})
	if tg, err := e.svc.BotWebByKey(t.Context(), newKey); err != nil || tg.Available() || tg.BotEnabled {
		t.Fatalf("机器人停用后: %+v %v", tg, err)
	}

	// 没有对外地址时只给路径，由界面补上当前站点地址
	e.svc.d.PublicURL = ""
	if g := e.mustInvoke(t, e.admin, "platform.bot.embed.get", map[string]any{"botId": id}); g["url"] != "" || g["path"] != "/bot/web/"+newKey {
		t.Fatalf("没有对外地址: %v", g)
	}
	// 只有平台管理员能看
	if _, err := e.invoke(t, principal(f.kbAdmin), "platform.bot.embed.get", map[string]any{"botId": id}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("非平台管理员应被拒: %v", err)
	}
	if _, err := e.invoke(t, principal(f.kbAdmin), "platform.bot.embed.reset", map[string]any{"botId": id}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("非平台管理员不能重置: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.embed.reset", map[string]any{"botId": uuid.New()}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("机器人不存在: %v", err)
	}
}

// 服务号（第 23.6.3.2 节，ADR-410、411）：回调地址、公网检查、令牌与密钥校验、渠道层读取。
func TestBotMPChannel(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	e.exec(t, `DELETE FROM platform.enterprise_app_credential WHERE item = 'wechat_mp'`)
	e.exec(t, `INSERT INTO platform.enterprise_app_credential (item, app_id, secret, updated_at) VALUES ('wechat_mp', 'wxAPP', 'v1:k:n:sec', now())`)
	e.svc.d.PublicURL = "http://10.0.0.5:8080"
	id := f.createBot(t, map[string]any{"greeting": "欢迎关注"})

	info := e.mustInvoke(t, e.admin, "platform.bot.mp.get", map[string]any{"botId": id})
	if info["callbackUrl"] != "http://10.0.0.5:8080/bot/mp/"+id.String() || !strings.Contains(info["problem"].(string), "内网地址") {
		t.Fatalf("内网地址应说明未连通的原因: %v", info)
	}
	e.svc.d.PublicURL = "https://ai.example.com"
	info = e.mustInvoke(t, e.admin, "platform.bot.mp.get", map[string]any{"botId": id})
	if info["callbackUrl"] != "https://ai.example.com/bot/mp/"+id.String() || info["problem"] != "" {
		t.Fatalf("公网地址: %v", info)
	}

	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "enabled": true,
		"secrets": map[string]any{"token": "bad_token"}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("令牌格式不对应校验失败: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "enabled": true,
		"secrets": map[string]any{"token": "tok123", "aesKey": "short"}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("密钥格式不对应校验失败: %v", err)
	}
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "enabled": true,
		"secrets": map[string]any{"token": "tok123", "aesKey": testMPAESKey}})

	mp, err := e.svc.BotMPChannel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !mp.Available() || mp.Token != "tok123" || mp.AESKey != testMPAESKey || mp.AppID != "wxAPP" || mp.AppSecret != "sec" || mp.Greeting != "欢迎关注" || mp.ChannelID == uuid.Nil {
		t.Fatalf("渠道层读到的服务号配置: %+v", mp)
	}
	if _, err := e.svc.BotMPChannel(t.Context(), uuid.New()); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("没有服务号渠道: %v", err)
	}
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "enabled": false})
	if mp, err := e.svc.BotMPChannel(t.Context(), id); err != nil || mp.Available() || mp.Token != "tok123" {
		t.Fatalf("停用后仍能读到令牌（用于校验签名），但不可用: %+v %v", mp, err)
	}
}
