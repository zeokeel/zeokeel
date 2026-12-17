package assistant

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "完整应用"（第 14.4 节）只有一个实现：评测断言 complete_app、每批结果的 incomplete、自动续写与提议的 incomplete
// 都取自 CompleteAppGaps；断言的失败消息逐项等于平台给出的缺项。
func TestCompleteAppAssertionUsesPlatformRule(t *testing.T) {
	base, err := ParseDSL(completeApp)
	require.NoError(t, err)
	run7, err := os.ReadFile("../../test/fixtures/assistant/complete_app/run7_create_crm.yaml")
	require.NoError(t, err)
	crm, err := ParseDSL(string(run7))
	require.NoError(t, err)
	cases := map[string]Resources{"完整": base, "run7 crm": crm}
	for _, drop := range []string{"Form/b_form", "View/a_list", "Role/user", "Navigation/main", "Object/a"} {
		r := Resources{}
		for k, v := range base {
			if k != drop {
				r[k] = v
			}
		}
		cases["缺 "+drop] = r
	}
	for name, r := range cases {
		probs := CompleteAppProblems(r)
		fails := CheckAssertions(r, []Assertion{{Type: "complete_app"}})
		if len(probs) == 0 {
			assert.Empty(t, fails, name)
			continue
		}
		require.Len(t, fails, 1, name)
		assert.True(t, strings.HasSuffix(fails[0], "不是完整应用："+strings.Join(probs, "；")), "%s: %s", name, fails[0])
		gaps := CompleteAppGaps(r)
		require.Len(t, gaps, len(probs), name)
		for i, g := range gaps {
			assert.Equal(t, probs[i], g.Problem, name)
			assert.NotEmpty(t, g.Hint, "%s: %s 没有修正指引", name, g.Problem)
		}
	}
}

// run7 真实模型评测（create_crm）的候选：Navigation 只列出了 customer 的视图。平台判定的缺项与评测断言一致，
// 修正指引给出要修改的 Navigation 与各对象可用的入口。
func TestCompleteAppRun7NavigationGaps(t *testing.T) {
	src, err := os.ReadFile("../../test/fixtures/assistant/complete_app/run7_create_crm.yaml")
	require.NoError(t, err)
	r, err := ParseDSL(string(src))
	require.NoError(t, err)
	assert.Equal(t, []string{"导航未覆盖对象 contact", "导航未覆盖对象 contract", "导航未覆盖对象 followup", "导航未覆盖对象 opportunity"},
		CompleteAppProblems(r))
	g := CompleteAppGaps(r)[0]
	assert.Contains(t, g.Hint, "Navigation/main_nav")
	assert.Contains(t, g.Hint, "{view: contact_table}")
	text := completeAppGuidance(CompleteAppGaps(r))
	assert.Contains(t, text, "导航未覆盖对象 contact：请在 Navigation/main_nav")
	assert.Contains(t, text, "{view: opportunity_table}")
	assert.Contains(t, text, "包含已有菜单项的完整 YAML", "Navigation 只有一个：重新提交时保留已有菜单项")
	assert.Equal(t, 1, strings.Count(text, "包含已有菜单项的完整 YAML"), "共同说明只出现一次")
}

// 缺项的修正指引：各类缺项都给出具体的提交内容。
func TestCompleteAppGapHints(t *testing.T) {
	r := hintResources(t, hintObjectYAML("a", "title"))
	gaps := CompleteAppGaps(r)
	got := map[string]string{}
	for _, g := range gaps {
		got[g.Problem] = g.Hint
	}
	assert.Contains(t, got["对象 a 没有 Form"], "spec.object: a")
	assert.Contains(t, got["对象 a 没有 table 视图"], "type: table")
	assert.Contains(t, got["没有非 admin 角色"], "Role")
	assert.Contains(t, got["没有 Navigation"], "{view: <对象的 table 视图>}")
	// 已有 table 视图的对象：导航入口建议直接用该视图
	r = hintResources(t, hintObjectYAML("a", "title"), viewV, navN, hintObjectYAML("b", "title"),
		"apiVersion: paas.example.com/v1\nkind: View\nmetadata:\n  name: b_grid\nspec: {object: b, type: table}\n")
	for _, g := range CompleteAppGaps(r) {
		if g.Problem == "导航未覆盖对象 b" {
			assert.Contains(t, g.Hint, "{view: b_grid}")
			assert.Contains(t, g.Hint, "Navigation/main")
			return
		}
	}
	t.Fatalf("应报告导航未覆盖对象 b：%v", CompleteAppProblems(r))
}
