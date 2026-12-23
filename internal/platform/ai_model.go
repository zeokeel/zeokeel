package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 多模型（第 21.15 节，ADR-279、ADR-280）：员工不选模型，平台按用途自动选用。
// 默认模型仍是 assistant.* 设置（存储与写法不变）；其他模型存 platform.ai_model（迁移 0029）。
// 能力仅界面、仅平台管理员（authz.go 未登记 = platform_admin）。

//go:embed ai_model.sql
var aiModelSQLText string

var aiModelSQL = parseNamedSQL(aiModelSQLText)

func aiModelQ(name string) string { return namedQ(aiModelSQL, "ai_model.sql", name) }

// 多模型相关的设置键（settings.update 只读，经 platform.ai_model.* 修改）。
const (
	SettingAIModelKey    = "assistant.model_key"    // 默认模型的 key（缺省 default）
	SettingAIModelTitle  = "assistant.model_title"  // 默认模型的名称（缺省空 = 显示模型名）
	SettingAIModelRoutes = "assistant.model_routes" // {用途: 模型 key}
	SettingAILightAuto   = "assistant.light_auto"   // 轻任务自动用最便宜的已定价模型
	// SettingAssistantVision 是默认模型的 "支持读图" 开关（布尔；未设置 = 推断，ADR-430）。
	SettingAssistantVision = "assistant.supports_vision"

	settingAssistantAPIKey = "assistant.api_key"
	// aiModelSecretPurpose 与 assistant.api_key 的加密用途相同（secretSettings），密文可在默认模型与 ai_model 之间原样搬移。
	aiModelSecretPurpose = "assistant"
	defaultAIModelKey    = "default"
	maxAIModels          = 20
	maxAIModelTitle      = 40
	aiModelDefaultOutput = 16000 // 与 assistant.DefaultMaxOutputTokens 一致
)

// AIModelPurposes 是可按用途指定模型的用途（顺序即界面顺序）。
var AIModelPurposes = []string{"personal", "data", "build", "routine", "light"}

// AIModelConfig 是一个模型的接入配置；KeyCipher 为密文（不出平台，由 cmd 解密后调用模型）。
type AIModelConfig struct {
	Key             string
	Title           string
	Provider        string
	BaseURL         string
	KeyCipher       string
	Model           string
	MaxOutputTokens *int
	IsDefault       bool
	// Vision 是 "支持读图" 开关（ADR-430）：nil = 按协议与型号推断。
	Vision *bool
	// ContextWindow 是上下文长度（token，ADR-465）：nil = 未设置（平台按 128000）。
	ContextWindow *int
	// ChannelKey 是所属渠道（ADR-491）：DefaultAIChannelKey = 默认渠道（assistant.* 设置），其余为 ai_channel.key。
	// Provider / BaseURL / KeyCipher 已按渠道填好。
	ChannelKey string
	// Params 是并入请求体顶层的自定义参数（ADR-520）：nil = 无。
	Params map[string]any
}

// modelParamsArg 把模型参数转为 jsonb 参数：没有参数时为 NULL。
func modelParamsArg(p map[string]any) any {
	if len(p) == 0 {
		return nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil
	}
	return string(b)
}

// parseModelParams 解析请求中的 params：省略（len = 0）→ given = false；null 或 {} → 清除（nil）；对象 → 参数。
func parseModelParams(raw json.RawMessage) (given bool, params map[string]any, err error) {
	if len(raw) == 0 {
		return false, nil, nil
	}
	if string(raw) == "null" {
		return true, nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return true, nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return true, nil, errors.New("模型参数必须是 JSON 对象（参数名 → 值）")
	}
	if len(m) == 0 {
		return true, nil, nil
	}
	return true, m, nil
}

// SupportsVision 返回生效的 "支持读图"：显式开关优先，否则按协议与型号推断。
func (m *AIModelConfig) SupportsVision() bool {
	if m == nil {
		return false
	}
	if m.Vision != nil {
		return *m.Vision
	}
	return InferAIModelVision(m.Provider, m.Model)
}

// aiModelVisionHints 是 OpenAI 兼容协议下视为支持读图的模型名片段（小写，第 21.15 节；前端 inferModelVision 同一清单）。
var aiModelVisionHints = []string{"gpt-4o", "gpt-4.1", "gpt-4-turbo", "gpt-5", "vision", "-vl", "qvq", "omni", "gemini", "claude",
	"glm-4v", "glm-4.1v", "glm-4.5v", "llava", "pixtral", "internvl", "minicpm-v", "kimi-vl", "step-1v", "doubao-seed", "llama-4",
	"mistral-medium", "mistral-small-3"}

// aiModelOSeriesRe 匹配 o1 / o3 / o4 系列（名称或 / 之后以它们开头，其后为结尾或 -）。
var aiModelOSeriesRe = regexp.MustCompile(`(^|/)o[134](-|$)`)

