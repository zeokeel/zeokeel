package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// draftCall 记录升级导入交给生命周期的参数。
type draftCall struct {
	app     string
	src     ImportSource
	replace bool
}

// fakeDraftLifecycle 在 fakeLifecycle 之上实现 ImportDraft（升级导入，ADR-097）。
type fakeDraftLifecycle struct {
	fakeLifecycle
	drafts []draftCall
}

func (f *fakeDraftLifecycle) ImportDraft(_ context.Context, app AppRecord, src ImportSource, _ uuid.UUID, replace bool) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drafts = append(f.drafts, draftCall{app: app.Key, src: src, replace: replace})
	return map[string]any{"draft": map[string]any{"contentHash": "h1", "valid": true, "diagnostics": []any{}},
		"plan": map[string]any{"risk": "low", "text": "新增字段", "executable": true}, "trashDays": 30}, nil
}

// 升级导入：targetApp 把导出包存为已有应用的草稿并返回计划；平台管理员或目标应用的应用管理员可以执行，新建导入仍只限平台管理员。
func TestAppImportUpgrade(t *testing.T) {
	lc := &fakeDraftLifecycle{}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = lc })
	app := e.newAppWithSysTables(t)
	bundle := "apiVersion: zeokeel.io/v1\nkind: Application\n"

	r := e.mustInvoke(t, e.admin, "platform.app.import", map[string]any{"targetApp": app, "content": bundle})
	if r["draft"] == nil || r["plan"] == nil || r["trashDays"] != float64(30) {
		t.Fatalf("升级导入结果 = %v", r)
	}
	if len(lc.drafts) != 1 || lc.drafts[0].app != app || lc.drafts[0].src.Content != bundle || lc.drafts[0].replace {
		t.Fatalf("应交给 ImportDraft: %+v", lc.drafts)
	}
	if len(lc.imports) != 0 {
		t.Fatal("升级导入不新建应用")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.app.import' AND args->>'targetApp' = $1 AND (args->>'contentBytes')::int = $2`, app, len(bundle)); n != 1 {
		t.Fatal("审计应记录 targetApp 与 contentBytes（不含正文）")
	}
	e.mustInvoke(t, e.admin, "platform.app.import", map[string]any{"targetApp": app, "fileId": app + "/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "replaceDraft": true})
	if len(lc.drafts) != 2 || !lc.drafts[1].replace || lc.drafts[1].src.FileID == "" {
		t.Fatalf("replaceDraft 与 fileId: %+v", lc.drafts)
	}

	// 目标应用的应用管理员可以升级；普通用户不可以；应用管理员不能用导入新建应用。
	appAdmin := e.seedUser(t, uniq("impadm"))
	e.bindAppRole(t, app, store.RoleAdminID, "user", appAdmin, false)
	e.mustInvoke(t, principal(appAdmin), "platform.app.import", map[string]any{"targetApp": app, "content": bundle})
	_, err := e.invoke(t, principal(appAdmin), "platform.app.import", map[string]any{"key": appKey(), "name": "x", "content": bundle})
	wantCode(t, err, contract.CodeForbidden)
	other := e.seedUser(t, uniq("impusr"))
	_, err = e.invoke(t, principal(other), "platform.app.import", map[string]any{"targetApp": app, "content": bundle})
	wantCode(t, err, contract.CodeForbidden)
	// 开发者可以升级导入（ADR-227）；业务管理员不可以
	dev := e.seedUser(t, uniq("impdev"))
	e.bindAppRole(t, app, store.RoleDeveloperID, "user", dev, false)
	e.mustInvoke(t, principal(dev), "platform.app.import", map[string]any{"targetApp": app, "content": bundle, "replaceDraft": true})
	biz := e.seedUser(t, uniq("impbiz"))
	e.bindAppRole(t, app, store.RoleBizAdminID, "user", biz, false)
	_, err = e.invoke(t, principal(biz), "platform.app.import", map[string]any{"targetApp": app, "content": bundle})
	wantCode(t, err, contract.CodeForbidden)

	// 参数：targetApp 不能与 key / name 同时给出；目标不存在；新建模式仍要求 key 与 name。
	_, err = e.invoke(t, e.admin, "platform.app.import", map[string]any{"targetApp": app, "key": appKey(), "content": bundle})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.app.import", map[string]any{"targetApp": appKey(), "content": bundle})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, e.admin, "platform.app.import", map[string]any{"name": "x", "content": bundle})
	wantCode(t, err, contract.CodeValidationFailed)
	if len(lc.drafts) != 4 {
		t.Fatalf("校验失败不应调用 ImportDraft: %d", len(lc.drafts))
	}
}

// 生命周期未实现升级导入时返回 unavailable。
func TestAppImportUpgradeUnavailable(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = &fakeLifecycle{} })
	app := e.newAppWithSysTables(t)
	_, err := e.invoke(t, e.admin, "platform.app.import", map[string]any{"targetApp": app, "content": "x"})
	wantCode(t, err, contract.CodeUnavailable)
}
