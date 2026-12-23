package platform

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// assistant.* 的取值校验（第 14.2 节）：与控制台 "AI 模型" 页的前端校验一致。
func TestValidateAssistantSettings(t *testing.T) {
	ok := map[string][]string{
		"assistant.provider":           {`"openai_compatible"`, `"openai_responses"`, `"anthropic"`},
		"assistant.model_params":       {`{}`, `{"temperature":0.7,"reasoning":{"effort":"low"},"enable_thinking":false}`},
		"assistant.base_url":           {`"https://llm.example.com/v1"`, `"http://10.0.0.8:8000/v1"`},
		"assistant.model":              {`"qwen-max"`},
		"assistant.max_tokens_per_day": {`0`, `2000000`},
		"assistant.max_fix_rounds":     {`0`, `3`, `5`},
		"assistant.max_output_tokens":  {`1024`, `16000`, `131072`},
	}
	bad := map[string][]string{
		"assistant.provider":           {`"openai"`, `""`, `1`},
		"assistant.model_params":       {`[]`, `"x"`, `null`, `{"messages":[]}`, `{"input":"x"}`, `{"bad key":1}`},
		"assistant.base_url":           {`"ftp://x"`, `"llm.example.com"`, `""`, `"https://"`},
		"assistant.model":              {`""`, `"   "`, `3`},
		"assistant.max_tokens_per_day": {`-1`, `1.5`, `"100"`},
		"assistant.max_fix_rounds":     {`-1`, `6`, `2.5`, `"3"`},
		"assistant.max_output_tokens":  {`1023`, `131073`, `0`, `16000.5`, `"16000"`},
	}
	for k, vs := range ok {
		for _, v := range vs {
			if err := validateSetting(k, json.RawMessage(v)); err != nil {
				t.Errorf("%s = %s 应通过：%v", k, v, err)
			}
		}
	}
	for k, vs := range bad {
		for _, v := range vs {
			if err := validateSetting(k, json.RawMessage(v)); err == nil {
				t.Errorf("%s = %s 应被拒绝", k, v)
			}
		}
	}
}

// settings.update 的批量形式把 secrets 声明为一次性密钥输入：确认记录中加密保存、确认页与审计显示 ***（第 10.1.1 节）。
func TestSettingsUpdateDeclaresSecretsInput(t *testing.T) {
	s, _ := New(Deps{DB: noDB{}})
	sp, ok := s.Spec("platform.settings.update")
	if !ok || !slices.Equal(sp.SecretInput, []string{"secrets"}) {
		t.Fatalf("SecretInput = %v", sp.SecretInput)
	}
}

func TestAssistantTestSpec(t *testing.T) {
	s, _ := New(Deps{DB: noDB{}})
	sp, ok := s.Spec("platform.assistant.test")
	if !ok {
		t.Fatal("缺少 platform.assistant.test")
	}
	if sp.Kind != contract.KindQuery || sp.Risk != contract.RiskLow || sp.Expose.MCP || !sp.Expose.UI || sp.Tier != contract.TierHidden {
		t.Fatalf("spec: kind=%v risk=%v expose=%+v tier=%v", sp.Kind, sp.Risk, sp.Expose, sp.Tier)
	}
	if !slices.Equal(sp.SecretInput, []string{"apiKey"}) {
		t.Fatalf("SecretInput = %v", sp.SecretInput)
	}
	if RequirementFor("platform.assistant.test") != RequirePlatformAdmin {
		t.Fatal("只有 platform_admin 可以测试连接")
	}
}

func adminPrincipal() *contract.Principal { return principal(uuid.Must(uuid.NewV7())) }

