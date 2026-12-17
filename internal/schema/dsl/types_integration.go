package dsl

// 本文件定义集成类 kind（第 5.20 节 Inbound、第 5.21 节 PublicForm，ADR-081、082、086）。

// Inbound 是入站接口（ADR-081）：第三方回调或邮件经签名校验后调用能力或写入事件。
type Inbound struct {
	Header
	Spec InboundSpec `json:"spec" jsonschema:"required"`
}

// InboundSpec 是 Inbound.spec。
type InboundSpec struct {
	Enabled     *bool           `json:"enabled,omitempty" jsonschema_description:"是否启用，默认 true"`
	Auth        InboundAuthSpec `json:"auth" jsonschema:"required"`
	IPAllowlist []string        `json:"ipAllowlist,omitempty" jsonschema:"maxItems=50" jsonschema_description:"允许的来源地址（CIDR 或单个 IP）；省略时不限"`
	Accept      string          `json:"accept,omitempty" jsonschema:"enum=json,enum=form,enum=text,enum=email" jsonschema_description:"请求体格式：json（默认）、form、text、email（原始邮件，ADR-082）"`
	// MaxBodyBytes 是请求体上限，默认 262144（256 KiB），最大 1048576。
	MaxBodyBytes int `json:"maxBodyBytes,omitempty" jsonschema:"minimum=1,maximum=1048576" jsonschema_description:"请求体上限（字节），默认 262144"`
	// RateLimit 是每分钟最多接受的请求数（进程内计数），默认 60。
	RateLimit int    `json:"rateLimit,omitempty" jsonschema:"minimum=1,maximum=6000" jsonschema_description:"每分钟最多接受的请求数，默认 60"`
	When      string `json:"when,omitempty" jsonschema_description:"CEL（变量 request）：为假时忽略该请求，返回 202"`
	Dedupe    string `json:"dedupe,omitempty" jsonschema_description:"CEL（变量 request）→ 字符串：相同值的请求只处理一次"`
	RunAs     string `json:"runAs,omitempty" jsonschema_description:"执行身份：system（默认）或服务账号的用户名"`
	// Call 与 Emit 恰好给出一个。
	Call     *InboundCall     `json:"call,omitempty" jsonschema_description:"同步调用本应用的一个能力"`
	Emit     *InboundEmit     `json:"emit,omitempty" jsonschema_description:"写入事件 inbound.received，由流程订阅处理"`
	Response *InboundResponse `json:"response,omitempty" jsonschema_description:"call 模式的响应体"`
}

// InboundAuthSpec 是 Inbound.spec.auth（不提供无鉴权模式）。
type InboundAuthSpec struct {
	Type      string `json:"type" jsonschema:"required,enum=hmac,enum=token" jsonschema_description:"hmac：请求签名；token：共享令牌"`
	SecretRef string `json:"secretRef" jsonschema:"required" jsonschema_description:"应用密钥名（用途 inbound）"`
	Header    string `json:"header,omitempty" jsonschema_description:"签名头（hmac 必填）或令牌头（token，默认 X-Token）"`
	Query     string `json:"query,omitempty" jsonschema_description:"token：令牌所在的查询参数（与 header 二选一）"`
	Algorithm string `json:"algorithm,omitempty" jsonschema:"enum=sha1,enum=sha256,enum=sha512" jsonschema_description:"hmac 算法，默认 sha256"`
	Encoding  string `json:"encoding,omitempty" jsonschema:"enum=hex,enum=base64" jsonschema_description:"签名编码，默认 hex"`
	Prefix    string `json:"prefix,omitempty" jsonschema_description:"签名或令牌前的固定前缀，如 sha256= 或 Bearer "`
	Payload   string `json:"payload,omitempty" jsonschema:"enum=body,enum=timestamp_body" jsonschema_description:"签名内容：body（默认）或 <时间戳>.<body>"`
	// TimestampHeader 是 payload = timestamp_body 时的时间戳头（Unix 秒，允许 ±300 秒）。
	TimestampHeader string `json:"timestampHeader,omitempty" jsonschema_description:"timestamp_body 的时间戳头（Unix 秒）"`
}

// InboundCall 是 call 模式。
type InboundCall struct {
	Capability string `json:"capability" jsonschema:"required" jsonschema_description:"本应用的能力 ID，如 itsm.ticket.create"`
	Args       string `json:"args,omitempty" jsonschema_description:"CEL（变量 request）→ 对象：能力参数"`
}

// InboundEmit 是 emit 模式（目前没有选项）。
type InboundEmit struct{}

