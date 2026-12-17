package exec

import "testing"

// 测试环境的迁移任务：app_key 为应用 key、env = test、unique_key 带 "test:" 前缀（第 4.5.7 节）。
func TestJobFields(t *testing.T) {
	app, env, uk := jobFields("crm@test", "mig_1")
	if app != "crm" || env != "test" || uk != "test:migration.run:mig_1" {
		t.Fatalf("测试环境 = %q %q %q", app, env, uk)
	}
	app, env, uk = jobFields("crm", "mig_1")
	if app != "crm" || env != "prod" || uk != "migration.run:mig_1" {
		t.Fatalf("正式版 = %q %q %q", app, env, uk)
	}
}
