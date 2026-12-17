package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 企业应用（第 23.6.1.1 节，ADR-381）：platform.idp（企业微信 / 钉钉 / 飞书）的展示与复用层，
// 加上 enterprise_app_credential 中的企业微信智能机器人与公众号凭据。

// 企业应用类型与凭据项。
const (
	EnterpriseAppWeCom    = "wecom"
	EnterpriseAppDingTalk = "dingtalk"
	EnterpriseAppFeishu   = "feishu"
	EnterpriseAppWechatMP = "wechat_mp"
	EnterpriseAppWeComBot = "wecom_bot" // 企业微信智能机器人（企业微信应用下的一项凭据）
)

var enterpriseAppKinds = []string{EnterpriseAppWeCom, EnterpriseAppDingTalk, EnterpriseAppFeishu, EnterpriseAppWechatMP}

// wecomBotWSHost 是企业微信智能机器人长连接地址（只检查网络）。
const wecomBotWSHost = "openws.work.weixin.qq.com"

// wechatMPHost 是微信公众平台接口地址（只检查网络）。
const wechatMPHost = "api.weixin.qq.com"

func enterpriseAppTitle(kind string) string {
	switch kind {
	case EnterpriseAppWeCom:
		return "企业微信"
	case EnterpriseAppDingTalk:
		return "钉钉"
	case EnterpriseAppFeishu:
		return "飞书"
	case EnterpriseAppWechatMP:
		return "微信公众号"
	}
	return kind
}

// enterpriseAppItemTitle 是连接器"需要的企业应用"一栏的名称。
func enterpriseAppItemTitle(item string) string {
	if item == EnterpriseAppWeComBot {
		return "企业微信智能机器人"
	}
	return enterpriseAppTitle(item)
}

// EnterpriseAppSecret 是企业应用的凭据明文（只在服务端使用：连接器凭据注入、连通性检查）。
type EnterpriseAppSecret struct {
	Kind          string
	AppID         string // 企业微信 corpId、钉钉 AppKey、飞书 App ID、公众号 AppID
	Secret        string
	AgentID       string
	CorpID        string
	Domain        string // 飞书 feishu | lark
	ContactSecret string
	BotID         string // 企业微信智能机器人
	BotSecret     string
}

// EnterpriseAppProber 用应用凭据换取访问令牌以检查连通性（cmd/zeokeel 用 imapi 实现）。
type EnterpriseAppProber interface {
	ProbeEnterpriseApp(ctx context.Context, sec EnterpriseAppSecret) error
}

// SetEnterpriseAppProber 注入企业应用连通性检查。
func (s *Service) SetEnterpriseAppProber(p EnterpriseAppProber) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	s.conn.prober = p
}

func (s *Service) enterpriseAppProber() EnterpriseAppProber {
	s.conn.mu.RLock()
	defer s.conn.mu.RUnlock()
	return s.conn.prober
}

type appIdP struct {
	ID      uuid.UUID
	Kind    string
	Name    string
	Enabled bool
	Config  IMConfig
	Secret  *string
	Sync    json.RawMessage
}

func loadAppIdPs(ctx context.Context, tx pgx.Tx) (map[string]*appIdP, error) {
	rows, err := tx.Query(ctx, connQ("app_idps"))
	if err != nil {
		return nil, fmt.Errorf("读取企业应用: %w", err)
	}
	defer rows.Close()
	out := map[string]*appIdP{}
	for rows.Next() {
		var a appIdP
		var cfg []byte
		if err := rows.Scan(&a.ID, &a.Kind, &a.Name, &a.Enabled, &cfg, &a.Secret, &a.Sync); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(cfg, &a.Config)
		out[a.Kind] = &a
	}
	return out, rows.Err()
}

type appCred struct {
	AppID  string
	Secret string // 密文
}

func loadAppCreds(ctx context.Context, tx pgx.Tx) (map[string]appCred, error) {
	rows, err := tx.Query(ctx, connQ("app_cred_get"))
	if err != nil {
		return nil, fmt.Errorf("读取企业应用凭据: %w", err)
	}
	defer rows.Close()
	out := map[string]appCred{}
	for rows.Next() {
		var item string
		var c appCred
		if err := rows.Scan(&item, &c.AppID, &c.Secret); err != nil {
			return nil, err
		}
		out[item] = c
	}
	return out, rows.Err()
}

