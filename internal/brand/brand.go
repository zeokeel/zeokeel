// Package brand 提供编译期选中的品牌事实与界面品牌文案。
//
// 品牌源是仓库 brands/<brand>/（目前为 brands/official/，以后可换成独立私有品牌仓库）；
// 每个品牌目录只保留 brand.json（品牌事实 + i18n 文案）与 logo.svg、logo-dark.svg 两张源 logo。
// 构建时 tools/brandgen 从 brand.json 生成 branddata.gen.go 供本包编译期嵌入，生成物不入库；
// 前端由 @zeokeel/brand 读取同一品牌源生成的 brand.gen.json，图形由 tools/brandassets 在构建期派生。
// OEM 定制：切换品牌目录并重新构建即可（详见 brands/README.md）；技术标识（@zeokeel/* 包名、
// DB 角色、环境变量、x-zeokeel-* 等）由下面的规则从 id/name 派生。
package brand

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Config 是 brand.json 的结构：品牌事实与各语言的界面文案。
type Config struct {
	ID                    string          `json:"id"`
	Name                  string          `json:"name"`
	APIGroup              string          `json:"apiGroup"`
	ShortName             string          `json:"shortName"`
	Description           string          `json:"description"`
	Tagline               string          `json:"tagline"`
	SubTagline            string          `json:"subTagline"`
	AssistantName         string          `json:"assistantName"`
	DocCreator            string          `json:"docCreator"`
	ExtensionName         string          `json:"extensionName"`
	ExtensionDescription  string          `json:"extensionDescription"`
	MailFrom              string          `json:"mailFrom"`
	TOTPIssuer            string          `json:"totpIssuer"`
	WebAuthnRPDisplayName string          `json:"webauthnRPDisplayName"`
	OAuthClientName       string          `json:"oauthClientName"`
	DWSAgentProduct       string          `json:"dwsAgentProduct"`
	ILinkBotAgent         string          `json:"ilinkBotAgent"`
	UserAgent             string          `json:"userAgent"`
	I18n                  map[string]Copy `json:"i18n"`
}

// Copy 是某一语言的界面品牌文案（brand.json 的 i18n.<locale>）。
type Copy struct {
	Product         string `json:"product"`
	Tagline         string `json:"tagline"`
	SubTagline      string `json:"subTagline"`
	AssistantName   string `json:"assistantName"`
	PoweredBy       string `json:"poweredBy"`
	ExtensionName   string `json:"extensionName"`
	ExtensionPin    string `json:"extensionPin"`
	ExtensionDetect string `json:"extensionDetect"`
}

// 品牌配置在包初始化时先解析（cfg 是其他包级变量的依赖，Go 按依赖顺序初始化，保证派生标识一定非空）。
var cfg = mustLoadConfig()

// 常用品牌事实的只读视图（从 brand.json 解析；缺失或非法 JSON 会直接 panic，避免静默降级）。
var (
	ID                    = cfg.ID
	Name                  = cfg.Name
	ShortName             = cfg.ShortName
	Description           = cfg.Description
	Tagline               = cfg.Tagline
	SubTagline            = cfg.SubTagline
	AssistantName         = cfg.AssistantName
	DocCreator            = cfg.DocCreator
	ExtensionName         = cfg.ExtensionName
	ExtensionDescription  = cfg.ExtensionDescription
	MailFrom              = cfg.MailFrom
	TOTPIssuer            = cfg.TOTPIssuer
	WebAuthnRPDisplayName = cfg.WebAuthnRPDisplayName
	OAuthClientName       = cfg.OAuthClientName
	DWSAgentProduct       = cfg.DWSAgentProduct
	ILinkBotAgent         = cfg.ILinkBotAgent
	UserAgent             = cfg.UserAgent
	// APIGroup 是固定的 DSL API 组名（ADR-456）：DSL apiVersion、平台注解前缀由它派生。
	APIGroup = cfg.APIGroup
	// APIGroupReversed 是按 . 分段逆序拼接的组名：CloudEvents type 前缀、能力结果 _meta 键前缀由它派生。
	APIGroupReversed = reverseDNS(cfg.APIGroup)
)

