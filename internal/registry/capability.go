package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// MaxDescriptionLen 是能力描述的最大字符数（规格第 10.1.1 节、第 10.9.2 节）。
const MaxDescriptionLen = 1024

// MaxInputSchemaBytes 是 inputSchema 序列化后的上限（规格第 10.4.3 节）。
const MaxInputSchemaBytes = 8 * 1024

// IdempotencyKeyArg 是 mutation / job 输入中的幂等键参数名（规格第 10.4.3 节）。
const IdempotencyKeyArg = "idempotency_key"

// Capability 是 registry 组装后的能力（规格第 10.1.1 节），由 Build 从 contract.CapabilitySpec 生成，组装后不可变。
type Capability struct {
	ID          string
	Scope       contract.Scope
	App         string
	Env         contract.Env // v2：应用能力所属环境（平台能力为零值，第 3.9 节）
	Kind        contract.Kind
	Verb        contract.Verb
	Title       string
	Description string
	Input       *jsonschema.Schema
	Output      *jsonschema.Schema // catalog_invoke 为 nil
	// InputDoc / OutputDoc 是原始 Schema 文档（紧凑 JSON），供 MCP、OpenAPI、/api/capabilities 输出。
	InputDoc    json.RawMessage
	OutputDoc   json.RawMessage
	Examples    []contract.Example
	Annotations contract.Annotations
	Risk        contract.Risk
	Confirm     contract.ConfirmPolicy
	Reauth      bool
	Scopes      []string
	Authorize   func(ctx context.Context, p *contract.Principal, args json.RawMessage) error
	RateClass   contract.RateClass
	Audit       contract.AuditPolicy
	Idempotent  bool
	Tier        contract.Tier
	Expose      contract.Exposure
	Source      contract.Source
	DryRun      func(ctx context.Context, call *contract.Call) (string, error)
	Handler     func(ctx context.Context, call *contract.Call) (*contract.Result, error)
	// SecretOutput 是只返回一次的输出字段（第 10.1.1 节）。
	SecretOutput []string
	// SecretInput 是一次性密钥输入字段：确认记录中加密保存（第 10.1.1 节）。
	SecretInput []string
	// Precheck 可选：确认前校验（第 10.5 节第 ⑦ 步之前）。在 Schema 校验、授权与限流之后、确认闸门之前执行，
	// 返回的错误直接作为调用结果，不创建待确认记录；确认执行与审批通过后的执行不再调用。
	// 由 Deps.Prechecks 在组装快照时按能力 ID 提供（contract.CapabilitySpec 不含此字段）。
	Precheck PrecheckFunc

	spec contract.CapabilitySpec
}

// Spec 返回组装前的原始描述。
func (c *Capability) Spec() contract.CapabilitySpec { return c.spec }

// IsCatalogInvoke 报告能力是否为 catalog_invoke（没有 outputSchema，注解按最坏情况声明）。
func (c *Capability) IsCatalogInvoke() bool { return isCatalogInvoke(c.ID) }

func isCatalogInvoke(id string) bool { return strings.HasSuffix(id, ".catalog.invoke") }

// ValidateInput 按 inputSchema 校验已解码的参数（数字应为 json.Number 或 float64）。
func (c *Capability) ValidateInput(v any) error { return c.Input.Validate(v) }

// ValidateOutput 把结果值按 JSON 序列化后按 outputSchema 校验；没有 outputSchema 时不校验。
func (c *Capability) ValidateOutput(value any) error {
	if c.Output == nil {
		return nil
	}
	b, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("序列化结果: %w", err)
	}
	v, err := decodeJSON(b)
	if err != nil {
		return err
	}
	return c.Output.Validate(v)
}

// decodeJSON 把 JSON 解码为 jsonschema 可校验的值（数字为 json.Number）。
func decodeJSON(b []byte) (any, error) {
	return jsonschema.UnmarshalJSON(bytes.NewReader(b))
}

