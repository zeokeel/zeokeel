package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 企业机器人（第 23 章 6.2、5.7.5，ADR-391～396）：公司的公共答疑窗口。
//   - 只读管理员绑定的知识库（kb_grant.subject_type = 'bot'），访问判定按机器人主体，不按提问人；
//   - 不进员工的 Agent 任务循环：轻量问答服务 BotAnswer（bot_answer.go），工具只有知识库只读工具；
//   - 平台管理员在管理后台「集成 → 企业机器人」配置；运营页看对话记录、赞踩、没答上来的问题、按天用量；
//   - 用量计到机器人所属部门（不计到任何个人）。

const (
	botAudienceInternal = "internal"
	botAudienceExternal = "external"

	botNameMaxRunes     = 40
	botIntroMaxRunes    = 200
	botGreetingMaxRunes = 500
	botPersonaMaxRunes  = 2000
	botFallbackMaxRunes = 500
	botMaxKBs           = 20

	// botChannelTrial 是管理后台网页试用的渠道标识（只出现在对话记录里，不是可配置渠道）。
	botChannelTrial = "trial"
)

// botDefaultFallback 是「查不到时的提示语」的默认值。
const botDefaultFallback = "这个问题我暂时没有查到答案，可以换个说法再问问，或者联系相关负责同事。"

//go:embed bot.sql
var botSQLText string

var botSQL = parseNamedSQL(botSQLText)

func botQ(name string) string { return namedQ(botSQL, "bot.sql", name) }

// botInput 是新建 / 修改机器人的可编辑字段。
type botInput struct {
	Name         string     `json:"name"`
	Avatar       string     `json:"avatar"`
	Intro        string     `json:"intro"`
	Greeting     string     `json:"greeting"`
	Persona      string     `json:"persona"`
	ModelKey     string     `json:"modelKey"`
	FallbackText string     `json:"fallbackText"`
	DepartmentID *uuid.UUID `json:"departmentId"`
	Audience     string     `json:"audience"`
	Enabled      bool       `json:"enabled"`
}

func botTooLong(field string, max int, what string) error {
	return validation(field, reasonInvalid, fmt.Sprintf("%s不能超过 %d 字", what, max))
}

// normalizeBotInput 去掉首尾空白并校验长度；面向默认内部，提示语为空时用默认值。
func normalizeBotInput(in botInput) (botInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Avatar = strings.TrimSpace(in.Avatar)
	in.Intro = strings.TrimSpace(in.Intro)
	in.Greeting = strings.TrimSpace(in.Greeting)
	in.Persona = strings.TrimSpace(in.Persona)
	in.ModelKey = strings.TrimSpace(in.ModelKey)
	in.FallbackText = strings.TrimSpace(in.FallbackText)
	if in.Name == "" {
		return in, validation("name", reasonRequired, "请填写机器人名称")
	}
	if utf8.RuneCountInString(in.Name) > botNameMaxRunes {
		return in, botTooLong("name", botNameMaxRunes, "名称")
	}
	if utf8.RuneCountInString(in.Avatar) > 32 {
		return in, validation("avatar", reasonInvalid, "头像不合法")
	}
	if utf8.RuneCountInString(in.Intro) > botIntroMaxRunes {
		return in, botTooLong("intro", botIntroMaxRunes, "一句话介绍")
	}
	if utf8.RuneCountInString(in.Greeting) > botGreetingMaxRunes {
		return in, botTooLong("greeting", botGreetingMaxRunes, "开场白")
	}
	if utf8.RuneCountInString(in.Persona) > botPersonaMaxRunes {
		return in, botTooLong("persona", botPersonaMaxRunes, "人设提示词")
	}
	if utf8.RuneCountInString(in.FallbackText) > botFallbackMaxRunes {
		return in, botTooLong("fallbackText", botFallbackMaxRunes, "查不到时的提示语")
	}
	if utf8.RuneCountInString(in.ModelKey) > 32 {
		return in, validation("modelKey", reasonInvalid, "模型不合法")
	}
	if in.FallbackText == "" {
		in.FallbackText = botDefaultFallback
	}
	switch in.Audience {
	case "":
		in.Audience = botAudienceInternal
	case botAudienceInternal, botAudienceExternal:
	default:
		return in, validation("audience", reasonInvalid, "面向只能是内部或外部")
	}
	return in, nil
}

