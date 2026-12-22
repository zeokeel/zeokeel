package adapt

import (
	"sort"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

var _ physical.PolicyCompiler = (*PolicyCompiler)(nil)

func fixtureContent(t *testing.T) []byte {
	t.Helper()
	docs, ds := dsl.Parse([]byte(fixtureSrc))
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	return dsl.Content(docs)
}

func contentOrderApp(t *testing.T) *dsl.App {
	t.Helper()
	docs, _ := dsl.Parse([]byte(fixtureSrc))
	sort.SliceStable(docs, func(i, j int) bool {
		if docs[i].Kind() != docs[j].Kind() {
			return docs[i].Kind() < docs[j].Kind()
		}
		return docs[i].Name() < docs[j].Name()
	})
	parts := make([]string, len(docs))
	for i, d := range docs {
		parts[i] = d.Source
	}
	r := dsl.ValidateSource([]byte(strings.Join(parts, "---\n")), dsl.Options{AppKey: fixtureKey, Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	return r.App
}

func TestPolicyCompilerMatchesAuthz(t *testing.T) {
	eng := newChecker().Engine
	pc := &PolicyCompiler{Engine: eng}
	// 生产中快照的 DSL 按 content 中的资源顺序（kind, name）从 sources 重建（schema.JoinSources），
	// 期望值按同一顺序构造。
	want, err := authz.Compile(authz.CompileInput{App: AuthzInput(contentOrderApp(t)), Engine: eng})
	if err != nil {
		t.Fatal(err)
	}
	content := fixtureContent(t)
	for _, obj := range []string{"customer", "opportunity"} {
		got, err := pc.RowPolicyUsing(fixtureKey, content, obj)
		if err != nil {
			t.Fatal(err)
		}
		tp, err := want.TablePolicy(obj)
		if err != nil {
			t.Fatal(err)
		}
		if got != tp.Using {
			t.Fatalf("%s:\n%s\n期望\n%s", obj, got, tp.Using)
		}
	}
	// opportunity 的策略含 owner 与部门范围（manager）
	got, _ := pc.RowPolicyUsing(fixtureKey, content, "opportunity")
	if !strings.Contains(got, "owner_id") || !strings.Contains(got, "department_closure") {
		t.Fatalf("USING = %s", got)
	}
	// 再次调用（缓存）结果一致
	again, err := pc.RowPolicyUsing(fixtureKey, content, "opportunity")
	if err != nil || again != got {
		t.Fatalf("缓存结果不一致：%v", err)
	}
}

func TestPolicyCompilerErrors(t *testing.T) {
	pc := &PolicyCompiler{Engine: newChecker().Engine}
	if _, err := pc.RowPolicyUsing(fixtureKey, []byte(`not json`), "customer"); err == nil {
		t.Fatal("非法 content 应报错")
	}
	if _, err := pc.RowPolicyUsing(fixtureKey, fixtureContent(t), "nope"); err == nil {
		t.Fatal("不存在的对象应报错")
	}
	if _, err := (&PolicyCompiler{}).RowPolicyUsing(fixtureKey, fixtureContent(t), "customer"); err == nil {
		t.Fatal("未配置 Engine 应报错")
	}
}

// 没有任何 Role 时：只有内置 admin（以及共享、本事务写入的行）。
func TestPolicyCompilerNoRoles(t *testing.T) {
	src := fixtureSrc[:strings.Index(fixtureSrc, "---\napiVersion: zeokeel.com/v1\nkind: Role")]
	docs, ds := dsl.Parse([]byte(src))
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	pc := &PolicyCompiler{Engine: newChecker().Engine}
	got, err := pc.RowPolicyUsing(fixtureKey, dsl.Content(docs), "customer")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "rol_admin") || strings.Contains(got, "owner_id = ") {
		t.Fatalf("USING = %s", got)
	}
}

// 测试环境（第 3.9 节）：应用引用 "<key>@test" 生成引用测试环境系统表的策略。
func TestPolicyCompilerTestEnv(t *testing.T) {
	pc := &PolicyCompiler{Engine: newChecker().Engine}
	content := fixtureContent(t)
	prod, err := pc.RowPolicyUsing(fixtureKey, content, "customer")
	if err != nil {
		t.Fatal(err)
	}
	test, err := pc.RowPolicyUsing(fixtureKey+"@test", content, "customer")
	if err != nil {
		t.Fatal(err)
	}
	sys := `"app_` + fixtureKey + `_sys"`
	tsys := `"app_` + fixtureKey + `_test_sys"`
	if !strings.Contains(prod, sys) || !strings.Contains(test, tsys) || strings.Contains(test, sys) {
		t.Fatalf("正式版：%s\n测试版：%s", prod, test)
	}
	if strings.ReplaceAll(test, tsys, sys) != prod {
		t.Fatal("两环境的策略除 schema 名外应相同")
	}
}

// PolicyCompiler.App：草稿第 8 步直接用已校验的 DSL 编译（按 content 的资源顺序排列），不再从 content 还原，
// 结果与从 content 还原相同（ADR-512）。
func TestPolicyCompilerWithApp(t *testing.T) {
	eng := newChecker().Engine
	content := fixtureContent(t)
	r := dsl.ValidateSource([]byte(fixtureSrc), dsl.Options{AppKey: fixtureKey, Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	from := &PolicyCompiler{Engine: eng}
	with := &PolicyCompiler{Engine: eng, App: r.App}
	for _, obj := range []string{"customer", "opportunity"} {
		a, err := from.RowPolicyUsing(fixtureKey, content, obj)
		if err != nil {
			t.Fatal(err)
		}
		b, err := with.RowPolicyUsing(fixtureKey, content, obj)
		if err != nil {
			t.Fatal(err)
		}
		if a != b {
			t.Fatalf("%s：\n%s\n从 content 还原\n%s", obj, b, a)
		}
	}
}
