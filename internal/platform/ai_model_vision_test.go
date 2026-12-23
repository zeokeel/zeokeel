package platform

import "testing"

// 模型 "支持读图" 的推断规则（ADR-430，第 21.15 节）：前端 @zeokeel/api-client aiModels.test.ts 用同一组用例。
func TestInferAIModelVision(t *testing.T) {
	yes := []string{"gpt-4o", "GPT-4o-mini", "gpt-4.1-mini", "gpt-5", "o3", "o4-mini", "openai/o1", "qwen-vl-max",
		"qwen2.5-vl-72b-instruct", "qwen3-vl-plus", "qvq-max", "qwen-omni-turbo", "glm-4v-plus", "glm-4.5v", "gemini-2.5-pro",
		"claude-sonnet-4", "llava-1.6", "pixtral-12b", "internvl2.5", "minicpm-v-2.6", "kimi-vl-a3b", "step-1v-8k",
		"doubao-1.5-vision-pro", "doubao-seed-1.6", "grok-2-vision", "llama-4-maverick", "moonshot-v1-8k-vision-preview"}
	no := []string{"deepseek-chat", "deepseek-reasoner", "qwen-max", "qwen-turbo", "glm-4-plus", "kimi-k2", "moonshot-v1-8k",
		"gpt-3.5-turbo", "yi-large", "baichuan4", "", "pro1"}
	for _, m := range yes {
		for _, p := range []string{"openai_compatible", "openai_responses"} {
			if !InferAIModelVision(p, m) {
				t.Errorf("%s %s 应推断为支持读图", p, m)
			}
		}
	}
	for _, m := range no {
		for _, p := range []string{"openai_compatible", "openai_responses"} {
			if InferAIModelVision(p, m) {
				t.Errorf("%s %q 应推断为不支持读图", p, m)
			}
		}
	}
	if !InferAIModelVision("anthropic", "anything") || !InferAIModelVision("anthropic", "") {
		t.Error("Anthropic 协议一律推断为支持")
	}
	if InferAIModelVision("other", "gpt-4o") {
		t.Error("未知协议不支持")
	}
}

// 生效值：显式开关优先，否则推断。
func TestAIModelConfigVision(t *testing.T) {
	on, off := true, false
	if !(&AIModelConfig{Provider: "openai_compatible", Model: "qwen-max", Vision: &on}).SupportsVision() {
		t.Error("显式开启应生效")
	}
	if (&AIModelConfig{Provider: "anthropic", Model: "x", Vision: &off}).SupportsVision() {
		t.Error("显式关闭应生效")
	}
	if !(&AIModelConfig{Provider: "openai_compatible", Model: "gpt-4o"}).SupportsVision() {
		t.Error("未设置时按推断")
	}
}

// assistant.supports_vision 只接受布尔（ADR-430）。
func TestValidateAssistantVisionSetting(t *testing.T) {
	if h, msg := validateAssistantSetting(SettingAssistantVision, true); !h || msg != "" {
		t.Fatalf("布尔应通过: %v %q", h, msg)
	}
	if h, msg := validateAssistantSetting(SettingAssistantVision, "yes"); !h || msg == "" {
		t.Fatalf("非布尔应拒绝: %v %q", h, msg)
	}
}
