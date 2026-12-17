package main

import (
	"cmp"
	"context"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// 统一待办与全局搜索的装配（ADR-092、094）：workflow.TodoWriter 与 search.AppDirectory 由 platform 实现。

// todoStore 是 platform.Service 中待办索引的部分。
type todoStore interface {
	UpsertApprovalTodos(ctx context.Context, app string, env contract.Env, items []platform.ApprovalTodo) error
	OpenApprovalTodos(ctx context.Context, app string, env contract.Env) (map[string][]uuid.UUID, error)
}

// todoWriter 把 workflow.TodoWriter 适配到 platform（规格 3.3 workflow → platform）。
type todoWriter struct{ p todoStore }

func (t todoWriter) UpsertApprovalTodos(ctx context.Context, app string, env contract.Env, items []workflow.ApprovalTodo) error {
	out := make([]platform.ApprovalTodo, len(items))
	for i, it := range items {
		out[i] = platform.ApprovalTodo{Source: it.Source, RefID: it.RefID, UserID: it.UserID, Title: it.Title, Summary: it.Summary,
			Link: it.Link, Status: it.Status, DueAt: it.DueAt, DelegatedFrom: it.DelegatedFrom, CreatedAt: it.CreatedAt}
	}
	return t.p.UpsertApprovalTodos(ctx, app, env, out)
}

func (t todoWriter) OpenApprovalTodos(ctx context.Context, app string, env contract.Env) (map[string][]uuid.UUID, error) {
	return t.p.OpenApprovalTodos(ctx, app, env)
}

// searchAppDirectory 实现 search.AppDirectory（规格 3.3 search → platform）：用户在正式版中有角色的已上线应用中，
// 当前快照里有可检索对象的那些；应用名取应用名称（platform.app.name，与工作台一致，ADR-103），对象名取 metadata.title。
type searchAppDirectory struct {
	prodApps func(ctx context.Context, user uuid.UUID) ([]platform.LaunchedApp, error)
	dslApp   func(app string) *dsl.App
}

func (d searchAppDirectory) SearchableApps(ctx context.Context, p *contract.Principal) ([]search.AppRef, error) {
	apps, err := d.prodApps(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	var out []search.AppRef
	for _, a := range apps {
		da := d.dslApp(a.Key)
		if da == nil || !hasSearch(da) {
			continue
		}
		title := cmp.Or(a.Name, a.Key)
		objs := map[string]string{}
		for _, o := range da.Objects {
			objs[o.Metadata.Name] = cmp.Or(o.Metadata.Title, o.Metadata.Name)
		}
		out = append(out, search.AppRef{Key: a.Key, Title: title, Objects: objs})
	}
	return out, nil
}

// globalSearchSpecs 返回 platform.search；全文检索未启用时为空。
func (w *wiring) globalSearchSpecs() []contract.CapabilitySpec {
	if w.search == nil || w.platform == nil {
		return nil
	}
	return w.search.PlatformSpecs(searchAppDirectory{prodApps: w.platform.ProdAppsOf, dslApp: w.dslApp})
}
