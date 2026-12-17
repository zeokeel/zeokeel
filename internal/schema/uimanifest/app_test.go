package uimanifest_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

type fakeStatus struct {
	launched bool
	err      error
	app      string
}

func (f *fakeStatus) Launched(_ context.Context, app string) (bool, error) {
	f.app = app
	return f.launched, f.err
}

func brandedApp(t *testing.T) *dsl.App {
	t.Helper()
	app := schematest.Replace(schematest.Application, "  title: 客户关系管理\n", "  title: 客户关系管理\n  description: 管理客户\n") +
		"  icon: briefcase\n  branding:\n    title: 销售管理\n    primaryColor: '#1A7F4B'\n    navLayout: top\n    footer: 信息部\n"
	return schematest.App(t, schematest.Join(app, schematest.Customer))
}

// manifest 的 app 字段：key、标题、说明、图标、填入默认值的 branding、环境、是否已上线（第 10.4.2 节、第 12.12.1 节）。
func TestBuildAppField(t *testing.T) {
	st := &fakeStatus{launched: true}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}, AppStatus: st})
	out := build(t, svc, brandedApp(t))
	assert.Equal(t, map[string]any{
		"key": "crm", "title": "客户关系管理", "description": "管理客户", "icon": "briefcase", "env": "prod", "launched": true, "defaultLocale": "zh-CN",
		"branding": map[string]any{
			"title": "销售管理", "primaryColor": "#1A7F4B", "navLayout": "top", "home": "auto", "density": "comfortable", "footer": "信息部",
		},
	}, out["app"])
	assert.Equal(t, "crm", st.app)
}

// 没有 branding 时填入默认值；未注入 AppStatus 时视为已上线。
func TestBuildAppFieldDefaults(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, fixture(t))
	app := out["app"].(map[string]any)
	assert.Equal(t, true, app["launched"])
	assert.NotContains(t, app, "description")
	assert.NotContains(t, app, "actAs")
	assert.Equal(t, map[string]any{
		"title": "客户关系管理", "primaryColor": dsl.DefaultPrimaryColor, "navLayout": "sidebar", "home": "auto", "density": "comfortable",
	}, app["branding"])
}

// 测试环境：env = test，actAs 取 Principal.ActAs；构建中的应用 launched = false。
func TestBuildAppFieldTestEnv(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}, AppStatus: &fakeStatus{launched: false}})
	p := principal()
	p.Env = contract.EnvTest
	p.ActAs = "sales"
	m, err := svc.Build(context.Background(), brandedApp(t), 3, p)
	require.NoError(t, err)
	assert.Equal(t, "test", m.App.Env)
	assert.Equal(t, "sales", m.App.ActAs)
	assert.False(t, m.App.Launched)
}

func TestBuildAppStatusError(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}, AppStatus: &fakeStatus{err: errors.New("db down")}})
	_, err := svc.Build(context.Background(), fixture(t), 3, principal())
	require.Error(t, err)
}
