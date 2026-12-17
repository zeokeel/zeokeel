package platform

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// 页面路径规范化（ADR-356）：/ 分层、去空段与首尾空白、长度与字符限制；index 为总览页。
func TestNormalizeKBPath(t *testing.T) {
	ok := map[string]string{
		"index":              "index",
		" 产品 / 定价策略 ":        "产品/定价策略",
		"/产品//定价/":           "产品/定价",
		"制度\\报销":             "制度/报销",
		"FAQ/常见问题 2026":      "FAQ/常见问题 2026",
		"  人事 /  入职  / 第一天 ": "人事/入职/第一天",
	}
	for in, want := range ok {
		got, err := normalizeKBPath(in)
		if err != nil || got != want {
			t.Errorf("normalizeKBPath(%q) = %q, %v；期望 %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "  ", "///", strings.Repeat("长", 201), "a/" + strings.Repeat("b", 81), "a/../b", "a/./b", "x\x00y", "a/b/c/d/e/f/g"} {
		if got, err := normalizeKBPath(bad); err == nil {
			t.Errorf("normalizeKBPath(%q) 应失败，得到 %q", bad, got)
		}
	}
}

func TestKBPageTitleDefault(t *testing.T) {
	if got := kbDefaultTitle("产品/定价策略"); got != "定价策略" {
		t.Fatalf("默认标题取最后一段: %q", got)
	}
	if got := kbDefaultTitle(KBIndexPath); got != "总览" {
		t.Fatalf("index 默认标题: %q", got)
	}
}

// 员工助理的知识库段（ADR-358）：只放名称 + 简介 + 顶层目录，按需用工具读取；格式与 Skill / 记忆索引一致（一个小节，每项一行）。
func TestBuildKBAgentPrompt(t *testing.T) {
	id := uuid.MustParse("0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b01")
	kbs := []kbAgentEntry{
		{ID: id, Name: "销售手册", Description: "报价、折扣与合同流程", Pages: 12, Top: []string{"报价", "合同", "折扣政策", "客户分级", "常见问题", "培训", "案例", "竞品", "附录"}},
		{ID: uuid.MustParse("0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b02"), Name: "人事制度", Pages: 0},
	}
	got := buildKBAgentPrompt(kbs)
	for _, want := range []string{
		"\n【可查阅的知识库】",
		"kb_search", "kb_read_page", "kb_list",
		"- 销售手册：报价、折扣与合同流程（12 页；目录：报价、合同、折扣政策、客户分级、常见问题、培训、案例、竞品 等）",
		"- 人事制度：（暂无内容）",
		"[页面标题](链接)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("知识库段缺少 %q：\n%s", want, got)
		}
	}
	if strings.Contains(got, id.String()) {
		t.Errorf("系统提示不放知识库 ID（模型按名称引用）：\n%s", got)
	}
	if buildKBAgentPrompt(nil) != "" {
		t.Fatal("没有授权的知识库时不注入")
	}
}

func TestKBTopSegments(t *testing.T) {
	got := kbTopSegments([]kbPageBrief{{Path: "index", Title: "总览"}, {Path: "报价/标准报价", Title: "标准报价"}, {Path: "报价/折扣"}, {Path: "合同", Title: "合同流程"}, {Path: "合同/模板"}})
	if strings.Join(got, ",") != "报价,合同流程" {
		t.Fatalf("顶层目录: %v", got)
	}
}

func TestKBSnippet(t *testing.T) {
	content := strings.Repeat("前言。", 50) + "出差住宿标准：一线城市每晚 600 元。" + strings.Repeat("其他。", 50)
	got := kbSnippet(content, "住宿标准", 40)
	if !strings.Contains(got, "住宿标准") || len([]rune(got)) > 44 {
		t.Fatalf("摘要片段应包含关键词且不超过长度: %q", got)
	}
	if got := kbSnippet("短文本", "不相干", 40); got != "短文本" {
		t.Fatalf("没有命中时取开头: %q", got)
	}
}

func TestKBPageLink(t *testing.T) {
	id := uuid.MustParse("0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b01")
	if got := kbPageLink(id, "报价/标准 报价"); got != "/assistant/knowledge/"+id.String()+"?page=%E6%8A%A5%E4%BB%B7%2F%E6%A0%87%E5%87%86+%E6%8A%A5%E4%BB%B7" {
		t.Fatalf("页面链接: %s", got)
	}
}

// 编译（整理）系统提示（ADR-356、357）：LLM Wiki 约定、人工内容优先、锁定页、待核实、索引页与链接、来源标注。
func TestKBCompileSystemPrompt(t *testing.T) {
	got := kbCompileSystemPrompt("销售手册", "报价、折扣与合同流程")
	for _, want := range []string{"销售手册", "index", "[[", "待核实", "人工", "锁定", "kb_write_page", "kb_read_source", "sources", "合并"} {
		if !strings.Contains(got, want) {
			t.Errorf("编译系统提示缺少 %q", want)
		}
	}
}

func TestKBCompileToolDefsValidJSON(t *testing.T) {
	for _, d := range kbCompileToolDefs() {
		var v map[string]any
		if err := json.Unmarshal(d.InputSchema, &v); err != nil {
			t.Errorf("%s schema 不是合法 JSON: %v", d.Name, err)
		}
		if !strings.HasPrefix(d.Name, "kb_") {
			t.Errorf("编译工具名应以 kb_ 开头: %s", d.Name)
		}
	}
	for _, d := range kbAgentToolDefs() {
		var v map[string]any
		if err := json.Unmarshal(d.InputSchema, &v); err != nil {
			t.Errorf("%s schema 不是合法 JSON: %v", d.Name, err)
		}
		if !isAgentKBTool(d.Name) {
			t.Errorf("员工侧工具 %s 应被识别", d.Name)
		}
	}
	if isAgentKBTool("kb_write_page") {
		t.Fatal("员工的助理不能写知识库")
	}
}

func TestAgentKBToolTitle(t *testing.T) {
	cases := map[string]string{
		`{"query":"差旅标准"}`: "查阅知识库：差旅标准",
	}
	for in, want := range cases {
		if got := agentKBToolTitle(agentToolCall{Name: AgentToolKBSearch, Input: json.RawMessage(in)}); got != want {
			t.Errorf("标题 %q，期望 %q", got, want)
		}
	}
	if got := agentKBToolTitle(agentToolCall{Name: AgentToolKBReadPage, Input: json.RawMessage(`{"kb":"销售手册","path":"报价/折扣"}`)}); got != "阅读知识库页面：报价/折扣" {
		t.Errorf("阅读标题: %q", got)
	}
	if got := agentKBToolTitle(agentToolCall{Name: AgentToolKBList, Input: json.RawMessage(`{}`)}); got != "查看知识库目录" {
		t.Errorf("目录标题: %q", got)
	}
}

// 抽取结果判定（ADR-355）：PDF 抽不出文字视为扫描件，提示不支持 OCR。
func TestKBExtractOutcome(t *testing.T) {
	if st, msg := kbExtractOutcome("application/pdf", "   \n ", nil); st != kbSourceFailed || !strings.Contains(msg, "扫描") {
		t.Fatalf("扫描件: %s %s", st, msg)
	}
	if st, _ := kbExtractOutcome("text/plain", "内容", nil); st != kbSourcePending {
		t.Fatalf("正常文本应待编译: %s", st)
	}
	if st, msg := kbExtractOutcome("application/zip", "", errKBUnsupported); st != kbSourceFailed || !strings.Contains(msg, "docx") {
		t.Fatalf("不支持的格式: %s %s", st, msg)
	}
}

func TestKBMimeOf(t *testing.T) {
	cases := map[string]string{
		"a.PDF":  "application/pdf",
		"b.docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"c.md":   "text/markdown",
		"d.txt":  "text/plain",
		"e.doc":  "",
		"f":      "",
	}
	for name, want := range cases {
		if got := kbMimeOf(name); got != want {
			t.Errorf("kbMimeOf(%q) = %q，期望 %q", name, got, want)
		}
	}
}
