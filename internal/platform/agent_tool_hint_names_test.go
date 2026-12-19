package platform

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// agentHintToolRef 匹配提示文本里 "用 / 调用 / 改用 … <工具名>" 形式的工具引用。
var agentHintToolRef = regexp.MustCompile("(?:调用|改用|使用|先用|再用|可用|请用|用)\\s*`?([a-z][a-z0-9]*(?:_[a-z0-9]+)+)")

// 个人助理运行时（agent_*.go、kb_agent.go）字符串里引导模型使用的工具名都必须是实际存在的工具，
// 防止提示与工具集脱节（如曾提示 "用 shell_exec 执行 curl"，而当时只有 bash）。
func TestAgentHintToolNamesExist(t *testing.T) {
	known := func(name string) bool {
		if isAgentMetaTool(name) {
			return true
		}
		switch name {
		case AgentToolMCPDescribe, AgentToolMCPCall, AgentToolSaveFileToRecord:
			return true
		}
		return false
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files {
		base := filepath.Base(f)
		if strings.HasSuffix(base, "_test.go") || !(strings.HasPrefix(base, "agent_") || base == "kb_agent.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, m := range agentHintToolRef.FindAllStringSubmatch(s, -1) {
				checked++
				if !known(m[1]) {
					t.Errorf("%s: 提示文本引用了不存在的工具 %q：%s", fset.Position(lit.Pos()), m[1], s)
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("没有扫描到任何工具引用，检查正则")
	}
}
