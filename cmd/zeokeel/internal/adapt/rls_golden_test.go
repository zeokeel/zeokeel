package adapt

import (
	"os"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 物理编译锁定（ADR-240）：引入内置开发者、业务管理员后，生成的 RLS 策略与升级前逐字相同——业务管理员的全部只读
// 经会话变量（zeokeel.role_ids 额外含 rol_admin）表达，不进入策略，既有应用不必重新生成策略。
// testdata/rls_fixture.golden 由引入内置角色之前的实现生成。
func TestRLSGoldenUnchangedByBuiltinRoles(t *testing.T) {
	want, err := os.ReadFile("testdata/rls_fixture.golden")
	if err != nil {
		t.Fatal(err)
	}
	pc := &PolicyCompiler{Engine: newChecker().Engine}
	var b strings.Builder
	for _, obj := range []string{"customer", "opportunity"} {
		got, err := pc.RowPolicyUsing(fixtureKey, fixtureContent(t), obj)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString("=====" + obj + "\n" + got + "\n")
	}
	if b.String() != string(want) {
		t.Fatalf("RLS 策略与升级前不同：\n%s\n---- 期望 ----\n%s", b.String(), want)
	}
	if strings.Contains(b.String(), "rol_biz_admin") || strings.Contains(b.String(), "rol_developer") {
		t.Fatal("策略中不应出现内置开发者 / 业务管理员")
	}
}

// 升级兼容（ADR-228）：已有名为 developer 的业务角色的应用仍可校验（警告）、编译与生成策略；名称解析为 DSL 角色，
// 流转 roles 与 CEL hasRole 中的 developer 指 DSL 角色。
func TestDSLRoleNamedDeveloperStillCompiles(t *testing.T) {
	src := strings.ReplaceAll(fixtureSrc, "name: manager\n", "name: developer\n")
	src = strings.ReplaceAll(src, "[manager]", "[developer]")
	src = strings.ReplaceAll(src, "'manager'", "'developer'")
	r := dsl.ValidateSource([]byte(src), dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: fixtureKey, Features: dsl.FeaturesAll, Expr: newChecker()})
	if !r.OK() {
		t.Fatalf("应能通过：\n%s", r.Diagnostics.Errors().Error())
	}
	warned := false
	for _, d := range r.Diagnostics.Warnings() {
		warned = warned || d.Code == dsl.CodeReservedRoleName
	}
	if !warned {
		t.Fatal("缺少 reserved_role_name 警告")
	}
	p, err := authz.Compile(authz.CompileInput{App: AuthzInput(r.App), Engine: newChecker().Engine})
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := p.RoleIDByName("developer"); id != mgrRole {
		t.Fatalf("developer 应解析为 DSL 角色：%s", id)
	}
	if _, ok := p.Role(authz.DeveloperRoleID); !ok {
		t.Fatal("内置开发者仍按 ID 存在")
	}
	if _, err := p.TablePolicies(); err != nil {
		t.Fatal(err)
	}
}
