package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// 国内 IM 身份提供方（ADR-083）：企业微信、钉钉、飞书不按 OIDC 接入，各自走 "code → 用户信息" 接口。
const (
	IdPKindWeCom    = "wecom"
	IdPKindDingTalk = "dingtalk"
	IdPKindFeishu   = "feishu"
)

// IsIMKind 报告 kind 是否为国内 IM 类型。
func IsIMKind(kind string) bool {
	return kind == IdPKindWeCom || kind == IdPKindDingTalk || kind == IdPKindFeishu
}

// 飞书外部身份字段（IMConfig.SubjectField）。
const (
	FeishuSubjectUserID  = "user_id"
	FeishuSubjectUnionID = "union_id"
	FeishuSubjectOpenID  = "open_id"
)

// DefaultIMMessageKinds 是默认推送工作通知的站内通知类别（ADR-084）。
var DefaultIMMessageKinds = []string{"approval", "mention"}

// IMConfig 是 kind = wecom | dingtalk | feishu 的 platform.idp.config；应用 Secret（与可选的通讯录 Secret）
// 存在 platform.idp.secret（加密，JSON：IMSecret）。
type IMConfig struct {
	LinkRules
	// ClientID：企业微信为 corpId，钉钉为 AppKey，飞书为 App ID。
	ClientID string `json:"clientId"`
	// AgentID 是企业微信、钉钉应用的 AgentId（企业微信必填；钉钉开启工作通知时必填）。
	AgentID string `json:"agentId,omitempty"`
	// CorpID 是钉钉的企业 corpId（可选，仅用于说明与校验回调）。
	CorpID string `json:"corpId,omitempty"`
	// Domain 是飞书的站点：feishu（默认）或 lark。
	Domain string `json:"domain,omitempty"`
	// SubjectField 是飞书外部身份取用的字段：user_id（默认）、union_id 或 open_id。
	SubjectField string `json:"subjectField,omitempty"`
	// QRLogin / InAppLogin：桌面扫码登录与 IM 客户端内免登（默认均开启）；都关闭表示不用于登录（ADR-422）。
	QRLogin    *bool `json:"qrLogin,omitempty"`
	InAppLogin *bool `json:"inAppLogin,omitempty"`
	// Messaging 开启个人工作通知（ADR-084）；MessageKinds 是推送的通知类别（默认 approval、mention）。
	Messaging    bool     `json:"messaging,omitempty"`
	MessageKinds []string `json:"messageKinds,omitempty"`
	// EmailVerified 为 true 时厂商返回的 email 视为已验证（可用于 linkEmail）；默认视为未验证。
	EmailVerified bool `json:"emailVerified,omitempty"`
}

// QR 报告是否允许扫码登录。
func (c *IMConfig) QR() bool { return c.QRLogin == nil || *c.QRLogin }

// InApp 报告是否允许 IM 客户端内免登。
func (c *IMConfig) InApp() bool { return c.InAppLogin == nil || *c.InAppLogin }

// Subject 返回飞书外部身份字段（默认 user_id）。
func (c *IMConfig) Subject() string { return orDefault(c.SubjectField, FeishuSubjectUserID) }

// Kinds 返回推送工作通知的通知类别。
func (c *IMConfig) Kinds() []string {
	if len(c.MessageKinds) == 0 {
		return slices.Clone(DefaultIMMessageKinds)
	}
	return c.MessageKinds
}

// PushKinds 返回实际推送工作通知的类别：含审批时也推 "助理在等你"（agent_waiting，ADR-244），
// 升级前已开启审批推送的 IdP 无需重新配置。
func (c *IMConfig) PushKinds() []string {
	ks := slices.Clone(c.Kinds())
	if slices.Contains(ks, "approval") && !slices.Contains(ks, NotifyKindAgentWaiting) {
		ks = append(ks, NotifyKindAgentWaiting)
	}
	return ks
}

