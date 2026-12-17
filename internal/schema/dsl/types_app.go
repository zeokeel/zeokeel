package dsl

// Application 是应用的全局设置（第 5.4 节）。metadata.name 必须等于应用 key。
type Application struct {
	Header
	Spec ApplicationSpec `json:"spec" jsonschema:"required"`
}

// ApplicationSpec 是 Application.spec。
type ApplicationSpec struct {
	DefaultLocale string     `json:"defaultLocale,omitempty" jsonschema:"enum=zh-CN,enum=en-US" jsonschema_description:"默认 zh-CN"`
	Timezone      string     `json:"timezone" jsonschema:"required" jsonschema_description:"IANA 时区名"`
	Icon          string     `json:"icon,omitempty"`
	Branding      *Branding  `json:"branding,omitempty" jsonschema_description:"v2：应用站点外观（第 12.12 节）；全部可选"`
	MCP           *AppMCP    `json:"mcp,omitempty"`
	BI            *AppBI     `json:"bi,omitempty"`
	RecordHistory *Toggle    `json:"recordHistory,omitempty"`
	Retention     *Retention `json:"retention,omitempty"`
	Webhooks      []Webhook  `json:"webhooks,omitempty" jsonschema_description:"P1，第 11.7 节"`
	// Calendar 是工作日函数与 SLA 的默认平台日历名（ADR-090）。
	Calendar string `json:"calendar,omitempty" jsonschema_description:"默认工作日历（平台日历名），省略为 default"`
}

// AppMCP 是 Application.spec.mcp。
type AppMCP struct {
	Stage                 string       `json:"stage,omitempty" jsonschema:"enum=off,enum=readonly,enum=write_confirm,enum=write" jsonschema_description:"默认 readonly（第 10.9.3 节）"`
	Exposure              string       `json:"exposure,omitempty" jsonschema:"enum=full,enum=progressive" jsonschema_description:"默认 progressive（第 10.9.1 节）"`
	ApprovalDecideConfirm string       `json:"approvalDecideConfirm,omitempty" jsonschema:"enum=human,enum=none" jsonschema_description:"默认 human"`
	DefaultRisk           *DefaultRisk `json:"defaultRisk,omitempty"`
}

// DefaultRisk 覆盖生成能力的默认风险等级，只能高于或等于默认值。
type DefaultRisk struct {
	Delete Risk `json:"delete,omitempty" jsonschema:"enum=low,enum=medium,enum=high,enum=critical"`
	Bulk   Risk `json:"bulk,omitempty" jsonschema:"enum=low,enum=medium,enum=high,enum=critical"`
}

// AppBI 是 Application.spec.bi。
type AppBI struct {
	Enabled bool `json:"enabled,omitempty" jsonschema_description:"是否生成 app_<key>_bi 视图（P1）"`
}

// Toggle 是只有 enabled 的开关。
type Toggle struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// Retention 是 Application.spec.retention。
type Retention struct {
	TrashDays *int `json:"trashDays,omitempty" jsonschema:"minimum=7,maximum=365" jsonschema_description:"回收站保留天数，默认 30"`
	AliasDays *int `json:"aliasDays,omitempty" jsonschema:"minimum=0,maximum=365" jsonschema_description:"改名后旧名作为别名保留的天数，默认 30"`
}

// Webhook 是出站 webhook（P1）。
type Webhook struct {
	Name      string   `json:"name" jsonschema:"required"`
	URL       string   `json:"url" jsonschema:"required"`
	Events    []string `json:"events" jsonschema:"required,minItems=1"`
	SecretRef string   `json:"secretRef" jsonschema:"required"`
}

// HistoryEnabled 返回应用级的变更历史默认值（默认 true）。
func (s *ApplicationSpec) HistoryEnabled() bool {
	if s.RecordHistory == nil || s.RecordHistory.Enabled == nil {
		return true
	}
	return *s.RecordHistory.Enabled
}

// MCPExposure 返回 mcp.exposure，默认 progressive。
func (s *ApplicationSpec) MCPExposure() string {
	if s.MCP == nil || s.MCP.Exposure == "" {
		return "progressive"
	}
	return s.MCP.Exposure
}

// AliasDaysOrDefault 返回 retention.aliasDays，默认 30。
func (s *ApplicationSpec) AliasDaysOrDefault() int {
	if s.Retention == nil || s.Retention.AliasDays == nil {
		return 30
	}
	return *s.Retention.AliasDays
}

// TrashDaysOrDefault 返回 retention.trashDays，默认 30。
func (s *ApplicationSpec) TrashDaysOrDefault() int {
	if s.Retention == nil || s.Retention.TrashDays == nil {
		return 30
	}
	return *s.Retention.TrashDays
}
