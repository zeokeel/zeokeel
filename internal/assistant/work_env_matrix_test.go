package assistant

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// 工作环境矩阵的构建助手部分（30 条：15 个模板/业务场景 × 新建/修改），与 internal/platform 的 90 条合计 120 条。
func TestWorkEnvMatrixBuilderPrompt(t *testing.T) {
	raw, err := os.ReadFile("../../test/fixtures/scenarios/work-environments.json")
	if err != nil {
		t.Fatalf("读取场景矩阵: %v", err)
	}
	var m struct {
		Scenarios []workEnvScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("解析场景矩阵: %v", err)
	}
	ran := 0
	for _, s := range m.Scenarios {
		if s.Category != "builder-prompt" {
			continue
		}
		ran++
		t.Run(s.ID+"/"+s.Environment.Template+"/"+s.Environment.Mode, func(t *testing.T) {
			sys := buildSystemPrompt(promptInput{App: "crm", Knowledge: Knowledge{TemplateCatalog: "TEMPLATE_MARKER"},
				NewApp: s.Expected.NewApp, MaxFixRounds: 5, MaxOutputTokens: 16000})
			for _, want := range []string{"## 提交前自检", "args 必须带 row_version", "spec.branding", "100.0", "同时给出 scope 与 schema"} {
				if !strings.Contains(sys, want) {
					t.Fatalf("构建提示缺少 %q", want)
				}
			}
			if s.Expected.NewApp && !strings.Contains(sys, "template_get") {
				t.Fatal("新建应用提示应要求模板相近时调用 template_get")
			}
			ts := NewToolset("crm", nil, ToolsetOptions{AllowTemplates: s.Expected.TemplatesAllowed})
			if ts.Internal(ToolTemplateGet) != s.Expected.TemplatesAllowed {
				t.Fatalf("template_get 内部工具: got %v want %v", ts.Internal(ToolTemplateGet), s.Expected.TemplatesAllowed)
			}
		})
	}
	if ran != 30 {
		t.Fatalf("构建助手矩阵实际执行 %d 条，期望 30", ran)
	}
}

// 与矩阵 JSON 对齐的最小结构（测试只使用构建场景需要的字段）。
type workEnvScenario struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Expected struct {
		TemplatesAllowed bool `json:"templatesAllowed"`
		NewApp           bool `json:"newApp"`
	} `json:"expected"`
	Environment struct {
		Template string `json:"template"`
		Mode     string `json:"mode"`
	} `json:"environment"`
}
