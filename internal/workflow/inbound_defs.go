package workflow

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
)

// Inbound 与 PublicForm 资源的编译（第 5.20、5.21 节，ADR-081、086）：DSL 已在发布前校验，这里只做解析、
// 默认值与 CEL 预编译；公开表单的 JSON Schema 从对象字段裁剪后保存。

// 入站接口的默认值（ADR-081 第 3 条）。
const (
	inboundDefaultMaxBody = 256 << 10
	inboundMaxBody        = 1 << 20
	inboundDefaultRate    = 60
)

// InboundDef 是 Inbound 资源。
type InboundDef struct {
	ID, Name, Title string
	Enabled         bool
	Auth            InboundAuth
	IPAllowlist     []string
	Accept          string // json | form | text | email
	MaxBodyBytes    int
	RateLimit       int // 每分钟
	RunAs           string
	// Capability 非空为 call 模式，否则为 emit 模式。
	Capability string

	when, dedupe, args, respBody *expr.Program
}

// Mode 返回 call 或 emit。
func (d *InboundDef) Mode() string {
	if d.Capability != "" {
		return "call"
	}
	return "emit"
}

// 公开表单的默认值（ADR-086 第 4 条）。
const (
	publicDefaultPoW        = 16
	publicMaxPoW            = 22
	publicDefaultMinSeconds = 3
	publicDefaultPerIPHour  = 10
	publicDefaultPerDay     = 500
	publicDefaultStatusDays = 180
)

// PublicFormDef 是 PublicForm 资源。
type PublicFormDef struct {
	ID, Name, Title string
	Object          string
	Fields          []string
	Form            string
	IdentityMode    string // none | email
	EmailField      string
	RunAs           string
	PoWBits         int
	Honeypot        bool
	MinSeconds      int
	PerIPPerHour    int
	PerDay          int
	Enabled         bool
	Until           string // YYYY-MM-DD，应用时区，含当天
	Intro           string
	Success         string
	SubmitLabel     string
	StatusFields    []string
	StatusDays      int

	defaults map[string]*expr.Program
	// schema 是裁剪后的 JSON Schema（只含 fields）；uischema 为引用的 Form 布局（可为空）。
	schema   map[string]any
	uischema json.RawMessage
	// brand 是应用名称与品牌（公开页面的页眉，第 12.12.4 节）。
	brand publicBrand
	// fieldInfo 是对象全部字段的标题、逻辑类型与枚举标题（进度页显示）。
	fieldInfo map[string]publicFieldInfo
	objectID  string
}

type publicBrand struct {
	Title        string `json:"title"`
	Logo         string `json:"logo,omitempty"`
	PrimaryColor string `json:"primaryColor,omitempty"`
	Footer       string `json:"footer,omitempty"`
}

type publicFieldInfo struct {
	Title   string
	Logical string
	Enum    map[string]string // 值 → 标题
}

// integrationResources 收集 BuildAppDefs 第二遍遍历中的 Inbound、PublicForm 与其依赖的 Object、Form。
type integrationResources struct {
	inbounds, publicForms, objects, forms []Resource
	app                                   *Resource
}

func (ir *integrationResources) add(r Resource) {
	switch r.Kind {
	case "Inbound":
		ir.inbounds = append(ir.inbounds, r)
	case "PublicForm":
		ir.publicForms = append(ir.publicForms, r)
	case "Object":
		ir.objects = append(ir.objects, r)
	case "Form":
		ir.forms = append(ir.forms, r)
	case "Application":
		ir.app = &r
	}
}

func compileProgram(env *expr.Env, what, src string, want expr.Result) (*expr.Program, error) {
	if src == "" {
		return nil, nil
	}
	p, err := env.Compile(src, want)
	if err != nil {
		return nil, fmt.Errorf("%s 的表达式无效: %w", what, err)
	}
	return p, nil
}

