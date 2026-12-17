package registry

import (
	"context"
	"encoding/json"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const (
	testQueryInput   = `{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":200},"name":{"type":"string"},"email":{"type":"string","format":"email"}},"additionalProperties":false}`
	testMutInput     = `{"type":"object","properties":{"name":{"type":"string","minLength":1},"amount":{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"},"idempotency_key":{"type":"string","maxLength":128}},"required":["name"],"additionalProperties":false}`
	testOutput       = `{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"}}}`
	testOutputStrict = `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`
)

func echoHandler(_ context.Context, call *contract.Call) (*contract.Result, error) {
	var m map[string]any
	_ = json.Unmarshal(call.Args, &m)
	out := map[string]any{"id": "r1"}
	if n, ok := m["name"].(string); ok {
		out["name"] = n
	}
	return &contract.Result{Value: out}, nil
}

// querySpec 返回一个合法的应用 query 能力。
func querySpec(app, id string) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopeApp, App: app, Kind: contract.KindQuery, Verb: contract.VerbQuery,
		Title: "查询", Description: "查询记录",
		Input: json.RawMessage(testQueryInput), Output: json.RawMessage(testOutput),
		Examples: []contract.Example{{Title: "示例", Input: json.RawMessage(`{"limit":10}`)}},
		Tier:     contract.TierCore, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: echoHandler,
	}
}

// mutationSpec 返回一个合法的应用 mutation 能力。
func mutationSpec(app, id string, verb contract.Verb) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopeApp, App: app, Kind: contract.KindMutation, Verb: verb,
		Title: "写入", Description: "写入记录",
		Input: json.RawMessage(testMutInput), Output: json.RawMessage(testOutput),
		Examples:   []contract.Example{{Title: "示例", Input: json.RawMessage(`{"name":"甲"}`), Output: json.RawMessage(`{"id":"r1","name":"甲"}`)}},
		Idempotent: true, Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: echoHandler,
	}
}

// platformSpec 返回一个合法的平台能力。
func platformSpec(id string, kind contract.Kind, risk contract.Risk) contract.CapabilitySpec {
	s := contract.CapabilitySpec{
		ID: id, Scope: contract.ScopePlatform, Kind: kind, Title: "平台能力", Description: "平台能力说明",
		Input: json.RawMessage(testQueryInput), Output: json.RawMessage(testOutput),
		Examples: []contract.Example{{Title: "示例", Input: json.RawMessage(`{}`)}},
		Risk:     risk, Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: echoHandler,
	}
	if kind != contract.KindQuery {
		s.Input = json.RawMessage(testMutInput)
		s.Examples = []contract.Example{{Title: "示例", Input: json.RawMessage(`{"name":"x"}`)}}
		s.Idempotent = true
	}
	return s
}