// Build 由 CapabilitySpec 组装能力：补全默认值（规格第 10.1.2、10.1.3 节、第 8.2 节）、编译 Schema、检查不变式。
// 违反不变式时返回列出全部违规的错误。
func Build(spec contract.CapabilitySpec) (*Capability, error) {
	var errs []error
	fail := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	s := spec
	checkIdentity(&s, fail)
	applyDefaults(&s, fail)
	checkPolicy(&s, fail)

	c := &Capability{
		ID: s.ID, Scope: s.Scope, App: s.App, Kind: s.Kind, Verb: s.Verb,
		Title: s.Title, Description: s.Description,
		Examples: s.Examples, Annotations: s.Annotations, Risk: s.Risk, Confirm: s.Confirm, Reauth: s.Reauth,
		Scopes: s.Scopes, Authorize: s.Authorize, RateClass: s.RateClass, Audit: s.Audit, Idempotent: s.Idempotent,
		Tier: s.Tier, Expose: s.Expose, Source: s.Source, DryRun: s.DryRun, Handler: s.Handler,
		SecretOutput: append([]string(nil), s.SecretOutput...),
		SecretInput:  append([]string(nil), s.SecretInput...),
		spec:         spec,
	}

	// Schema
	if len(s.Input) == 0 {
		fail("Input 不能为空")
	} else if doc, sch, err := compileSchema(s.ID+"/input", s.Input); err != nil {
		fail("Input schema 无效: %w", err)
	} else {
		c.Input, c.InputDoc = sch, doc
		checkInputDoc(&s, doc, fail)
		checkSecretInput(&s, doc, fail)
	}
	if len(s.Output) == 0 {
		if !isCatalogInvoke(s.ID) {
			fail("Output 不能为空（只有 catalog_invoke 没有 outputSchema）")
		}
	} else if doc, sch, err := compileSchema(s.ID+"/output", s.Output); err != nil {
		fail("Output schema 无效: %w", err)
	} else {
		c.Output, c.OutputDoc = sch, doc
		checkSecretOutput(&s, doc, fail)
	}

	// 示例
	if len(s.Examples) == 0 {
		fail("Examples 至少需要一个")
	}
	for i, ex := range s.Examples {
		if c.Input != nil {
			if err := validateRaw(c.Input, ex.Input); err != nil {
				fail("示例 %d（%s）的输入不符合 inputSchema: %w", i, ex.Title, err)
			}
		}
		if c.Output != nil && len(ex.Output) > 0 {
			if err := validateRaw(c.Output, ex.Output); err != nil {
				fail("示例 %d（%s）的输出不符合 outputSchema: %w", i, ex.Title, err)
			}
		}
	}
	if s.Handler == nil {
		fail("Handler 不能为空")
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("能力 %s 无效: %w", spec.ID, errors.Join(errs...))
	}
	return c, nil
}

// checkSecretInput 要求 SecretInput 中的每个字段都是 inputSchema 的顶层属性；审批型确认的能力不能声明
// （冻结参数原样进入审批实例，第 10.6.4 节）。
func checkSecretInput(s *contract.CapabilitySpec, doc json.RawMessage, fail func(string, ...any)) {
	if len(s.SecretInput) == 0 {
		return
	}
	if s.Confirm == contract.ConfirmApproval {
		fail("Confirm = approval 的能力不能声明 SecretInput")
	}
	var top struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(doc, &top)
	for _, f := range s.SecretInput {
		if _, ok := top.Properties[f]; !ok || f == IdempotencyKeyArg {
			fail("SecretInput 字段 %q 不是 inputSchema 的顶层属性", f)
		}
	}
}

// checkSecretOutput 要求 SecretOutput 中的每个字段都是 outputSchema 的顶层属性。
func checkSecretOutput(s *contract.CapabilitySpec, doc json.RawMessage, fail func(string, ...any)) {
	if len(s.SecretOutput) == 0 {
		return
	}
	var top struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(doc, &top)
	for _, f := range s.SecretOutput {
		if _, ok := top.Properties[f]; !ok {
			fail("SecretOutput 字段 %q 不是 outputSchema 的顶层属性", f)
		}
	}
}

func validateRaw(sch *jsonschema.Schema, raw json.RawMessage) error {
	if len(raw) == 0 {
		return errors.New("为空")
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return err
	}
	return sch.Validate(v)
}

func compileSchema(name string, raw json.RawMessage) (json.RawMessage, *jsonschema.Schema, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, nil, err
	}
	doc, err := decodeJSON(buf.Bytes())
	if err != nil {
		return nil, nil, err
	}
	schemaCompiles.Add(1)
	comp := jsonfmt.NewCompiler()
	url := "urn:zeokeel:capability:" + name
	if err := comp.AddResource(url, doc); err != nil {
		return nil, nil, err
	}
	sch, err := comp.Compile(url)
	if err != nil {
		return nil, nil, err
	}
	return json.RawMessage(buf.Bytes()), sch, nil
}