// build 编译入站接口与公开表单，写入 d。
func (ir *integrationResources) build(d *AppDefs, eng *expr.Engine) error {
	d.Inbounds, d.PublicForms = map[string]*InboundDef{}, map[string]*PublicFormDef{}
	if len(ir.inbounds) == 0 && len(ir.publicForms) == 0 {
		return nil
	}
	env, err := eng.Env(expr.Decls{Request: true}, d.Loc)
	if err != nil {
		return err
	}
	for _, r := range ir.inbounds {
		var s struct {
			Enabled      *bool       `json:"enabled"`
			Auth         InboundAuth `json:"auth"`
			IPAllowlist  []string    `json:"ipAllowlist"`
			Accept       string      `json:"accept"`
			MaxBodyBytes int         `json:"maxBodyBytes"`
			RateLimit    int         `json:"rateLimit"`
			When         string      `json:"when"`
			Dedupe       string      `json:"dedupe"`
			RunAs        string      `json:"runAs"`
			Call         *struct {
				Capability string `json:"capability"`
				Args       string `json:"args"`
			} `json:"call"`
			Response *struct {
				Body string `json:"body"`
			} `json:"response"`
		}
		if err := json.Unmarshal(r.Spec, &s); err != nil {
			return fmt.Errorf("入站接口 %s: %w", r.Metadata.Name, err)
		}
		in := &InboundDef{ID: r.Metadata.ID, Name: r.Metadata.Name, Title: r.Metadata.Title, Enabled: s.Enabled == nil || *s.Enabled,
			Auth: s.Auth, IPAllowlist: s.IPAllowlist, Accept: s.Accept, MaxBodyBytes: s.MaxBodyBytes, RateLimit: s.RateLimit, RunAs: s.RunAs}
		if in.Title == "" {
			in.Title = in.Name
		}
		if in.Accept == "" {
			in.Accept = "json"
		}
		if in.MaxBodyBytes <= 0 {
			in.MaxBodyBytes = inboundDefaultMaxBody
		}
		in.MaxBodyBytes = min(in.MaxBodyBytes, inboundMaxBody)
		if in.RateLimit <= 0 {
			in.RateLimit = inboundDefaultRate
		}
		if in.RunAs == "" {
			in.RunAs = RunAsSystem
		}
		what := "入站接口 " + in.Name
		if in.when, err = compileProgram(env, what+" when", s.When, expr.BoolResult); err != nil {
			return err
		}
		if in.dedupe, err = compileProgram(env, what+" dedupe", s.Dedupe, expr.StringResult); err != nil {
			return err
		}
		if s.Call != nil {
			in.Capability = s.Call.Capability
			if in.args, err = compileProgram(env, what+" call.args", s.Call.Args, expr.AnyResult); err != nil {
				return err
			}
		}
		if s.Response != nil {
			if in.respBody, err = compileProgram(env, what+" response.body", s.Response.Body, expr.AnyResult); err != nil {
				return err
			}
		}
		d.Inbounds[in.Name] = in
	}
	if len(ir.publicForms) == 0 {
		return nil
	}
	objects := map[string]Resource{}
	for _, r := range ir.objects {
		objects[r.Metadata.Name] = r
	}
	forms := map[string]Resource{}
	for _, r := range ir.forms {
		forms[r.Metadata.Name] = r
	}
	var brand publicBrand
	if ir.app != nil {
		var as struct {
			Branding *publicBrand `json:"branding"`
		}
		_ = json.Unmarshal(ir.app.Spec, &as)
		if as.Branding != nil {
			brand = *as.Branding
		}
		if brand.Title == "" {
			brand.Title = ir.app.Metadata.Title
		}
		if brand.Title == "" {
			brand.Title = ir.app.Metadata.Name
		}
	}
	for _, r := range ir.publicForms {
		var s struct {
			Object   string            `json:"object"`
			Fields   []string          `json:"fields"`
			Form     string            `json:"form"`
			Defaults map[string]string `json:"defaults"`
			Identity *struct {
				Mode       string `json:"mode"`
				EmailField string `json:"emailField"`
			} `json:"identity"`
			RunAs    string `json:"runAs"`
			AntiSpam *struct {
				ProofOfWork  *int  `json:"proofOfWork"`
				Honeypot     *bool `json:"honeypot"`
				MinSeconds   *int  `json:"minSeconds"`
				PerIPPerHour *int  `json:"perIpPerHour"`
				PerDay       *int  `json:"perDay"`
			} `json:"antiSpam"`
			Enabled     *bool  `json:"enabled"`
			Until       string `json:"until"`
			Intro       string `json:"intro"`
			Success     string `json:"success"`
			SubmitLabel string `json:"submitLabel"`
			Status      *struct {
				Fields []string `json:"fields"`
				Days   int      `json:"days"`
			} `json:"status"`
		}
		if err := json.Unmarshal(r.Spec, &s); err != nil {
			return fmt.Errorf("公开表单 %s: %w", r.Metadata.Name, err)
		}
		pf := &PublicFormDef{ID: r.Metadata.ID, Name: r.Metadata.Name, Title: r.Metadata.Title, Object: s.Object, Fields: s.Fields,
			Form: s.Form, IdentityMode: "none", RunAs: s.RunAs, PoWBits: publicDefaultPoW, Honeypot: true,
			MinSeconds: publicDefaultMinSeconds, PerIPPerHour: publicDefaultPerIPHour, PerDay: publicDefaultPerDay,
			Enabled: s.Enabled == nil || *s.Enabled, Until: s.Until, Intro: s.Intro, Success: s.Success, SubmitLabel: s.SubmitLabel,
			defaults: map[string]*expr.Program{}, brand: brand}
		if pf.Title == "" {
			pf.Title = pf.Name
		}
		if pf.RunAs == "" {
			pf.RunAs = RunAsSystem
		}
		if s.Identity != nil && s.Identity.Mode == "email" {
			pf.IdentityMode, pf.EmailField = "email", s.Identity.EmailField
		}
		if a := s.AntiSpam; a != nil {
			if a.ProofOfWork != nil {
				pf.PoWBits = min(max(*a.ProofOfWork, 0), publicMaxPoW)
			}
			if a.Honeypot != nil {
				pf.Honeypot = *a.Honeypot
			}
			if a.MinSeconds != nil {
				pf.MinSeconds = max(*a.MinSeconds, 0)
			}
			if a.PerIPPerHour != nil {
				pf.PerIPPerHour = *a.PerIPPerHour
			}
			if a.PerDay != nil {
				pf.PerDay = *a.PerDay
			}
		}
		if s.Status != nil {
			pf.StatusFields, pf.StatusDays = s.Status.Fields, s.Status.Days
			if pf.StatusDays <= 0 {
				pf.StatusDays = publicDefaultStatusDays
			}
		}
		for k, src := range s.Defaults {
			p, err := compileProgram(env, "公开表单 "+pf.Name+" defaults."+k, src, expr.AnyResult)
			if err != nil {
				return err
			}
			pf.defaults[k] = p
		}
		obj, ok := objects[pf.Object]
		if !ok {
			return fmt.Errorf("公开表单 %s 的对象 %s 不存在", pf.Name, pf.Object)
		}
		if err := pf.buildSchema(obj); err != nil {
			return err
		}
		if f, ok := forms[pf.Form]; ok && pf.Form != "" {
			var fs struct {
				UISchema json.RawMessage `json:"uischema"`
			}
			_ = json.Unmarshal(f.Spec, &fs)
			pf.uischema = fs.UISchema
		}
		d.PublicForms[pf.Name] = pf
	}
	return nil
}

