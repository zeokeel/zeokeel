// Package contracttest 是能力契约测试的共享工具（规格第 17.1 节）。
//
// 本包位于 internal/contract 子包（archcheck 归入第 6 层 contract），各层测试都可以 import；
// 它把原先复制在 authz、platform、schema、federation、data、files、search 等包测试里的
// JSON Schema 编译、静态不变式检查、示例执行与参数归一化逻辑统一到一处。
// 本包不 import registry 等上层包：需要 registry 能力的调用方（例如 registrytest）通过
// Option 注入编译器和参数归一化函数（WithCompiler / WithNormalize）。
package contracttest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const (
	maxDescriptionLen   = 1024
	maxInputSchemaBytes = 8 * 1024
	idempotencyKeyArg   = "idempotency_key"
)

// capabilityIDRe 与 registry.ValidCapabilityID 的规则一致（规格第 10.2 节：小写、点分隔）。
var capabilityIDRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)

// testPrincipalID 是默认执行示例的测试用户（与 registrytest 原默认值一致）。
var testPrincipalID = uuid.MustParse("01900000-0000-7000-8000-0000000000ff")

// NormalizeFunc 校验并归一化示例输入，返回归一化参数、幂等键与参数哈希（registry 第 ④ 步）。
type NormalizeFunc func(spec contract.CapabilitySpec, raw json.RawMessage) (args json.RawMessage, key, hash string, err error)

type options struct {
	principal     *contract.Principal
	exact         bool
	compiler      func() *jsonschema.Compiler
	normalize     NormalizeFunc
	skipStatic    bool
	skipAuthorize bool
}

// Option 配置 CheckSpecStatic / RunExamples / CheckExamples。
type Option func(*options)

// WithPrincipal 指定执行示例的调用者（默认为界面通道的测试用户）。
func WithPrincipal(p *contract.Principal) Option { return func(o *options) { o.principal = p } }

// WithExactOutput 要求示例给出 Output 时，结果与之 JSON 相等。
func WithExactOutput() Option { return func(o *options) { o.exact = true } }

// WithCompiler 指定 JSON Schema 编译器工厂（例如 jsonfmt.NewCompiler 会注册平台 time 格式）。
// 为 nil 时保持默认编译器。
func WithCompiler(newCompiler func() *jsonschema.Compiler) Option {
	return func(o *options) {
		if newCompiler != nil {
			o.compiler = newCompiler
		}
	}
}

// WithNormalize 注入参数归一化实现（registrytest 用 registry.Capability.NormalizeArgs 注入）。
// 注入后 RunExamples 不再用默认的 inputSchema 校验与归一化。
func WithNormalize(fn NormalizeFunc) Option { return func(o *options) { o.normalize = fn } }

// WithSkipStaticCheck 跳过 CheckSpecStatic（调用方已用 registry.Build 完整校验时使用）。
func WithSkipStaticCheck() Option { return func(o *options) { o.skipStatic = true } }

// WithSkipAuthorize 跳过 Authorize 调用（registrytest 保留原有"只测 handler 契约"语义时使用）。
func WithSkipAuthorize() Option { return func(o *options) { o.skipAuthorize = true } }

func newOptions(opts ...Option) *options {
	o := &options{
		principal: &contract.Principal{UserID: testPrincipalID, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI},
		compiler:  DefaultCompiler,
	}
	for _, f := range opts {
		if f != nil {
			f(o)
		}
	}
	return o
}

// DefaultCompiler 返回默认 JSON Schema 编译器：Draft 2020-12，format 作断言。
// 平台自定义的 time 格式（internal/jsonfmt）由调用方通过 WithCompiler / CompileSchemaWith 注入。
func DefaultCompiler() *jsonschema.Compiler {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	return c
}

// CompileSchema 用默认编译器编译一份 JSON Schema。
func CompileSchema(name string, raw json.RawMessage) (*jsonschema.Schema, error) {
	return CompileSchemaWith(DefaultCompiler, name, raw)
}

