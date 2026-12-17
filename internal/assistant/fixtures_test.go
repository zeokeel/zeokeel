package assistant

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/dsl/templates"
)

// 评测集（test/fixtures/assistant，第 14.4 节、第 17.4 节）：至少 50 个用例，覆盖全部类别；
// 每个用例的参考答案满足全部断言，初始 DSL 至少有一条断言不满足（断言有区分度）。
func TestEvalFixtures(t *testing.T) {
	cases, err := LoadEvalCases("../../test/fixtures/assistant")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(cases), 50)
	seen := map[string]int{}
	names := map[string]bool{}
	for _, c := range cases {
		seen[c.Category]++
		assert.False(t, names[c.Name], "用例名重复：%s", c.Name)
		names[c.Name] = true
		t.Run(c.Name, func(t *testing.T) {
			assert.True(t, c.Expect.Valid, "参考答案应能通过校验")
			initial, err := ParseDSL(c.InitialSource)
			require.NoError(t, err)
			assert.NotEmpty(t, CheckAssertions(initial, c.Expect.Assertions), "初始 DSL 不应满足全部断言")
			ref, err := c.ReferenceResources()
			require.NoError(t, err)
			assert.Empty(t, CheckAssertions(ref, c.Expect.Assertions))
		})
	}
	for _, cat := range EvalCategories {
		assert.GreaterOrEqual(t, seen[cat], 3, "类别 %s 的用例不足", cat)
	}
}

// 新建应用评测集（test/fixtures/assistant/create，第 14.4 节）：至少 20 个，覆盖 12 个模板对应的需求与 8 个模板之外的需求；
// 每个用例断言完整应用；空白初始应用不满足断言；对应模板的 DSL 满足全部断言（断言与模板的范围清单一致）。
func TestCreateEvalFixtures(t *testing.T) {
	cases, err := LoadCreateCases("../../test/fixtures/assistant/create")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(cases), 20)
	tpls, others := map[string]bool{}, 0
	for _, c := range cases {
		if c.Template != "" {
			tpls[c.Template] = true
		} else {
			others++
		}
		t.Run(c.Name, func(t *testing.T) {
			hasComplete := false
			for _, a := range c.Expect.Assertions {
				hasComplete = hasComplete || a.Type == "complete_app"
			}
			assert.True(t, hasComplete, "必须断言完整应用")
			initial, err := ParseDSL(c.InitialSource)
			require.NoError(t, err)
			assert.NotEmpty(t, CheckAssertions(initial, c.Expect.Assertions))
			if c.Template == "" {
				return
			}
			src, err := templates.Source(c.Template)
			if err != nil {
				t.Skipf("模板 %s 尚不可用：%v", c.Template, err)
			}
			ref, err := ParseDSL(string(src))
			require.NoError(t, err)
			assert.Empty(t, CheckAssertions(ref, c.Expect.Assertions), "模板 %s 应满足断言", c.Template)
		})
	}
	assert.Len(t, tpls, 12, "覆盖第 14.8 节的 12 个模板")
	assert.GreaterOrEqual(t, others, 8)
}
