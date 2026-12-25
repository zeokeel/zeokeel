package store

import (
	"strings"
	"testing"
)

// PG 参数提示（ADR-538）：只给出与本项目负载相关的几项建议。
func TestPGTuningAdvice(t *testing.T) {
	good := map[string]string{
		"jit": "off", "random_page_cost": "1.1", "shared_preload_libraries": "pg_stat_statements",
		"huge_pages_status": "on", "shared_buffers_bytes": "17179869184",
	}
	if a := pgTuningAdvice(good); len(a) != 0 {
		t.Fatalf("推荐配置不应有提示：%v", a)
	}
	bad := map[string]string{
		"jit": "on", "random_page_cost": "4", "shared_preload_libraries": "auto_explain",
		"huge_pages_status": "off", "shared_buffers_bytes": "8589934592",
	}
	a := pgTuningAdvice(bad)
	want := []string{"jit", "random_page_cost", "pg_stat_statements", "huge_pages"}
	if len(a) != len(want) {
		t.Fatalf("提示：%v", a)
	}
	for i, w := range want {
		if !strings.Contains(a[i], w) {
			t.Errorf("第 %d 条提示应涉及 %s：%s", i, w, a[i])
		}
	}
	// shared_buffers 小于 8 GB 时不建议大页；缺少的参数（旧版本）不报
	small := map[string]string{"jit": "off", "random_page_cost": "1.1", "shared_preload_libraries": "pg_stat_statements,auto_explain",
		"huge_pages_status": "off", "shared_buffers_bytes": "2147483648"}
	if a := pgTuningAdvice(small); len(a) != 0 {
		t.Fatalf("小内存不建议大页：%v", a)
	}
	if a := pgTuningAdvice(map[string]string{}); len(a) != 0 {
		t.Fatalf("没有参数时不报：%v", a)
	}
}