// InboundResponse 是 call 模式的响应。
type InboundResponse struct {
	Body string `json:"body,omitempty" jsonschema_description:"CEL（变量 request、result）：响应体；省略时为 {ok: true}"`
}

// InboundEnabled 报告入站接口是否启用。
func (s InboundSpec) InboundEnabled() bool { return s.Enabled == nil || *s.Enabled }

// PublicForm 是公开表单（ADR-086）：外部人员匿名提交，服务端以 runAs 身份创建记录。
type PublicForm struct {
	Header
	Spec PublicFormSpec `json:"spec" jsonschema:"required"`
}

// PublicFormSpec 是 PublicForm.spec。
type PublicFormSpec struct {
	Object string   `json:"object" jsonschema:"required" jsonschema_description:"提交后创建记录的对象"`
	Fields []string `json:"fields" jsonschema:"required,minItems=1,maxItems=50" jsonschema_description:"外部人员可填写的字段"`
	Form   string   `json:"form,omitempty" jsonschema_description:"布局：同一对象、purpose 含 create 的 Form"`
	// Defaults 是字段 → CEL（变量 request：remoteIp、email），提交时与填写值合并。
	Defaults    map[string]string     `json:"defaults,omitempty" jsonschema_description:"字段 → CEL 默认值（变量 request）"`
	Identity    *PublicFormIdentity   `json:"identity,omitempty"`
	RunAs       string                `json:"runAs,omitempty" jsonschema_description:"创建记录的身份：system（默认）或服务账号的用户名"`
	AntiSpam    *PublicFormAntiSpam   `json:"antiSpam,omitempty"`
	Enabled     *bool                 `json:"enabled,omitempty" jsonschema_description:"是否接受提交，默认 true"`
	Until       string                `json:"until,omitempty" jsonschema:"format=date" jsonschema_description:"截止日期（含当天，应用时区）"`
	Intro       string                `json:"intro,omitempty" jsonschema:"maxLength=2000" jsonschema_description:"表单上方的说明"`
	Success     string                `json:"success,omitempty" jsonschema:"maxLength=500" jsonschema_description:"提交成功的提示，可用 {字段名} 引用新记录的值"`
	SubmitLabel string                `json:"submitLabel,omitempty" jsonschema:"maxLength=20" jsonschema_description:"提交按钮文字，默认 提交"`
	Status      *PublicFormStatusSpec `json:"status,omitempty" jsonschema_description:"提交后可凭链接查看进度"`
}

// PublicFormIdentity 是提交人身份核验。
type PublicFormIdentity struct {
	Mode       string `json:"mode" jsonschema:"required,enum=none,enum=email" jsonschema_description:"none：匿名；email：需要邮箱验证码"`
	EmailField string `json:"emailField,omitempty" jsonschema_description:"mode = email 时保存邮箱的字段（email 类型，须在 fields 中）"`
}

// PublicFormAntiSpam 是防刷设置。
type PublicFormAntiSpam struct {
	ProofOfWork  *int  `json:"proofOfWork,omitempty" jsonschema:"minimum=0,maximum=22" jsonschema_description:"浏览器工作量证明难度（位），默认 16，0 关闭"`
	Honeypot     *bool `json:"honeypot,omitempty" jsonschema_description:"蜜罐字段，默认 true"`
	MinSeconds   *int  `json:"minSeconds,omitempty" jsonschema:"minimum=0,maximum=600" jsonschema_description:"最短填写时间（秒），默认 3"`
	PerIPPerHour *int  `json:"perIpPerHour,omitempty" jsonschema:"minimum=1,maximum=10000" jsonschema_description:"每个 IP 每小时最多提交次数，默认 10"`
	PerDay       *int  `json:"perDay,omitempty" jsonschema:"minimum=1,maximum=1000000" jsonschema_description:"每天最多提交总数，默认 500"`
}

// PublicFormStatusSpec 是进度查看。
type PublicFormStatusSpec struct {
	Fields []string `json:"fields" jsonschema:"required,minItems=1,maxItems=20" jsonschema_description:"进度页显示的字段"`
	Days   int      `json:"days,omitempty" jsonschema:"minimum=1,maximum=730" jsonschema_description:"进度链接有效天数，默认 180"`
}

// PublicFormFieldTypes 是公开表单可填写字段的逻辑类型（ADR-086 第 1 条）。
var PublicFormFieldTypes = []LogicalType{TypeText, TypeLongtext, TypeInteger, TypeDecimal, TypeMoney, TypePercent, TypeBoolean,
	TypeDate, TypeDatetime, TypeTime, TypeEnum, TypeMultienum, TypeEmail, TypePhone, TypeURL, TypeFile, TypeMultifile}
