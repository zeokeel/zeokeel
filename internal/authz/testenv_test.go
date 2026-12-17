package authz

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 测试环境（第 3.9 节）：同一 DSL 的权限以 <sk> = <key>_test 生成 RLS 策略与谓词中的 schema、角色名；能力 ID 前缀仍为应用 key。
func TestCompileTestEnv(t *testing.T) {
	in := crmApp("crm")
	in.Env = contract.EnvTest
	p, err := Compile(CompileInput{App: in, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	if p.AppKey != "crm" || p.Env != contract.EnvTest {
		t.Fatalf("AppKey = %q Env = %q", p.AppKey, p.Env)
	}
	tp, err := p.TablePolicy("customer")
	if err != nil {
		t.Fatal(err)
	}
	if tp.Table != `"app_crm_test"."customer"` || tp.Role != "zeokeel_app_crm_test_rw" {
		t.Fatalf("%+v", tp)
	}
	if !strings.Contains(tp.Using, `"app_crm_test_sys".record_share`) || strings.Contains(tp.Using, `"app_crm_sys"`) {
		t.Fatalf("USING 应引用测试环境的系统表：%s", tp.Using)
	}
}

// 测试环境的 role.* 能力（第 6.20.6 节）：以应用引用 "<key>@test" 绑定，能力 ID 仍以应用 key 为前缀。
func TestRolesSpecsTestEnv(t *testing.T) {
	for _, s := range NewRoles(RolesOptions{}).Specs("crm@test") {
		if !strings.HasPrefix(s.ID, "crm.role.") || s.App != "crm" || strings.Contains(strings.Join(s.Scopes, " "), "@") {
			t.Errorf("%s app=%s scopes=%v", s.ID, s.App, s.Scopes)
		}
	}
}