func callAssistantTest(t *testing.T, s *Service, args string) (map[string]any, error) {
	t.Helper()
	sp, _ := s.Spec("platform.assistant.test")
	res, err := sp.Handler(t.Context(), &contract.Call{CapabilityID: sp.ID, Principal: adminPrincipal(), Args: json.RawMessage(args)})
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Value)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestAssistantTestHandler(t *testing.T) {
	var got AssistantProbe
	s, _ := New(Deps{DB: noDB{}, AssistantTest: func(_ context.Context, p AssistantProbe) (AssistantProbeResult, error) {
		got = p
		if p.Model == "bad" {
			return AssistantProbeResult{}, contract.Errorf(contract.CodeUnavailable, "模型服务返回 HTTP 401：invalid key")
		}
		return AssistantProbeResult{Model: p.Model, Reply: "pong", LatencyMs: 12, StreamTimeoutMs: 600000}, nil
	}})
	out, err := callAssistantTest(t, s, `{"provider":"openai_compatible","baseUrl":"http://127.0.0.1:9/v1","apiKey":"sk-x","model":"m1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || out["model"] != "m1" || out["reply"] != "pong" || out["latencyMs"] != float64(12) {
		t.Fatalf("成功输出: %v", out)
	}
	// 当前生效的流式总超时上限（security.outbound_max_stream_timeout，ADR-030），界面据此提示生成完整应用是否可能超时
	if out["streamTimeoutMs"] != float64(600000) {
		t.Fatalf("应输出 streamTimeoutMs: %v", out)
	}
	if !reflect.DeepEqual(got, AssistantProbe{Provider: "openai_compatible", BaseURL: "http://127.0.0.1:9/v1", APIKey: "sk-x", Model: "m1"}) {
		t.Fatalf("传给探测的参数: %+v", got)
	}
	// 模型参数（ADR-520）：给出时传给探测；保留字段按协议拒绝
	if _, err := callAssistantTest(t, s, `{"provider":"openai_responses","params":{"temperature":0.5}}`); err != nil {
		t.Fatal(err)
	}
	if !got.ParamsGiven || !reflect.DeepEqual(got.Params, map[string]any{"temperature": 0.5}) {
		t.Fatalf("模型参数应传给探测: %+v", got)
	}
	if _, err := callAssistantTest(t, s, `{"provider":"openai_responses","params":{"input":"x"}}`); err == nil {
		t.Fatal("保留字段应拒绝")
	}
	// 模型服务的错误不作为能力错误：输出 ok = false 与原因，界面直接展示
	out, err = callAssistantTest(t, s, `{"model":"bad"}`)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := out["error"].(map[string]any)
	if out["ok"] != false || e["code"] != "unavailable" || e["message"] == "" {
		t.Fatalf("失败输出: %v", out)
	}
	// 未注入探测时不可用
	s2, _ := New(Deps{DB: noDB{}})
	if _, err := callAssistantTest(t, s2, `{}`); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("未注入: %v", err)
	}
}

// 确认前校验（registry.Prechecks）：settings.update 的单项与批量形式在创建确认之前按同样规则校验。
func TestSettingsUpdatePrecheck(t *testing.T) {
	s, _ := New(Deps{DB: noDB{}})
	if s.Precheck("platform.settings.get") != nil {
		t.Fatal("其他能力没有确认前校验")
	}
	pc := s.Precheck("platform.settings.update")
	if pc == nil {
		t.Fatal("settings.update 应声明确认前校验")
	}
	run := func(args string) error {
		return pc(t.Context(), &contract.Call{CapabilityID: "platform.settings.update", Principal: adminPrincipal(), Args: json.RawMessage(args)})
	}
	bad := []string{
		`{"key":"assistant.max_fix_rounds","value":9}`,
		`{"key":"assistant.provider","value":"openai"}`,
		`{"key":"deployment_id","value":"x"}`,
		`{"key":"ui.preferences.x","value":1}`,
		`{"key":"assistant.api_key","value":""}`,
		`{"values":{"assistant.model":"m","assistant.max_fix_rounds":9}}`,
		`{"values":{"assistant.api_key":"sk"}}`,
		`{"secrets":{"assistant.model":"x"}}`,
		`{"key":"site.name","value":"x","values":{"a":1}}`,
		`{}`,
	}
	for _, b := range bad {
		err := run(b)
		if err == nil {
			t.Errorf("应拒绝：%s", b)
			continue
		}
		if c := contract.AsError(err).Code; c != contract.CodeValidationFailed {
			t.Errorf("%s：%v", b, err)
		}
	}
	e := contract.AsError(run(`{"values":{"assistant.max_fix_rounds":9}}`))
	if len(e.FieldErrors) != 1 || e.FieldErrors[0].Field != "values.assistant.max_fix_rounds" {
		t.Fatalf("fieldErrors: %+v", e.FieldErrors)
	}
	for _, g := range []string{
		`{"key":"site.name","value":"x"}`,
		`{"key":"assistant.api_key","value":"sk-1"}`,
		`{"values":{"assistant.model":"m","assistant.max_fix_rounds":2},"secrets":{"assistant.api_key":"sk"}}`,
	} {
		if err := run(g); err != nil {
			t.Errorf("应通过：%s：%v", g, err)
		}
	}
}
