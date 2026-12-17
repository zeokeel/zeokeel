package federation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestBuildResultLabelsAndTruncates(t *testing.T) {
	srv := serverRef{Prefix: "jira", Title: "Jira"}
	long := strings.Repeat("字", MaxContentRunes+10)
	res := buildResult(srv, "get_issue", long, nil, 0)
	out := res.Value.(extOutput)
	if !out.Truncated || len([]rune(out.Content)) != MaxContentRunes {
		t.Fatalf("应截断到 %d 字符: truncated=%v len=%d", MaxContentRunes, out.Truncated, len([]rune(out.Content)))
	}
	if out.Source != "jira" || out.Tool != "get_issue" {
		t.Fatalf("来源标注错误: %+v", out)
	}
	if !strings.HasPrefix(res.Text, "【以下内容来自外部服务 \"Jira\"（jira）") {
		t.Fatalf("Text 缺少外部来源标注: %.60s", res.Text)
	}
	if !strings.Contains(res.Text, out.Content) {
		t.Fatal("Text 应包含内容")
	}
}

func TestBuildResultStructuredLimit(t *testing.T) {
	srv := serverRef{Prefix: "x", Title: "X"}
	small := map[string]any{"a": 1}
	out := buildResult(srv, "t", "ok", small, 200).Value.(extOutput)
	if out.StructuredContent == nil || out.Status != 200 {
		t.Fatalf("小的结构化内容应保留: %+v", out)
	}
	big := map[string]any{"a": strings.Repeat("x", maxStructuredBytes)}
	out = buildResult(srv, "t", "ok", big, 0).Value.(extOutput)
	if out.StructuredContent != nil {
		t.Fatal("超过 16 KB 的结构化内容应丢弃")
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), `"status"`) {
		t.Fatal("status 为 0 时不输出")
	}
}

func TestToolErrorIsLabeledValidationFailed(t *testing.T) {
	e := toolError(serverRef{Prefix: "jira", Title: "Jira"}, strings.Repeat("e", 3000))
	if e.Code != contract.CodeValidationFailed {
		t.Fatalf("code = %s", e.Code)
	}
	if !strings.HasPrefix(e.Hint, "【以下内容来自外部服务") {
		t.Fatalf("hint 缺少标注: %.40s", e.Hint)
	}
	if n := len([]rune(e.Hint)); n > maxHintRunes+200 {
		t.Fatalf("hint 过长: %d", n)
	}
}
