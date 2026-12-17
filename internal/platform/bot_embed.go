package platform

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/wxmp"
)

// 企业机器人的网页嵌入与微信服务号（第 23.6.3.2 节，ADR-409～412）：
//   - 网页嵌入：每个机器人的网页渠道一个访问密钥（bot_channel.access_key），嵌入链接 /bot/web/<密钥>，管理员可以重置；
//     访客不登录，入口与问答在 internal/botweb（第 1 层），经 cmd/zeokeel 注入本文件的 BotWebByKey 与 BotAnswer；
//   - 微信服务号：回调地址 /bot/mp/<机器人 ID>；令牌与加解密密钥存渠道机密，AppID / AppSecret 取企业应用；
//     回调需要公网可访问的地址，能从配置看出的问题（没设对外地址、内网地址、端口不是 80 / 443）在管理端直接说明。

//go:embed bot_embed.sql
var botEmbedSQLText string

var botEmbedSQL = parseNamedSQL(botEmbedSQLText)

func botEmbedQ(name string) string { return namedQ(botEmbedSQL, "bot_embed.sql", name) }

// botEmbedKeyLen 是访问密钥长度（24 字节随机数的 URL 安全 Base64）。
const botEmbedKeyLen = 32

func newBotEmbedKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// botEmbedKeyOK 判断字符串是否可能是访问密钥（不合格的直接按"链接无效"处理，不查库）。
func botEmbedKeyOK(k string) bool {
	if len(k) != botEmbedKeyLen {
		return false
	}
	for _, c := range k {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// BotEmbedKeyOK 供网页入口在查库前过滤明显不合法的密钥。
func BotEmbedKeyOK(k string) bool { return botEmbedKeyOK(k) }

// botEmbedIframe 生成嵌入代码。
func botEmbedIframe(src, title string) string {
	return `<iframe src="` + html.EscapeString(src) + `" title="` + html.EscapeString(title) +
		`" style="width:100%;height:600px;border:0;border-radius:12px" allow="clipboard-write"></iframe>`
}

// botPublicURLProblem 检查服务号回调能否从公网访问（只看配置，不发请求）：返回原因，看不出问题时为空。
func botPublicURLProblem(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "还没有设置平台的对外访问地址（server.public_url），微信服务器不知道把消息推到哪里。"
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "平台的对外访问地址不合法：" + raw
	}
	host := strings.ToLower(u.Hostname())
	if botPrivateHost(host) {
		return "平台的对外访问地址 " + u.Host + " 是内网地址，微信服务器无法从公网访问。请为平台配置一个公网可以访问的域名（80 或 443 端口）。"
	}
	if p := u.Port(); p != "" && !(u.Scheme == "http" && p == "80" || u.Scheme == "https" && p == "443") {
		return "微信要求回调地址使用 80（http）或 443（https）端口，当前是 " + p + "。可以在前面加一层反向代理。"
	}
	return ""
}

func botPrivateHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		cgnat := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || cgnat.Contains(ip)
	}
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	for _, suf := range []string{".local", ".lan", ".internal", ".localhost", ".intranet", ".corp", ".home.arpa"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// botChannelValidateSecrets 在保存渠道前校验机密项的格式（目前只有服务号：令牌 3–32 位、EncodingAESKey 43 位）；空串表示不修改。
func botChannelValidateSecrets(kind string, secrets map[string]string) error {
	if kind != "mp" {
		return nil
	}
	if v := strings.TrimSpace(secrets["token"]); v != "" {
		if err := wxmp.ValidateToken(v); err != nil {
			return validation("token", reasonInvalid, err.Error())
		}
	}
	if v := strings.TrimSpace(secrets["aesKey"]); v != "" {
		if err := wxmp.ValidateAESKey(v); err != nil {
			return validation("aesKey", reasonInvalid, err.Error())
		}
	}
	return nil
}

// BotPlainTextParts 把回答（Markdown）转成微信纯文本并切成每条不超过 limit 字、最多 maxParts 条；more 为是否截断（ADR-411）。
func BotPlainTextParts(md string, limit, maxParts int) (parts []string, more bool) {
	return wechatSplitReply(wechatPlainText(md), limit, maxParts)
}

// botWebEnsureTx 在保存网页渠道后补访问密钥并刷新状态（启用即可用）。
func (s *Service) botWebEnsureTx(ctx context.Context, tx pgx.Tx, channelID uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, botEmbedQ("bot_web_ensure"), channelID, newBotEmbedKey(), now); err != nil {
		return fmt.Errorf("生成网页嵌入访问密钥: %w", err)
	}
	return nil
}

