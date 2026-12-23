package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 平台设置键（第 15.1.2 节、第 8.12 节、第 10.9.3 节）。
const (
	SettingClientPolicy = "mcp.client_policy"
	settingPassword     = "security.password_policy"
)

// readOnlySettings：初始化或运维命令写入、能力不可修改的键（第 15.1.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var readOnlySettings = map[string]bool{
	store.SettingDeploymentID: true,
	store.SettingAPIGroup:     true,
	store.SettingPGMajor:      true,
	// 浏览器站点黑名单只能经 platform.browser.policy.set 修改（归一化 + 推送已连接会话 + 审计）；
	// 直接经 settings.update/settings 批量写入会绕过推送与归一化，故设为只读。
	SettingBrowserSiteBlocklist: true,
	// 浏览器连接总开关只能经 platform.browser.policy.set 修改（同时断开/恢复插件连接，ADR-194）。
	SettingBrowserEnabled: true,
	// 助理暂停名单只能经 platform.assistant.suspension.set 修改（范围校验 + 审计，ADR-213）。
	settingAssistantSuspendedUsers: true,
	// 助理默认人设与组织守则只能经 platform.agent.admin.persona.set 修改（ADR-256）。
	SettingAgentPersonaDefault: true,
	SettingAgentOrgGuidelines:  true,
	// 助理 "总是允许" 规则策略只能经 platform.assistant.auto_rule.policy.set 修改（取值校验 + 审计，ADR-265）。
	SettingAutoRuleEnabled: true,
	SettingAutoRuleMaxRisk: true,
	// 助理联网设置只能经 platform.assistant.web.set 修改（校验 + 密钥加密 + 审计脱敏，ADR-271）。
	SettingAgentWebSearch:    true,
	SettingAgentWebSearchKey: true,
	SettingAgentWebFetch:     true,
	// 微信 ClawBot 渠道只能经 platform.assistant.wechat.admin.set 修改（ADR-306）。
	SettingAgentWechat: true,
	// 多模型的默认模型标识与按用途指定只能经 platform.ai_model.* 修改（ADR-279）。
	SettingAIModelKey:    true,
	SettingAIModelTitle:  true,
	SettingAIModelRoutes: true,
	SettingAILightAuto:   true,
	// 账号密码登录开关只能经 platform.login.password.set 修改（还剩登录方式检查，ADR-423）。
	SettingPasswordLogin: true,
	// 日账本水位只由计费维护任务写（ADR-282）。
	SettingUsageDailyThrough: true,
}

// secretSettings：值加密保存、读取与审计中替换为 "***" 的键 → 加密用途（第 4.4 节、第 14.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var secretSettings = map[string]string{
	"assistant.api_key":      "assistant",
	SettingAgentWebSearchKey: agentWebSecretPurpose, // 只读：经 platform.assistant.web.set 写入
}

const maskedValue = "***"

// ClientPolicy 是 mcp.client_policy 中一个 OAuth 客户端的策略（第 10.9.3 节）。
// 设置值的结构为 {"<client_id>": {"apps": ["crm"], "maxStage": "readonly"}}；apps 省略表示全部应用。
type ClientPolicy struct {
	Apps     []string `json:"apps,omitempty"`
	MaxStage string   `json:"maxStage"`
}

// ParseClientPolicy 解析并校验 mcp.client_policy。
func ParseClientPolicy(raw json.RawMessage) (map[string]ClientPolicy, error) {
	var m map[string]ClientPolicy
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("mcp.client_policy 必须是 {client_id: {apps, maxStage}}: %w", err)
	}
	for id, p := range m {
		if id == "" {
			return nil, errors.New("mcp.client_policy 的客户端 ID 不能为空")
		}
		if _, ok := stageRank[p.MaxStage]; !ok {
			return nil, fmt.Errorf("客户端 %s 的 maxStage %q 无效（off、readonly、write_confirm、write）", id, p.MaxStage)
		}
	}
	return m, nil
}

