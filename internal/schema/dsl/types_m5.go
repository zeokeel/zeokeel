package dsl

// 本文件放 M5 新增的对象级声明。SLA 部分归 m5-sla（ADR-091），Company 部分归 m5-org（ADR-095）。

// SLASpec 是 Object.spec.sla 的一项（第 5.5.9 节，ADR-091）。
type SLASpec struct {
	Name       string     `json:"name" jsonschema:"required" jsonschema_description:"SLA 名，对象内唯一（小写字母、数字、下划线）"`
	Title      string     `json:"title,omitempty"`
	Calendar   string     `json:"calendar,omitempty" jsonschema_description:"平台工作日历名；省略时取 Application.spec.calendar，再省略为 default"`
	Start      string     `json:"start,omitempty" jsonschema_description:"CEL bool：何时开始计时，默认 true（创建即开始）"`
	Pause      string     `json:"pause,omitempty" jsonschema_description:"CEL bool：为真时暂停计时"`
	Stop       string     `json:"stop" jsonschema:"required" jsonschema_description:"CEL bool：为真时停止计时（达成或超时）"`
	Target     string     `json:"target" jsonschema:"required" jsonschema_description:"CEL duration：目标工作时长，按 self 求值"`
	WarnBefore string     `json:"warnBefore,omitempty" jsonschema_description:"到期前多久预警，如 1h、30m"`
	Fields     *SLAFields `json:"fields,omitempty" jsonschema_description:"把截止时间与状态写回记录字段（字段须只读）"`
	OnWarn     *SLAAction `json:"onWarn,omitempty"`
	OnBreach   *SLAAction `json:"onBreach,omitempty"`
}

// SLAFields 是 SLA 写回字段。
type SLAFields struct {
	Due   string `json:"due,omitempty" jsonschema_description:"datetime 字段：写回截止时间"`
	State string `json:"state,omitempty" jsonschema_description:"enum 字段：写回状态，取值须含 running、paused、met、breached"`
}

// SLAAction 是预警或超时时的动作。
type SLAAction struct {
	Notify *SLANotify `json:"notify,omitempty"`
}

// SLANotify 是 SLA 通知接收人。
type SLANotify struct {
	ToField string `json:"toField,omitempty" jsonschema_description:"user 字段名：通知该字段中的用户"`
	ToRole  string `json:"toRole,omitempty" jsonschema_description:"角色名：通知该角色的成员"`
}

// CompanySpec 是 Object.spec.company（ADR-095）：记录所属公司的字段。
type CompanySpec struct {
	Field   string `json:"field" jsonschema:"required" jsonschema_description:"department 字段名，取值须为公司部门"`
	Default string `json:"default,omitempty" jsonschema:"enum=primary,enum=none" jsonschema_description:"primary（默认）：新建时为空则取创建者的主公司；none：不填"`
}