func checkIdentity(s *contract.CapabilitySpec, fail func(string, ...any)) {
	if !ValidCapabilityID(s.ID) {
		fail("能力 ID %q 不符合命名规则（小写、点分隔）", s.ID)
	}
	switch s.Scope {
	case contract.ScopePlatform:
		if s.App != "" {
			fail("平台能力的 App 必须为空")
		}
		if !strings.HasPrefix(s.ID, "platform.") {
			fail("平台能力 ID 必须以 platform. 开头")
		}
	case contract.ScopeApp:
		switch {
		case s.App == "":
			fail("应用能力的 App 不能为空")
		case s.App == "platform":
			fail("应用 key 不能为 platform")
		case !strings.HasPrefix(s.ID, s.App+"."):
			fail("应用能力 ID 必须以应用 key 为前缀（%s.）", s.App)
		}
	default:
		fail("Scope %q 无效", s.Scope)
	}
	switch s.Kind {
	case contract.KindQuery, contract.KindMutation, contract.KindJob:
	default:
		fail("Kind %q 无效", s.Kind)
	}
	if s.Title == "" {
		fail("Title 不能为空")
	}
	if s.Description == "" {
		fail("Description 不能为空")
	} else if utf8.RuneCountInString(s.Description) > MaxDescriptionLen {
		fail("Description 不能超过 %d 字符", MaxDescriptionLen)
	}
}

// defaultRisk 返回生成动词的默认风险（规格第 10.1.2 节）；ok=false 表示没有按动词的默认值。
func defaultRisk(v contract.Verb, k contract.Kind) (contract.Risk, bool) {
	switch v {
	case contract.VerbQuery, contract.VerbGet, contract.VerbAggregate, contract.VerbHistory, contract.VerbShares,
		contract.VerbCreate, contract.VerbUpdate, contract.VerbTransition, contract.VerbAssign, contract.VerbAction:
		return contract.RiskLow, true
	case contract.VerbDelete, contract.VerbRestore, contract.VerbShare, contract.VerbUnshare:
		return contract.RiskMedium, true
	case contract.VerbBulkUpdate, contract.VerbBulkTransition, contract.VerbBulkDelete, contract.VerbImport, contract.VerbExport:
		return contract.RiskHigh, true
	}
	if k == contract.KindQuery {
		return contract.RiskLow, true
	}
	return 0, false
}

// generatedAnnotations 返回生成动词的工具注解（规格第 10.1.3 节）；ok=false 表示按 spec 取值。
func generatedAnnotations(v contract.Verb) (contract.Annotations, bool) {
	switch v {
	case contract.VerbQuery, contract.VerbGet, contract.VerbAggregate, contract.VerbHistory, contract.VerbShares, contract.VerbPrint:
		return contract.Annotations{ReadOnly: true, Idempotent: true}, true
	case contract.VerbCreate, contract.VerbExport:
		return contract.Annotations{}, true
	case contract.VerbUpdate, contract.VerbTransition, contract.VerbAssign, contract.VerbShare, contract.VerbUnshare,
		contract.VerbDelete, contract.VerbBulkUpdate, contract.VerbBulkTransition, contract.VerbBulkDelete, contract.VerbImport:
		return contract.Annotations{Destructive: true}, true
	case contract.VerbRestore:
		return contract.Annotations{Idempotent: true}, true
	}
	return contract.Annotations{}, false
}

func isBulkLike(v contract.Verb) bool {
	switch v {
	case contract.VerbBulkUpdate, contract.VerbBulkTransition, contract.VerbBulkDelete, contract.VerbImport, contract.VerbExport:
		return true
	}
	return false
}

