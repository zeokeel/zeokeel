package perf

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestK6ScriptsSmoke 在 node 中用桩替代 k6 运行时与被测服务执行每个 k6 脚本（k6 是外部工具，不进依赖；
// 本机没有 k6 时用它检查脚本的语法、运行时错误、请求格式与阈值标签）。没有 node 时跳过。
func TestK6ScriptsSmoke(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("没有 node")
	}
	for _, s := range []string{"read", "write", "mcp", "concurrent", "snapshot"} {
		t.Run(s, func(t *testing.T) {
			// concurrent 场景按随机比例混合 get/query/create/update：迭代次数太少会偶发某个 cap 标签没有请求
			// （阈值引用的子指标缺失），200 次迭代让 create/update 都必现，冒烟结果稳定。
			cmd := exec.Command(node, "--import", "./register.mjs", "run.mjs", filepath.Join("..", s+".js"), "200")
			cmd.Dir = filepath.Join("k6", "smoke")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			t.Logf("%s", out)
		})
	}
}