// botRow 是一个机器人（含所属部门名）。
type botRow struct {
	ID             uuid.UUID  `json:"id"`
	Name           string     `json:"name"`
	Avatar         string     `json:"avatar"`
	Intro          string     `json:"intro"`
	Greeting       string     `json:"greeting"`
	Persona        string     `json:"persona"`
	ModelKey       string     `json:"modelKey"`
	FallbackText   string     `json:"fallbackText"`
	DepartmentID   *uuid.UUID `json:"departmentId,omitempty"`
	DepartmentName string     `json:"departmentName"`
	Audience       string     `json:"audience"`
	Enabled        bool       `json:"enabled"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

func scanBotRow(r pgx.Row) (botRow, error) {
	var b botRow
	err := r.Scan(&b.ID, &b.Name, &b.Avatar, &b.Intro, &b.Greeting, &b.Persona, &b.ModelKey, &b.FallbackText, &b.DepartmentID,
		&b.DepartmentName, &b.Audience, &b.Enabled, &b.CreatedAt, &b.UpdatedAt)
	return b, err
}

func loadBotTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (botRow, error) {
	b, err := scanBotRow(tx.QueryRow(ctx, botQ("bot_get"), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, notFound("机器人")
	}
	if err != nil {
		return b, fmt.Errorf("读取机器人: %w", err)
	}
	return b, nil
}

// botKBRef 是机器人绑定的一个知识库。
type botKBRef struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Pages       int       `json:"pages"`
}

func loadBotKBsTx(ctx context.Context, tx pgx.Tx, botID uuid.UUID) ([]botKBRef, error) {
	rows, err := tx.Query(ctx, kbQ("kb_bot_accessible"), botID)
	if err != nil {
		return nil, fmt.Errorf("读取机器人绑定的知识库: %w", err)
	}
	defer rows.Close()
	out := []botKBRef{}
	for rows.Next() {
		var k botKBRef
		if err := rows.Scan(&k.ID, &k.Name, &k.Description, &k.Pages); err != nil {
			return nil, fmt.Errorf("读取机器人绑定的知识库: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// setBotKBsTx 整体替换机器人绑定的知识库（kb_grant 中 subject_type = 'bot' 的行）。
func setBotKBsTx(ctx context.Context, tx pgx.Tx, botID uuid.UUID, kbIDs []uuid.UUID, now time.Time) error {
	ids := uniqueUUIDs(kbIDs)
	if len(ids) > botMaxKBs {
		return validation("kbIds", reasonInvalid, fmt.Sprintf("一个机器人最多绑定 %d 个知识库", botMaxKBs))
	}
	if _, err := tx.Exec(ctx, kbQ("kb_bot_grants_clear"), botID); err != nil {
		return fmt.Errorf("设置机器人知识库: %w", err)
	}
	for _, id := range ids {
		tag, err := tx.Exec(ctx, kbQ("kb_bot_grant_insert"), id, botID, now)
		if err != nil {
			return fmt.Errorf("设置机器人知识库: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return validation("kbIds", reasonNotFound, "有的知识库不存在或已删除")
		}
	}
	return nil
}

// ---- 渠道定义 ----

// botChannelField 是渠道配置表单中的一项（机密项只写不回显）。
type botChannelField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Secret      bool   `json:"secret,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

// botChannelKind 是一种渠道：名称、是否需要企业应用、配置项、在对方后台要做的事、是否支持流式。
type botChannelKind struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	// AppKind 是需要的企业应用（第 23 章 6.1）：feishu / dingtalk 为 platform.idp 中该类身份源（可选择具体哪一个）；
	// wecom_bot / wechat_mp 为渠道设置里填写的单项凭据（platform.enterprise_app_credential）；空为不需要。
	AppKind   string            `json:"appKind,omitempty"`
	Fields    []botChannelField `json:"fields"`
	Steps     []string          `json:"steps"`
	Streaming bool              `json:"streaming"`
	PublicURL bool              `json:"publicUrl,omitempty"` // 需要公网可访问的回调地址
}