// InferAIModelVision 按协议与型号推断模型是否支持读图（ADR-430）：Anthropic 一律支持；OpenAI 兼容按模型名判断。
func InferAIModelVision(provider, model string) bool {
	switch provider {
	case "anthropic":
		return true
	case "openai_compatible", "openai_responses":
		m := strings.ToLower(strings.TrimSpace(model))
		if m == "" {
			return false
		}
		for _, h := range aiModelVisionHints {
			if strings.Contains(m, h) {
				return true
			}
		}
		return aiModelOSeriesRe.MatchString(m)
	}
	return false
}

func scanAIModel(row pgx.Row) (*AIModelConfig, error) {
	var m AIModelConfig
	var params []byte
	if err := row.Scan(&m.Key, &m.Title, &m.Provider, &m.BaseURL, &m.KeyCipher, &m.Model, &m.MaxOutputTokens, &m.Vision, &m.ContextWindow,
		&m.ChannelKey, &params); err != nil {
		return nil, err
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &m.Params); err != nil {
			return nil, fmt.Errorf("解析模型 %s 的参数: %w", m.Key, err)
		}
	}
	return &m, nil
}

// applyDefaultChannelTx 把默认渠道下模型的接入方式换成 assistant.* 设置（默认渠道不在 ai_channel 表中，ADR-491）。
func applyDefaultChannelTx(ctx context.Context, tx pgx.Tx, ms ...*AIModelConfig) error {
	var conn *aiChannel
	for _, m := range ms {
		if m == nil || m.ChannelKey != DefaultAIChannelKey {
			continue
		}
		if conn == nil {
			c, err := defaultAIChannelTx(ctx, tx)
			if err != nil {
				return err
			}
			conn = c
		}
		m.Provider, m.BaseURL, m.KeyCipher = conn.Provider, conn.BaseURL, conn.KeyCipher
	}
	return nil
}

func listAIModelsTx(ctx context.Context, tx pgx.Tx) ([]*AIModelConfig, error) {
	rows, err := tx.Query(ctx, aiModelQ("list"))
	if err != nil {
		return nil, fmt.Errorf("读取模型列表: %w", err)
	}
	defer rows.Close()
	var out []*AIModelConfig
	for rows.Next() {
		m, err := scanAIModel(rows)
		if err != nil {
			return nil, fmt.Errorf("读取模型列表: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := applyDefaultChannelTx(ctx, tx, out...); err != nil {
		return nil, err
	}
	return out, nil
}

func getAIModelTx(ctx context.Context, tx pgx.Tx, key string, forUpdate bool) (*AIModelConfig, error) {
	q := "get"
	if forUpdate {
		q = "get_for_update"
	}
	m, err := scanAIModel(tx.QueryRow(ctx, aiModelQ(q), key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取模型 %s: %w", key, err)
	}
	if err := applyDefaultChannelTx(ctx, tx, m); err != nil {
		return nil, err
	}
	return m, nil
}

// settingStr 读取字符串设置；不存在时返回空串。
func settingStr(ctx context.Context, tx pgx.Tx, key string) (string, error) {
	v, err := store.GetSettingString(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// defaultAIModelTx 读取默认模型（assistant.* 设置）；KeyCipher 为已保存的密文。
func defaultAIModelTx(ctx context.Context, tx pgx.Tx) (*AIModelConfig, error) {
	m := &AIModelConfig{IsDefault: true, ChannelKey: DefaultAIChannelKey}
	for key, dst := range map[string]*string{settingAssistantProvider: &m.Provider, settingAssistantBaseURL: &m.BaseURL,
		settingAssistantModel: &m.Model, settingAssistantAPIKey: &m.KeyCipher, SettingAIModelKey: &m.Key, SettingAIModelTitle: &m.Title} {
		v, err := settingStr(ctx, tx, key)
		if err != nil {
			return nil, err
		}
		*dst = v
	}
	if m.Key == "" {
		m.Key = defaultAIModelKey
	}
	raw, err := store.GetSetting(ctx, tx, settingAssistantOutput)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		var n int
		if json.Unmarshal(raw, &n) == nil {
			m.MaxOutputTokens = &n
		}
	}
	raw, err = store.GetSetting(ctx, tx, SettingAssistantVision)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		var v bool
		if json.Unmarshal(raw, &v) == nil {
			m.Vision = &v
		}
	}
	raw, err = store.GetSetting(ctx, tx, SettingAssistantContextWindow)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		var n int
		if json.Unmarshal(raw, &n) == nil {
			m.ContextWindow = &n
		}
	}
	raw, err = store.GetSetting(ctx, tx, SettingAssistantModelParams)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		var p map[string]any
		if json.Unmarshal(raw, &p) == nil && len(p) > 0 {
			m.Params = p
		}
	}
	return m, nil
}

func aiModelRoutesTx(ctx context.Context, tx pgx.Tx) (map[string]string, bool, error) {
	routes := map[string]string{}
	raw, err := store.GetSetting(ctx, tx, SettingAIModelRoutes)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, false, err
	default:
		if err := json.Unmarshal(raw, &routes); err != nil {
			return nil, false, fmt.Errorf("解析设置 %s: %w", SettingAIModelRoutes, err)
		}
	}
	lightAuto := false
	raw, err = store.GetSetting(ctx, tx, SettingAILightAuto)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, false, err
	default:
		_ = json.Unmarshal(raw, &lightAuto)
	}
	return routes, lightAuto, nil
}

