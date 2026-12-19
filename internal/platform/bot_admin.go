package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 企业机器人管理能力（管理后台「集成 → 企业机器人」，第 23 章 5.7.5，ADR-394）：全部界面专用，平台管理员可用；
// 「没答上来的问题」另对知识库管理员开放（按库查看与转为资料草稿，ADR-396）。

const (
	exBotID       = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c7a01"
	exBotDeleteID = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c7a02"
	exBotConvID   = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c7b01"
	exBotAnswerID = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c7c01"
	exBotGapID    = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c7c02"
	exBotGap2ID   = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c7c03"
)

func botForbidden() error {
	return contract.Errorf(contract.CodeForbidden, "只有平台管理员可以管理企业机器人")
}

// botAdminCheck 要求调用者是平台管理员。
func (s *Service) botAdminCheck(ctx context.Context, c *contract.Call) error {
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return err
	}
	if !admin {
		return botForbidden()
	}
	return nil
}

const botRowProps = `"id":` + uuidType + `,"name":{"type":"string"},"avatar":{"type":"string"},"intro":{"type":"string"},"greeting":{"type":"string"},` +
	`"persona":{"type":"string"},"modelKey":{"type":"string"},"fallbackText":{"type":"string"},"departmentId":` + uuidType + `,"departmentName":{"type":"string"},` +
	`"audience":{"type":"string","enum":["internal","external"]},"enabled":{"type":"boolean"},"createdAt":` + dateTime + `,"updatedAt":` + dateTime

var botRowSchema = `{"type":"object","properties":{` + botRowProps + `},"required":["id","name","audience","enabled","fallbackText"]}`

const botChannelViewSchema = `{"type":"object","properties":{"id":` + uuidType + `,"kind":{"type":"string"},"enabled":{"type":"boolean"},` +
	`"enterpriseAppId":` + uuidType + `,"enterpriseAppName":{"type":"string"},"config":{"type":"object"},"secretsSet":{"type":"array","items":{"type":"string"}},` +
	`"status":{"type":"string","enum":["off","pending","connected","error"]},"lastError":{"type":"string"},"statusAt":` + dateTime + `,"updatedAt":` + dateTime + `},` +
	`"required":["kind","enabled","status","config","secretsSet"]}`

const botCitationSchema = `{"type":"object","properties":{"kbId":` + uuidType + `,"kbName":{"type":"string"},"path":{"type":"string"},"title":{"type":"string"},"link":{"type":"string"}},"required":["kbId","path","title","link"]}`

func botEditableProps() string {
	return prop("name", `{"type":"string","minLength":1,"maxLength":40}`) + "," +
		prop("avatar", `{"type":"string","maxLength":32}`) + "," +
		prop("intro", `{"type":"string","maxLength":200}`) + "," +
		prop("greeting", `{"type":"string","maxLength":500}`) + "," +
		prop("persona", `{"type":"string","maxLength":2000}`) + "," +
		prop("modelKey", `{"type":"string","maxLength":32}`) + "," +
		prop("fallbackText", `{"type":"string","maxLength":500}`) + "," +
		prop("departmentId", `{"type":["string","null"],"format":"uuid"}`) + "," +
		prop("audience", `{"type":"string","enum":["internal","external"]}`) + "," +
		prop("enabled", `{"type":"boolean"}`) + "," +
		prop("kbIds", `{"type":"array","maxItems":20,"items":`+uuidType+`}`)
}

