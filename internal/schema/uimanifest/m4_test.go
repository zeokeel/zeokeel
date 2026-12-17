package uimanifest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

// 打印模板与仪表盘部件按读权限裁剪（ADR-087、ADR-088）。
func m4Fixture(t *testing.T) *dsl.App {
	t.Helper()
	product := `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: product, title: 产品}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 产品名称}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
`
	more := `apiVersion: paas.example.com/v1
kind: View
metadata: {name: board, title: 驾驶舱}
spec:
  object: opportunity
  type: dashboard
  dashboard:
    widgets:
      - {type: metric, title: 商机数, aggregate: {metrics: [{fn: count, as: n}]}}
      - {type: metric, title: 产品数, object: product, aggregate: {metrics: [{fn: count, as: n}]}}
      - type: table
        title: 客户产品比
        sources:
          o: {object: opportunity, aggregate: {groupBy: [customer], metrics: [{fn: count, as: opps}]}}
          p: {object: product, aggregate: {groupBy: [customer], metrics: [{fn: count, as: prods}]}}
        join: customer
        computed: [{as: r, title: 比例, expr: "prods > 0.0 ? opps / prods : 0.0"}]
      - type: table
        title: 各客户商机
        sources:
          o: {object: opportunity, aggregate: {groupBy: [customer], metrics: [{fn: count, as: opps}]}}
        join: customer
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: product_pivot, title: 产品透视}
spec:
  object: product
  type: pivot
  pivot: {rows: [customer], metrics: [{fn: count, as: n}]}
---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: opp_print, title: 商机单}
spec:
  object: opportunity
  paper: {size: A5, orientation: landscape}
  body: "<h1>{{.record.name}}</h1>"
---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: opp_manager, title: 经理版}
spec:
  object: opportunity
  roles: [manager]
  body: "<h1>{{.record.name}}</h1>"
---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: product_label, title: 产品标签}
spec:
  object: product
  mode: list
  body: "{{range .records}}{{.name}}{{end}}"
`
	manager := `apiVersion: paas.example.com/v1
kind: Role
metadata: {name: manager, title: 经理}
spec:
  permissions:
    - {objects: ["*"], actions: [read]}
`
	return schematest.App(t, schematest.Join(schematest.Application, schematest.Customer, schematest.Opportunity, product, manager, more))
}

func TestBuildM4WidgetsTrimmed(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	a := m4Fixture(t)
	out := build(t, svc, a)
	views := out["views"].(map[string]any)
	assert.NotContains(t, views, "product_pivot", "视图对象不可读")
	widgets := views["board"].(map[string]any)["spec"].(map[string]any)["dashboard"].(map[string]any)["widgets"].([]any)
	var titles []string
	for _, w := range widgets {
		titles = append(titles, w.(map[string]any)["title"].(string))
	}
	// 产品不可读：指定 object 为产品的部件与含产品来源的多来源部件都被删去
	assert.Equal(t, []string{"商机数", "各客户商机"}, titles)
	// 不修改共享的 DSL
	require.Len(t, a.Views[0].Spec.Dashboard.Widgets, 4)
}

func TestBuildPrintTemplates(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, m4Fixture(t))
	pts := out["printTemplates"].(map[string]any)
	require.Equal(t, []string{"opp_print"}, keys(pts), "产品不可读；经理版限经理角色")
	p := pts["opp_print"].(map[string]any)
	assert.Equal(t, "商机单", p["title"])
	assert.Equal(t, "opportunity", p["object"])
	assert.Equal(t, "record", p["mode"])
	assert.Equal(t, "A5", p["paper"])
	assert.Equal(t, "landscape", p["orientation"])

	v := salesViewer()
	v.User.Roles = []string{"sales", "manager"}
	v.Perms = perms{readable: map[string]bool{"customer": true, "opportunity": true, "product": true}}
	out = build(t, uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: v}}), m4Fixture(t))
	assert.ElementsMatch(t, []string{"opp_manager", "opp_print", "product_label"}, keys(out["printTemplates"].(map[string]any)))
}
