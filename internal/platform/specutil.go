package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type handlerFunc func(ctx context.Context, c *contract.Call) (*contract.Result, error)

// idemProp 是 mutation / job 输入中可选的幂等键（第 10.4.3 节）。
const idemProp = `"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}`

// objSchema 生成输入 Schema：顶层 object，禁止未声明的属性。
func objSchema(props string, required ...string) string {
	return objSchemaIdem(false, props, required...)
}

func objSchemaIdem(idem bool, props string, required ...string) string {
	if idem {
		if strings.TrimSpace(props) == "" {
			props = idemProp
		} else {
			props += "," + idemProp
		}
	}
	req := ""
	if len(required) > 0 {
		req = requiredSchema(required)
	}
	return `{"type":"object","properties":{` + props + `}` + req + `,"additionalProperties":false}`
}

// outSchema 生成输出 Schema（不设 additionalProperties: false，第 10.4.4 节）。
func outSchema(props string, required ...string) string {
	req := ""
	if len(required) > 0 {
		req = requiredSchema(required)
	}
	return `{"type":"object","properties":{` + props + `}` + req + `}`
}

// requiredSchema 生成 JSON Schema 的 required 数组片段；字段名由 strconv.Quote 转义，
// 不把易受引号影响的手工拼接当作前置条件（避免 CodeQL 的 unsafe-quoting 告警）。
func requiredSchema(required []string) string {
	var b strings.Builder
	b.WriteString(`,"required":[`)
	for i, name := range required {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Quote(name))
	}
	b.WriteByte(']')
	return b.String()
}

func ex(title, input, output string) contract.Example {
	e := contract.Example{Title: title, Input: json.RawMessage(input)}
	if output != "" {
		e.Output = json.RawMessage(output)
	}
	return e
}

// querySpec 描述平台查询能力（Risk low，按 8.2 需要 platform:read）。
func querySpec(id, title, desc, in, out string, h handlerFunc, exs ...contract.Example) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopePlatform, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: json.RawMessage(objSchema(in)), Output: json.RawMessage(out),
		Examples: exs, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}

// mutationSpec 描述平台写能力。平台管理类默认 high + human（第 10.1.2 节）；destructive 为是否覆盖已有数据（第 10.1.3 节）。
func mutationSpec(id, title, desc string, risk contract.Risk, destructive bool, in, out string, required []string, h handlerFunc,
	exs ...contract.Example) contract.CapabilitySpec {
	confirm := contract.ConfirmNone
	if risk >= contract.RiskHigh {
		confirm = contract.ConfirmHuman
	}
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopePlatform, Kind: contract.KindMutation, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: json.RawMessage(objSchemaIdem(true, in, required...)), Output: json.RawMessage(out),
		Examples: exs, Risk: risk, Confirm: confirm, Reauth: risk == contract.RiskCritical, Idempotent: true,
		Annotations: contract.Annotations{Destructive: destructive},
		Tier:        contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}

// 输入属性片段。
const (
	uuidType    = `{"type":"string","format":"uuid"}`
	dateTime    = `{"type":"string","format":"date-time"}`
	nullDateStr = `{"type":["string","null"],"format":"date-time"}`
)

func prop(name, schema string) string { return fmt.Sprintf("%q:%s", name, schema) }

// validation 构造 validation_failed 错误。
func validation(field, reason, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: reason, Message: msg}}
	return e
}

func notFound(what string) *contract.Error {
	return contract.Errorf(contract.CodeNotFound, "%s不存在", what)
}

func result(v any) *contract.Result { return &contract.Result{Value: v} }

// 字段错误 reason（与第 5 章规则错误码一致，同 registry）。
const (
	reasonInvalid   = "FieldValueInvalid"
	reasonRequired  = "FieldValueRequired"
	reasonDuplicate = "FieldValueDuplicate"
	reasonNotFound  = "FieldValueNotFound"
)