// Validate 按类型校验（第 9.1.2 节）。
func (c *IMConfig) Validate(kind string) error {
	if strings.TrimSpace(c.ClientID) == "" {
		return errors.New("clientId 必填（企业微信为 corpId，钉钉为 AppKey，飞书为 App ID）")
	}
	numeric := func(s string) bool { _, err := strconv.ParseInt(s, 10, 64); return err == nil }
	switch kind {
	case IdPKindWeCom:
		if !numeric(c.AgentID) {
			return errors.New("企业微信的 agentId 必填，且必须是数字")
		}
	case IdPKindDingTalk:
		if c.AgentID != "" && !numeric(c.AgentID) {
			return errors.New("钉钉的 agentId 必须是数字")
		}
		if c.Messaging && c.AgentID == "" {
			return errors.New("开启工作通知时钉钉的 agentId 必填")
		}
	case IdPKindFeishu:
	default:
		return fmt.Errorf("未知的 IM 类型 %q", kind)
	}
	if kind != IdPKindFeishu && (c.Domain != "" || c.SubjectField != "") {
		return errors.New("domain、subjectField 只用于飞书")
	}
	switch c.Domain {
	case "", "feishu", "lark":
	default:
		return fmt.Errorf("domain 只能是 feishu 或 lark，不能是 %q", c.Domain)
	}
	switch c.SubjectField {
	case "", FeishuSubjectUserID, FeishuSubjectUnionID, FeishuSubjectOpenID:
	default:
		return fmt.Errorf("subjectField 只能是 user_id、union_id 或 open_id，不能是 %q", c.SubjectField)
	}
	for _, k := range c.MessageKinds {
		if !slices.Contains(NotifyKinds, k) { // sla：时限预警与超时（ADR-093）；agent_task / agent_waiting：助理（ADR-244）
			return fmt.Errorf("messageKinds 只能是 %s，不能是 %q", strings.Join(NotifyKinds, "、"), k)
		}
	}
	// qrLogin 与 inAppLogin 都关闭 = 不用于登录（只用于通讯录 / 通知，ADR-422），允许
	return nil
}

// normalize 补默认值。
func (c *IMConfig) normalize(kind string) {
	t := true
	if c.QRLogin == nil {
		c.QRLogin = &t
	}
	if c.InAppLogin == nil {
		c.InAppLogin = &t
	}
	if kind == IdPKindFeishu {
		c.Domain = orDefault(c.Domain, "feishu")
		c.SubjectField = c.Subject()
	}
	if len(c.MessageKinds) == 0 {
		c.MessageKinds = c.Kinds()
	}
}

// IMSecret 是国内 IM 身份提供方的密钥：应用 Secret（登录、工作通知）与可选的通讯录 Secret（企业微信通讯录同步）。
type IMSecret struct {
	App     string `json:"app"`
	Contact string `json:"contact,omitempty"`
}

// ForDirectory 返回通讯录同步使用的 Secret（通讯录 Secret，未配置时为应用 Secret）。
func (s IMSecret) ForDirectory() string { return orDefault(s.Contact, s.App) }

// ParseIMSecret 解析 IM 密钥：JSON {"app","contact"}，或纯文本（视为应用 Secret）。
func ParseIMSecret(raw string) (IMSecret, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") {
		if raw == "" {
			return IMSecret{}, errors.New("应用 Secret 必填")
		}
		return IMSecret{App: raw}, nil
	}
	var s IMSecret
	if err := decodeStrict(json.RawMessage(raw), &s); err != nil {
		return IMSecret{}, fmt.Errorf("密钥格式应为 {\"app\":…,\"contact\":…}: %w", err)
	}
	if s.App == "" {
		return IMSecret{}, errors.New("应用 Secret（app）必填")
	}
	return s, nil
}

// normalizeIdPSecret 规范化写入的明文密钥：IM 类型统一为 IMSecret JSON，其他类型原样返回。
func normalizeIdPSecret(kind, secret string) (string, error) {
	if !IsIMKind(kind) {
		return secret, nil
	}
	s, err := ParseIMSecret(secret)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(s)
	return string(b), nil
}