// botChannelKinds 是全部渠道（顺序即界面顺序）。连接逻辑在渠道适配器（r7channel / r7embed），这里只定义配置项与说明。
func botChannelKinds() []botChannelKind {
	kinds := []botChannelKind{
		{Kind: "wecom", Title: "企业微信", Summary: "企业微信智能机器人，单聊直接问，群里 @ 它提问；回答逐字显示。", Streaming: true, AppKind: "wecom_bot",
			Steps: []string{
				"在企业微信管理后台「应用管理 → 智能机器人」创建机器人，接收消息方式选择「API 模式（长连接）」，不需要公网地址。",
				"把机器人的 BotID 和 Secret 填到本渠道的「应用凭据」里（只需填一次，所有机器人共用）。",
				"回到这里启用；把机器人添加到需要的群，或告诉同事可以单聊它。",
			}},
		{Kind: "feishu", Title: "飞书", Summary: "飞书机器人，单聊直接问，群里 @ 它提问；回答以卡片逐字显示。", Streaming: true, AppKind: "feishu",
			Steps: []string{
				"在飞书开放平台打开公司的企业自建应用（与登录共用的那个即可），在「添加应用能力」里开启机器人。",
				"「事件与回调」选择「使用长连接接收事件」，订阅「接收消息」事件，不需要公网地址。",
				"在「权限管理」开通：读取用户发给机器人的单聊消息、获取群组中 @ 机器人的消息、以应用的身份发消息；" +
					"需要逐字显示时再开通「创建与更新卡片」（cardkit:card:write），没开通时一次性回复。",
				"发布新版本，然后在下面选择这个企业应用。",
			}},
		{Kind: "dingtalk", Title: "钉钉", Summary: "钉钉机器人，单聊直接问，群里 @ 它提问。", AppKind: "dingtalk",
			Fields: []botChannelField{
				{Key: "robotCode", Label: "机器人编码（RobotCode）", Placeholder: "一般与应用的 Client ID 相同，可不填"},
				{Key: "aiCardTemplateId", Label: "AI 卡片模板 ID（可选）", Placeholder: "在钉钉卡片平台创建 AI 卡片模板后填写；不填时一次性回复"},
			},
			Steps: []string{
				"在钉钉开发者后台打开公司的企业内部应用，在「应用能力」里添加机器人。",
				"消息接收模式选择「Stream 模式」，不需要公网地址。",
				"发布机器人，然后在下面选择这个企业应用。",
				"需要逐字显示时，在钉钉卡片平台新建 AI 卡片模板（变量 content），把模板 ID 填到上面，并给应用开通卡片相关权限。",
			}},
		{Kind: "web", Title: "网页嵌入", Summary: "放在公司官网或内部系统里的对话窗口，可以用链接打开，也可以用 iframe 嵌入。", Streaming: true,
			Steps: []string{
				"启用后平台会生成专属访问链接和嵌入代码。",
				"把链接发给需要的人，或把嵌入代码交给网站管理员放到页面上。",
			}},
		{Kind: "mp", Title: "微信服务号", Summary: "关注服务号的人在公众号对话框里提问；回答为纯文本。", PublicURL: true, AppKind: "wechat_mp",
			Fields: []botChannelField{
				{Key: "token", Label: "令牌（Token）", Secret: true, Required: true, Placeholder: "3–32 位英文字母或数字，与公众平台填写的一致"},
				{Key: "aesKey", Label: "消息加解密密钥（EncodingAESKey）", Secret: true, Placeholder: "43 位，安全模式或兼容模式时填写"},
			},
			// 第 23.6.3.2 节（r7embed，ADR-410、411）：先在平台保存令牌，再到公众平台提交（提交时微信会来验证）。
			Steps: []string{
				"需要已认证的微信服务号（客服消息接口只对认证号开放），并且平台地址能从公网访问（80 或 443 端口）。",
				"把服务号的 AppID 和 AppSecret 填到本渠道的「应用凭据」里（只需填一次，所有机器人共用），并把平台服务器的出口 IP 加到公众平台「基本配置 → IP 白名单」。",
				"在这里填写令牌（和消息加解密密钥），打开开关并保存。",
				"到微信公众平台「设置与开发 → 基本配置 → 服务器配置」：URL 填上面的服务器地址，令牌、密钥与这里一致，加解密方式推荐安全模式；点「提交」后再点「启用」。状态变为「已连通」即可使用。",
			}},
	}
	// 没有配置项的渠道也输出空数组（界面直接 fields.map，null 会让向导崩溃）。
	for i := range kinds {
		if kinds[i].Fields == nil {
			kinds[i].Fields = []botChannelField{}
		}
	}
	return kinds
}

func botChannelKindOf(kind string) (botChannelKind, bool) {
	for _, k := range botChannelKinds() {
		if k.Kind == kind {
			return k, true
		}
	}
	return botChannelKind{}, false
}

// botChannelKindEnum 是 JSON Schema 中的渠道枚举。
func botChannelKindEnum() string {
	var ks []string
	for _, k := range botChannelKinds() {
		ks = append(ks, `"`+k.Kind+`"`)
	}
	return `{"type":"string","enum":[` + strings.Join(ks, ",") + `]}`
}

// botJSON 把值编码为 JSON（编码失败返回空对象）。
func botJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