// pricedModelsTx 返回给定模型名中当前有生效价目的及其输入 + 输出单价（micros / 百万 token）。
func pricedModelsTx(ctx context.Context, tx pgx.Tx, models []string, now time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	if len(models) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, aiModelQ("priced_models"), models, now)
	if err != nil {
		return nil, fmt.Errorf("读取模型价目: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, sum string
		if err := rows.Scan(&id, &sum); err != nil {
			return nil, err
		}
		v, err := parseBillingRate(sum)
		if err != nil {
			return nil, fmt.Errorf("解析价目 %s: %w", id, err)
		}
		out[id] = v
	}
	return out, rows.Err()
}

// ResolveAIModelTx 解析本次模型调用使用的模型：modelKey 非空时按 key（测试连接）；否则按用途。
// 返回 nil 表示使用默认模型（assistant.*）；指向已删除模型的用途回落到默认模型。
func ResolveAIModelTx(ctx context.Context, tx pgx.Tx, purpose, modelKey string, now time.Time) (*AIModelConfig, error) {
	defKey, err := settingStr(ctx, tx, SettingAIModelKey)
	if err != nil {
		return nil, err
	}
	if defKey == "" {
		defKey = defaultAIModelKey
	}
	if modelKey != "" {
		if modelKey == defKey {
			return nil, nil
		}
		m, err := getAIModelTx(ctx, tx, modelKey, false)
		if err != nil {
			return nil, err
		}
		if m == nil {
			return nil, contract.Errorf(contract.CodeNotFound, "模型 %s 不存在或已删除", modelKey)
		}
		return m, nil
	}
	if purpose == "" {
		return nil, nil
	}
	routes, lightAuto, err := aiModelRoutesTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	if key := routes[purpose]; key != "" {
		if key == defKey {
			return nil, nil
		}
		return getAIModelTx(ctx, tx, key, false) // 已删除 → nil（默认模型）
	}
	if purpose != "light" || !lightAuto {
		return nil, nil
	}
	return cheapestAIModelTx(ctx, tx, now)
}

// cheapestAIModelTx 在默认模型与全部 ai_model 中选当前价目最低者（并列取默认模型、再按 key）；都没有价目时用默认模型。
func cheapestAIModelTx(ctx context.Context, tx pgx.Tx, now time.Time) (*AIModelConfig, error) {
	def, err := defaultAIModelTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	extras, err := listAIModelsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	names := []string{def.Model}
	for _, m := range extras {
		names = append(names, m.Model)
	}
	prices, err := pricedModelsTx(ctx, tx, names, now)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(extras, func(i, j int) bool { return extras[i].Key < extras[j].Key })
	var best *AIModelConfig
	bestPrice, ok := prices[def.Model]
	found := ok && def.Model != ""
	for _, m := range extras {
		p, ok := prices[m.Model]
		if !ok {
			continue
		}
		if !found || p < bestPrice {
			best, bestPrice, found = m, p, true
		}
	}
	return best, nil
}

