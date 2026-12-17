package uimanifest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

// actionPerms 在 perms 之上加动作授权表（"<对象>.<动作>"，应用级为 ".<动作>"）。
type actionPerms struct {
	perms
	actions map[string]bool
}

func (p actionPerms) ActionAllowed(object, name string) bool { return p.actions[object+"."+name] }

// actionFixture：商机上的三个对象级动作（一个无权限）、不可读对象上的动作、一个应用级动作，以及多语言显示名。
func actionFixture(t *testing.T) *dsl.App {
	t.Helper()
	app := schematest.Replace(schematest.Application, "  title: 客户关系管理\n", "  title: 客户关系管理\n  titles: {en-US: CRM}\n")
	opp := schematest.Replace(schematest.Opportunity, "  title: 商机\n", "  title: 商机\n  titles: {en-US: Opportunity}\n")
	opp = schematest.Replace(opp, "title: 预计金额,", "title: 预计金额, x-zeokeel-titles: {en-US: Amount},")
	rest := `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: product, title: 产品}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 产品名称}
---
apiVersion: paas.example.com/v1
kind: Script
metadata: {name: noop, title: 空}
spec: {language: javascript, source: "function main(ctx, input) { return {}; }"}
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: recalc, title: 重新计算, titles: {en-US: Recalculate}, description: 按最新价格重新计算}
spec:
  object: opportunity
  kind: mutation
  input:
    type: object
    required: [reason]
    properties:
      reason: {type: string, title: 原因}
  output:
    type: object
    properties:
      total: {type: number, title: 合计}
  ui: {confirmText: 将覆盖现有金额，确定继续？, bulk: true}
  run: {script: noop}
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: peek, title: 预览}
spec:
  object: opportunity
  kind: query
  risk: high
  run: {script: noop}
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: secret, title: 机密}
spec:
  object: opportunity
  kind: mutation
  run: {script: noop}
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: stock, title: 盘点}
spec:
  object: product
  kind: mutation
  run: {script: noop}
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: sync_all, title: 全部同步}
spec:
  kind: mutation
  confirm: human
  run: {script: noop}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: opps, title: 商机列表, titles: {en-US: Opportunities}}
spec:
  object: opportunity
  type: table
  actions: [recalc]
`
	return schematest.App(t, schematest.Join(app, schematest.Customer, opp, rest))
}

func actionViewer() *uimanifest.Viewer {
	v := salesViewer()
	v.Perms = actionPerms{
		perms:   v.Perms.(perms),
		actions: map[string]bool{"opportunity.recalc": true, "opportunity.peek": true, "product.stock": true, ".sync_all": true},
	}
	return v
}

// TestBuildActions：manifest 下发当前用户有权执行的动作（ADR-050）：对象可读且授予动作名；应用级按 appActions。
func TestBuildActions(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: actionViewer()}})
	out := build(t, svc, actionFixture(t))
	actions, ok := out["actions"].(map[string]any)
	require.True(t, ok, "manifest 应有 actions：%v", out["actions"])
	assert.ElementsMatch(t, []string{"recalc", "peek", "sync_all"}, keys(actions), "无权限的动作、不可读对象上的动作不下发")

	recalc := actions["recalc"].(map[string]any)
	assert.Equal(t, "opportunity", recalc["object"])
	assert.Equal(t, "重新计算", recalc["title"])
	assert.Equal(t, map[string]any{"en-US": "Recalculate"}, recalc["titles"])
	assert.Equal(t, "按最新价格重新计算", recalc["description"])
	assert.Equal(t, "mutation", recalc["kind"])
	assert.Equal(t, "low", recalc["risk"], "risk 默认 low")
	assert.Equal(t, "none", recalc["confirm"], "confirm 默认 none")
	assert.Equal(t, "将覆盖现有金额，确定继续？", recalc["confirmText"])
	assert.Equal(t, true, recalc["bulk"])
	in := recalc["input"].(map[string]any)
	assert.Equal(t, []any{"reason"}, in["required"])
	assert.Contains(t, in["properties"], "reason")
	assert.Contains(t, recalc["output"].(map[string]any)["properties"], "total")

	peek := actions["peek"].(map[string]any)
	assert.Equal(t, "high", peek["risk"])
	assert.Equal(t, false, peek["bulk"])
	assert.NotContains(t, peek, "input")
	assert.NotContains(t, peek, "confirmText")

	sync := actions["sync_all"].(map[string]any)
	assert.NotContains(t, sync, "object", "应用级动作没有 object")
	assert.Equal(t, "human", sync["confirm"])
}

// TestBuildActionsEmpty：没有可执行的动作时 actions 为空对象（不是 null）。
func TestBuildActionsEmpty(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, fixture(t))
	assert.Equal(t, map[string]any{}, out["actions"])
}

// TestBuildTitles：对象、视图、应用带 metadata.titles，字段保留 x-zeokeel-titles（ADR-052）。
func TestBuildTitles(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: actionViewer()}})
	out := build(t, svc, actionFixture(t))
	opp := out["objects"].(map[string]any)["opportunity"].(map[string]any)
	assert.Equal(t, map[string]any{"en-US": "Opportunity"}, opp["titles"])
	amount := opp["schema"].(map[string]any)["properties"].(map[string]any)["amount"].(map[string]any)
	assert.Equal(t, map[string]any{"en-US": "Amount"}, amount["x-zeokeel-titles"])
	assert.NotContains(t, out["objects"].(map[string]any)["customer"], "titles", "没有 titles 时省略")
	view := out["views"].(map[string]any)["opps"].(map[string]any)
	assert.Equal(t, map[string]any{"en-US": "Opportunities"}, view["titles"])
	assert.Equal(t, map[string]any{"en-US": "CRM"}, out["app"].(map[string]any)["titles"])
	assert.Equal(t, "zh-CN", out["app"].(map[string]any)["defaultLocale"], "defaultLocale 缺省 zh-CN")
}
