package contract

import (
	"strings"
	"testing"
)

// 模型参数（ADR-520）：管理员自定义的请求参数并入请求体；平台控制的字段不能覆盖。

func TestValidateModelParams(t *testing.T) {
	ok := map[string]any{"temperature": 1.0, "top_p": 0.9, "reasoning": map[string]any{"effort": "low"}, "enable_thinking": false}
	for _, p := range []string{"openai_compatible", "openai_responses", "anthropic", ""} {
		if msg := ValidateModelParams(p, ok); msg != "" {
			t.Errorf("%s: %s", p, msg)
		}
		if msg := ValidateModelParams(p, nil); msg != "" {
			t.Errorf("%s nil: %s", p, msg)
		}
	}
	cases := []struct {
		provider string
		params   map[string]any
		want     string
	}{
		{"openai_compatible", map[string]any{"messages": []any{}}, "messages"},
		{"openai_compatible", map[string]any{"max_tokens": 10}, "max_tokens"},
		{"openai_compatible", map[string]any{"max_completion_tokens": 10}, "max_completion_tokens"},
		{"openai_compatible", map[string]any{"stream_options": map[string]any{}}, "stream_options"},
		{"openai_responses", map[string]any{"input": "x"}, "input"},
		{"openai_responses", map[string]any{"instructions": "x"}, "instructions"},
		{"openai_responses", map[string]any{"max_output_tokens": 10}, "max_output_tokens"},
		{"anthropic", map[string]any{"system": "x"}, "system"},
		{"anthropic", map[string]any{"model": "x"}, "model"},
		{"anthropic", map[string]any{"tools": []any{}}, "tools"},
		{"anthropic", map[string]any{"stream": false}, "stream"},
		{"anthropic", map[string]any{"bad key": 1}, "bad key"},
		{"anthropic", map[string]any{"": 1}, "参数名"},
		{"anthropic", map[string]any{strings.Repeat("a", 65): 1}, "参数名"},
		{"anthropic", map[string]any{"x": strings.Repeat("a", MaxModelParamsBytes)}, "过大"},
		// 协议未定（默认模型的设置项单独保存）时按全部协议的保留字段校验
		{"", map[string]any{"input": "x"}, "input"},
		{"", map[string]any{"system": "x"}, "system"},
		{"", map[string]any{"max_completion_tokens": 1}, "max_completion_tokens"},
	}
	for _, c := range cases {
		if msg := ValidateModelParams(c.provider, c.params); !strings.Contains(msg, c.want) {
			t.Errorf("%s %v: %q 不含 %q", c.provider, c.params, msg, c.want)
		}
	}
	many := map[string]any{}
	for i := range MaxModelParams + 1 {
		many[strings.Repeat("k", i+1)] = i
	}
	if msg := ValidateModelParams("anthropic", many); !strings.Contains(msg, "最多") {
		t.Errorf("超量：%q", msg)
	}
	if !IsReservedModelParam("openai_responses", "input") || IsReservedModelParam("anthropic", "input") || !IsReservedModelParam("", "input") {
		t.Error("IsReservedModelParam 结果不对")
	}
	if r := ReservedModelParams("anthropic"); len(r) != 6 || r[0] != "max_tokens" {
		t.Errorf("ReservedModelParams = %v", r)
	}
}