// aiModelsInUseTx 返回在用的模型名（去重、保序）：默认模型 + 被用途指定且仍存在的模型（计费前置检查，ADR-280）。
func aiModelsInUseTx(ctx context.Context, tx pgx.Tx, defaultModel string) ([]string, error) {
	var out []string
	add := func(m string) {
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	add(defaultModel)
	routes, _, err := aiModelRoutesTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, p := range AIModelPurposes {
		if k := routes[p]; k != "" {
			m, err := getAIModelTx(ctx, tx, k, false)
			if err != nil {
				return nil, err
			}
			if m != nil {
				add(m.Model)
			}
		}
	}
	return out, nil
}

// ---------- 能力 ----------

const aiModelViewSchema = `{"type":"object","properties":{"key":{"type":"string"},"title":{"type":"string"},` +
	`"provider":{"type":"string"},"baseUrl":{"type":"string"},"model":{"type":"string"},"maxOutputTokens":{"type":["integer","null"]},` +
	`"apiKeySet":{"type":"boolean"},"isDefault":{"type":"boolean"},"configured":{"type":"boolean"},"priced":{"type":"boolean"},` +
	`"vision":{"type":"boolean","description":"是否支持读图（生效值，ADR-430）"},"visionAuto":{"type":"boolean","description":"是否为按协议与型号推断的值"},` +
	`"contextWindow":{"type":["integer","null"],"description":"上下文长度（token；null = 未设置，按 128000，ADR-465）"},` +
	`"params":{"type":["object","null"],"description":"并入请求体顶层的自定义参数（ADR-520；null = 无）"},` +
	`"usedFor":{"type":"array","items":{"type":"string"}},"channelKey":{"type":"string","description":"所属渠道（ADR-491）"}},"required":["key","provider","model","isDefault"]}`

func (s *Service) aiModelSpecs() []contract.CapabilitySpec {
	purposeEnum := `{"type":"string","enum":["` + strings.Join(AIModelPurposes, `","`) + `"]}`
	keyS := `{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,31}$"}`
	listOut := outSchema(prop("models", `{"type":"array","items":`+aiModelViewSchema+`}`)+","+
		prop("routes", `{"type":"object","additionalProperties":{"type":"string"}}`)+","+
		prop("lightAuto", `{"type":"boolean"}`)+","+prop("purposes", `{"type":"array","items":`+purposeEnum+`}`)+","+
		prop("channels", `{"type":"array","items":`+aiChannelViewSchema+`,"description":"渠道（第一个为默认渠道，ADR-491）"}`),
		"models", "channels", "routes", "lightAuto", "purposes")
	list := querySpec("platform.ai_model.list", "AI 模型列表",
		"列出默认模型（assistant.* 设置）与其他模型：名称、提供方、地址、模型名、是否已设置密钥（不含密钥）、当前是否有生效价目、被哪些用途使用；以及按用途的指定与轻任务自动选择开关。",
		"", listOut, s.aiModelList, ex("列出模型", `{}`, ""))
	uiOnly(&list)

	saveIn := prop("key", keyS) + "," + prop("channelKey", `{"type":"string","maxLength":32,"description":"所属渠道（platform.ai_model.list 的 channels[].key；default = 默认渠道）。省略时按 provider / baseUrl / apiKey 自动建渠道（旧调用，ADR-491）"}`) + "," +
		prop("title", `{"type":"string","maxLength":40}`) + "," +
		prop("provider", aiProviderEnum) + "," +
		prop("baseUrl", `{"type":"string","maxLength":500}`) + "," + prop("model", `{"type":"string","maxLength":200}`) + "," +
		prop("maxOutputTokens", `{"type":["integer","null"],"minimum":1024,"maximum":131072}`) + "," +
		prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`) + "," +
		prop("contextWindow", `{"type":["integer","null"],"minimum":8000,"maximum":2000000,"description":"上下文长度（token，ADR-465）：null 或省略 = 未设置（按 128000）"}`) + "," +
		prop("vision", `{"type":["boolean","null"],"description":"支持读图（ADR-430）：省略 = 新增时按协议与型号推断、修改时不变；null = 恢复推断"}`) + "," +
		prop("params", `{"type":["object","null"],"maxProperties":20,"description":"模型参数（ADR-520）：并入请求体顶层，如 temperature、top_p、reasoning；不能设置平台填写的字段（模型名、消息、工具、流式、输出上限）。省略 = 新增时无、修改时不变；null 或 {} = 清除"}`)
	save := mutationSpec("platform.ai_model.save", "保存 AI 模型",
		"新增（不给 key）或修改（给 key）一个非默认模型：选渠道（channelKey）并填模型名，接入方式与密钥取渠道。不给 channelKey 时按 provider / baseUrl / apiKey 自动建渠道（新增时 apiKey 必填）。默认模型请用 platform.settings.update 修改 assistant.*。",
		contract.RiskMedium, false, saveIn, aiModelViewSchema, []string{"model"}, s.aiModelSave,
		ex("在渠道下加一个便宜的模型", `{"channelKey":"c0a1b2c3d","title":"快速","model":"qwen-turbo"}`, ""))
	save.SecretInput = []string{"apiKey"}
	uiOnly(&save)

	del := mutationSpec("platform.ai_model.delete", "删除 AI 模型",
		"删除一个非默认模型，并清除指向它的用途指定（这些用途改用默认模型）。默认模型不能删除。",
		contract.RiskMedium, true, prop("key", keyS), outSchema(prop("key", `{"type":"string"}`), "key"), []string{"key"}, s.aiModelDelete,
		ex("删除模型", `{"key":"m0a1b2c3e"}`, ""))
	uiOnly(&del)

	setDef := mutationSpec("platform.ai_model.set_default", "设为默认模型",
		"把一个模型设为默认：与当前默认模型交换（按用途的指定不变）。默认模型始终在默认渠道：选中的模型在其他渠道时，默认渠道的接入方式随之换成该渠道的，原默认渠道另存为一个渠道（密钥原样搬移，ADR-491）。",
		contract.RiskMedium, false, prop("key", keyS), outSchema(prop("key", `{"type":"string"}`), "key"), []string{"key"}, s.aiModelSetDefault,
		ex("设为默认", `{"key":"m0a1b2c3d"}`, ""))
	uiOnly(&setDef)

	routes := mutationSpec("platform.ai_model.routes.set", "按用途选用模型",
		"设置各用途使用的模型（routes 整体替换；值为空串或省略的用途使用默认模型），以及轻任务是否自动用最便宜的已定价模型（lightAuto）。",
		contract.RiskMedium, false,
		prop("routes", `{"type":"object","propertyNames":`+purposeEnum+`,"additionalProperties":{"type":"string","maxLength":32}}`)+","+
			prop("lightAuto", `{"type":"boolean"}`),
		listOut, []string{"routes"}, s.aiModelRoutesSet,
		ex("定时任务用便宜的模型", `{"routes":{"routine":"m0a1b2c3d"},"lightAuto":true}`, ""))
	uiOnly(&routes)
	return append([]contract.CapabilitySpec{list, save, del, setDef, routes}, s.aiChannelSpecs()...)
}

// aiModelListTx 组装列表输出。
func aiModelListTx(ctx context.Context, tx pgx.Tx, now time.Time) (map[string]any, error) {
	def, err := defaultAIModelTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	extras, err := listAIModelsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	routes, lightAuto, err := aiModelRoutesTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	all := append([]*AIModelConfig{def}, extras...)
	names := make([]string, 0, len(all))
	exists := map[string]bool{}
	for _, m := range all {
		names = append(names, m.Model)
		exists[m.Key] = true
	}
	prices, err := pricedModelsTx(ctx, tx, names, now)
	if err != nil {
		return nil, err
	}
	// 每个用途实际使用的模型 key（指向已删除模型的用途 = 默认模型）
	effective := map[string]string{}
	cleanRoutes := map[string]string{}
	for _, p := range AIModelPurposes {
		k := routes[p]
		if k != "" && exists[k] {
			effective[p] = k
			cleanRoutes[p] = k
			continue
		}
		if p == "light" && lightAuto {
			effective[p] = "" // 自动选择，不归属任何一行
			continue
		}
		effective[p] = def.Key
	}
	models := make([]map[string]any, 0, len(all))
	for _, m := range all {
		used := []string{}
		for _, p := range AIModelPurposes {
			if effective[p] == m.Key {
				used = append(used, p)
			}
		}
		_, priced := prices[m.Model]
		v := map[string]any{"key": m.Key, "title": m.Title, "provider": m.Provider, "baseUrl": m.BaseURL, "model": m.Model,
			"maxOutputTokens": m.MaxOutputTokens, "apiKeySet": m.KeyCipher != "", "isDefault": m.IsDefault,
			"configured": m.Provider != "" && m.BaseURL != "" && m.KeyCipher != "" && (m.Model != "" || m.Provider == "anthropic"),
			"priced":     priced && m.Model != "", "usedFor": used, "vision": m.SupportsVision(), "visionAuto": m.Vision == nil,
			"contextWindow": m.ContextWindow, "channelKey": m.ChannelKey, "params": m.Params}
		models = append(models, v)
	}
	chs, err := listAIChannelsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	channels := make([]map[string]any, 0, len(chs))
	for _, ch := range chs {
		channels = append(channels, aiChannelView(ch))
	}
	return map[string]any{"models": models, "channels": channels, "routes": cleanRoutes, "lightAuto": lightAuto, "purposes": AIModelPurposes}, nil
}

func (s *Service) aiModelList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var out map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = aiModelListTx(ctx, tx, s.d.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: out, Text: fmt.Sprintf("共 %d 个模型", len(out["models"].([]map[string]any)))}, nil
}

func aiModelView(m *AIModelConfig) map[string]any {
	return map[string]any{"key": m.Key, "title": m.Title, "provider": m.Provider, "baseUrl": m.BaseURL, "model": m.Model,
		"maxOutputTokens": m.MaxOutputTokens, "apiKeySet": m.KeyCipher != "", "isDefault": m.IsDefault,
		"vision": m.SupportsVision(), "visionAuto": m.Vision == nil, "contextWindow": m.ContextWindow, "channelKey": m.ChannelKey,
		"params": m.Params}
}

func (s *Service) aiModelSave(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key        string `json:"key"`
		ChannelKey string `json:"channelKey"`
		Title      string `json:"title"`
		// Provider / BaseURL / APIKey 只用于不给 channelKey 的旧调用（ADR-491）：新增时自动建一个渠道，修改时改所属渠道。
		Provider        string `json:"provider"`
		BaseURL         string `json:"baseUrl"`
		Model           string `json:"model"`
		MaxOutputTokens *int   `json:"maxOutputTokens"`
		APIKey          string `json:"apiKey"`
		ContextWindow   *int   `json:"contextWindow"`
		// Vision：省略（len = 0）= 新增推断 / 修改不变；null = 恢复推断；布尔 = 显式开关（ADR-430）。
		Vision json.RawMessage `json:"vision"`
		// Params：省略 = 新增无 / 修改不变；null 或 {} = 清除；对象 = 模型参数（ADR-520）。
		Params json.RawMessage `json:"params"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	visionGiven, vision, verr := parseOptionalBool(in.Vision)
	if verr != nil {
		return nil, validation("vision", reasonInvalid, "支持读图必须是是 / 否")
	}
	paramsGiven, params, perr := parseModelParams(in.Params)
	if perr != nil {
		return nil, validation("params", reasonInvalid, perr.Error())
	}
	in.ChannelKey = strings.TrimSpace(in.ChannelKey)
	in.Title, in.BaseURL, in.Model, in.APIKey = strings.TrimSpace(in.Title), strings.TrimSpace(in.BaseURL), strings.TrimSpace(in.Model), strings.TrimSpace(in.APIKey)
	legacy := in.ChannelKey == ""
	// 旧调用（不给渠道）：新增时必须给出完整接入方式；修改时给出了接入方式才改所属渠道
	legacyConn := legacy && (in.Key == "" || in.Provider != "" || in.BaseURL != "")
	if legacyConn {
		if e := validateChannelConn(in.Provider, in.BaseURL); e != nil {
			return nil, e
		}
	}
	if _, msg := validateAssistantSetting(settingAssistantModel, in.Model); msg != "" {
		return nil, validation("model", reasonInvalid, msg)
	}
	if len([]rune(in.Title)) > maxAIModelTitle {
		return nil, validation("title", reasonInvalid, "名称最长 40 个字")
	}
	if in.MaxOutputTokens != nil {
		if _, msg := validateAssistantSetting(settingAssistantOutput, float64(*in.MaxOutputTokens)); msg != "" {
			return nil, validation("maxOutputTokens", reasonInvalid, msg)
		}
	}
	if in.ContextWindow != nil {
		if _, msg := validateAssistantSetting(SettingAssistantContextWindow, float64(*in.ContextWindow)); msg != "" {
			return nil, validation("contextWindow", reasonInvalid, msg)
		}
	}
	if legacy && in.Key == "" && in.APIKey == "" {
		return nil, validation("apiKey", reasonRequired, "新增模型需要填写 API Key")
	}
	cipher, err := s.encryptModelKey(in.APIKey)
	if err != nil {
		return nil, err
	}
	auditArgs := map[string]any{"key": in.Key, "channelKey": in.ChannelKey, "title": in.Title, "model": in.Model,
		"maxOutputTokens": in.MaxOutputTokens, "contextWindow": in.ContextWindow}
	if legacyConn {
		auditArgs["provider"], auditArgs["baseUrl"] = in.Provider, in.BaseURL
	}
	if visionGiven {
		auditArgs["vision"] = vision
	}
	if paramsGiven {
		auditArgs["params"] = params
	}
	if cipher != "" {
		auditArgs["apiKey"] = maskedValue
	}
	logArgs, _ := json.Marshal(auditArgs)
	var view map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		by, now := c.Principal.UserID, s.d.Now()
		defKey, err := settingStr(ctx, tx, SettingAIModelKey)
		if err != nil {
			return nil, err
		}
		if defKey == "" {
			defKey = defaultAIModelKey
		}
		key := in.Key
		if key == defKey {
			return nil, validation("key", reasonInvalid, "默认模型请在默认模型设置中修改")
		}
		var old *AIModelConfig
		if key != "" {
			if old, err = getAIModelTx(ctx, tx, key, true); err != nil {
				return nil, err
			}
			if old == nil {
				return nil, contract.Errorf(contract.CodeNotFound, "模型 %s 不存在或已删除", key)
			}
		}
		channel := in.ChannelKey
		switch {
		case !legacy:
			ch, err := getAIChannelTx(ctx, tx, channel)
			if err != nil {
				return nil, err
			}
			if ch == nil {
				return nil, validation("channelKey", reasonNotFound, "所选渠道不存在或已删除")
			}
		case old == nil:
			// 旧调用新增：自动建渠道（名称取地址的主机名）
			if channel, err = s.insertAIChannelTx(ctx, tx, c, channelTitleOf(in.BaseURL), in.Provider, in.BaseURL, cipher); err != nil {
				return nil, err
			}
		default:
			channel = old.ChannelKey
			if legacyConn {
				if channel == DefaultAIChannelKey {
					return nil, validation("baseUrl", reasonInvalid, "默认渠道的接入方式请在默认模型设置中修改")
				}
				ch, err := getAIChannelTx(ctx, tx, channel)
				if err != nil {
					return nil, err
				}
				if _, err := tx.Exec(ctx, aiModelQ("channel_update"), channel, ch.Title, in.Provider, in.BaseURL, cipher, by, now); err != nil {
					return nil, fmt.Errorf("修改渠道: %w", err)
				}
			}
		}
		// 保留字段与协议有关：渠道确定后按其协议校验
		if params != nil {
			ch, err := getAIChannelTx(ctx, tx, channel)
			if err != nil {
				return nil, err
			}
			// 默认渠道尚未配置（协议为空）时按全部协议的保留字段校验
			if msg := checkModelParams(ch.Provider, params); msg != "" {
				return nil, validation("params", reasonInvalid, msg)
			}
		}
		if old == nil {
			var n int
			if err := tx.QueryRow(ctx, aiModelQ("count")).Scan(&n); err != nil {
				return nil, err
			}
			if n >= maxAIModels {
				return nil, validation("key", reasonInvalid, fmt.Sprintf("最多添加 %d 个模型", maxAIModels))
			}
			ch, err := getAIChannelTx(ctx, tx, channel)
			if err != nil {
				return nil, err
			}
			provider := ch.Provider
			if provider == "" {
				provider = "openai_compatible" // 默认渠道尚未配置：本列只是副本，读取以渠道为准
			}
			id := strings.ReplaceAll(s.d.NewID().String(), "-", "")
			key = "m" + id[len(id)-8:]
			if _, err := tx.Exec(ctx, aiModelQ("insert"), key, in.Title, provider, ch.BaseURL, "", in.Model, in.MaxOutputTokens, by, now,
				vision, in.ContextWindow, channel, modelParamsArg(params)); err != nil {
				return nil, fmt.Errorf("新增模型: %w", err)
			}
		} else if _, err := tx.Exec(ctx, aiModelQ("update"), key, in.Title, channel, in.Model, in.MaxOutputTokens, by, now,
			visionGiven, vision, in.ContextWindow, paramsGiven, modelParamsArg(params)); err != nil {
			return nil, fmt.Errorf("修改模型: %w", err)
		}
		m, err := getAIModelTx(ctx, tx, key, false)
		if err != nil {
			return nil, err
		}
		view = aiModelView(m)
		sum := map[string]any{"key": key, "model": in.Model, "channelKey": channel}
		return &outcome{Value: view, Ident: sum, Summary: sum, AuditArgs: logArgs}, nil
	})
	if err != nil || res != nil {
		return res, err
	}
	return result(view), nil
}