func applyDefaults(s *contract.CapabilitySpec, fail func(string, ...any)) {
	// Risk：生成动词只能提高（Application.spec.mcp.defaultRisk），不能低于默认值。
	if def, ok := defaultRisk(s.Verb, s.Kind); ok {
		if s.Risk == 0 {
			s.Risk = def
		} else if s.Verb != contract.VerbAction && s.Verb != contract.VerbOther && s.Risk < def {
			fail("风险等级 %v 低于动词 %s 的默认值 %v", s.Risk, s.Verb, def)
		}
	} else if s.Risk == 0 {
		fail("Risk 必须显式声明")
	}
	// Confirm
	if s.Confirm == "" {
		switch {
		case isBulkLike(s.Verb):
			s.Confirm = contract.ConfirmHuman
		case s.Verb == contract.VerbOther && s.Kind != contract.KindQuery && s.Risk >= contract.RiskHigh:
			s.Confirm = contract.ConfirmHuman
		default:
			s.Confirm = contract.ConfirmNone
		}
	}
	// Reauth：只对 critical 强制。
	if s.Reauth && s.Risk != contract.RiskCritical {
		fail("Reauth 只用于 Risk = critical 的能力")
	}
	s.Reauth = s.Risk == contract.RiskCritical
	// 注解
	if ann, ok := generatedAnnotations(s.Verb); ok {
		s.Annotations = ann
	} else if s.Kind == contract.KindQuery {
		s.Annotations = contract.Annotations{ReadOnly: true, Idempotent: true}
	}
	if s.RateClass == "" {
		switch s.Kind {
		case contract.KindQuery:
			s.RateClass = contract.RateRead
		case contract.KindJob:
			s.RateClass = contract.RateHeavy
		default:
			s.RateClass = contract.RateWrite
		}
	}
	if s.Audit == "" {
		switch {
		case s.Kind != contract.KindQuery:
			s.Audit = contract.AuditMutation
		case s.Scope == contract.ScopeApp:
			s.Audit = contract.AuditReadAsync
		default:
			s.Audit = contract.AuditNone
		}
	}
	if s.Tier == "" {
		s.Tier = contract.TierExtended
	}
	if s.Source == "" {
		s.Source = contract.SourceStatic
	}
	if s.Scopes == nil {
		s.Scopes = DefaultScopes(s.Scope, s.App, s.ID, s.Kind)
	}
}

func checkPolicy(s *contract.CapabilitySpec, fail func(string, ...any)) {
	if s.Risk != 0 && (s.Risk < contract.RiskLow || s.Risk > contract.RiskCritical) {
		fail("Risk %d 无效", s.Risk)
	}
	switch s.Confirm {
	case contract.ConfirmNone, contract.ConfirmHuman:
	case contract.ConfirmApproval:
		if s.Scope != contract.ScopeApp {
			fail("Confirm = approval 只允许用于应用能力")
		}
	default:
		fail("Confirm %q 无效", s.Confirm)
	}
	switch s.RateClass {
	case contract.RateRead, contract.RateWrite, contract.RateHeavy:
	default:
		fail("RateClass %q 无效", s.RateClass)
	}
	switch s.Audit {
	case contract.AuditNone, contract.AuditMutation, contract.AuditReadAsync:
	default:
		fail("Audit %q 无效", s.Audit)
	}
	switch s.Source {
	case contract.SourceStatic, contract.SourceDSL, contract.SourceFederated:
	default:
		fail("Source %q 无效", s.Source)
	}
	switch s.Tier {
	case contract.TierCore, contract.TierExtended:
	case contract.TierHidden:
		if s.Expose.MCP {
			fail("Tier = hidden 的能力必须 Expose.MCP = false")
		}
	default:
		fail("Tier %q 无效", s.Tier)
	}
	if !s.Expose.MCP && !s.Expose.UI {
		fail("能力必须至少暴露给 MCP 或界面之一")
	}
	if (s.Kind == contract.KindMutation || s.Kind == contract.KindJob) && !s.Idempotent {
		fail("mutation 与 job 必须 Idempotent = true")
	}
	if s.Annotations.ReadOnly && s.Kind != contract.KindQuery {
		fail("只有 query 能力可以声明 readOnly 注解")
	}
}

func checkInputDoc(s *contract.CapabilitySpec, doc json.RawMessage, fail func(string, ...any)) {
	if len(doc) > MaxInputSchemaBytes {
		fail("inputSchema 序列化后超过 8 KB（%d 字节）", len(doc))
	}
	var top struct {
		Type       any                        `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(doc, &top); err != nil || top.Type != "object" {
		fail("inputSchema 顶层必须是 type: object")
		return
	}
	if s.Idempotent {
		if _, ok := top.Properties[IdempotencyKeyArg]; !ok {
			fail("Idempotent 能力的 inputSchema 必须声明可选的 idempotency_key")
		}
	}
}
