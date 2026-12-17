package federation

import (
	"strings"
	"testing"
)

func TestValidPrefix(t *testing.T) {
	for _, ok := range []string{"gh", "jira2", "abcdefghijklmnop"} {
		if !ValidPrefix(ok) {
			t.Errorf("%q 应合法", ok)
		}
	}
	for _, bad := range []string{"", "a", "1ab", "Ab", "a_b", "abcdefghijklmnopq", "a-b"} {
		if ValidPrefix(bad) {
			t.Errorf("%q 应不合法", bad)
		}
	}
}

func TestToolKeyNormalization(t *testing.T) {
	cases := map[string]string{
		"get_issue":      "get_issue",
		"Get-Issue":      "get_issue",
		"repo.list  all": "repo_list_all",
		"__x__":          "x",
		"9lives":         "t_9lives",
		"查询":             "", // 全部非法字符：由 assignKeys 用哈希兜底
	}
	for in, want := range cases {
		if got := baseKey(in); got != want {
			t.Errorf("baseKey(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestAssignKeysLengthAndCollision(t *testing.T) {
	long := strings.Repeat("very_long_name_", 6)
	keys := assignKeys("jira", []string{"get-issue", "get_issue", long, "查询"})
	seen := map[string]bool{}
	for name, k := range keys {
		tool := ToolName("jira", k)
		if len(tool) > 48 {
			t.Errorf("%s 工具名超长: %s", name, tool)
		}
		if !toolKeyRe.MatchString(k) {
			t.Errorf("%s 工具键不合法: %q", name, k)
		}
		if seen[k] {
			t.Errorf("工具键重复: %s", k)
		}
		seen[k] = true
	}
	// 排在前面的名称保留原键；冲突者带哈希后缀。
	if keys["get-issue"] != "get_issue" {
		t.Errorf("首个名称应保留基础键，得到 %q", keys["get-issue"])
	}
	if !strings.HasPrefix(keys["get_issue"], "get_issue_") {
		t.Errorf("冲突名称应追加哈希，得到 %q", keys["get_issue"])
	}
	// 稳定：同样输入得到同样结果。
	again := assignKeys("jira", []string{"get-issue", "get_issue", long, "查询"})
	for k, v := range keys {
		if again[k] != v {
			t.Errorf("键分配不稳定: %s", k)
		}
	}
}

func TestCapabilityIDAndToolName(t *testing.T) {
	if got := CapabilityID("jira", "get_issue"); got != "platform.ext.jira.get_issue" {
		t.Fatal(got)
	}
	if got := ToolName("jira", "get_issue"); got != "ext_jira_get_issue" {
		t.Fatal(got)
	}
}