func (s *Service) botSpecs() []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	botIn := prop("botId", uuidType)
	list := querySpec("platform.bot.list", "企业机器人列表",
		"平台管理员查看全部企业机器人：基本信息、绑定的知识库数、各渠道状态、近 7 天提问数与没答上来的数量、待处理的问题数。",
		"", outSchema(`"items":{"type":"array","items":{"type":"object","properties":{`+botRowProps+`,"kbs":{"type":"integer"},"channels":{"type":"array"},`+
			`"questions7d":{"type":"integer"},"unanswered7d":{"type":"integer"},"openGaps":{"type":"integer"}},"required":["id","name","kbs","channels"]}}`, "items"),
		s.botList, ex("机器人列表", `{}`, ""))
	get := querySpec("platform.bot.get", "企业机器人详情",
		"读取一个机器人的配置、绑定的知识库、渠道配置与状态（机密项只回报是否已填写），以及可选的渠道、企业应用与模型。",
		idIn, outSchema(`"bot":`+botRowSchema+`,"kbs":{"type":"array"},"channels":{"type":"array","items":`+botChannelViewSchema+`},`+
			`"channelKinds":{"type":"array"},"enterpriseApps":{"type":"array"},"models":{"type":"array"}`, "bot", "kbs", "channels", "channelKinds"),
		s.botGet, ex("查看机器人", `{"id":"`+exBotID+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idIn, "id"))
	create := mutationSpec("platform.bot.create", "新建企业机器人",
		"新建一个企业机器人：名称、介绍、开场白、人设、查不到时的提示语、所属部门（用量归属）、面向内部还是外部、绑定的知识库。"+
			"绑定的知识库内容对所有能找到这个机器人的人可见。",
		contract.RiskLow, false, botEditableProps(), botRowSchema, []string{"name"}, s.botCreate,
		ex("新建人事答疑机器人", `{"name":"示例：人事小助手","intro":"回答考勤、假期问题","kbIds":["`+exKBID+`"]}`, ""))
	update := mutationSpec("platform.bot.update", "修改企业机器人", "修改机器人配置；给出 kbIds 时整体替换绑定的知识库。",
		contract.RiskLow, false, idIn+","+botEditableProps(), botRowSchema, []string{"id"}, s.botUpdate,
		ex("改提示语", `{"id":"`+exBotID+`","fallbackText":"没查到，请联系人事部"}`, ""))
	del := mutationSpec("platform.bot.delete", "删除企业机器人", "删除机器人及其渠道配置、对话记录与知识库绑定（不可恢复）。",
		contract.RiskMedium, true, idIn, outSchema(`"id":`+uuidType+`,"deleted":{"type":"boolean"}`, "id", "deleted"), []string{"id"}, s.botDelete,
		ex("删除机器人", `{"id":"`+exBotDeleteID+`"}`, `{"id":"`+exBotDeleteID+`","deleted":true}`))
	chSave := mutationSpec("platform.bot.channel.save", "设置机器人渠道",
		"保存机器人在某个渠道（企业微信、飞书、钉钉、网页、微信服务号）的启用状态与配置；机密项只写不回显，不填表示保持原值。保存后由渠道服务重新连接。",
		contract.RiskLow, false, botIn+","+prop("kind", botChannelKindEnum())+","+prop("enabled", `{"type":"boolean"}`)+","+
			prop("enterpriseAppId", `{"type":["string","null"],"format":"uuid"}`)+","+
			prop("config", `{"type":"object","additionalProperties":{"type":"string","maxLength":500}}`)+","+
			prop("secrets", `{"type":"object","additionalProperties":{"type":"string","maxLength":2000}}`),
		botChannelViewSchema, []string{"botId", "kind"}, s.botChannelSave,
		ex("启用网页嵌入", `{"botId":"`+exBotID+`","kind":"web","enabled":true}`, ""))
	trial := mutationSpec("platform.bot.trial", "试用企业机器人",
		"在管理后台用网页和机器人对话（与渠道里的回答完全相同）。请求头 Accept: text/event-stream 时以 `event: delta`（data 为 {text}）流式输出，"+
			"最后返回完整回答、引用的页面与消息 ID；出错时 answered 为 false 并在 error 中说明原因。",
		contract.RiskLow, false, botIn+","+prop("sessionId", `{"type":"string","minLength":1,"maxLength":64}`)+","+prop("text", `{"type":"string","minLength":1,"maxLength":2000}`),
		outSchema(`"messageId":`+uuidType+`,"text":{"type":"string"},"citations":{"type":"array","items":`+botCitationSchema+`},"answered":{"type":"boolean"},"error":{"type":"string"}`,
			"text", "citations", "answered"),
		[]string{"botId", "sessionId", "text"}, s.botTrial,
		ex("试用", `{"botId":"`+exBotID+`","sessionId":"example","text":"年假有几天？"}`, ""))
	convList := querySpec("platform.bot.conversation.list", "机器人对话记录",
		"按最近活跃时间列出机器人的对话（可按渠道、关键词筛选，before 翻页）：渠道、对方、提问数、没答上来数、赞踩、最后一个问题。",
		botIn+","+prop("channel", `{"type":"string","maxLength":16}`)+","+prop("q", `{"type":"string","maxLength":100}`)+","+
			prop("before", dateTime)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":100}`),
		outSchema(`"items":{"type":"array"},"nextBefore":`+nullDateStr, "items"), s.botConversationList,
		ex("对话记录", `{"botId":"`+exBotID+`"}`, ""))
	convList.Input = json.RawMessage(objSchema(botIn+","+prop("channel", `{"type":"string","maxLength":16}`)+","+prop("q", `{"type":"string","maxLength":100}`)+","+
		prop("before", dateTime)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":100}`), "botId"))
	convGet := querySpec("platform.bot.conversation.get", "机器人对话详情", "读取一段对话的全部提问与回答（含引用、是否答上来、赞踩、用量）。",
		idIn, outSchema(`"conversation":{"type":"object"},"messages":{"type":"array"}`, "conversation", "messages"), s.botConversationGet,
		ex("对话详情", `{"id":"`+exBotConvID+`"}`, ""))
	convGet.Input = json.RawMessage(objSchema(idIn, "id"))
	feedback := mutationSpec("platform.bot.feedback", "评价机器人回答",
		"给一条回答点赞（1）、点踩（-1）或取消（0）。被踩的回答进入「没答上来的问题」待处理。",
		contract.RiskLow, false, botIn+","+prop("messageId", uuidType)+","+prop("value", `{"type":"integer","enum":[-1,0,1]}`),
		outSchema(`"messageId":`+uuidType+`,"value":{"type":"integer"}`, "messageId", "value"), []string{"botId", "messageId", "value"}, s.botFeedbackCap,
		ex("点赞", `{"botId":"`+exBotID+`","messageId":"`+exBotAnswerID+`","value":1}`, ""))
	gapList := querySpec("platform.bot.gap.list", "没答上来的问题",
		"列出机器人没答上来或被点踩的问题。平台管理员按机器人（botId）查看；知识库管理员按自己管理的库（kbId）查看绑定了该库的机器人的问题。status 默认 open（待处理）。",
		botIn+","+prop("kbId", uuidType)+","+prop("status", `{"type":"string","enum":["open","converted","ignored"]}`)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":200}`),
		outSchema(`"items":{"type":"array"}`, "items"), s.botGapList, ex("待处理的问题", `{"botId":"`+exBotID+`"}`, ""))
	gapConvert := mutationSpec("platform.bot.gap.convert", "把问题补进知识库",
		"把一个没答上来的问题连同管理员补写的答案，作为一份文字资料导入机器人绑定的某个知识库（随后自动整理进页面），问题标为已处理。需要该知识库的管理权限。",
		contract.RiskLow, false, idIn+","+prop("kbId", uuidType)+","+prop("title", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("text", `{"type":"string","minLength":1,"maxLength":200000}`),
		outSchema(`"id":`+uuidType+`,"sourceId":`+uuidType+`,"compileId":`+uuidType, "id", "sourceId"), []string{"id", "kbId", "title", "text"}, s.botGapConvert,
		ex("补进知识库", `{"id":"`+exBotGapID+`","kbId":"`+exKBID+`","title":"加班费计算","text":"问：加班费怎么算？\n答：工作日加班按 1.5 倍工资计算。"}`, ""))
	gapIgnore := mutationSpec("platform.bot.gap.ignore", "忽略问题", "把一个没答上来的问题标为不需要处理（例如与业务无关的闲聊）。",
		contract.RiskLow, false, idIn, outSchema(`"id":`+uuidType+`,"status":{"type":"string"}`, "id", "status"), []string{"id"}, s.botGapIgnore,
		ex("忽略", `{"id":"`+exBotGap2ID+`"}`, `{"id":"`+exBotGap2ID+`","status":"ignored"}`))
	stats := querySpec("platform.bot.stats", "机器人按天用量",
		"最近 7 或 30 天（平台时区）每天的提问数、答上来数、赞踩、模型调用、token 与费用（计到机器人所属部门），以及合计。",
		botIn+","+prop("days", `{"type":"integer","enum":[7,30]}`),
		outSchema(`"days":{"type":"array"},"totals":{"type":"object"}`, "days", "totals"), s.botStats, ex("近 7 天", `{"botId":"`+exBotID+`","days":7}`, ""))
	stats.Input = json.RawMessage(objSchema(botIn+","+prop("days", `{"type":"integer","enum":[7,30]}`), "botId"))

	out := []contract.CapabilitySpec{list, get, create, update, del, chSave, trial, convList, convGet, feedback, gapList, gapConvert, gapIgnore, stats}
	out = append(out, s.botEmbedSpecs()...) // 网页嵌入与服务号（bot_embed.go，ADR-409～411）
	for i := range out {
		out[i] = kbUIOnly(out[i])
	}
	return out
}

// ---- 列表与详情 ----

func (s *Service) botList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	items := []map[string]any{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, botQ("bot_list"), s.d.Now().Add(-7*24*time.Hour))
		if err != nil {
			return fmt.Errorf("读取机器人: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var b botRow
			var kbs, q7, u7, gaps int
			var channels json.RawMessage
			if err := rows.Scan(&b.ID, &b.Name, &b.Avatar, &b.Intro, &b.Greeting, &b.Persona, &b.ModelKey, &b.FallbackText, &b.DepartmentID,
				&b.DepartmentName, &b.Audience, &b.Enabled, &b.CreatedAt, &b.UpdatedAt, &kbs, &channels, &q7, &u7, &gaps); err != nil {
				return fmt.Errorf("读取机器人: %w", err)
			}
			m := botRowMap(b)
			m["kbs"], m["channels"], m["questions7d"], m["unanswered7d"], m["openGaps"] = kbs, channels, q7, u7, gaps
			items = append(items, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func botRowMap(b botRow) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(botJSON(b), &m)
	return m
}

// botChannelView 是渠道配置的展示形态（机密只回报已填写的项名）。
type botChannelView struct {
	ID                uuid.UUID         `json:"id"`
	Kind              string            `json:"kind"`
	Enabled           bool              `json:"enabled"`
	EnterpriseAppID   *uuid.UUID        `json:"enterpriseAppId,omitempty"`
	EnterpriseAppName string            `json:"enterpriseAppName"`
	Config            map[string]string `json:"config"`
	SecretsSet        []string          `json:"secretsSet"`
	Status            string            `json:"status"`
	LastError         string            `json:"lastError"`
	StatusAt          *time.Time        `json:"statusAt,omitempty"`
	UpdatedAt         time.Time         `json:"updatedAt"`
}

func loadBotChannelsTx(ctx context.Context, tx pgx.Tx, botID uuid.UUID) ([]botChannelView, error) {
	rows, err := tx.Query(ctx, botQ("bot_channels"), botID)
	if err != nil {
		return nil, fmt.Errorf("读取机器人渠道: %w", err)
	}
	defer rows.Close()
	out := []botChannelView{}
	for rows.Next() {
		var v botChannelView
		var cfg []byte
		if err := rows.Scan(&v.ID, &v.Kind, &v.Enabled, &v.EnterpriseAppID, &v.EnterpriseAppName, &cfg, &v.SecretsSet, &v.Status, &v.LastError,
			&v.StatusAt, &v.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取机器人渠道: %w", err)
		}
		v.Config = map[string]string{}
		_ = json.Unmarshal(cfg, &v.Config)
		if v.SecretsSet == nil {
			v.SecretsSet = []string{}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) botGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	out := map[string]any{"channelKinds": botChannelKinds()}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		b, err := loadBotTx(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		out["bot"] = b
		if out["kbs"], err = loadBotKBsTx(ctx, tx, in.ID); err != nil {
			return err
		}
		if out["channels"], err = loadBotChannelsTx(ctx, tx, in.ID); err != nil {
			return err
		}
		apps, err := botEnterpriseAppsTx(ctx, tx)
		if err != nil {
			return err
		}
		out["enterpriseApps"] = apps
		models, err := botModelChoicesTx(ctx, tx)
		if err != nil {
			return err
		}
		out["models"] = models
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

// botIdpAppKind 判断企业应用是否为身份源类（需要选择具体哪一个身份源）。
func botIdpAppKind(k string) bool { return k == "feishu" || k == "dingtalk" }

// botEnterpriseAppTitle 是单项凭据类企业应用的名称。
// bounded: 只读常量表，初始化后不再写入。
var botEnterpriseAppTitle = map[string]string{"wecom_bot": "企业微信智能机器人", "wechat_mp": "微信服务号"}

// botEnterpriseAppsTx 列出渠道可用的企业应用：飞书 / 钉钉身份源（id、名称、是否启用），企业微信智能机器人与服务号（是否已在企业应用页填写）。
func botEnterpriseAppsTx(ctx context.Context, tx pgx.Tx) ([]map[string]any, error) {
	apps := []map[string]any{}
	rows, err := tx.Query(ctx, botQ("bot_enterprise_apps"))
	if err != nil {
		return nil, fmt.Errorf("读取企业应用: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		var kind, name string
		var enabled bool
		if err := rows.Scan(&id, &kind, &name, &enabled); err != nil {
			rows.Close()
			return nil, err
		}
		if botIdpAppKind(kind) {
			apps = append(apps, map[string]any{"kind": kind, "id": id, "name": name, "configured": true, "enabled": enabled})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	creds := map[string]string{}
	rows, err = tx.Query(ctx, botQ("bot_app_credentials"))
	if err != nil {
		return nil, fmt.Errorf("读取企业应用凭据: %w", err)
	}
	for rows.Next() {
		var item, appID string
		if err := rows.Scan(&item, &appID); err != nil {
			rows.Close()
			return nil, err
		}
		creds[item] = appID
	}
	rows.Close()
	for _, k := range []string{"wecom_bot", "wechat_mp"} {
		appID, ok := creds[k]
		apps = append(apps, map[string]any{"kind": k, "name": botEnterpriseAppTitle[k], "configured": ok, "appId": appID, "enabled": ok})
	}
	return apps, rows.Err()
}

// botCheckEnterpriseAppTx 校验启用渠道时所需的企业应用：已配置、类型正确、没有被其他机器人占用。
func (s *Service) botCheckEnterpriseAppTx(ctx context.Context, tx pgx.Tx, kind botChannelKind, botID uuid.UUID, appID *uuid.UUID) error {
	if kind.AppKind == "" {
		return nil
	}
	var inUseKey *uuid.UUID
	if botIdpAppKind(kind.AppKind) {
		if appID == nil {
			return validation("enterpriseAppId", reasonRequired, "请选择"+kind.Title+"企业应用")
		}
		var appKind string
		err := tx.QueryRow(ctx, botQ("bot_idp_kind"), *appID).Scan(&appKind)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && appKind != kind.AppKind {
			return validation("enterpriseAppId", reasonInvalid, "请选择"+kind.Title+"的企业应用")
		}
		if err != nil {
			return fmt.Errorf("校验企业应用: %w", err)
		}
		inUseKey = appID
	} else {
		var ok bool
		if err := tx.QueryRow(ctx, botQ("bot_app_credential_exists"), kind.AppKind).Scan(&ok); err != nil {
			return fmt.Errorf("校验企业应用: %w", err)
		}
		if !ok {
			return validation("enterpriseAppId", reasonRequired, "请先填写"+botEnterpriseAppTitle[kind.AppKind]+"的凭据（飞书、钉钉在「登录方式」里填写，企业微信智能机器人与服务号在本渠道里填写）")
		}
	}
	var other string
	err := tx.QueryRow(ctx, botQ("bot_channel_app_in_use"), botID, kind.Kind, inUseKey).Scan(&other)
	if err == nil {
		return validation("enterpriseAppId", reasonDuplicate, fmt.Sprintf("这个%s企业应用已经接在机器人「%s」上；一个企业应用只能接一个机器人", kind.Title, other))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("校验企业应用: %w", err)
	}
	return nil
}

// BotEnterpriseAppUsageTx 返回每个企业应用被多少个启用的机器人渠道使用（键与连接器框架一致：wecom_bot / feishu / dingtalk / wechat_mp），
// 由 cmd/zeokeel 注入企业应用页（SetEnterpriseAppBotUsage）。
func BotEnterpriseAppUsageTx(ctx context.Context, tx pgx.Tx) (map[string]int, error) {
	rows, err := tx.Query(ctx, botQ("bot_enterprise_app_usage"))
	if err != nil {
		return nil, fmt.Errorf("读取机器人渠道: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		if k, ok := botChannelKindOf(kind); ok && k.AppKind != "" {
			out[k.AppKind] += n
		}
	}
	return out, rows.Err()
}

// botModelChoicesTx 是可选的模型：平台默认模型（key 为空）在前，然后是「AI 模型」页中保存的其他模型。
func botModelChoicesTx(ctx context.Context, tx pgx.Tx) ([]map[string]any, error) {
	def, err := defaultAIModelTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{{"key": "", "title": "平台默认模型", "model": def.Model}}
	extras, err := listAIModelsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, m := range extras {
		if m.Key == def.Key {
			continue
		}
		title := m.Title
		if title == "" {
			title = m.Model
		}
		out = append(out, map[string]any{"key": m.Key, "title": title, "model": m.Model})
	}
	return out, nil
}

// ---- 新建 / 修改 / 删除 ----

func (s *Service) botCheckDeptTx(ctx context.Context, tx pgx.Tx, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, botQ("bot_dept_exists"), *id).Scan(&ok); err != nil {
		return fmt.Errorf("校验部门: %w", err)
	}
	if !ok {
		return validation("departmentId", reasonNotFound, "所属部门不存在")
	}
	return nil
}

func botDupName(err error) error {
	if isUniqueViolation(err) {
		return validation("name", reasonDuplicate, "已有同名的机器人")
	}
	return err
}

func (s *Service) botCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		botInput
		KBIDs []uuid.UUID `json:"kbIds"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	b, err := normalizeBotInput(in.botInput)
	if err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := s.botCheckDeptTx(ctx, tx, b.DepartmentID); err != nil {
			return nil, err
		}
		id, now := s.d.NewID(), s.d.Now()
		if _, err := tx.Exec(ctx, botQ("bot_insert"), id, b.Name, b.Avatar, b.Intro, b.Greeting, b.Persona, b.ModelKey, b.FallbackText,
			b.DepartmentID, b.Audience, b.Enabled, c.Principal.UserID, now); err != nil {
			return nil, fmt.Errorf("新建机器人: %w", botDupName(err))
		}
		if err := setBotKBsTx(ctx, tx, id, in.KBIDs, now); err != nil {
			return nil, err
		}
		row, err := loadBotTx(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: row, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) botUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID           uuid.UUID       `json:"id"`
		Name         *string         `json:"name"`
		Avatar       *string         `json:"avatar"`
		Intro        *string         `json:"intro"`
		Greeting     *string         `json:"greeting"`
		Persona      *string         `json:"persona"`
		ModelKey     *string         `json:"modelKey"`
		FallbackText *string         `json:"fallbackText"`
		DepartmentID json.RawMessage `json:"departmentId"`
		Audience     *string         `json:"audience"`
		Enabled      *bool           `json:"enabled"`
		KBIDs        *[]uuid.UUID    `json:"kbIds"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := loadBotTx(ctx, tx, in.ID)
		if err != nil {
			return nil, err
		}
		b := botInput{Name: cur.Name, Avatar: cur.Avatar, Intro: cur.Intro, Greeting: cur.Greeting, Persona: cur.Persona, ModelKey: cur.ModelKey,
			FallbackText: cur.FallbackText, DepartmentID: cur.DepartmentID, Audience: cur.Audience, Enabled: cur.Enabled}
		for _, f := range []struct {
			src *string
			dst *string
		}{{in.Name, &b.Name}, {in.Avatar, &b.Avatar}, {in.Intro, &b.Intro}, {in.Greeting, &b.Greeting}, {in.Persona, &b.Persona},
			{in.ModelKey, &b.ModelKey}, {in.FallbackText, &b.FallbackText}, {in.Audience, &b.Audience}} {
			if f.src != nil {
				*f.dst = *f.src
			}
		}
		if in.Enabled != nil {
			b.Enabled = *in.Enabled
		}
		if len(in.DepartmentID) > 0 {
			var d *uuid.UUID
			if err := json.Unmarshal(in.DepartmentID, &d); err != nil {
				return nil, validation("departmentId", reasonInvalid, "所属部门不合法")
			}
			b.DepartmentID = d
		}
		if b, err = normalizeBotInput(b); err != nil {
			return nil, err
		}
		if err := s.botCheckDeptTx(ctx, tx, b.DepartmentID); err != nil {
			return nil, err
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, botQ("bot_update"), in.ID, b.Name, b.Avatar, b.Intro, b.Greeting, b.Persona, b.ModelKey, b.FallbackText,
			b.DepartmentID, b.Audience, b.Enabled, now); err != nil {
			return nil, fmt.Errorf("修改机器人: %w", botDupName(err))
		}
		if in.KBIDs != nil {
			if err := setBotKBsTx(ctx, tx, in.ID, *in.KBIDs, now); err != nil {
				return nil, err
			}
		}
		row, err := loadBotTx(ctx, tx, in.ID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: row, Ident: map[string]any{"id": in.ID}}, nil
	})
}

func (s *Service) botDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := tx.Exec(ctx, kbQ("kb_bot_grants_clear"), in.ID); err != nil {
			return nil, fmt.Errorf("解除机器人的知识库绑定: %w", err)
		}
		var name string
		err := tx.QueryRow(ctx, botQ("bot_delete"), in.ID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("机器人")
		}
		if err != nil {
			return nil, fmt.Errorf("删除机器人: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"id": in.ID, "name": name})
		return &outcome{Value: map[string]any{"id": in.ID, "deleted": true}, AuditArgs: args}, nil
	})
}

// ---- 渠道 ----

func (s *Service) botChannelSave(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		BotID           uuid.UUID          `json:"botId"`
		Kind            string             `json:"kind"`
		Enabled         *bool              `json:"enabled"`
		EnterpriseAppID json.RawMessage    `json:"enterpriseAppId"`
		Config          *map[string]string `json:"config"`
		Secrets         map[string]string  `json:"secrets"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	kind, ok := botChannelKindOf(in.Kind)
	if !ok {
		return nil, validation("kind", reasonInvalid, "未知的渠道")
	}
	plain, secret := map[string]botChannelField{}, map[string]botChannelField{}
	for _, f := range kind.Fields {
		if f.Secret {
			secret[f.Key] = f
		} else {
			plain[f.Key] = f
		}
	}
	if in.Config != nil {
		for k := range *in.Config {
			if _, ok := plain[k]; !ok {
				return nil, validation("config", reasonInvalid, fmt.Sprintf("%s渠道没有配置项 %s", kind.Title, k))
			}
		}
	}
	for k := range in.Secrets {
		if _, ok := secret[k]; !ok {
			return nil, validation("secrets", reasonInvalid, fmt.Sprintf("%s渠道没有机密项 %s", kind.Title, k))
		}
	}
	if err := botChannelValidateSecrets(in.Kind, in.Secrets); err != nil { // 服务号令牌与密钥格式（bot_embed.go）
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadBotTx(ctx, tx, in.BotID); err != nil {
			return nil, err
		}
		var id uuid.UUID
		var enabled bool
		var appID *uuid.UUID
		var cfgRaw []byte
		var cipher string
		var keys []string
		err := tx.QueryRow(ctx, botQ("bot_channel_lock"), in.BotID, in.Kind).Scan(&id, &enabled, &appID, &cfgRaw, &cipher, &keys)
		exists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("读取渠道: %w", err)
		}
		cfg := map[string]string{}
		_ = json.Unmarshal(cfgRaw, &cfg)
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		if len(in.EnterpriseAppID) > 0 {
			var a *uuid.UUID
			if err := json.Unmarshal(in.EnterpriseAppID, &a); err != nil {
				return nil, validation("enterpriseAppId", reasonInvalid, "企业应用不合法")
			}
			appID = a
		}
		if in.Config != nil {
			cfg = map[string]string{}
			for k, v := range *in.Config {
				if v = strings.TrimSpace(v); v != "" {
					cfg[k] = v
				}
			}
		}
		// 机密：解开已有的，合入新填的（空串表示保持原值）。
		secrets := map[string]string{}
		if cipher != "" && len(in.Secrets) > 0 {
			if s.d.DecryptSecret == nil {
				return nil, contract.Errorf(contract.CodeUnavailable, "平台未配置密钥加密，不能保存渠道机密")
			}
			plainText, err := s.d.DecryptSecret(cipher)
			if err != nil {
				return nil, fmt.Errorf("解密渠道机密: %w", err)
			}
			_ = json.Unmarshal([]byte(plainText), &secrets)
		}
		changedSecret := false
		for k, v := range in.Secrets {
			if v = strings.TrimSpace(v); v != "" {
				secrets[k], changedSecret = v, true
			}
		}
		if changedSecret {
			if s.d.EncryptSecret == nil {
				return nil, contract.Errorf(contract.CodeUnavailable, "平台未配置密钥加密，不能保存渠道机密")
			}
			enc, err := s.d.EncryptSecret("bot_channel", string(botJSON(secrets)))
			if err != nil {
				return nil, fmt.Errorf("加密渠道机密: %w", err)
			}
			cipher = enc
			keys = keys[:0]
			for k := range secrets {
				keys = append(keys, k)
			}
			slices.Sort(keys)
		}
		if keys == nil {
			keys = []string{}
		}
		if enabled {
			for _, f := range kind.Fields {
				if !f.Required {
					continue
				}
				if f.Secret && !slices.Contains(keys, f.Key) || !f.Secret && cfg[f.Key] == "" {
					return nil, validation(f.Key, reasonRequired, "请填写"+f.Label)
				}
			}
			if err := s.botCheckEnterpriseAppTx(ctx, tx, kind, in.BotID, appID); err != nil {
				return nil, err
			}
		}
		status := "off"
		if enabled {
			status = "pending"
		}
		now := s.d.Now()
		if exists {
			_, err = tx.Exec(ctx, botQ("bot_channel_update"), id, enabled, appID, botJSON(cfg), cipher, keys, status, now)
		} else {
			id = s.d.NewID()
			_, err = tx.Exec(ctx, botQ("bot_channel_insert"), id, in.BotID, in.Kind, enabled, appID, botJSON(cfg), cipher, keys, status, now)
		}
		if err != nil {
			return nil, fmt.Errorf("保存渠道: %w", err)
		}
		if in.Kind == "web" { // 网页嵌入：补访问密钥，启用即可用（bot_embed.go，ADR-409）
			if err := s.botWebEnsureTx(ctx, tx, id, now); err != nil {
				return nil, err
			}
		}
		views, err := loadBotChannelsTx(ctx, tx, in.BotID)
		if err != nil {
			return nil, err
		}
		for _, v := range views {
			if v.ID == id {
				args, _ := json.Marshal(map[string]any{"botId": in.BotID, "kind": in.Kind, "enabled": enabled, "config": cfg, "secretsSet": keys})
				return &outcome{Value: v, Ident: map[string]any{"id": id}, AuditArgs: args}, nil
			}
		}
		return nil, notFound("渠道")
	})
}

// BotChannelConfig 是渠道适配器读取的一个已启用渠道（机密已解密）。
type BotChannelConfig struct {
	ID              uuid.UUID
	BotID           uuid.UUID
	BotName         string
	Kind            string
	AppKind         string     // 需要的企业应用：wecom_bot / wechat_mp（凭据在 platform.enterprise_app_credential）、feishu / dingtalk
	EnterpriseAppID *uuid.UUID // 飞书 / 钉钉：platform.idp 的 ID（企业应用凭据按身份源读取）
	Config          map[string]string
	Secrets         map[string]string
	UpdatedAt       time.Time // 配置变化后适配器据此重连
}

// BotChannelsForKind 返回某种渠道下全部启用的配置（机器人也须启用），供渠道适配器建立连接。
func (s *Service) BotChannelsForKind(ctx context.Context, kind string) ([]BotChannelConfig, error) {
	def, ok := botChannelKindOf(kind)
	if !ok {
		return nil, contract.Errorf(contract.CodeInvalidInput, "未知的渠道 %s", kind)
	}
	var out []BotChannelConfig
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, botQ("bot_channels_for_kind"), kind)
		if err != nil {
			return fmt.Errorf("读取机器人渠道: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			c := BotChannelConfig{Kind: kind, AppKind: def.AppKind, Config: map[string]string{}, Secrets: map[string]string{}}
			var cfg []byte
			var cipher string
			if err := rows.Scan(&c.ID, &c.BotID, &c.BotName, &c.EnterpriseAppID, &cfg, &cipher, &c.UpdatedAt); err != nil {
				return fmt.Errorf("读取机器人渠道: %w", err)
			}
			_ = json.Unmarshal(cfg, &c.Config)
			if cipher != "" {
				if s.d.DecryptSecret == nil {
					return contract.Errorf(contract.CodeUnavailable, "平台未配置密钥解密，不能读取渠道机密")
				}
				plain, err := s.d.DecryptSecret(cipher)
				if err != nil {
					return fmt.Errorf("解密渠道机密: %w", err)
				}
				_ = json.Unmarshal([]byte(plain), &c.Secrets)
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// SetBotChannelStatus 由渠道适配器回写连接状态（pending / connected / error；off 由管理员停用产生）。
func (s *Service) SetBotChannelStatus(ctx context.Context, channelID uuid.UUID, status, lastError string) error {
	switch status {
	case "pending", "connected", "error":
	default:
		return contract.Errorf(contract.CodeInvalidInput, "渠道状态不合法：%s", status)
	}
	lastError = truncateAgentRunes(strings.TrimSpace(lastError), 500)
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, botQ("bot_channel_set_status"), channelID, status, lastError, s.d.Now())
		return err
	})
}

// BotPublicInfo 是渠道展示用的机器人信息（网页嵌入的标题、头像、开场白）。
type BotPublicInfo struct {
	ID       uuid.UUID
	Name     string
	Avatar   string
	Intro    string
	Greeting string
	Enabled  bool
}

// BotInfo 读取机器人的展示信息。
func (s *Service) BotInfo(ctx context.Context, botID uuid.UUID) (BotPublicInfo, error) {
	var b botRow
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		b, err = loadBotTx(ctx, tx, botID)
		return err
	})
	if err != nil {
		return BotPublicInfo{}, err
	}
	return BotPublicInfo{ID: b.ID, Name: b.Name, Avatar: b.Avatar, Intro: b.Intro, Greeting: b.Greeting, Enabled: b.Enabled}, nil
}

// BotFeedback 记录提问人对一条回答的赞（1）、踩（-1）或取消（0）；渠道适配器与网页嵌入使用。
func (s *Service) BotFeedback(ctx context.Context, botID, messageID uuid.UUID, value int) error {
	if value < -1 || value > 1 {
		return contract.Errorf(contract.CodeInvalidInput, "评价只能是 1、0 或 -1")
	}
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var id uuid.UUID
		err := tx.QueryRow(ctx, botQ("bot_feedback"), messageID, botID, value).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("回答")
		}
		return err
	})
}

// ---- 试用 ----

// botTrialSink 把回答片段写成 SSE delta 事件。
type botTrialSink struct {
	ctx  context.Context
	sink contract.StreamSink
}

func (t *botTrialSink) Delta(text string) {
	if t.sink != nil && text != "" {
		data, _ := json.Marshal(map[string]string{"text": text})
		_ = t.sink.Emit(t.ctx, "delta", data)
	}
}
func (t *botTrialSink) Done(string, []BotCitation) {}

func (s *Service) botTrial(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		BotID     uuid.UUID `json:"botId"`
		SessionID string    `json:"sessionId"`
		Text      string    `json:"text"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Text) == "" {
		return nil, validation("text", reasonRequired, "请输入问题")
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	sink := &botTrialSink{ctx: ctx, sink: contract.StreamSinkFrom(ctx)}
	peer := "trial:" + c.Principal.UserID.String() + ":" + strings.TrimSpace(in.SessionID)
	res, err := s.botAnswer(ctx, BotQuestion{BotID: in.BotID, Channel: botChannelTrial, PeerKey: peer, Text: in.Text}, sink)
	if err != nil && res.MessageID == uuid.Nil {
		return nil, err // 没有回答（机器人不存在等）：按错误返回
	}
	out := map[string]any{"messageId": res.MessageID, "text": res.Text, "citations": res.Citations, "answered": res.Answered}
	if err != nil {
		out["error"] = botErrorText(err)
	}
	return result(out), nil
}

// ---- 对话记录 ----

func (s *Service) botConversationList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		BotID   uuid.UUID  `json:"botId"`
		Channel string     `json:"channel"`
		Q       string     `json:"q"`
		Before  *time.Time `json:"before"`
		Limit   int        `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 30
	}
	before := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if in.Before != nil {
		before = *in.Before
	}
	q := ""
	if t := strings.TrimSpace(in.Q); t != "" {
		q = "%" + store.EscapeLike(t) + "%"
	}
	items := []map[string]any{}
	var next *time.Time
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := loadBotTx(ctx, tx, in.BotID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, botQ("bot_conversations"), in.BotID, in.Channel, q, before, in.Limit+1)
		if err != nil {
			return fmt.Errorf("读取对话记录: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var channel, peer, last string
			var group bool
			var created, lastAt time.Time
			var questions, unanswered, up, down int
			if err := rows.Scan(&id, &channel, &peer, &group, &created, &lastAt, &questions, &unanswered, &up, &down, &last); err != nil {
				return fmt.Errorf("读取对话记录: %w", err)
			}
			if len(items) == in.Limit {
				t := items[len(items)-1]["lastAt"].(time.Time)
				next = &t
				break
			}
			items = append(items, map[string]any{"id": id, "channel": channel, "peer": botPeerLabel(channel, peer), "isGroup": group, "createdAt": created,
				"lastAt": lastAt, "questions": questions, "unanswered": unanswered, "up": up, "down": down, "lastQuestion": last})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items, "nextBefore": next}), nil
}

// botPeerLabel 是对话对方的展示名：试用显示「网页试用」，其他渠道显示渠道给的标识。
func botPeerLabel(channel, peer string) string {
	if channel == botChannelTrial {
		return "网页试用"
	}
	return peer
}

func (s *Service) botConversationGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	out := map[string]any{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var id, botID uuid.UUID
		var channel, peer string
		var group bool
		var created, last time.Time
		err := tx.QueryRow(ctx, botQ("bot_conversation_get"), in.ID).Scan(&id, &botID, &channel, &peer, &group, &created, &last)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("对话")
		}
		if err != nil {
			return fmt.Errorf("读取对话: %w", err)
		}
		out["conversation"] = map[string]any{"id": id, "botId": botID, "channel": channel, "peer": botPeerLabel(channel, peer), "isGroup": group,
			"createdAt": created, "lastAt": last}
		rows, err := tx.Query(ctx, botQ("bot_messages"), in.ID, 500)
		if err != nil {
			return fmt.Errorf("读取对话: %w", err)
		}
		defer rows.Close()
		msgs := []map[string]any{}
		for rows.Next() {
			var mid uuid.UUID
			var role, content, question, errText, gap, cost string
			var cites []byte
			var answered bool
			var feedback, latency int
			var inTok, outTok int64
			var at time.Time
			if err := rows.Scan(&mid, &role, &content, &question, &cites, &answered, &errText, &feedback, &gap, &inTok, &outTok, &cost, &latency, &at); err != nil {
				return fmt.Errorf("读取对话: %w", err)
			}
			m := map[string]any{"id": mid, "role": role, "content": content, "createdAt": at}
			if role == "assistant" {
				var cs []BotCitation
				_ = json.Unmarshal(cites, &cs)
				if cs == nil {
					cs = []BotCitation{}
				}
				m["citations"], m["answered"], m["error"], m["feedback"], m["gapStatus"] = cs, answered, errText, feedback, gap
				m["inputTokens"], m["outputTokens"], m["cost"], m["latencyMs"] = inTok, outTok, cost, latency
			}
			msgs = append(msgs, m)
		}
		out["messages"] = msgs
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) botFeedbackCap(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		BotID     uuid.UUID `json:"botId"`
		MessageID uuid.UUID `json:"messageId"`
		Value     int       `json:"value"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, botQ("bot_feedback"), in.MessageID, in.BotID, in.Value).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("回答")
		}
		if err != nil {
			return nil, fmt.Errorf("记录评价: %w", err)
		}
		return &outcome{Value: map[string]any{"messageId": id, "value": in.Value}}, nil
	})
}