// CompileSchemaWith 用指定的编译器工厂编译一份 JSON Schema；newCompiler 为 nil 时使用 DefaultCompiler。
func CompileSchemaWith(newCompiler func() *jsonschema.Compiler, name string, raw json.RawMessage) (*jsonschema.Schema, error) {
	if newCompiler == nil {
		newCompiler = DefaultCompiler
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	comp := newCompiler()
	url := "urn:contracttest:" + name
	if err := comp.AddResource(url, doc); err != nil {
		return nil, err
	}
	return comp.Compile(url)
}

// CompileSchemaT 用默认编译器编译 Schema，失败时 t.Fatal（测试便捷入口）。
func CompileSchemaT(t *testing.T, name string, raw json.RawMessage) *jsonschema.Schema {
	t.Helper()
	sch, err := CompileSchema(name, raw)
	if err != nil {
		t.Fatalf("schema %s 不合法: %v\n%s", name, err, raw)
	}
	return sch
}

// ValidateJSON 按 Schema 校验一段 JSON 文本（与 registry 的解码方式一致：数字为 json.Number）。
func ValidateJSON(sch *jsonschema.Schema, raw []byte) error {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return sch.Validate(v)
}

// ValidateValue 把值序列化为 JSON 后按 Schema 校验。
func ValidateValue(sch *jsonschema.Schema, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return ValidateJSON(sch, b)
}

// JSONEqual 报告两段 JSON 语义上是否相等（忽略键顺序与空白）。
func JSONEqual(a, b []byte) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	ca, _ := json.Marshal(va)
	cb, _ := json.Marshal(vb)
	return bytes.Equal(ca, cb)
}

type schemaTop struct {
	Type       any                        `json:"type"`
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
}

