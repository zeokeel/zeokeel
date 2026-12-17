package main

import (
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
)

var _ platform.AppBranding = appInfo{}

// Branding 实现 platform.AppBranding（platform.app.list / get 的 branding，第 10.13 节）：正式版取已发布版本的快照；
// draft（构建中的应用）取测试环境快照（运行草稿），测试环境未加载时退回正式版。
func (a appInfo) Branding(app string, draft bool) (platform.AppBrandingInfo, bool) {
	var d *dsl.App
	if draft {
		d = a.w.dslApp(store.AppRef(app, contract.EnvTest))
	}
	if d == nil {
		d = a.w.dslApp(app)
	}
	if d == nil || d.Application == nil {
		return platform.AppBrandingInfo{}, false
	}
	return brandingOf(d.Application), true
}

// brandingOf 取 Application 填入默认值后的 branding；icon 取 spec.icon。
func brandingOf(a *dsl.Application) platform.AppBrandingInfo {
	b := a.ResolveBranding()
	return platform.AppBrandingInfo{Title: b.Title, Icon: a.Spec.Icon, Logo: b.Logo, PrimaryColor: b.PrimaryColor}
}