// ---- 没答上来的问题 ----

// botGapScope 解析调用者可查看的机器人范围：平台管理员按 botId；知识库管理员按 kbId（该库绑定的机器人）。
func (s *Service) botGapScope(ctx context.Context, tx pgx.Tx, c *contract.Call, admin bool, botID, kbID *uuid.UUID) ([]uuid.UUID, error) {
	switch {
	case botID != nil:
		if !admin {
			return nil, botForbidden()
		}
		if _, err := loadBotTx(ctx, tx, *botID); err != nil {
			return nil, err
		}
		return []uuid.UUID{*botID}, nil
	case kbID != nil:
		a, err := s.kbAccessTx(ctx, tx, *kbID, c.Principal.UserID, admin)
		if err != nil {
			return nil, err
		}
		if !a.canManage() {
			return nil, kbForbiddenManage()
		}
		rows, err := tx.Query(ctx, botQ("bot_ids_for_kb"), *kbID)
		return pgxCollectUUIDs(rows, err)
	}
	return nil, validation("botId", reasonRequired, "请指定机器人或知识库")
}

func botGapReason(answered bool, feedback int, errText string) string {
	switch {
	case errText != "":
		return "error"
	case !answered:
		return "unanswered"
	case feedback < 0:
		return "disliked"
	}
	return "unanswered"
}