// publicDroppedKeys 是裁剪 JSON Schema 时去掉的平台扩展（内部标识、存储、服务端规则）。
var publicDroppedKeys = []string{"x-zeokeel-id", "x-zeokeel-db", "x-zeokeel-validations", "x-zeokeel-sensitive", "x-zeokeel-encrypted",
	"x-zeokeel-formula", "x-zeokeel-rollup", "x-zeokeel-lookup", "x-zeokeel-autonumber", "x-zeokeel-ref"}

// buildSchema 从对象的 spec.schema 裁剪出公开表单的 JSON Schema，并记录字段标题与枚举标题。
func (pf *PublicFormDef) buildSchema(obj Resource) error {
	var spec struct {
		Schema struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"schema"`
	}
	if err := json.Unmarshal(obj.Spec, &spec); err != nil {
		return fmt.Errorf("公开表单 %s 的对象 %s: %w", pf.Name, pf.Object, err)
	}
	pf.objectID = obj.Metadata.ID
	pf.fieldInfo = map[string]publicFieldInfo{}
	props := map[string]any{}
	for name, raw := range spec.Schema.Properties {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return fmt.Errorf("对象 %s 字段 %s: %w", pf.Object, name, err)
		}
		info := publicFieldInfo{Title: name, Logical: logicalTypeOf(m)}
		if t, ok := m["title"].(string); ok && t != "" {
			info.Title = t
		}
		info.Enum = enumTitles(m["oneOf"])
		if it, ok := m["items"].(map[string]any); ok && info.Enum == nil {
			info.Enum = enumTitles(it["oneOf"])
		}
		pf.fieldInfo[name] = info
		if !slices.Contains(pf.Fields, name) {
			continue
		}
		for _, k := range publicDroppedKeys {
			delete(m, k)
		}
		props[name] = m
	}
	required := []string{}
	for _, r := range spec.Schema.Required {
		if slices.Contains(pf.Fields, r) {
			required = append(required, r)
		}
	}
	if pf.IdentityMode == "email" && !slices.Contains(required, pf.EmailField) {
		required = append(required, pf.EmailField)
	}
	pf.schema = map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	return nil
}

// enumTitles 返回 oneOf 形式枚举的 值 → 标题；不是 oneOf 时返回 nil。
func enumTitles(v any) map[string]string {
	opts, ok := v.([]any)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, o := range opts {
		om, _ := o.(map[string]any)
		c := fmt.Sprint(om["const"])
		t, _ := om["title"].(string)
		if t == "" {
			t = c
		}
		out[c] = t
	}
	return out
}

// logicalTypeOf 是逻辑类型的简化推断（只区分公开表单关心的类型，第 5.5.4 节）。
func logicalTypeOf(m map[string]any) string {
	if t, ok := m["x-zeokeel-type"].(string); ok && t != "" {
		return t
	}
	typ, _ := m["type"].(string)
	format, _ := m["format"].(string)
	switch {
	case typ == "string" && format == "date":
		return "date"
	case typ == "string" && format == "date-time":
		return "datetime"
	case typ == "string" && format == "time":
		return "time"
	case typ == "string" && format == "email":
		return "email"
	case typ == "string" && format == "uri":
		return "url"
	case typ == "string" && (m["enum"] != nil || m["oneOf"] != nil):
		return "enum"
	case typ == "array":
		return "multienum"
	case typ == "integer":
		return "integer"
	case typ == "number":
		return "decimal"
	case typ == "boolean":
		return "boolean"
	}
	return "text"
}

// open 报告表单在 now 是否接受提交（启用且未过截止日期，截止日按应用时区含当天）。
func (pf *PublicFormDef) open(now time.Time, loc *time.Location) bool {
	if !pf.Enabled {
		return false
	}
	if pf.Until == "" {
		return true
	}
	return strings.Compare(now.In(loc).Format(time.DateOnly), pf.Until) <= 0
}