func reverseDNS(g string) string {
	parts := strings.Split(g, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}

// mustLoadConfig 解析构建期注入的 brandJSON；必须同时校验 id（派生标识的来源）与展示/邮件/认证显示字段。
func mustLoadConfig() Config {
	var c Config
	if err := json.Unmarshal([]byte(brandJSON), &c); err != nil {
		panic(fmt.Sprintf("brand: 解析 brand.json 失败: %v", err))
	}
	if c.ID == "" || c.Name == "" || c.APIGroup == "" || c.MailFrom == "" || c.TOTPIssuer == "" || c.OAuthClientName == "" || len(c.I18n) == 0 {
		panic("brand: brand.json 缺少必填字段（id/name/apiGroup/mailFrom/totpIssuer/oauthClientName/i18n）")
	}
	return c
}

// CopyFor 返回指定语言的界面品牌文案；未知语言回退 zh-CN。
func CopyFor(locale string) (Copy, error) {
	c, ok := cfg.I18n[locale]
	if !ok {
		locale = "zh-CN"
		c, ok = cfg.I18n[locale]
	}
	if !ok {
		return Copy{}, fmt.Errorf("brand: brand.json 缺少 i18n.%s", locale)
	}
	if c.Product == "" || c.Tagline == "" {
		return Copy{}, fmt.Errorf("brand: i18n.%s 缺少 product/tagline", locale)
	}
	return c, nil
}

// Locales 返回品牌提供的界面文案语言（按字典序）。
func Locales() []string {
	out := make([]string, 0, len(cfg.I18n))
	for loc := range cfg.I18n {
		out = append(out, loc)
	}
	sort.Strings(out)
	return out
}

// 由 id / name 派生的技术标识（所有标识都由品牌目录决定；make brand-apply 会把它们同步到源码/配置/文档/迁移）。
// 运行时常用标识直接从这里取（见 internal/store、internal/httpapi、internal/schema 等）。
var (
	Upper             = strings.ToUpper(ID)
	EnvPrefix         = Upper + "_"
	RolePrefix        = ID + "_"
	SessionPrefix     = ID + "."
	DSLPrefix         = "x-" + ID + "-"
	CallNamespace     = ID + ":"
	CallDefault       = ID + ":1.0.0@default"
	BundlePrefix      = ID + ".app-bundle/"
	SealedArgPrefix   = ID + "-sealed:"
	EventSourceScheme = ID + "://"
	MetricPrefix      = ID + "_"
	ConfigFile        = ID + ".yaml"
	ConfigPath        = "/etc/" + ID + "/" + ConfigFile
	ConfigDir         = "/etc/" + ID
	DataDir           = "/var/lib/" + ID
	RunDir            = "/run/" + ID
	OptDir            = "/opt/" + ID
	HostPrefix        = ID + "-h"
)

// Env 返回带品牌前缀的环境变量名（如 ZEOKEEL_EVAL_URL）。
func Env(suffix string) string { return EnvPrefix + suffix }

// Role 返回带品牌前缀的数据库角色名（如 zeokeel_admin）。
func Role(suffix string) string { return RolePrefix + suffix }

// SessionVar 返回 RLS 会话变量名（如 zeokeel.user_id）。
func SessionVar(name string) string { return ID + "." + name }

// DSLKey 返回 DSL 扩展键名（如 x-zeokeel-type）。
func DSLKey(suffix string) string { return "x-" + ID + "-" + suffix }

// Header 返回品牌 HTTP 头名（如 ZeoKeel-Env；HTTP 头实际按大小写不敏感处理）。
func Header(suffix string) string { return Name + "-" + suffix }

// XHeader 返回 X- 前缀的品牌 HTTP 头名（如 X-ZeoKeel-Signature）。
func XHeader(suffix string) string { return "X-" + Name + "-" + suffix }

// Metric 返回带品牌前缀的指标名（如 zeokeel_http_requests_total）。
func Metric(suffix string) string { return ID + "_" + suffix }

// BundleFormat 返回应用导出包格式标识（如 zeokeel.app-bundle/v1）。
func BundleFormat(version string) string { return ID + ".app-bundle/" + version }

// Channel 返回 LISTEN/NOTIFY 通道名（如 zeokeel_events）。
func Channel(suffix string) string { return ID + "_" + suffix }
