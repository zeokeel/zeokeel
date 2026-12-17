package physical_test

import (
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 测试环境（第 6.20.1 节）：以应用引用 "<key>@test" 编译时，名称以 <sk> = <key>_test 代入。
func TestCompileTestEnvNames(t *testing.T) {
	// 汇总过滤中的 round 翻译为 app_<sk>_sys.round_half_even（第 8.6 节）
	src := st.Join(st.Application, st.Replace(st.CustomerRollups(), `filter: "child.stage == 'won'"`, `filter: "round(child.amount, 0) > 0.0"`), st.Opportunity)
	m, err := physical.Compile(st.App(t, src), physical.Options{Key: st.Key + "@test", Content: st.Content(t, src), Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	tb := m.Tables[st.CustomerID]
	if got := tb.Policies[0].Roles; len(got) != 1 || got[0] != "zeokeel_app_crm_test_rw" {
		t.Fatalf("RLS 策略角色 = %v", got)
	}
	var defs []string
	for _, f := range m.Functions {
		defs = append(defs, f.Definition)
	}
	all := strings.Join(defs, "\n")
	if !strings.Contains(all, "app_crm_test") || strings.Contains(strings.ReplaceAll(all, "app_crm_test", ""), "app_crm") {
		t.Fatalf("汇总函数应只引用测试环境的 schema：\n%s", all)
	}
}

// 测试策略：别名保留期为 0（改名后旧名立即失效，第 6.20.2 节）。
func TestCompileAliasDaysOverride(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v1 := st.Join(st.Application, st.Customer)
	m1 := compileWith(t, v1, nil, now)
	v2 := st.Replace(v1, "name: customer\n", "name: client\n")
	zero := 0
	m2, err := physical.Compile(st.App(t, v2), physical.Options{Key: st.Key, Content: st.Content(t, v2), Policies: &st.Policies{}, Prev: m1, Now: now, AliasDays: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if as := m2.Tables[st.CustomerID].Aliases; len(as) != 0 {
		t.Fatalf("别名保留期为 0 时不应有别名：%+v", as)
	}
}