func (s *Service) botGapList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		BotID  *uuid.UUID `json:"botId"`
		KBID   *uuid.UUID `json:"kbId"`
		Status string     `json:"status"`
		Limit  int        `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Status == "" {
		in.Status = "open"
	}
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 100
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		bots, err := s.botGapScope(ctx, tx, c, admin, in.BotID, in.KBID)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, botQ("bot_gaps"), bots, in.Status, in.Limit)
		if err != nil {
			return fmt.Errorf("读取没答上来的问题: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, botID, convID uuid.UUID
			var botName, question, answer, channel, errText, status, kbName string
			var answered bool
			var feedback int
			var kbID *uuid.UUID
			var at time.Time
			if err := rows.Scan(&id, &botID, &botName, &question, &answer, &channel, &answered, &feedback, &errText, &status, &kbID, &kbName, &convID, &at); err != nil {
				return fmt.Errorf("读取没答上来的问题: %w", err)
			}
			m := map[string]any{"id": id, "botId": botID, "botName": botName, "question": question, "answer": answer, "channel": channel,
				"reason": botGapReason(answered, feedback, errText), "status": status, "conversationId": convID, "createdAt": at}
			if kbID != nil {
				m["kbId"], m["kbName"] = *kbID, kbName
			}
			items = append(items, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) botGapConvert(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID    uuid.UUID `json:"id"`
		KBID  uuid.UUID `json:"kbId"`
		Title string    `json:"title"`
		Text  string    `json:"text"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	title, text := strings.TrimSpace(in.Title), strings.TrimSpace(in.Text)
	if title == "" {
		return nil, validation("title", reasonRequired, "请填写资料标题")
	}
	if utf8.RuneCountInString(title) > 200 {
		return nil, validation("title", reasonInvalid, "资料标题不能超过 200 字")
	}
	if text == "" {
		return nil, validation("text", reasonRequired, "请填写答案内容")
	}
	if utf8.RuneCountInString(text) > kbPasteMaxRunes {
		return nil, validation("text", reasonInvalid, "内容不能超过 20 万字")
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	uid := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := s.kbAccessTx(ctx, tx, in.KBID, uid, admin)
		if err != nil {
			return nil, err
		}
		if !a.canManage() {
			return nil, kbForbiddenManage()
		}
		var botID uuid.UUID
		var question, status string
		err = tx.QueryRow(ctx, botQ("bot_gap_lock"), in.ID).Scan(&botID, &question, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("问题")
		}
		if err != nil {
			return nil, fmt.Errorf("读取问题: %w", err)
		}
		if _, err := kbAccessForBotTx(ctx, tx, in.KBID, botID); err != nil {
			return nil, validation("kbId", reasonInvalid, "这个机器人没有绑定该知识库，请选择它绑定的知识库")
		}
		if status != "open" {
			return nil, contract.Errorf(contract.CodeConflict, "这个问题已经处理过了")
		}
		sid, now := s.d.NewID(), s.d.Now()
		if _, err := tx.Exec(ctx, kbQ("kb_source_insert"), sid, in.KBID, title, "text", "", "text/plain", int64(len(text)), text, kbSourcePending, "", uid, now); err != nil {
			return nil, fmt.Errorf("导入资料: %w", err)
		}
		cid, err := s.kbEnqueueCompileTx(ctx, tx, in.KBID, "incremental", uid)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, botQ("bot_gap_set"), in.ID, "converted", in.KBID); err != nil {
			return nil, fmt.Errorf("标记问题: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"id": in.ID, "kbId": in.KBID, "sourceId": sid, "title": title, "question": question})
		return &outcome{Value: map[string]any{"id": in.ID, "sourceId": sid, "compileId": cid}, AuditArgs: args}, nil
	})
}

