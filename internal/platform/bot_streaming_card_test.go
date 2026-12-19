package platform

import "testing"

// 飞书流式卡片、钉钉 AI 卡片（第 23 章 §6.3，ADR-477）：渠道说明标出流式，钉钉可配置 AI 卡片模板。
func TestBotChannelKindsStreamingCards(t *testing.T) {
	kinds := map[string]botChannelKind{}
	for _, k := range botChannelKinds() {
		kinds[k.Kind] = k
	}
	if !kinds["feishu"].Streaming {
		t.Error("飞书应支持流式（CardKit 流式卡片）")
	}
	found := false
	for _, f := range kinds["dingtalk"].Fields {
		if f.Key == "aiCardTemplateId" && !f.Required && !f.Secret {
			found = true
		}
	}
	if !found {
		t.Errorf("钉钉应有可选配置 aiCardTemplateId：%+v", kinds["dingtalk"].Fields)
	}
}
