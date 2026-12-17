package botweb

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// 嵌入页的纯逻辑（assets/embed-core.js）用 node 自带的测试运行器测试；没有 node 时跳过（CI 的前端任务装有 node）。
func TestEmbedCoreJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("没有 node，跳过嵌入页脚本测试")
	}
	// 逐个传文件：旧版 node 不接受目录参数
	files, err := filepath.Glob("jstest/*.test.cjs")
	if err != nil || len(files) == 0 {
		t.Fatalf("没有找到嵌入页脚本测试：%v", err)
	}
	out, err := exec.CommandContext(t.Context(), node, append([]string{"--test"}, files...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("嵌入页脚本测试失败：%v\n%s", err, out)
	}
}
