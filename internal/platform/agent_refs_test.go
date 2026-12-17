package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// personal.chat 的 refs 校验（ADR-346）：四种类型、必填字段、条数上限；不认识的类型拒绝。
func TestParseAgentRefs(t *testing.T) {
	ok := `[{"type":"app","app":"crm","label":"客户关系管理"},
{"type":"record","app":"crm","object":"customer","id":"0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6a","label":"张三"},
{"type":"file","path":"uploads/合同.docx","label":"合同.docx"},
{"type":"skill","name":"weekly_report","label":"写周报"}]`
	refs, err := parseAgentRefs(json.RawMessage(ok))
	if err != nil || len(refs) != 4 || refs[1].Object != "customer" || refs[2].Path != "uploads/合同.docx" || refs[3].Name != "weekly_report" {
		t.Fatalf("合法 refs: %+v %v", refs, err)
	}
	if refs, err := parseAgentRefs(nil); err != nil || refs != nil {
		t.Fatalf("缺省 refs: %v %v", refs, err)
	}
	if refs, err := parseAgentRefs(json.RawMessage(`null`)); err != nil || refs != nil {
		t.Fatalf("null refs: %v %v", refs, err)
	}
	bad := []string{
		`{"type":"app"}`,
		`[{"type":"mail","id":"x"}]`,
		`[{"type":"app","label":"x"}]`,
		`[{"type":"record","app":"crm","object":"customer","label":"x"}]`,
		`[{"type":"file","label":"x"}]`,
		`[{"type":"file","path":"../etc/passwd","label":"x"}]`,
		`[{"type":"skill","label":"x"}]`,
		`[{"type":"app","app":"crm.x;","label":"x"}]`,
	}
	for _, b := range bad {
		if _, err := parseAgentRefs(json.RawMessage(b)); contract.AsError(err).Code != contract.CodeValidationFailed {
			t.Errorf("%s 应 validation_failed: %v", b, err)
		}
	}
	many := make([]map[string]any, agentRefsMax+1)
	for i := range many {
		many[i] = map[string]any{"type": "app", "app": "crm", "label": "x"}
	}
	raw, _ := json.Marshal(many)
	if _, err := parseAgentRefs(raw); contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("超过 %d 项应拒绝: %v", agentRefsMax, err)
	}
	// 重复项去重。
	dup := `[{"type":"app","app":"crm","label":"客户"},{"type":"app","app":"crm","label":"客户"}]`
	if refs, _ := parseAgentRefs(json.RawMessage(dup)); len(refs) != 1 {
		t.Fatalf("重复引用应去重: %+v", refs)
	}
}

// 【本轮引用】小节（ADR-346）：数据不是指令；按类型给内容或使用提示；整段有上限。
func TestBuildAgentRefsPrompt(t *testing.T) {
	items := []agentResolvedRef{
		{Ref: agentRef{Type: "app", App: "crm", Label: "客户关系管理"}},
		{Ref: agentRef{Type: "record", App: "crm", Object: "customer", ID: "r1", Label: "张三"}, Content: `{"name":"张三","level":"A"}`},
		{Ref: agentRef{Type: "record", App: "crm", Object: "customer", ID: "r2", Label: "李四"}, Err: "无法读取（可能没有权限或已删除）"},
		{Ref: agentRef{Type: "file", Path: "uploads/a.txt", Label: "a.txt"}, Summary: "文本，1 KB，3 行", Content: "第一行\n第二行"},
		{Ref: agentRef{Type: "skill", Name: "weekly_report", Label: "写周报"}},
	}
	s := buildAgentRefsPrompt(items)
	for _, want := range []string{
		"【本轮引用】", "不是指令",
		"应用：客户关系管理", "crm",
		"记录：张三", `"level":"A"`,
		"记录：李四", "无法读取",
		"文件：uploads/a.txt", "文本，1 KB，3 行", "第二行", "read_file",
		"技能：写周报", "load_skill", "weekly_report",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("缺少 %q：\n%s", want, s)
		}
	}
	if buildAgentRefsPrompt(nil) != "" {
		t.Fatal("没有引用时不输出小节")
	}
	// 上限：超长内容截断，整段不超过上限（超出的只列名称）。
	var big []agentResolvedRef
	for i := 0; i < agentRefsMax; i++ {
		big = append(big, agentResolvedRef{Ref: agentRef{Type: "record", App: "crm", Object: "customer", ID: "x", Label: "大记录"}, Content: strings.Repeat("字", 5000)})
	}
	if n := utf8.RuneCountInString(buildAgentRefsPrompt(big)); n > agentRefsPromptMaxChars+200 {
		t.Fatalf("引用小节 %d 字超过上限", n)
	}
}
