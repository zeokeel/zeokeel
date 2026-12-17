package main

// 本文件装配 <app>.ui.manifest（第 12.3.1 节）：uimanifest 由 schema 提供，
// 字段权限经 adapt.ManifestPerms（authz），保存的视图经 platform.SavedViews 注入。

import (
	"context"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

// savedViewLister 是 platform.SavedViews 中 manifest 用到的部分。
type savedViewLister interface {
	List(ctx context.Context, p *contract.Principal, app string) ([]platform.SavedViewItem, error)
}

// manifestViews 实现 uimanifest.SavedViews（注入边 schema → platform）。
type manifestViews struct{ list savedViewLister }

func (m manifestViews) List(ctx context.Context, p *contract.Principal, app string) ([]uimanifest.SavedView, error) {
	if m.list == nil {
		return nil, nil
	}
	items, err := m.list.List(ctx, p, app)
	if err != nil {
		return nil, err
	}
	out := make([]uimanifest.SavedView, 0, len(items))
	for _, it := range items {
		out = append(out, uimanifest.SavedView(it))
	}
	return out, nil
}

// appLauncher 是 platform.Service 中 manifest 用到的部分。
type appLauncher interface {
	AppLaunched(ctx context.Context, app string) (bool, error)
}

// manifestAppStatus 实现 uimanifest.AppStatus（注入边 schema → platform）：app.launched（第 12.12.1 节）。
type manifestAppStatus struct{ p appLauncher }

func (m manifestAppStatus) Launched(ctx context.Context, app string) (bool, error) {
	return m.p.AppLaunched(ctx, app)
}

// manifest 返回 ui.manifest 服务（按需创建：依赖在 openSnapshots 与扩展功能装配之后才齐全）。
func (w *wiring) manifest() *uimanifest.Service {
	var views manifestViews
	if w.ext.views != nil {
		views.list = w.ext.views
	}
	return uimanifest.New(uimanifest.Deps{
		Permissions: &adapt.ManifestPerms{Policies: w.policy, Subjects: w.subjects},
		SavedViews:  views,
		AppStatus:   manifestAppStatus{w.platform},
	})
}

// manifestSpecs 返回绑定快照 a（快照号 no）的 <app>.ui.manifest；没有 DSL 产物时为空。
func (w *wiring) manifestSpecs(a *dsl.App, no int64) []contract.CapabilitySpec {
	if a == nil {
		return nil
	}
	return []contract.CapabilitySpec{w.manifest().Spec(a, no)}
}
