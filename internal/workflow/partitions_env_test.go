package workflow

import (
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 测试环境的审计分区保留 30 天，与 audit.retention_days 无关（第 6.20.4 节）。
func TestAppPartitionSpecsTestEnv(t *testing.T) {
	year := 365 * 24 * time.Hour
	prod, _ := store.AppNamesForEnv("crm", contract.EnvProd)
	test, _ := store.AppNamesForEnv("crm", contract.EnvTest)
	if s := appPartitionSpecs(prod, year); s[0].keep != year || s[0].schema != "app_crm_sys" {
		t.Fatalf("%+v", s)
	}
	s := appPartitionSpecs(test, year)
	if s[0].keep != 30*24*time.Hour || s[0].schema != "app_crm_test_sys" || s[0].owner != "zeokeel_app_crm_test_owner" || s[1].keep != 0 {
		t.Fatalf("%+v", s)
	}
}