// ---- 管理能力 ----

func (s *Service) botEmbedSpecs() []contract.CapabilitySpec {
	botIn := prop("botId", uuidType)
	embedOut := outSchema(`"botId":`+uuidType+`,"channelId":{"type":["string","null"],"format":"uuid"},"enabled":{"type":"boolean"},"botEnabled":{"type":"boolean"},`+
		`"key":{"type":"string"},"path":{"type":"string"},"url":{"type":"string"},"iframe":{"type":"string"}`, "botId", "enabled", "botEnabled", "key", "path", "url", "iframe")
	get := querySpec("platform.bot.embed.get", "网页嵌入信息",
		"读取机器人网页渠道的访问链接与嵌入代码（iframe）。还没启用过网页渠道时 key 为空。没有设置平台对外地址时 url 为空，只给 path。",
		botIn, embedOut, s.botEmbedGet, ex("嵌入信息", `{"botId":"`+exBotID+`"}`, ""))
	get.Input = json.RawMessage(objSchema(botIn, "botId"))
	reset := mutationSpec("platform.bot.embed.reset", "重置网页嵌入访问密钥",
		"生成新的访问密钥：旧的嵌入链接和已经放到网站上的嵌入代码立即失效，需要换成新的。",
		contract.RiskLow, false, botIn, embedOut, []string{"botId"}, s.botEmbedReset, ex("重置访问密钥", `{"botId":"`+exBotID+`"}`, ""))
	mp := querySpec("platform.bot.mp.get", "服务号回调信息",
		"读取机器人微信服务号渠道的服务器地址（URL），并按平台对外地址检查微信服务器能否访问：problem 为看得出的原因（没设对外地址、内网地址、端口不是 80 / 443），看不出问题时为空。",
		botIn, outSchema(`"botId":`+uuidType+`,"callbackUrl":{"type":"string"},"callbackPath":{"type":"string"},"problem":{"type":"string"}`, "botId", "callbackUrl", "callbackPath", "problem"),
		s.botMPGet, ex("服务号回调", `{"botId":"`+exBotID+`"}`, ""))
	mp.Input = json.RawMessage(objSchema(botIn, "botId"))
	return []contract.CapabilitySpec{get, reset, mp}
}

func (s *Service) publicBase() string {
	return strings.TrimRight(strings.TrimSpace(s.d.PublicURL), "/")
}

func (s *Service) botEmbedView(botID uuid.UUID, name string, botEnabled bool, chID *uuid.UUID, chEnabled bool, key string) map[string]any {
	out := map[string]any{"botId": botID, "channelId": chID, "enabled": chEnabled, "botEnabled": botEnabled, "key": key, "path": "", "url": "", "iframe": ""}
	if key == "" {
		return out
	}
	path := "/bot/web/" + key
	out["path"] = path
	if base := s.publicBase(); base != "" {
		out["url"] = base + path
		out["iframe"] = botEmbedIframe(base+path, name)
	}
	return out
}

func (s *Service) loadBotWebTx(ctx context.Context, tx pgx.Tx, botID uuid.UUID) (map[string]any, error) {
	var name, key string
	var botEnabled, chEnabled bool
	var chID *uuid.UUID
	err := tx.QueryRow(ctx, botEmbedQ("bot_web_channel"), botID).Scan(&name, &botEnabled, &chID, &chEnabled, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("机器人")
	}
	if err != nil {
		return nil, fmt.Errorf("读取网页嵌入信息: %w", err)
	}
	return s.botEmbedView(botID, name, botEnabled, chID, chEnabled, key), nil
}