func (a *appIdP) configured() bool {
	return a != nil && a.Secret != nil && *a.Secret != "" && strings.TrimSpace(a.Config.ClientID) != ""
}

// enterpriseAppConfiguredTx 返回每个企业应用 / 凭据项是否已配置（连接器"需要的企业应用"判定）。
func (s *Service) enterpriseAppConfiguredTx(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	idps, err := loadAppIdPs(ctx, tx)
	if err != nil {
		return nil, err
	}
	creds, err := loadAppCreds(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, k := range []string{EnterpriseAppWeCom, EnterpriseAppDingTalk, EnterpriseAppFeishu} {
		out[k] = idps[k].configured()
	}
	for _, k := range []string{EnterpriseAppWeComBot, EnterpriseAppWechatMP} {
		_, out[k] = creds[k]
	}
	return out, nil
}

func (s *Service) decrypt(cipher string) (string, error) {
	if cipher == "" {
		return "", nil
	}
	if s.d.DecryptSecret == nil {
		return "", contract.Errorf(contract.CodeUnavailable, "密钥解密服务未启用")
	}
	return s.d.DecryptSecret(cipher)
}

// enterpriseAppSecretTx 返回企业应用（或凭据项 wecom_bot）的凭据明文；未配置时返回 nil。
func (s *Service) enterpriseAppSecretTx(ctx context.Context, tx pgx.Tx, item string) (*EnterpriseAppSecret, error) {
	idps, err := loadAppIdPs(ctx, tx)
	if err != nil {
		return nil, err
	}
	creds, err := loadAppCreds(ctx, tx)
	if err != nil {
		return nil, err
	}
	kind := item
	if item == EnterpriseAppWeComBot {
		kind = EnterpriseAppWeCom
	}
	sec := &EnterpriseAppSecret{Kind: kind}
	if a := idps[kind]; a.configured() {
		plain, err := s.decrypt(*a.Secret)
		if err != nil {
			return nil, fmt.Errorf("解密企业应用凭据: %w", err)
		}
		im, err := ParseIMSecret(plain)
		if err != nil {
			return nil, fmt.Errorf("解析企业应用凭据: %w", err)
		}
		sec.AppID, sec.Secret, sec.ContactSecret = a.Config.ClientID, im.App, im.Contact
		sec.AgentID, sec.CorpID, sec.Domain = a.Config.AgentID, a.Config.CorpID, a.Config.Domain
	}
	credItem := item
	if kind == EnterpriseAppWeCom {
		credItem = EnterpriseAppWeComBot
	}
	if c, ok := creds[credItem]; ok {
		plain, err := s.decrypt(c.Secret)
		if err != nil {
			return nil, fmt.Errorf("解密企业应用凭据: %w", err)
		}
		if credItem == EnterpriseAppWeComBot {
			sec.BotID, sec.BotSecret = c.AppID, plain
		} else {
			sec.AppID, sec.Secret = c.AppID, plain
		}
	}
	if sec.AppID == "" && sec.BotID == "" {
		return nil, nil
	}
	return sec, nil
}

// ---------- 视图 ----------

func enterpriseAppUse(key, label, state, detail, link string) map[string]any {
	u := map[string]any{"key": key, "label": label, "state": state, "detail": detail}
	if link != "" {
		u["link"] = link
	}
	return u
}

// enterpriseAppViewsTx 生成固定四张企业应用卡片（ADR-381）。
func (s *Service) enterpriseAppViewsTx(ctx context.Context, tx pgx.Tx) ([]map[string]any, error) {
	idps, err := loadAppIdPs(ctx, tx)
	if err != nil {
		return nil, err
	}
	creds, err := loadAppCreds(ctx, tx)
	if err != nil {
		return nil, err
	}
	// 连接器用途：已导入、已开放、需要该应用的连接器名称
	connUse := map[string][]string{}
	if pkgs, err := s.currentConnectors(); err == nil && len(pkgs) > 0 {
		granted := map[string]bool{}
		grants, err := loadConnectorGrants(ctx, tx)
		if err != nil {
			return nil, err
		}
		for n, gs := range grants {
			granted[n] = len(gs) > 0
		}
		for n, p := range pkgs {
			app := p.Manifest.EnterpriseApp
			if app == EnterpriseAppWeComBot {
				app = EnterpriseAppWeCom
			}
			if app != "" && granted[n] {
				connUse[app] = append(connUse[app], p.Manifest.Title)
			}
		}
	}
	s.conn.mu.RLock()
	botFn := s.conn.botUsage
	s.conn.mu.RUnlock()
	var bots map[string]int
	if botFn != nil {
		if bots, err = botFn(ctx, tx); err != nil {
			return nil, err
		}
	}
	out := []map[string]any{}
	for _, kind := range enterpriseAppKinds {
		v := map[string]any{"kind": kind, "title": enterpriseAppTitle(kind), "configured": false, "idpId": nil, "idpName": "", "appId": "", "hasSecret": false}
		var uses []any
		connState, connDetail := "off", "没有连接器使用"
		if ns := connUse[kind]; len(ns) > 0 {
			connState, connDetail = "on", strings.Join(ns, "、")
		}
		botState, botDetail := "na", "暂不支持"
		if bots != nil {
			botState, botDetail = "off", "没有机器人使用"
			if n := bots[kind]; n > 0 {
				botState, botDetail = "on", fmt.Sprintf("%d 个机器人渠道", n)
			}
		}
		if kind == EnterpriseAppWechatMP {
			c, ok := creds[EnterpriseAppWechatMP]
			v["configured"], v["appId"], v["hasSecret"] = ok, c.AppID, ok
			uses = []any{
				enterpriseAppUse("login", "扫码登录", "na", "公众号不用于登录", ""),
				enterpriseAppUse("directory", "通讯录同步", "na", "公众号没有通讯录", ""),
				enterpriseAppUse("notify", "消息通知", "na", "公众号不用于工作通知", ""),
				enterpriseAppUse("connector", "员工连接器", connState, connDetail, "/admin/integrations/connectors"),
				enterpriseAppUse("bot", "企业机器人", botState, botDetail, "/admin/integrations/bots"),
			}
			v["uses"] = uses
			out = append(out, v)
			continue
		}
		a := idps[kind]
		if a != nil {
			v["configured"] = a.configured()
			v["idpId"], v["idpName"] = a.ID, a.Name
			v["appId"], v["hasSecret"] = a.Config.ClientID, a.Secret != nil && *a.Secret != ""
			v["agentId"], v["corpId"], v["domain"] = a.Config.AgentID, a.Config.CorpID, a.Config.Domain
			hasContact := false
			if a.Secret != nil && *a.Secret != "" {
				if plain, err := s.decrypt(*a.Secret); err == nil {
					if im, err := ParseIMSecret(plain); err == nil {
						hasContact = im.Contact != ""
					}
				}
			}
			v["hasContactSecret"] = hasContact
		}
		loginState, loginDetail := "off", "登录页不显示"+enterpriseAppTitle(kind)+"扫码登录"
		dirState, dirDetail := "off", "不同步组织架构"
		notifyState, notifyDetail := "off", "不推送待办与通知"
		var u imUses
		if a != nil {
			u = imUsesOf(a.Enabled, a.Config, a.Sync)
		} else {
			loginDetail = "未配置"
		}
		if u.Login {
			loginState, loginDetail = "on", "登录页显示"+enterpriseAppTitle(kind)+"扫码登录"
		}
		if u.Directory {
			dirState, dirDetail = "on", "按计划同步组织架构"
		}
		if u.Notify {
			notifyState, notifyDetail = "on", "待办与通知推送到"+enterpriseAppTitle(kind)
		}
		uses = []any{
			// 登录、通讯录、通知在卡片上直接开关（ADR-422），不需要跳转链接
			enterpriseAppUse("login", "扫码登录", loginState, loginDetail, ""),
			enterpriseAppUse("directory", "通讯录同步", dirState, dirDetail, ""),
			enterpriseAppUse("notify", "消息通知", notifyState, notifyDetail, ""),
			enterpriseAppUse("connector", "员工连接器", connState, connDetail, "/admin/integrations/connectors"),
			enterpriseAppUse("bot", "企业机器人", botState, botDetail, "/admin/integrations/bots"),
		}
		v["uses"] = uses
		if kind == EnterpriseAppWeCom {
			bot := map[string]any{"botId": "", "hasSecret": false}
			if c, ok := creds[EnterpriseAppWeComBot]; ok {
				bot["botId"], bot["hasSecret"] = c.AppID, true
			}
			v["bot"] = bot
		}
		out = append(out, v)
	}
	return out, nil
}

// ---------- 能力 ----------

const enterpriseAppSchema = `{"type":"object","properties":{"kind":{"type":"string","enum":["wecom","dingtalk","feishu","wechat_mp"]},"title":{"type":"string"},` +
	`"configured":{"type":"boolean"},"idpId":{"type":["string","null"]},"idpName":{"type":"string"},"appId":{"type":"string"},"hasSecret":{"type":"boolean"},` +
	`"agentId":{"type":"string"},"corpId":{"type":"string"},"domain":{"type":"string"},"hasContactSecret":{"type":"boolean"},` +
	`"bot":{"type":"object","properties":{"botId":{"type":"string"},"hasSecret":{"type":"boolean"}}},` +
	`"uses":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"label":{"type":"string"},"state":{"type":"string","enum":["on","off","na"]},"detail":{"type":"string"},"link":{"type":"string"}},"required":["key","label","state","detail"]}}},` +
	`"required":["kind","title","configured","appId","hasSecret","uses"]}`

func (s *Service) enterpriseAppSpecs() []contract.CapabilitySpec {
	kindIn := prop("kind", `{"type":"string","enum":["wecom","dingtalk","feishu","wechat_mp"]}`)
	list := querySpec("platform.enterprise_app.list", "企业应用",
		"列出企业微信、钉钉、飞书、微信公众号四个企业应用：凭据是否已配置（不返回密钥）、用于登录 / 通讯录 / 通知 / 连接器 / 机器人的状态。",
		"", outSchema(`"items":{"type":"array","items":`+enterpriseAppSchema+`}`, "items"), s.enterpriseAppList, ex("企业应用", `{}`, ""))
	uiOnly(&list)
	str := func(n int) string { return fmt.Sprintf(`{"type":"string","maxLength":%d}`, n) }
	save := mutationSpec("platform.enterprise_app.save", "保存企业应用凭据",
		"保存企业应用的凭据：企业微信 / 钉钉 / 飞书的应用 ID 与 Secret（没有身份源时新建一条未启用的身份源，只存凭据，不开启登录）、"+
			"企业微信智能机器人的 BotID / Secret、公众号的 AppID / Secret。Secret 留空表示不修改；加密保存，之后不再返回。",
		contract.RiskHigh, true,
		kindIn+","+prop("appId", str(200))+","+prop("secret", str(4096))+","+prop("agentId", str(50))+","+prop("corpId", str(100))+","+
			prop("domain", `{"type":"string","enum":["","feishu","lark"]}`)+","+prop("contactSecret", str(4096))+","+prop("botId", str(200))+","+prop("botSecret", str(4096)),
		enterpriseAppSchema, []string{"kind"}, s.enterpriseAppSave,
		ex("保存飞书应用凭据", `{"kind":"feishu","appId":"cli_a1b2c3","secret":"feishu-app-secret"}`, ""),
		ex("保存企业微信智能机器人", `{"kind":"wecom","botId":"aibot-123","botSecret":"bot-secret"}`, ""))
	save.Confirm = contract.ConfirmNone
	save.SecretInput = []string{"secret", "contactSecret", "botSecret"}
	uiOnly(&save)
	clear := mutationSpec("platform.enterprise_app.clear", "清除企业应用凭据",
		"清除企业微信智能机器人（kind = wecom, item = bot）或公众号（kind = wechat_mp）的凭据。企业微信 / 钉钉 / 飞书的应用凭据随对应身份源保存，不在这里清除（不再使用时在登录方式页关闭各项用途即可）。",
		contract.RiskHigh, true, kindIn+","+prop("item", `{"type":"string","enum":["bot"]}`), enterpriseAppSchema, []string{"kind"}, s.enterpriseAppClear,
		ex("清除公众号凭据", `{"kind":"wechat_mp"}`, ""))
	clear.Confirm = contract.ConfirmNone
	uiOnly(&clear)
	check := querySpec("platform.enterprise_app.check", "检查企业应用连通性",
		"用已保存的凭据换取访问令牌，检查应用凭据是否正确、服务器能否访问厂商；企业微信智能机器人只检查网络。",
		kindIn, outSchema(`"ok":{"type":"boolean"},"items":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"label":{"type":"string"},"ok":{"type":"boolean"},"message":{"type":"string"}}}}`, "ok", "items"),
		s.enterpriseAppCheck, ex("检查飞书应用", `{"kind":"feishu"}`, ""))
	check.Input = json.RawMessage(objSchema(kindIn, "kind"))
	uiOnly(&check)
	setUse := mutationSpec("platform.enterprise_app.set_use", "开关企业应用用途",
		"打开或关闭企业微信 / 钉钉 / 飞书的一项用途：扫码登录（login）、通讯录同步（directory）、消息通知（notify）。"+
			"需要先保存应用凭据；三项都关闭时停用对应身份源。关闭扫码登录时，如果这是最后一个可用的登录方式会被拒绝（conflict）。"+
			"员工连接器与企业机器人在各自页面设置。",
		contract.RiskHigh, true,
		prop("kind", `{"type":"string","enum":["wecom","dingtalk","feishu"]}`)+","+prop("use", `{"type":"string","enum":["login","directory","notify"]}`)+","+prop("on", `{"type":"boolean"}`),
		enterpriseAppSchema, []string{"kind", "use", "on"}, s.enterpriseAppSetUse,
		ex("开启飞书扫码登录", `{"kind":"feishu","use":"login","on":true}`, ""),
		ex("关闭飞书通讯录同步", `{"kind":"feishu","use":"directory","on":false}`, ""))
	setUse.Confirm = contract.ConfirmNone
	uiOnly(&setUse)
	return []contract.CapabilitySpec{list, save, clear, check, setUse}
}

func (s *Service) enterpriseAppList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var items []map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		items, err = s.enterpriseAppViewsTx(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) enterpriseAppViewOf(ctx context.Context, tx pgx.Tx, kind string) (map[string]any, error) {
	items, err := s.enterpriseAppViewsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if it["kind"] == kind {
			return it, nil
		}
	}
	return nil, notFound("企业应用")
}

