package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// fixtureTemplates 用已有的 crm、oa DSL 加最小 template.yaml 元数据（夹具，不依赖模板库的元数据文件）。
func fixtureTemplates() templateStore {
	metas := map[string]templates.Meta{
		"crm": {Name: "crm", Title: "客户关系管理", Summary: "客户与商机", Description: "CRM 说明", Category: "sales",
			Industries: []string{"general"}, Tags: []string{"销售"}, Icon: "briefcase", Color: "#3358D4", Complexity: "advanced",
			Screenshots: []templates.Screenshot{{File: "list.png", Caption: "客户列表"}}, Samples: true},
		"oa": {Name: "oa", Departments: []string{"行政部", "人事部"}, Title: "行政办公", Summary: "请假、报销、用印", Description: "OA 说明", Category: "admin",
			Icon: "audit", Color: "#2F6FDE", Complexity: "standard"},
	}
	return templateStore{
		names: func() []string { return []string{"crm", "oa", "nometa"} },
		meta: func(n string) (templates.Meta, error) {
			m, ok := metas[n]
			if !ok {
				return templates.Meta{}, templates.ErrNoMeta
			}
			return m, nil
		},
		source:     templates.Source,
		hasSamples: func(n string) bool { return n == "crm" },
	}
}

// countFiles 独立地按模板目录中的文件计数（每个文件一个资源），用于核对平台计算的 scope。
func countFiles(t *testing.T, name, dir string) (n int, contents []string) {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join("..", "..", "dsl", "templates", name, dir))
	if os.IsNotExist(err) {
		return 0, nil
	}
	require.NoError(t, err)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".yaml") {
			b, err := os.ReadFile(filepath.Join("..", "..", "dsl", "templates", name, dir, e.Name()))
			require.NoError(t, err)
			n++
			contents = append(contents, string(b))
		}
	}
	return n, contents
}

func expectedScope(t *testing.T, name string) platform.TemplateScope {
	var s platform.TemplateScope
	s.Objects, _ = countFiles(t, name, "objects")
	s.Roles, _ = countFiles(t, name, "roles")
	s.Approvals, _ = countFiles(t, name, "approvals")
	s.Workflows, _ = countFiles(t, name, "workflows")
	var views []string
	s.Views, views = countFiles(t, name, "views")
	for _, v := range views {
		if strings.Contains(v, "type: dashboard") {
			s.Dashboards++
		}
	}
	return s
}

func TestTemplateCatalogFixture(t *testing.T) {
	cat := newTemplateCatalog(fixtureTemplates(), "corp.example.org")
	items, err := cat.Templates(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 2, "没有 template.yaml 的目录不列出")
	byName := map[string]platform.Template{}
	for _, it := range items {
		byName[it.Name] = it
	}
	crm := byName["crm"]
	assert.Equal(t, "客户关系管理", crm.Title)
	assert.Equal(t, "sales", crm.Category)
	assert.Equal(t, []string{"销售与客户"}, crm.Departments, "未写 departments 时为分类显示名")
	assert.Equal(t, []platform.TemplateScreenshot{{File: "list.png", Caption: "客户列表"}}, crm.Screenshots)
	assert.True(t, crm.HasSamples)
	assert.False(t, byName["oa"].HasSamples)
	assert.Equal(t, []string{"行政部", "人事部"}, byName["oa"].Departments)
	assert.Equal(t, "CRM 说明", crm.Description)
	assert.Contains(t, crm.Sources, "apiVersion: corp.example.org/v1", "sources 改写为部署组名")
	assert.NotContains(t, crm.Sources, "paas.example.com")

	for _, n := range []string{"crm", "oa"} {
		it := byName[n]
		assert.Equal(t, expectedScope(t, n), it.Scope, n)
		d := it.ScopeDetail
		assert.Len(t, d.Objects, it.Scope.Objects)
		assert.Len(t, d.Roles, it.Scope.Roles)
		assert.Len(t, d.Approvals, it.Scope.Approvals)
		assert.Len(t, d.Workflows, it.Scope.Workflows)
		assert.Len(t, d.Views, it.Scope.Views)
		nForms, _ := countFiles(t, n, "forms")
		assert.Len(t, d.Forms, nForms)
		for _, o := range d.Objects {
			assert.NotEmpty(t, o.Title)
			assert.Positive(t, o.Fields, o.Name)
		}
		for _, r := range d.Roles {
			assert.NotEmpty(t, r.Title, r.Name)
		}
		for _, v := range d.Views {
			assert.NotEmpty(t, v.Type, v.Name)
		}
	}
	// oa 的员工角色：summary 取 metadata.description
	var emp platform.TemplateRole
	for _, r := range byName["oa"].ScopeDetail.Roles {
		if r.Name == "employee" {
			emp = r
		}
	}
	assert.Equal(t, "员工", emp.Title)
	assert.Contains(t, emp.Summary, "全体员工")
	// crm 的对象顺序与 DSL 一致（按文件名）
	assert.Equal(t, "contact", byName["crm"].ScopeDetail.Objects[0].Name)
}

// 内置模板库：每个带 template.yaml 的模板，scope 计数与 DSL 一致（第 14.8.1 节：由平台计算，不手写）。
func TestTemplateCatalogBuiltin(t *testing.T) {
	cat := newTemplateCatalog(builtinTemplateStore(), "corp.example.org")
	items, err := cat.Templates(t.Context())
	require.NoError(t, err)
	require.Len(t, items, len(templates.Names()), "每个内置模板都有 template.yaml")
	require.GreaterOrEqual(t, len(items), 12, "模板库 12 个模板（第 14.8 节）")
	for _, it := range items {
		assert.Equal(t, expectedScope(t, it.Name), it.Scope, it.Name)
		assert.Positive(t, it.Scope.Dashboards, "%s 至少一个 dashboard 视图", it.Name)
		assert.NotEmpty(t, it.Title, it.Name)
		assert.NotEmpty(t, it.Departments, it.Name)
	}
	t.Logf("内置模板（带 template.yaml）：%d 个", len(items))
}