func (s *Service) aiModelDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		m, err := getAIModelTx(ctx, tx, in.Key, true)
		if err != nil {
			return nil, err
		}
		if m == nil {
			defKey, err := settingStr(ctx, tx, SettingAIModelKey)
			if err != nil {
				return nil, err
			}
			if in.Key == defKey || (defKey == "" && in.Key == defaultAIModelKey) {
				return nil, validation("key", reasonInvalid, "默认模型不能删除；请先把其他模型设为默认")
			}
			return nil, contract.Errorf(contract.CodeNotFound, "模型 %s 不存在或已删除", in.Key)
		}
		if _, err := tx.Exec(ctx, aiModelQ("delete"), in.Key); err != nil {
			return nil, fmt.Errorf("删除模型: %w", err)
		}
		routes, _, err := aiModelRoutesTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		changed := false
		for p, k := range routes {
			if k == in.Key {
				delete(routes, p)
				changed = true
			}
		}
		if changed {
			if err := store.PutSetting(ctx, tx, SettingAIModelRoutes, routes, c.Principal.UserID.String(), s.d.Now()); err != nil {
				return nil, err
			}
		}
		out := map[string]any{"key": in.Key}
		return &outcome{Value: out, Summary: map[string]any{"key": in.Key, "model": m.Model}}, nil
	})
}