func (s *Service) encryptIdP(plain string) (string, error) {
	if s.d.EncryptSecret == nil {
		return "", contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
	}
	enc, err := s.d.EncryptSecret(idpSecretPurpose, plain)
	if err != nil {
		return "", fmt.Errorf("加密企业应用凭据: %w", err)
	}
	return enc, nil
}

func (s *Service) enterpriseAppSave(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind          string  `json:"kind"`
		AppID         *string `json:"appId"`
		Secret        string  `json:"secret"`
		AgentID       *string `json:"agentId"`
		CorpID        *string `json:"corpId"`
		Domain        *string `json:"domain"`
		ContactSecret string  `json:"contactSecret"`
		BotID         *string `json:"botId"`
		BotSecret     string  `json:"botSecret"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	trim := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := strings.TrimSpace(*p)
		return &v
	}
	in.AppID, in.AgentID, in.CorpID, in.BotID = trim(in.AppID), trim(in.AgentID), trim(in.CorpID), trim(in.BotID)
	in.Secret, in.ContactSecret, in.BotSecret = strings.TrimSpace(in.Secret), strings.TrimSpace(in.ContactSecret), strings.TrimSpace(in.BotSecret)
	if in.Kind != EnterpriseAppWeCom && (in.BotID != nil || in.BotSecret != "") {
		return nil, validation("botId", reasonInvalid, "智能机器人只属于企业微信")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		now := s.d.Now()
		me := c.Principal.UserID
		creds, err := loadAppCreds(ctx, tx)
		if err != nil {
			return nil, err
		}
		saveCred := func(item, field string, id *string, secret string) error {
			old, exists := creds[item]
			appID := old.AppID
			if id != nil {
				appID = *id
			}
			if appID == "" {
				return validation(field, reasonInvalid, "请填写 "+map[string]string{EnterpriseAppWeComBot: "BotID", EnterpriseAppWechatMP: "AppID"}[item])
			}
			cipher := old.Secret
			if secret != "" {
				if cipher, err = s.encryptIdP(secret); err != nil {
					return err
				}
			} else if !exists {
				return validation(strings.Replace(field, "Id", "Secret", 1), reasonInvalid, "请填写 Secret")
			}
			if _, err := tx.Exec(ctx, connQ("app_cred_upsert"), item, appID, cipher, me, now); err != nil {
				return fmt.Errorf("保存企业应用凭据: %w", err)
			}
			return nil
		}
		changed := []string{}
		switch in.Kind {
		case EnterpriseAppWechatMP:
			if err := saveCred(EnterpriseAppWechatMP, "appId", in.AppID, in.Secret); err != nil {
				return nil, err
			}
			changed = append(changed, "mp")
		default:
			if in.AppID != nil || in.Secret != "" || in.AgentID != nil || in.CorpID != nil || in.Domain != nil || in.ContactSecret != "" {
				if err := s.saveIMAppTx(ctx, tx, in.Kind, in.AppID, in.Secret, in.AgentID, in.CorpID, in.Domain, in.ContactSecret); err != nil {
					return nil, err
				}
				changed = append(changed, "app")
			}
			if in.BotID != nil || in.BotSecret != "" {
				if err := saveCred(EnterpriseAppWeComBot, "botId", in.BotID, in.BotSecret); err != nil {
					return nil, err
				}
				changed = append(changed, "bot")
			}
		}
		if len(changed) == 0 {
			return nil, validation("appId", reasonInvalid, "没有要保存的内容")
		}
		v, err := s.enterpriseAppViewOf(ctx, tx, in.Kind)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"kind": in.Kind, "changed": strings.Join(changed, ",")}
		return &outcome{Value: v, Ident: sum, Summary: sum}, nil
	})
}

// saveIMAppTx 合并 IM 身份源的应用凭据；没有身份源时新建一条未启用的（不开启登录）。
func (s *Service) saveIMAppTx(ctx context.Context, tx pgx.Tx, kind string, appID *string, secret string, agentID, corpID, domain *string, contact string) error {
	idps, err := loadAppIdPs(ctx, tx)
	if err != nil {
		return err
	}
	a := idps[kind]
	var cfg IMConfig
	var oldSecret IMSecret
	if a != nil {
		raw, err := tx.Query(ctx, `SELECT config FROM platform.idp WHERE id = $1`, a.ID)
		if err != nil {
			return err
		}
		var b []byte
		for raw.Next() {
			if err := raw.Scan(&b); err != nil {
				raw.Close()
				return err
			}
		}
		raw.Close()
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("解析身份源配置: %w", err)
		}
		if a.Secret != nil && *a.Secret != "" {
			plain, err := s.decrypt(*a.Secret)
			if err != nil {
				return fmt.Errorf("解密身份源密钥: %w", err)
			}
			if oldSecret, err = ParseIMSecret(plain); err != nil {
				return fmt.Errorf("解析身份源密钥: %w", err)
			}
		}
	}
	if appID != nil {
		cfg.ClientID = *appID
	}
	if agentID != nil {
		cfg.AgentID = *agentID
	}
	if corpID != nil {
		cfg.CorpID = *corpID
	}
	if domain != nil {
		cfg.Domain = *domain
	}
	if secret != "" {
		oldSecret.App = secret
	}
	if contact != "" {
		oldSecret.Contact = contact
	}
	if oldSecret.App == "" {
		return validation("secret", reasonInvalid, "请填写应用 Secret")
	}
	rawCfg, _ := json.Marshal(cfg)
	norm, err := normalizeIdPConfig(kind, rawCfg)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			ce.FieldErrors = nil
			return validation("appId", reasonInvalid, strings.TrimPrefix(ce.Message, "config: "))
		}
		return err
	}
	b, _ := json.Marshal(oldSecret)
	enc, err := s.encryptIdP(string(b))
	if err != nil {
		return err
	}
	if a == nil {
		id := s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.idp (id, kind, name, config, secret, enabled) VALUES ($1, $2, $3, $4, $5, false)`,
			id, kind, enterpriseAppTitle(kind), []byte(norm), enc); err != nil {
			return fmt.Errorf("新建身份源: %w", err)
		}
		return notifyIdPChanged(ctx, tx, id)
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.idp SET config = $2, secret = $3 WHERE id = $1`, a.ID, []byte(norm), enc); err != nil {
		return fmt.Errorf("更新身份源凭据: %w", err)
	}
	return notifyIdPChanged(ctx, tx, a.ID)
}

func (s *Service) enterpriseAppClear(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind string `json:"kind"`
		Item string `json:"item"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var item string
	switch {
	case in.Kind == EnterpriseAppWechatMP:
		item = EnterpriseAppWechatMP
	case in.Kind == EnterpriseAppWeCom && in.Item == "bot":
		item = EnterpriseAppWeComBot
	default:
		return nil, validation("kind", reasonInvalid, "企业微信 / 钉钉 / 飞书的应用凭据不能单独清除；不再使用时在登录方式页关闭登录、通讯录同步与消息通知即可")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := tx.Exec(ctx, connQ("app_cred_delete"), item); err != nil {
			return nil, fmt.Errorf("清除企业应用凭据: %w", err)
		}
		v, err := s.enterpriseAppViewOf(ctx, tx, in.Kind)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"kind": in.Kind, "item": item}
		return &outcome{Value: v, Ident: sum, Summary: sum}, nil
	})
}

