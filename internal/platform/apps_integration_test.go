package platform

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeLifecycle 在同一事务中写入 platform.job，证明任务入队与 platform.app 变更同事务。
type fakeLifecycle struct {
	mu      sync.Mutex
	calls   []string
	imports []ImportSource
}

func (f *fakeLifecycle) enqueue(ctx context.Context, tx pgx.Tx, kind string, app AppRecord, by uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	f.calls = append(f.calls, kind+":"+app.Key)
	f.mu.Unlock()
	id := uuid.Must(uuid.NewV7())
	_, err := tx.Exec(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, unique_key, created_by, created_at)
VALUES ($1, 'maintenance', $2, $3, '{}', now(), 'queued', $4, $5, now())`, id, kind, app.Key, kind+":"+app.ID.String(), by)
	return id, err
}

func (f *fakeLifecycle) EnqueueProvision(ctx context.Context, tx pgx.Tx, app AppRecord, _ ProvisionRequest, by uuid.UUID) (uuid.UUID, error) {
	return f.enqueue(ctx, tx, "app.provision", app, by)
}

func (f *fakeLifecycle) EnqueueDelete(ctx context.Context, tx pgx.Tx, app AppRecord, exportBackup bool, by uuid.UUID) (uuid.UUID, error) {
	return f.enqueue(ctx, tx, "app.delete", app, by)
}

func (f *fakeLifecycle) EnqueueExport(ctx context.Context, tx pgx.Tx, app AppRecord, by uuid.UUID) (uuid.UUID, error) {
	return f.enqueue(ctx, tx, "app.export", app, by)
}

func (f *fakeLifecycle) EnqueueImport(ctx context.Context, tx pgx.Tx, app AppRecord, src ImportSource, by uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	f.imports = append(f.imports, src)
	f.mu.Unlock()
	return f.enqueue(ctx, tx, "app.import", app, by)
}

func appKey() string { return uniq("app") }

func TestAppCreateAndLifecycle(t *testing.T) {
	lc := &fakeLifecycle{}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = lc })
	key := appKey()
	res := e.mustInvoke(t, e.admin, "platform.app.create", map[string]any{"key": key, "name": "客户管理", "template": "crm"})
	if res["status"] != "provisioning" || res["jobId"] == nil {
		t.Fatalf("create: %v", res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE kind = 'app.provision' AND app_key = $1`, key); n != 1 {
		t.Fatal("应在同一事务入队 app.provision")
	}
	// 重复 key、保留名
	_, err := e.invoke(t, e.admin, "platform.app.create", map[string]any{"key": key, "name": "x"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.app.create", map[string]any{"key": "admin", "name": "x"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.app.create", map[string]any{"key": "Bad-Key", "name": "x"})
	wantCode(t, err, contract.CodeInvalidInput)

	// provisioning 状态不能停用
	_, err = e.invoke(t, e.admin, "platform.app.disable", map[string]any{"key": key})
	wantCode(t, err, contract.CodeValidationFailed)
	e.exec(t, `UPDATE platform.app SET status = 'active' WHERE key = $1`, key)
	if r := e.mustInvoke(t, e.admin, "platform.app.disable", map[string]any{"key": key}); r["status"] != "disabled" {
		t.Fatalf("disable: %v", r)
	}
	if r := e.mustInvoke(t, e.admin, "platform.app.enable", map[string]any{"key": key}); r["status"] != "active" {
		t.Fatalf("enable: %v", r)
	}
	if r := e.mustInvoke(t, e.admin, "platform.app.export", map[string]any{"key": key}); r["status"] != "queued" || r["jobId"] == nil {
		t.Fatalf("export: %v", r)
	}
	if r := e.mustInvoke(t, e.admin, "platform.app.delete", map[string]any{"key": key, "exportBackup": true}); r["status"] != "deleting" {
		t.Fatalf("delete: %v", r)
	}
	_, err = e.invoke(t, e.admin, "platform.app.enable", map[string]any{"key": key})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.app.delete", map[string]any{"key": appKey()})
	wantCode(t, err, contract.CodeNotFound)

	imp := appKey()
	if r := e.mustInvoke(t, e.admin, "platform.app.import", map[string]any{"key": imp, "name": "导入的应用", "fileId": "file-1"}); r["status"] != "queued" {
		t.Fatalf("import: %v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.app WHERE key = $1 AND status = 'provisioning'`, imp); n != 1 {
		t.Fatal("导入应登记 provisioning 应用")
	}
	want := []string{"app.provision:" + key, "app.export:" + key, "app.delete:" + key, "app.import:" + imp}
	if len(lc.calls) != len(want) {
		t.Fatalf("生命周期调用 = %v", lc.calls)
	}
}

// platform.app.import：fileId 与 content（导出包文本，≤ 10 MiB）二选一；审计中不保存 content。
func TestAppImportContent(t *testing.T) {
	lc := &fakeLifecycle{}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = lc })
	imp := appKey()
	bundle := "apiVersion: zeokeel.io/v1\nkind: Application\n# 导出包正文-" + imp
	if r := e.mustInvoke(t, e.admin, "platform.app.import", map[string]any{"key": imp, "name": "导入", "content": bundle}); r["status"] != "queued" {
		t.Fatalf("import: %v", r)
	}
	if len(lc.imports) != 1 || lc.imports[0].Content != bundle || lc.imports[0].FileID != "" {
		t.Fatalf("导出包文本应传给生命周期: %+v", lc.imports)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.app.import' AND args::text LIKE '%' || $1 || '%'`, "导出包正文-"+imp); n != 0 {
		t.Fatal("审计不得保存导出包正文")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.app.import' AND (args->>'contentBytes')::int = $1 AND args->>'key' = $2`, len(bundle), imp); n != 1 {
		t.Fatal("审计应记录 contentBytes")
	}
	for _, args := range []map[string]any{
		{"key": appKey(), "name": "x"},
		{"key": appKey(), "name": "x", "fileId": "f", "content": "y"},
	} {
		_, err := e.invoke(t, e.admin, "platform.app.import", args)
		wantCode(t, err, contract.CodeValidationFailed)
	}
	big := strings.Repeat("中", MaxImportContentBytes/3+1) // 字符数未超 maxLength，字节数超过 10 MiB
	_, err := e.invoke(t, e.admin, "platform.app.import", map[string]any{"key": appKey(), "name": "x", "content": big})
	wantCode(t, err, contract.CodeValidationFailed)
	if len(lc.imports) != 1 {
		t.Fatalf("校验失败不应入队: %d", len(lc.imports))
	}
}

