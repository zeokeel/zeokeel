package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

func objDoc(name string) string {
	return "apiVersion: paas.example.com/v1\nkind: Object\nmetadata: {name: " + name + "}\nspec: {schema: {type: object, properties: {n: {type: string}}}}\n"
}

func approvalDoc(name, object string) string {
	return "apiVersion: paas.example.com/v1\nkind: Approval\nmetadata: {name: " + name + "}\nspec: {object: " + object + "}\n"
}

func parse(t *testing.T, docs ...string) assistant.Resources {
	t.Helper()
	src := ""
	for i, d := range docs {
		if i > 0 {
			src += "---\n"
		}
		src += d
	}
	r, err := assistant.ParseDSL(src)
	require.NoError(t, err)
	return r
}

var assetAssertions = []assistant.Assertion{
	{Type: "resource", Kind: "Object", Name: "asset"},
	{Type: "resource", Kind: "Object", Name: "asset_assignment"},
	{Type: "approval", Object: "asset_assignment"},
	{Type: "resource", Kind: "Object", Name: "asset_assignment_old", Absent: true},
}

func TestBindSynonyms(t *testing.T) {
	syn := map[string][]string{"asset_assignment": {"assignment", "asset_issue"}}

	// 精确名存在：不替换
	r := parse(t, objDoc("asset"), objDoc("asset_assignment"), objDoc("assignment"), approvalDoc("a", "asset_assignment"))
	as, bound := bindSynonyms(r, assetAssertions, syn)
	assert.Empty(t, bound)
	assert.Equal(t, assetAssertions, as)
	assert.Empty(t, assistant.CheckAssertions(r, as))

	// 精确名不存在、同义名存在：引用该对象的断言（approval）沿用实际名字
	r = parse(t, objDoc("asset"), objDoc("assignment"), approvalDoc("a", "assignment"))
	as, bound = bindSynonyms(r, assetAssertions, syn)
	assert.Equal(t, map[string]string{"asset_assignment": "assignment"}, bound)
	assert.Equal(t, "assignment", as[1].Name)
	assert.Equal(t, "assignment", as[2].Object)
	assert.Equal(t, "asset_assignment_old", as[3].Name, "absent 断言不替换")
	assert.Equal(t, "asset_assignment", assetAssertions[1].Name, "不修改用例本身的断言")
	assert.Empty(t, assistant.CheckAssertions(r, as))

	// 按候选顺序选第一个存在的
	r = parse(t, objDoc("asset"), objDoc("asset_issue"), objDoc("assignment"))
	_, bound = bindSynonyms(r, assetAssertions, syn)
	assert.Equal(t, "assignment", bound["asset_assignment"])

	// 审批挂在别的对象上：同义名绑定后 approval 断言仍失败（不放宽其他断言）
	r = parse(t, objDoc("asset"), objDoc("assignment"), approvalDoc("a", "asset"))
	as, _ = bindSynonyms(r, assetAssertions, syn)
	assert.Len(t, assistant.CheckAssertions(r, as), 1)

	// 都不存在：保留精确名，失败信息不变
	r = parse(t, objDoc("asset"))
	as, bound = bindSynonyms(r, assetAssertions, syn)
	assert.Empty(t, bound)
	assert.Contains(t, assistant.CheckAssertions(r, as)[0], "Object/asset_assignment")

	// 同一个实际对象不能同时充当两个期望对象
	syn2 := map[string][]string{"leave_request": {"leave"}, "leave_note": {"leave"}}
	two := []assistant.Assertion{{Type: "resource", Kind: "Object", Name: "leave_request"}, {Type: "resource", Kind: "Object", Name: "leave_note"}}
	r = parse(t, objDoc("leave"))
	_, bound = bindSynonyms(r, two, syn2)
	assert.Len(t, bound, 1)
	// 精确名已被另一期望对象占用的也不能作同义名
	syn3 := map[string][]string{"payment": {"expense_claim"}}
	three := []assistant.Assertion{{Type: "resource", Kind: "Object", Name: "expense_claim"}, {Type: "resource", Kind: "Object", Name: "payment"}}
	r = parse(t, objDoc("expense_claim"))
	_, bound = bindSynonyms(r, three, syn3)
	assert.Empty(t, bound)
}

func TestEvaluateProposalSynonyms(t *testing.T) {
	c := &assistant.CreateCase{Name: "create_asset"}
	c.Expect.Assertions = []assistant.Assertion{{Type: "resource", Kind: "Object", Name: "leave_request"}, {Type: "complete_app"}}
	p := &assistant.Proposal{Items: completeItems()} // 对象名为 leave
	_, bound, fails := evaluateProposal(baseDSL, p, c, map[string][]string{"leave_request": {"leave"}})
	assert.Empty(t, fails)
	assert.Equal(t, map[string]string{"leave_request": "leave"}, bound)
	_, bound, fails = evaluateProposal(baseDSL, p, c, nil)
	assert.Empty(t, bound)
	assert.Len(t, fails, 1)
}

func TestLoadSynonyms(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "objects.yaml")
	require.NoError(t, os.WriteFile(f, []byte("create_asset:\n  asset_assignment: [assignment, asset_issue]\n"), 0o644))
	s, err := LoadSynonyms(f)
	require.NoError(t, err)
	assert.Equal(t, []string{"assignment", "asset_issue"}, s["create_asset"]["asset_assignment"])
	s, err = LoadSynonyms(filepath.Join(dir, "missing.yaml"))
	require.NoError(t, err, "没有同义名文件时不用同义名")
	assert.Empty(t, s)
	require.NoError(t, os.WriteFile(f, []byte("create_asset: [x]\n"), 0o644))
	_, err = LoadSynonyms(f)
	assert.Error(t, err)
}

// 同义名表（test/fixtures/assistant/create/synonyms/objects.yaml）只能为用例中实际断言的对象补充候选；
// 候选是合法对象名、互不重复，且不与同一用例的其他期望对象重名。
func TestSynonymsFixture(t *testing.T) {
	const dir = "../../test/fixtures/assistant/create"
	cases, err := assistant.LoadCreateCases(dir)
	require.NoError(t, err)
	syn, err := LoadSynonyms(filepath.Join(dir, synonymsFile))
	require.NoError(t, err)
	require.NotEmpty(t, syn)
	ident := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	byName := map[string]*assistant.CreateCase{}
	for _, c := range cases {
		byName[c.Name] = c
	}
	for name, m := range syn {
		c := byName[name]
		require.NotNil(t, c, "同义名表中的用例 %s 不存在", name)
		var expected []string
		for _, a := range c.Expect.Assertions {
			if a.Type == "resource" && a.Kind == "Object" && !a.Absent {
				expected = append(expected, a.Name)
			}
			if a.Object != "" {
				expected = append(expected, a.Object)
			}
		}
		seen := map[string]bool{}
		for canon, alts := range m {
			assert.Contains(t, expected, canon, "%s：%s 不是断言中的对象", name, canon)
			assert.NotEmpty(t, alts)
			for _, a := range alts {
				assert.Regexp(t, ident, a)
				assert.False(t, seen[a], "%s：同义名 %s 重复", name, a)
				seen[a] = true
				assert.False(t, slices.Contains(expected, a), "%s：同义名 %s 与期望对象重名", name, a)
			}
		}
	}
	assert.Contains(t, syn["create_asset"]["asset_assignment"], "assignment", "run5 中的同义命名")
}