func (s *Service) enterpriseAppCheck(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind string `json:"kind"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var sec *EnterpriseAppSecret
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		sec, err = s.enterpriseAppSecretTx(ctx, tx, in.Kind)
		return err
	})
	if err != nil {
		return nil, err
	}
	title := enterpriseAppTitle(in.Kind)
	items := []any{}
	ok := true
	if sec == nil || sec.AppID == "" {
		ok = false
		items = append(items, map[string]any{"key": "app", "label": "应用凭据", "ok": false, "message": "还没有填写" + title + "的应用凭据"})
	} else if in.Kind == EnterpriseAppWechatMP {
		// 公众号换取 access_token 会让已在用的令牌失效（公众号令牌全局唯一），这里只检查网络，凭据在首次使用时校验。
		pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		perr := s.connectorProbe()(pctx, wechatMPHost)
		cancel()
		msg := "服务器可以访问微信公众平台（凭据在第一次使用时校验）"
		if perr != nil {
			ok = false
			msg = "服务器访问不到微信公众平台，请检查网络或代理设置"
		}
		items = append(items, map[string]any{"key": "app", "label": "网络", "ok": perr == nil, "message": msg})
	} else if p := s.enterpriseAppProber(); p == nil {
		ok = false
		items = append(items, map[string]any{"key": "app", "label": "应用凭据", "ok": false, "message": "检查服务未启用"})
	} else {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		perr := p.ProbeEnterpriseApp(pctx, *sec)
		cancel()
		msg := "凭据正确，服务器可以访问" + title
		if perr != nil {
			ok = false
			msg = enterpriseAppProbeMessage(title, perr)
		}
		items = append(items, map[string]any{"key": "app", "label": "应用凭据", "ok": perr == nil, "message": msg})
	}
	if in.Kind == EnterpriseAppWeCom && sec != nil && sec.BotID != "" {
		pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		perr := s.connectorProbe()(pctx, wecomBotWSHost)
		cancel()
		msg := "服务器可以访问企业微信机器人长连接地址"
		if perr != nil {
			ok = false
			msg = "服务器访问不到企业微信机器人长连接地址，请检查网络或代理"
		}
		items = append(items, map[string]any{"key": "bot", "label": "智能机器人", "ok": perr == nil, "message": msg})
	}
	return result(map[string]any{"ok": ok, "items": items}), nil
}

// enterpriseAppProbeMessage 把检查失败转成业务话术（凭据错误 / 网络不通）。
func enterpriseAppProbeMessage(title string, err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Code == contract.CodeValidationFailed {
		return title + "拒绝了这组凭据，请核对应用 ID 与 Secret"
	}
	var perm interface{ Permanent() bool }
	if errors.As(err, &perm) && perm.Permanent() {
		return title + "拒绝了这组凭据，请核对应用 ID 与 Secret"
	}
	return "服务器连不上" + title + "，请检查网络或代理设置"
}