func (s *Service) settingsSpecs() []contract.CapabilitySpec {
	keyS := `{"type":"string","pattern":"^[a-z][a-z0-9_]*(\\.[a-z0-9_]+)*$","maxLength":100}`
	get := querySpec("platform.settings.get", "读取平台设置", "读取平台设置（站点名称、安全策略、额度、调用频率、MCP 客户端策略等）。keys 省略时返回全部；密钥类设置的值显示为 ***。",
		prop("keys", `{"type":"array","maxItems":100,"items":`+keyS+`}`),
		outSchema(`"settings":{"type":"object","additionalProperties":true}`, "settings"), s.settingsGet,
		ex("读取站点名称与调用频率", `{"keys":["site.name","ratelimit.read_rps"]}`, ""))
	batchS := `{"type":"object","minProperties":1,"maxProperties":20,"propertyNames":` + keyS + `}`
	update := mutationSpec("platform.settings.update", "修改平台设置",
		"修改平台设置，立即在所有实例生效。给出 key 与 value 修改一项；或用 values（普通设置）与 secrets（密钥类设置，例如 assistant.api_key，值为明文字符串）在一次确认、一个事务中修改多项。"+
			"deployment_id、dsl.api_group 等只读设置不能修改；已知设置按类型校验，任一项不合法时整批不写入。",
		contract.RiskHigh, true, prop("key", keyS)+","+prop("value", `{"description":"设置值（任意 JSON）"}`)+","+
			prop("values", batchS)+","+prop("secrets", strings.Replace(batchS, `"propertyNames"`, `"additionalProperties":{"type":"string","minLength":1,"maxLength":4096},"propertyNames"`, 1)),
		outSchema(`"key":{"type":"string"},"value":{},"values":{"type":"object","additionalProperties":true}`), nil, s.settingsUpdate,
		ex("修改站点名称", `{"key":"site.name","value":"集团业务平台"}`, `{"key":"site.name","value":"集团业务平台"}`),
		ex("限制外部 Agent 只读访问 CRM", `{"key":"mcp.client_policy","value":{"https://agent.example.com/client.json":{"apps":["crm"],"maxStage":"readonly"}}}`, ""),
		ex("配置 AI 模型", `{"values":{"assistant.provider":"openai_compatible","assistant.base_url":"https://llm.example.com/v1","assistant.model":"qwen-max"},"secrets":{"assistant.api_key":"sk-..."}}`, ""))
	update.SecretInput = []string{"secrets"} // 批量形式的密钥：确认记录中加密保存，确认页与审计显示 ***（第 10.1.1 节）
	return []contract.CapabilitySpec{get, update}
}