func (s *Service) botGapIgnore(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var botID uuid.UUID
		var question, status string
		err := tx.QueryRow(ctx, botQ("bot_gap_lock"), in.ID).Scan(&botID, &question, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("问题")
		}
		if err != nil {
			return nil, fmt.Errorf("读取问题: %w", err)
		}
		if !admin {
			// 知识库管理员：该机器人须绑定了自己管理的某个库。
			ok, err := s.botManagedByKBAdminTx(ctx, tx, botID, c.Principal.UserID)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, notFound("问题")
			}
		}
		if status != "open" {
			return nil, contract.Errorf(contract.CodeConflict, "这个问题已经处理过了")
		}
		if _, err := tx.Exec(ctx, botQ("bot_gap_set"), in.ID, "ignored", nil); err != nil {
			return nil, fmt.Errorf("标记问题: %w", err)
		}
		return &outcome{Value: map[string]any{"id": in.ID, "status": "ignored"}}, nil
	})
}

// botManagedByKBAdminTx：机器人是否绑定了该员工担任管理员的某个知识库。
func (s *Service) botManagedByKBAdminTx(ctx context.Context, tx pgx.Tx, botID, userID uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.kb_grant g JOIN platform.kb_admin a ON a.kb_id = g.kb_id
WHERE g.subject_type = 'bot' AND g.subject_id = $1 AND a.user_id = $2)`, botID, userID).Scan(&ok)
	return ok, err
}

// ---- 按天用量 ----

func (s *Service) botStats(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		BotID uuid.UUID `json:"botId"`
		Days  int       `json:"days"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Days != 30 {
		in.Days = 7
	}
	if err := s.botAdminCheck(ctx, c); err != nil {
		return nil, err
	}
	loc := s.billingLoc()
	now := s.d.Now().In(loc)
	first := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -(in.Days - 1))
	type dayRow struct {
		Day          string `json:"day"`
		Questions    int    `json:"questions"`
		Answered     int    `json:"answered"`
		Unanswered   int    `json:"unanswered"`
		Up           int    `json:"up"`
		Down         int    `json:"down"`
		ModelCalls   int64  `json:"modelCalls"`
		InputTokens  int64  `json:"inputTokens"`
		OutputTokens int64  `json:"outputTokens"`
		Cost         string `json:"cost"`
	}
	byDay := map[string]*dayRow{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := loadBotTx(ctx, tx, in.BotID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, botQ("bot_stats_daily"), in.BotID, loc.String(), first)
		if err != nil {
			return fmt.Errorf("读取机器人用量: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var d time.Time
			r := &dayRow{}
			if err := rows.Scan(&d, &r.Questions, &r.Answered, &r.Up, &r.Down, &r.ModelCalls, &r.InputTokens, &r.OutputTokens, &r.Cost); err != nil {
				return fmt.Errorf("读取机器人用量: %w", err)
			}
			r.Day = d.Format("2006-01-02")
			byDay[r.Day] = r
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	days := make([]*dayRow, 0, in.Days)
	tot := &dayRow{}
	var totCost int64
	for i := range in.Days {
		key := first.AddDate(0, 0, i).Format("2006-01-02")
		r, ok := byDay[key]
		if !ok {
			r = &dayRow{Day: key, Cost: "0"}
		}
		r.Unanswered = r.Questions - r.Answered
		if v, err := parseBillingAmount(r.Cost); err == nil {
			totCost += v
			r.Cost = formatBillingAmount(v)
		}
		tot.Questions += r.Questions
		tot.Answered += r.Answered
		tot.Unanswered += r.Unanswered
		tot.Up += r.Up
		tot.Down += r.Down
		tot.ModelCalls += r.ModelCalls
		tot.InputTokens += r.InputTokens
		tot.OutputTokens += r.OutputTokens
		days = append(days, r)
	}
	tot.Cost = formatBillingAmount(totCost)
	return result(map[string]any{"days": days, "totals": map[string]any{"questions": tot.Questions, "answered": tot.Answered, "unanswered": tot.Unanswered,
		"up": tot.Up, "down": tot.Down, "modelCalls": tot.ModelCalls, "inputTokens": tot.InputTokens, "outputTokens": tot.OutputTokens, "cost": tot.Cost}}), nil
}
