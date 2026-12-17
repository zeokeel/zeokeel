package federation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const idemProp = `"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}`

func objSchema(idem bool, props string, required ...string) string {
	if idem {
		if strings.TrimSpace(props) == "" {
			props = idemProp
		} else {
			props += "," + idemProp
		}
	}
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return `{"type":"object","properties":{` + props + `}` + req + `,"additionalProperties":false}`
}

func outSchema(props string, required ...string) string {
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return `{"type":"object","properties":{` + props + `}` + req + `}`
}

func prop(name, schema string) string { return fmt.Sprintf("%q:%s", name, schema) }

func ex(title, input string) contract.Example {
	return contract.Example{Title: title, Input: json.RawMessage(input)}
}

type handler = func(ctx context.Context, c *contract.Call) (*contract.Result, error)

func querySpec(id, title, desc, in, out string, h handler, exs ...contract.Example) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopePlatform, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: json.RawMessage(objSchema(false, in)), Output: json.RawMessage(out),
		Examples: exs, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true},
		Tier:        contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}

// adminSpec 是平台管理类写能力：high + human（规格第 10.1.2 节、第 10.14.6 节）。
func adminSpec(id, title, desc string, destructive bool, in, out string, required []string, h handler, exs ...contract.Example) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopePlatform, Kind: contract.KindMutation, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: json.RawMessage(objSchema(true, in, required...)), Output: json.RawMessage(out),
		Examples: exs, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman, Idempotent: true,
		Annotations: contract.Annotations{Destructive: destructive},
		Tier:        contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}

// selfSpec 是本人自助类写能力：low / none，scope platform:write（规格第 10.14.6 节）。
func selfSpec(id, title, desc string, in, out string, required []string, h handler, exs ...contract.Example) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopePlatform, Kind: contract.KindMutation, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: json.RawMessage(objSchema(true, in, required...)), Output: json.RawMessage(out),
		Examples: exs, Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Idempotent: true,
		Scopes: []string{"platform:write"}, Annotations: contract.Annotations{Destructive: true},
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}