func TestAppLifecycleUnavailable(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.invoke(t, e.admin, "platform.app.create", map[string]any{"key": appKey(), "name": "x"})
	wantCode(t, err, contract.CodeUnavailable)
}

func TestAppListVisibility(t *testing.T) {
	e := newTestEnv(t)
	mine := e.newAppWithSysTables(t)
	other := e.newAppWithSysTables(t)
	u := e.seedUser(t, uniq("appu"))
	e.bindAppRole(t, mine, "rol_sales", "user", u, false)

	has := func(res map[string]any, key string) bool {
		for _, it := range res["items"].([]any) {
			if it.(map[string]any)["key"] == key {
				return true
			}
		}
		return false
	}
	res := e.mustInvoke(t, principal(u), "platform.app.list", nil)
	if !has(res, mine) || has(res, other) {
		t.Fatalf("普通用户只看到有角色的应用: %v", res)
	}
	res = e.mustInvoke(t, e.admin, "platform.app.list", nil)
	if !has(res, mine) || !has(res, other) {
		t.Fatal("平台管理员看到全部")
	}
	aud := e.seedUser(t, uniq("aud"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'user', $1)`, aud)
	if res := e.mustInvoke(t, principal(aud), "platform.app.list", nil); !has(res, other) {
		t.Fatal("审计员看到全部")
	}
	if g := e.mustInvoke(t, principal(u), "platform.app.get", map[string]any{"key": mine}); g["key"] != mine {
		t.Fatalf("get: %v", g)
	}
	_, err := e.invoke(t, principal(u), "platform.app.get", map[string]any{"key": other})
	wantCode(t, err, contract.CodeNotFound)
}