func decodeBotID(c *contract.Call) (uuid.UUID, error) {
	var in struct {
		BotID uuid.UUID `json:"botId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return uuid.Nil, err
	}
	return in.BotID, nil
}

func (s *Service) botEmbedGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	botID, err := decodeBotID(c)
	if err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	var out map[string]any
	err = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.loadBotWebTx(ctx, tx, botID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) botEmbedReset(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	botID, err := decodeBotID(c)
	if err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadBotTx(ctx, tx, botID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, botEmbedQ("bot_web_reset"), s.d.NewID(), botID, newBotEmbedKey(), s.d.Now()); err != nil {
			return nil, fmt.Errorf("重置访问密钥: %w", err)
		}
		out, err := s.loadBotWebTx(ctx, tx, botID)
		if err != nil {
			return nil, err
		}
		ident := map[string]any{"botId": botID}
		args, _ := json.Marshal(ident)
		return &outcome{Value: out, Ident: ident, AuditArgs: args}, nil
	})
}

func (s *Service) botMPGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	botID, err := decodeBotID(c)
	if err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	err = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := loadBotTx(ctx, tx, botID)
		return err
	})
	if err != nil {
		return nil, err
	}
	path := "/bot/mp/" + botID.String()
	base := s.publicBase()
	return result(map[string]any{"botId": botID, "callbackPath": path, "callbackUrl": base + path, "problem": botPublicURLProblem(base)}), nil
}

// ---- 渠道入口（internal/botweb 经 cmd/zeokeel 调用）----

// BotWebTarget 是按访问密钥找到的网页渠道与机器人展示信息。
type BotWebTarget struct {
	ChannelID      uuid.UUID
	BotID          uuid.UUID
	Name           string
	Avatar         string
	Intro          string
	Greeting       string
	Audience       string // internal / external
	BotEnabled     bool
	ChannelEnabled bool
}

// Available 表示访客现在可以提问（机器人与网页渠道都已启用）。
func (t BotWebTarget) Available() bool { return t.BotEnabled && t.ChannelEnabled }

// BotWebByKey 按访问密钥找到网页渠道；密钥不存在（或已重置）返回 not_found。停用时照常返回，由入口给出友好提示。
func (s *Service) BotWebByKey(ctx context.Context, key string) (BotWebTarget, error) {
	var t BotWebTarget
	if !botEmbedKeyOK(key) {
		return t, notFound("网页嵌入")
	}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, botEmbedQ("bot_web_by_key"), key).Scan(&t.ChannelID, &t.BotID, &t.Name, &t.Avatar, &t.Intro, &t.Greeting,
			&t.Audience, &t.BotEnabled, &t.ChannelEnabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("网页嵌入")
		}
		return err
	})
	return t, err
}

// BotMPTarget 是一个机器人的服务号渠道（机密与企业应用凭据已解密，只在内存中使用）。
type BotMPTarget struct {
	ChannelID      uuid.UUID
	BotID          uuid.UUID
	Name           string
	Greeting       string
	Audience       string
	Token          string
	AESKey         string
	AppID          string
	AppSecret      string
	BotEnabled     bool
	ChannelEnabled bool
}

// Available 表示可以回答（机器人与服务号渠道都已启用）。
func (t BotMPTarget) Available() bool { return t.BotEnabled && t.ChannelEnabled }

// BotMPChannel 读取机器人的服务号渠道；没有该渠道返回 not_found。停用时照常返回（令牌仍用于校验签名）。
func (s *Service) BotMPChannel(ctx context.Context, botID uuid.UUID) (BotMPTarget, error) {
	var t BotMPTarget
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var cipher string
		err := tx.QueryRow(ctx, botEmbedQ("bot_mp_channel"), botID).Scan(&t.ChannelID, &t.BotID, &t.Name, &t.Greeting, &t.Audience,
			&t.BotEnabled, &t.ChannelEnabled, &cipher)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("服务号渠道")
		}
		if err != nil {
			return fmt.Errorf("读取服务号渠道: %w", err)
		}
		if cipher != "" {
			if s.d.DecryptSecret == nil {
				return contract.Errorf(contract.CodeUnavailable, "平台未配置密钥解密，不能读取渠道机密")
			}
			plain, err := s.d.DecryptSecret(cipher)
			if err != nil {
				return fmt.Errorf("解密渠道机密: %w", err)
			}
			var sec map[string]string
			_ = json.Unmarshal([]byte(plain), &sec)
			t.Token, t.AESKey = sec["token"], sec["aesKey"]
		}
		app, err := s.enterpriseAppSecretTx(ctx, tx, EnterpriseAppWechatMP)
		if err != nil {
			return err
		}
		if app != nil {
			t.AppID, t.AppSecret = app.AppID, app.Secret
		}
		return nil
	})
	return t, err
}