func (s *Service) aiModelSetDefault(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		// 与 settings.update 写 assistant.* 串行化，避免交换过程中被并发修改。
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('platform.ai_model:default'))`); err != nil {
			return nil, err
		}
		next, err := getAIModelTx(ctx, tx, in.Key, true)
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, contract.Errorf(contract.CodeNotFound, "模型 %s 不存在或已删除（或已是默认模型）", in.Key)
		}
		cur, err := defaultAIModelTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		by, now := c.Principal.UserID, s.d.Now()
		curComplete := cur.Provider != "" && cur.BaseURL != "" && cur.KeyCipher != "" && cur.Model != ""
		// 默认模型始终在默认渠道（ADR-491）。next 在其他渠道时，默认渠道的接入方式随之换成 next 所在渠道的；
		// 原默认渠道（还有其他模型，或原默认模型完整）另存为一个渠道，原来挂在默认渠道下的模型随之移过去。
		curChannel := DefaultAIChannelKey
		if next.ChannelKey != DefaultAIChannelKey {
			var n int
			if err := tx.QueryRow(ctx, aiModelQ("default_channel_models")).Scan(&n); err != nil {
				return nil, err
			}
			if n > 0 || curComplete {
				provider := cur.Provider
				if provider == "" {
					provider = "openai_compatible"
				}
				if curChannel, err = s.insertAIChannelTx(ctx, tx, c, channelTitleOf(cur.BaseURL), provider, cur.BaseURL, cur.KeyCipher); err != nil {
					return nil, err
				}
				if _, err := tx.Exec(ctx, `UPDATE platform.ai_model SET channel_key = $1 WHERE channel_key = $2`, curChannel, DefaultAIChannelKey); err != nil {
					return nil, fmt.Errorf("移动默认渠道的模型: %w", err)
				}
			}
		}
		if _, err := tx.Exec(ctx, aiModelQ("delete"), next.Key); err != nil {
			return nil, fmt.Errorf("交换默认模型: %w", err)
		}
		// 当前默认模型完整时写成一行（密文在渠道上，原样搬移，不解密）；不完整（从未配置）时直接被替换。
		if curComplete {
			if _, err := tx.Exec(ctx, aiModelQ("insert"), cur.Key, cur.Title, cur.Provider, cur.BaseURL, "", cur.Model,
				cur.MaxOutputTokens, by, now, cur.Vision, cur.ContextWindow, curChannel, modelParamsArg(cur.Params)); err != nil {
				return nil, fmt.Errorf("保存原默认模型: %w", err)
			}
		}
		// next 原来所在的渠道空了：并入默认渠道（删除，避免两个渠道接入方式相同）
		if next.ChannelKey != DefaultAIChannelKey {
			var n int
			if err := tx.QueryRow(ctx, aiModelQ("channel_models"), next.ChannelKey).Scan(&n); err != nil {
				return nil, err
			}
			if n == 0 {
				if _, err := tx.Exec(ctx, aiModelQ("channel_delete"), next.ChannelKey); err != nil {
					return nil, fmt.Errorf("删除空渠道: %w", err)
				}
			}
		}
		out := aiModelDefaultOutput
		if next.MaxOutputTokens != nil {
			out = *next.MaxOutputTokens
		}
		for key, v := range map[string]any{settingAssistantProvider: next.Provider, settingAssistantBaseURL: next.BaseURL,
			settingAssistantModel: next.Model, settingAssistantAPIKey: next.KeyCipher, settingAssistantOutput: out,
			SettingAIModelKey: next.Key, SettingAIModelTitle: next.Title} {
			if err := store.PutSetting(ctx, tx, key, v, by.String(), now); err != nil {
				return nil, fmt.Errorf("写入默认模型设置 %s: %w", key, err)
			}
		}
		// "支持读图" 随模型移动（ADR-430）：推断值（NULL）对应删除设置。
		if next.Vision != nil {
			if err := store.PutSetting(ctx, tx, SettingAssistantVision, *next.Vision, by.String(), now); err != nil {
				return nil, fmt.Errorf("写入默认模型设置 %s: %w", SettingAssistantVision, err)
			}
		} else if _, err := tx.Exec(ctx, aiModelQ("delete_setting"), SettingAssistantVision); err != nil {
			return nil, fmt.Errorf("清除默认模型设置 %s: %w", SettingAssistantVision, err)
		}
		// 上下文长度随模型移动（ADR-465）：未设置（NULL）对应删除设置。
		if next.ContextWindow != nil {
			if err := store.PutSetting(ctx, tx, SettingAssistantContextWindow, *next.ContextWindow, by.String(), now); err != nil {
				return nil, fmt.Errorf("写入默认模型设置 %s: %w", SettingAssistantContextWindow, err)
			}
		} else if _, err := tx.Exec(ctx, aiModelQ("delete_setting"), SettingAssistantContextWindow); err != nil {
			return nil, fmt.Errorf("清除默认模型设置 %s: %w", SettingAssistantContextWindow, err)
		}
		// 模型参数随模型移动（ADR-520）：没有参数对应删除设置。
		if len(next.Params) > 0 {
			if err := store.PutSetting(ctx, tx, SettingAssistantModelParams, next.Params, by.String(), now); err != nil {
				return nil, fmt.Errorf("写入默认模型设置 %s: %w", SettingAssistantModelParams, err)
			}
		} else if _, err := tx.Exec(ctx, aiModelQ("delete_setting"), SettingAssistantModelParams); err != nil {
			return nil, fmt.Errorf("清除默认模型设置 %s: %w", SettingAssistantModelParams, err)
		}
		res := map[string]any{"key": next.Key}
		return &outcome{Value: res, Summary: map[string]any{"key": next.Key, "model": next.Model, "previous": cur.Model}}, nil
	})
}

func (s *Service) aiModelRoutesSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Routes    map[string]string `json:"routes"`
		LightAuto *bool             `json:"lightAuto"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	for p := range in.Routes {
		if !slices.Contains(AIModelPurposes, p) {
			return nil, validation("routes", reasonInvalid, "未知用途 "+p)
		}
	}
	var view map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		def, err := defaultAIModelTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		clean := map[string]string{}
		for p, k := range in.Routes {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			if k != def.Key {
				m, err := getAIModelTx(ctx, tx, k, false)
				if err != nil {
					return nil, err
				}
				if m == nil {
					return nil, validation("routes", reasonNotFound, fmt.Sprintf("用途 %s 指定的模型不存在", p))
				}
			}
			clean[p] = k
		}
		by, now := c.Principal.UserID.String(), s.d.Now()
		if err := store.PutSetting(ctx, tx, SettingAIModelRoutes, clean, by, now); err != nil {
			return nil, err
		}
		if in.LightAuto != nil {
			if err := store.PutSetting(ctx, tx, SettingAILightAuto, *in.LightAuto, by, now); err != nil {
				return nil, err
			}
		}
		if view, err = aiModelListTx(ctx, tx, now); err != nil {
			return nil, err
		}
		sum := map[string]any{"routes": clean, "lightAuto": view["lightAuto"]}
		return &outcome{Value: view, Ident: sum, Summary: sum}, nil
	})
	if err != nil || res != nil {
		return res, err
	}
	return result(view), nil
}

// parseOptionalBool 解析可省略、可为 null 的布尔：省略 → given=false；null → (true, nil)；布尔 → (true, &v)。
func parseOptionalBool(raw json.RawMessage) (given bool, v *bool, err error) {
	t := strings.TrimSpace(string(raw))
	if t == "" {
		return false, nil, nil
	}
	if t == "null" {
		return true, nil, nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, nil, err
	}
	return true, &b, nil
}