func (s *Service) settingsGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Keys []string `json:"keys"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		all, err = store.ListSettings(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	keys := in.Keys
	if keys == nil {
		for k := range all {
			if isPreferenceKey(k) {
				continue // 个人界面偏好不是平台设置
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}
	for _, k := range keys {
		raw, ok := all[k]
		if !ok || isPreferenceKey(k) {
			continue
		}
		if _, secret := secretSettings[k]; secret {
			out[k] = maskedValue
			continue
		}
		if k == SettingNotifyChannels {
			out[k] = maskNotifyChannels(raw) // notifychannels.go
			continue
		}
		out[k] = raw
	}
	return result(map[string]any{"settings": out}), nil
}

// 网络日志保留天数设置（ADR-525）：审计默认 365 天，调用日志、助理行为记录默认 180 天；0 表示永久保留。
const (
	SettingAuditRetentionDays         = "audit.retention_days"
	SettingCallLogRetentionDays       = "call_log.retention_days"
	SettingAgentActivityRetentionDays = "agent.activity_retention_days"
	// MinNetworkLogRetentionDays 是网络日志的最短保留天数（《网络安全法》第二十一条：留存不少于六个月）。
	MinNetworkLogRetentionDays = 180
)

// networkLogRetentionError 校验网络日志保留天数：0（永久）或不小于 180 的整数。
func networkLogRetentionError(v any) string {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || f < 0 {
		return "必须是 0（永久保留）或不小于 180 的整数"
	}
	if f != 0 && f < MinNetworkLogRetentionDays {
		return "不得少于 180 天（《网络安全法》要求网络日志留存不少于六个月）"
	}
	return ""
}

func positiveNumber(v any, integer bool) bool {
	f, ok := v.(float64)
	if !ok || f <= 0 {
		return false
	}
	return !integer || f == math.Trunc(f)
}

// validateSetting 校验已知键的取值；未知键接受任意 JSON。
func validateSetting(key string, raw json.RawMessage) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return validation("value", reasonInvalid, "设置值不是合法 JSON")
	}
	bad := func(msg string) error { return validation("value", reasonInvalid, key+" "+msg) }
	if handled, msg := validateAssistantSetting(key, v); handled { // assistantadmin.go
		if msg != "" {
			return bad(msg)
		}
		return nil
	}
	if handled, msg := validateAgentTaskLimitSetting(key, v); handled { // agent_task_limits.go（ADR-310）
		if msg != "" {
			return bad(msg)
		}
		return nil
	}
	if handled, msg := validateRoutineSetting(key, v); handled { // agent_routine.go（ADR-255）
		if msg != "" {
			return bad(msg)
		}
		return nil
	}
	if handled, msg := validateWorkspaceUploadSetting(key, v); handled { // agent_files_chunked.go（ADR-477）
		if msg != "" {
			return bad(msg)
		}
		return nil
	}
	if handled, msg := validateRuntimeMirrorSetting(key, v); handled { // runtime_mirrors.go（沙箱软件源，ADR-418）
		if msg != "" {
			return bad(msg)
		}
		return nil
	}
	if handled, msg := validateDeploymentSetting(key, v); handled { // deployment.go（环境标识，ADR-097）
		if msg != "" {
			return bad(msg)
		}
		return nil
	}
	if key == SettingRuntimeLimitsDefault { // runtime_limits.go：需要按本机容量校验，只能经专用能力修改（ADR-462）
		return bad("请在「运行环境 → 资源限额」中修改（platform.runtime.limits.default.set）")
	}
	switch key {
	case "ratelimit.read_rps", "ratelimit.write_rps":
		if !positiveNumber(v, false) {
			return bad("必须是正数")
		}
	case SettingRecordsRetentionDays: // run_records.go（ADR-527）
		if msg := recordsRetentionError(v); msg != "" {
			return bad(msg)
		}
	case SettingAuditRetentionDays, SettingCallLogRetentionDays, SettingAgentActivityRetentionDays:
		if msg := networkLogRetentionError(v); msg != "" {
			return bad(msg)
		}
	case "quota.export_rows_per_day", "quota.bulk_max", SettingMaxUnlaunched:
		if !positiveNumber(v, true) {
			return bad("必须是正整数")
		}
	case settingPassword:
		var p struct {
			MinLength *float64 `json:"minLength"`
		}
		if json.Unmarshal(raw, &p) != nil || (p.MinLength != nil && (*p.MinLength < 10 || *p.MinLength != math.Trunc(*p.MinLength))) {
			return bad("的 minLength 必须是不小于 10 的整数")
		}
	case SettingUsageRetentionDays: // usage_daily.go（ADR-282）
		if msg := validateUsageRetention(v); msg != "" {
			return bad(msg)
		}
	case SettingBillingEnforce: // billing.go（ADR-196）
		if _, ok := v.(bool); !ok {
			return bad("必须是 true 或 false")
		}
	case SettingBillingUserDailyLimit, SettingBillingCarryOverLimit, SettingBillingDefaultUserBudget, SettingBillingDefaultDeptBudget: // billing.go
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed[0] == '"' {
			return bad("必须是金额数字（0 表示不限/不结转），不能是字符串")
		}
		var num json.Number
		if err := json.Unmarshal(raw, &num); err != nil {
			return bad("必须是金额数字（0 表示不限/不结转）")
		}
		amount, err := parseBillingAmount(string(num))
		if err != nil || amount < 0 {
			return bad("必须是不小于 0 的金额，且最多 6 位小数、不超出 numeric(14,6) 范围")
		}
	case settingAPITokenEnabled, settingAPITokenAllowMCP: // apitokens.go
		if _, ok := v.(bool); !ok {
			return bad("必须是 true 或 false")
		}
	case settingAPITokenMaxDays, settingAPITokenServiceMaxDays:
		if !positiveNumber(v, true) || v.(float64) > 3650 {
			return bad("必须是 1–3650 的整数")
		}
	case SettingClientPolicy:
		if _, err := ParseClientPolicy(raw); err != nil {
			return bad(err.Error())
		}
	case SettingBrowserSiteBlocklist: // browser.go（第 20.6.5 节）
		if _, err := ParseBrowserSiteBlocklist(raw); err != nil {
			return bad(err.Error())
		}
	case SettingExportRowsByRole: // exportquota.go
		if _, err := ParseExportRoleQuotas(raw); err != nil {
			return bad(err.Error())
		}
	case SettingFileMIMEAllowlist: // filesallowlist.go
		if _, err := parseFileMIMEAllowlist(raw); err != nil {
			return bad(err.Error())
		}
	case SettingSearchCustomWords: // customwords.go
		if _, err := ParseCustomWords(raw); err != nil {
			return bad(err.Error())
		}
	}
	return nil
}

func (s *Service) settingsUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in settingsUpdateArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := checkSettingsUpdate(in); err != nil { // 与确认前校验相同（settingsbatch.go）
		return nil, err
	}
	if in.Values != nil || in.Secrets != nil {
		return s.updateSettingsBatch(ctx, c, in.Values, in.Secrets) // settingsbatch.go
	}
	if in.Key == SettingNotifyChannels {
		return s.updateNotifyChannels(ctx, c, in.Value) // notifychannels.go
	}
	var value any = in.Value
	var shown any = in.Value
	logArgs := store.AuditArgs(c)
	if purpose, secret := secretSettings[in.Key]; secret {
		var plain string
		_ = json.Unmarshal(in.Value, &plain) // 已由 checkSettingsUpdate 校验为非空字符串
		if s.d.EncryptSecret == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
		}
		enc, err := s.d.EncryptSecret(purpose, plain)
		if err != nil {
			return nil, fmt.Errorf("加密设置 %s: %w", in.Key, err)
		}
		value, shown = enc, maskedValue
		logArgs, _ = json.Marshal(map[string]any{"key": in.Key, "value": maskedValue})
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := store.PutSetting(ctx, tx, in.Key, value, c.Principal.UserID.String(), s.d.Now()); err != nil {
			if errors.Is(err, store.ErrReadOnlySetting) {
				return nil, validation("key", reasonInvalid, "设置 "+in.Key+" 只读，不能修改")
			}
			return nil, err
		}
		if in.Key == SettingSearchCustomWords {
			if err := s.enqueueSearchReindexAll(ctx, tx, c.Principal.UserID); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: map[string]any{"key": in.Key, "value": shown}, Ident: map[string]any{"key": in.Key}, AuditArgs: logArgs}, nil
	})
}
