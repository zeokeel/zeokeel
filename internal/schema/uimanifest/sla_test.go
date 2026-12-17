package uimanifest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

// 对象的服务时限列表进入 manifest（ADR-091 第 6 条）：详情页据此显示时限区块。
func TestManifestObjectSLA(t *testing.T) {
	app := fixture(t)
	opp := app.Object("opportunity")
	opp.Spec.SLA = []dsl.SLASpec{{Name: "contact", Title: "首次联系", Stop: "true", Target: "duration('4h')"}, {Name: "close", Stop: "true", Target: "duration('8h')"}}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, app)
	o := out["objects"].(map[string]any)["opportunity"].(map[string]any)
	assert.Equal(t, []any{map[string]any{"name": "contact", "title": "首次联系"}, map[string]any{"name": "close", "title": "close"}}, o["sla"])
	_, has := out["objects"].(map[string]any)["customer"].(map[string]any)["sla"]
	assert.False(t, has, "没有服务时限的对象不输出")
}

// 服务时限的写回状态字段在列表与详情中按颜色徽标显示（ADR-091）：manifest 给出写回字段，
// 并为状态字段补上 x-zeokeel-ui.colors（计时中蓝、已暂停灰、按时完成绿、已超时红）。
func TestManifestSLAStateColors(t *testing.T) {
	app := fixture(t)
	opp := app.Object("opportunity")
	opp.Spec.SLA = []dsl.SLASpec{{Name: "close", Stop: "true", Target: "duration('8h')", Fields: &dsl.SLAFields{State: "stage"}}}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, app)
	o := out["objects"].(map[string]any)["opportunity"].(map[string]any)
	assert.Equal(t, []any{map[string]any{"name": "close", "title": "close", "stateField": "stage"}}, o["sla"])
	stage := o["schema"].(map[string]any)["properties"].(map[string]any)["stage"].(map[string]any)
	ui, _ := stage["x-zeokeel-ui"].(map[string]any)
	assert.Equal(t, map[string]any{"running": "blue", "paused": "default", "met": "green", "breached": "red"}, ui["colors"])
	assert.Equal(t, "read", stage["x-zeokeel-access"], "其他键保留")
}