// CheckSpecStatic 检查能力描述的静态不变式（对应 registry.Build 的身份、风险、策略与 Schema 校验，
// 规格第 10 章），并编译 input/output Schema、校验 Examples 的输入与输出；返回全部问题（为空表示通过）。
func CheckSpecStatic(s contract.CapabilitySpec, opts ...Option) []error {
	o := newOptions(opts...)
	var errs []error
	fail := func(format string, a ...any) { errs = append(errs, fmt.Errorf(s.ID+": "+format, a...)) }

	// 身份与命名（registry.checkIdentity，规格第 10.2 节）。
	if !capabilityIDRe.MatchString(s.ID) {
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
	} else if utf8.RuneCountInString(s.Description) > maxDescriptionLen {
		fail("Description 不能超过 %d 字符", maxDescriptionLen)
	}

	// 风险与策略（registry.applyDefaults / checkPolicy）。
	if s.Risk == 0 {
		fail("必须显式声明 Risk")
	} else if s.Risk < contract.RiskLow || s.Risk > contract.RiskCritical {
		fail("Risk %d 无效", s.Risk)
	}
	if (s.Kind == contract.KindMutation || s.Kind == contract.KindJob) && !s.Idempotent {
		fail("mutation 与 job 必须 Idempotent = true")
	}
	if s.Annotations.ReadOnly && s.Kind != contract.KindQuery {
		fail("只有 query 能力可以声明 readOnly 注解")
	}
	switch s.Confirm {
	case "", contract.ConfirmNone, contract.ConfirmHuman:
	case contract.ConfirmApproval:
		if s.Scope != contract.ScopeApp {
			fail("Confirm = approval 只允许用于应用能力")
		}
	default:
		fail("Confirm %q 无效", s.Confirm)
	}
	switch s.RateClass {
	case "", contract.RateRead, contract.RateWrite, contract.RateHeavy:
	default:
		fail("RateClass %q 无效", s.RateClass)
	}
	switch s.Audit {
	case "", contract.AuditNone, contract.AuditMutation, contract.AuditReadAsync:
	default:
		fail("Audit %q 无效", s.Audit)
	}
	switch s.Source {
	case "", contract.SourceStatic, contract.SourceDSL, contract.SourceFederated:
	default:
		fail("Source %q 无效", s.Source)
	}
	switch s.Tier {
	case "", contract.TierCore, contract.TierExtended:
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
	if s.Reauth && s.Risk != contract.RiskCritical {
		fail("Reauth 只用于 Risk = critical 的能力")
	}

	if s.Handler == nil {
		fail("Handler 不能为空")
	}
	if len(s.Examples) == 0 {
		fail("Examples 至少需要一个")
	}
	if len(s.Input) > maxInputSchemaBytes {
		fail("inputSchema 超过 8 KB（%d 字节）", len(s.Input))
	}

	// inputSchema（registry.Build 的 Schema 校验与 checkInputDoc/checkSecretInput）。
	var inSch *jsonschema.Schema
	if len(s.Input) == 0 {
		fail("Input 不能为空")
	} else if sch, err := CompileSchemaWith(o.compiler, s.ID+"/input", s.Input); err != nil {
		fail("Input schema 无效: %v", err)
	} else {
		inSch = sch
		var top schemaTop
		if err := json.Unmarshal(s.Input, &top); err != nil || top.Type != "object" {
			fail("inputSchema 顶层必须是 type: object")
		} else {
			if s.Idempotent {
				if _, ok := top.Properties[idempotencyKeyArg]; !ok {
					fail("Idempotent 能力的 inputSchema 必须声明可选的 idempotency_key")
				} else {
					for _, r := range top.Required {
						if r == idempotencyKeyArg {
							fail("Idempotent 能力的 idempotency_key 必须是可选的")
						}
					}
				}
			}
			if len(s.SecretInput) > 0 {
				if s.Confirm == contract.ConfirmApproval {
					fail("Confirm = approval 的能力不能声明 SecretInput")
				}
				for _, f := range s.SecretInput {
					if _, ok := top.Properties[f]; !ok || f == idempotencyKeyArg {
						fail("SecretInput 字段 %q 不是 inputSchema 的顶层属性", f)
					}
				}
			}
		}
	}

	// outputSchema（registry.Build 的 Schema 校验与 checkSecretOutput）。
	var outSch *jsonschema.Schema
	if len(s.Output) == 0 {
		if !isCatalogInvoke(s.ID) {
			fail("Output 不能为空（只有 catalog_invoke 没有 outputSchema）")
		}
	} else if sch, err := CompileSchemaWith(o.compiler, s.ID+"/output", s.Output); err != nil {
		fail("Output schema 无效: %v", err)
	} else {
		outSch = sch
		if len(s.SecretOutput) > 0 {
			var top schemaTop
			if err := json.Unmarshal(s.Output, &top); err == nil {
				for _, f := range s.SecretOutput {
					if _, ok := top.Properties[f]; !ok {
						fail("SecretOutput 字段 %q 不是 outputSchema 的顶层属性", f)
					}
				}
			}
		}
	}

	// Examples：输入与输出都必须符合各自的 Schema（registry.Build 与各包原 checkSpecStatic 的并集）。
	for i, ex := range s.Examples {
		if inSch != nil {
			if err := validateRaw(inSch, ex.Input); err != nil {
				fail("示例 %d（%s）的输入不符合 inputSchema: %v", i, ex.Title, err)
			}
		}
		if outSch != nil && len(ex.Output) > 0 {
			if err := validateRaw(outSch, ex.Output); err != nil {
				fail("示例 %d（%s）的输出不符合 outputSchema: %v", i, ex.Title, err)
			}
		}
	}
	return errs
}

func isCatalogInvoke(id string) bool { return strings.HasSuffix(id, ".catalog.invoke") }

func validateRaw(sch *jsonschema.Schema, raw json.RawMessage) error {
	if len(raw) == 0 {
		return errors.New("为空")
	}
	return ValidateJSON(sch, raw)
}

// NormalizedCall 模拟 registry 第 ④ 步：去掉 idempotency_key、键排序（encoding/json 对 map 按键排序）、SHA-256。
func NormalizedCall(p *contract.Principal, id string, raw json.RawMessage) *contract.Call {
	v, _ := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	m, _ := v.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	key, _ := m[idempotencyKeyArg].(string)
	delete(m, idempotencyKeyArg)
	args, _ := json.Marshal(m)
	sum := sha256.Sum256(args)
	return &contract.Call{
		CapabilityID: id, Principal: p, Args: args, IdempotencyKey: key,
		ArgsHash: hex.EncodeToString(sum[:]), RequestID: uuid.NewString(),
	}
}

// RunExamples 执行能力的全部示例：静态检查（可由 WithSkipStaticCheck 跳过）、输入符合 inputSchema、
// Authorize（可由 WithSkipAuthorize 跳过）、handler 成功、输出符合 outputSchema。
// 返回发现的问题（为空表示通过），每个示例独立执行，一个示例失败不影响其余示例。
func RunExamples(ctx context.Context, spec contract.CapabilitySpec, opts ...Option) []error {
	o := newOptions(opts...)
	var errs []error
	if !o.skipStatic {
		errs = append(errs, CheckSpecStatic(spec, opts...)...)
	}

	var inSch, outSch *jsonschema.Schema
	compileErr := false
	if len(spec.Input) > 0 {
		if sch, err := CompileSchemaWith(o.compiler, spec.ID+"/input", spec.Input); err != nil {
			errs = append(errs, fmt.Errorf("%s inputSchema: %w", spec.ID, err))
			compileErr = true
		} else {
			inSch = sch
		}
	}
	if len(spec.Output) > 0 {
		if sch, err := CompileSchemaWith(o.compiler, spec.ID+"/output", spec.Output); err != nil {
			errs = append(errs, fmt.Errorf("%s outputSchema: %w", spec.ID, err))
			compileErr = true
		} else {
			outSch = sch
		}
	}
	if spec.Handler == nil {
		return append(errs, fmt.Errorf("%s: Handler 不能为空", spec.ID))
	}
	if compileErr {
		return errs
	}

	for i, ex := range spec.Examples {
		tag := fmt.Sprintf("%s 示例 %d（%s）", spec.ID, i, ex.Title)
		var c *contract.Call
		if o.normalize != nil {
			args, key, hash, err := o.normalize(spec, ex.Input)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: 输入不符合 inputSchema: %w", tag, err))
				continue
			}
			c = &contract.Call{CapabilityID: spec.ID, Principal: o.principal, Args: args, IdempotencyKey: key, ArgsHash: hash, RequestID: uuid.NewString()}
		} else {
			if inSch == nil {
				errs = append(errs, fmt.Errorf("%s: 缺少 inputSchema", tag))
				continue
			}
			if err := validateRaw(inSch, ex.Input); err != nil {
				errs = append(errs, fmt.Errorf("%s: 输入不符合 inputSchema: %w", tag, err))
				continue
			}
			c = NormalizedCall(o.principal, spec.ID, ex.Input)
		}
		if spec.Idempotent && c.IdempotencyKey == "" {
			c.IdempotencyKey = "contract-test:" + c.RequestID
		}
		if spec.Authorize != nil && !o.skipAuthorize {
			if err := spec.Authorize(ctx, o.principal, c.Args); err != nil {
				errs = append(errs, fmt.Errorf("%s: Authorize 拒绝: %w", tag, err))
				continue
			}
		}
		res, err := callHandler(ctx, spec.Handler, c)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: 执行失败: %w", tag, err))
			continue
		}
		if res == nil {
			errs = append(errs, fmt.Errorf("%s: handler 返回空结果", tag))
			continue
		}
		b, err := json.Marshal(res.Value)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: 序列化结果: %w", tag, err))
			continue
		}
		if outSch != nil {
			if err := ValidateJSON(outSch, b); err != nil {
				errs = append(errs, fmt.Errorf("%s: 输出不符合 outputSchema: %w（%s）", tag, err, b))
				continue
			}
		}
		if o.exact && len(ex.Output) > 0 && !JSONEqual(b, ex.Output) {
			errs = append(errs, fmt.Errorf("%s: 输出与示例不一致: got %s want %s", tag, b, ex.Output))
		}
	}
	return errs
}

// callHandler 调用 handler 并把 panic 转成错误，避免一个示例的 panic 终止整个测试进程。
func callHandler(ctx context.Context, h func(context.Context, *contract.Call) (*contract.Result, error), c *contract.Call) (res *contract.Result, err error) {
	defer func() {
		if v := recover(); v != nil {
			res, err = nil, fmt.Errorf("handler panic: %v", v)
		}
	}()
	return h(ctx, c)
}

// CheckExamples 对一个能力执行契约测试，问题以 t.Error 报告。
func CheckExamples(t *testing.T, spec contract.CapabilitySpec, opts ...Option) {
	t.Helper()
	for _, err := range RunExamples(t.Context(), spec, opts...) {
		t.Error(err)
	}
}

// CheckAll 对一组能力执行契约测试，每个能力一个子测试。
func CheckAll(t *testing.T, specs []contract.CapabilitySpec, opts ...Option) {
	t.Helper()
	for _, s := range specs {
		t.Run(s.ID, func(t *testing.T) { CheckExamples(t, s, opts...) })
	}
}
