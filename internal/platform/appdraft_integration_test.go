package platform

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// addDSLVersionTable 建最小的 dsl_version 系统表（正式环境由迁移引擎按 sysdb/sys.sql 创建）。
func (e *testEnv) addDSLVersionTable(t *testing.T, key string) {
	t.Helper()
	n, _ := store.AppNamesFor(key)
	sys := pgx.Identifier{n.SysSchema}.Sanitize()
	err := store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{
			`CREATE TABLE ` + sys + `.dsl_version (version_no int, status text NOT NULL, content_hash text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now(), published_at timestamptz)`,
			`GRANT SELECT, INSERT, UPDATE ON ` + sys + `.dsl_version TO ` + pgx.Identifier{n.RWRole}.Sanitize(),
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// platform.app.list / get 的 hasDraft：存在与正式版内容不同的未发布草稿（第 10.13 节）。
func TestAppHasDraft(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	withDraft, noDraft, noTable, sameDraft := uniq("drf"), uniq("drf"), uniq("drf"), uniq("drf")
	for _, k := range []string{withDraft, noDraft, noTable, sameDraft} {
		e.createNamedApp(t, k)
	}
	e.addDSLVersionTable(t, withDraft)
	e.addDSLVersionTable(t, noDraft)
	e.addDSLVersionTable(t, sameDraft)
	e.execApp(t, withDraft, `INSERT INTO `+"app_"+withDraft+"_sys"+`.dsl_version (version_no, status, content_hash) VALUES (1, 'published', 'h1'), (NULL, 'draft', 'h2')`)
	e.execApp(t, noDraft, `INSERT INTO `+"app_"+noDraft+"_sys"+`.dsl_version (version_no, status) VALUES (1, 'published')`)
	// 草稿内容与正式版相同（打开设计器保存但没有改动）：没有可发布的变更，不显示 "待发布"
	e.execApp(t, sameDraft, `INSERT INTO `+"app_"+sameDraft+"_sys"+`.dsl_version (version_no, status, content_hash) VALUES (1, 'published', 'h1'), (NULL, 'draft', 'h1')`)
	res := e.mustInvoke(t, e.admin, "platform.app.list", map[string]any{})
	got := map[string]any{}
	for _, it := range res["items"].([]any) {
		m := it.(map[string]any)
		got[m["key"].(string)] = m["hasDraft"]
	}
	if got[withDraft] != true || got[noDraft] != false || got[noTable] != false || got[sameDraft] != false {
		t.Fatalf("hasDraft = %v / %v / %v / %v", got[withDraft], got[noDraft], got[noTable], got[sameDraft])
	}
	if r := e.mustInvoke(t, e.admin, "platform.app.get", map[string]any{"key": withDraft}); r["hasDraft"] != true {
		t.Fatalf("get: %v", r)
	}
}

// platform.app.list / get 的 updatedAt：应用最近更新时间 = 创建、首次发布与 DSL 版本（草稿保存、发布）时间中的最大值，
// 工作台 "我的应用" 据此排序（第 12.11.2 节、第 10.13 节）。
func TestAppUpdatedAt(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	edited, fresh, noTable := uniq("upd"), uniq("upd"), uniq("upd")
	for _, k := range []string{edited, fresh, noTable} {
		e.createNamedApp(t, k)
	}
	e.addDSLVersionTable(t, edited)
	e.addDSLVersionTable(t, fresh)
	e.execApp(t, edited, `INSERT INTO `+"app_"+edited+"_sys"+`.dsl_version (version_no, status, updated_at, published_at) VALUES
  (1, 'published', '2030-01-01T00:00:00Z', '2030-01-02T00:00:00Z'), (NULL, 'draft', '2030-03-04T05:06:07Z', NULL)`)
	res := e.mustInvoke(t, e.admin, "platform.app.list", map[string]any{})
	got := map[string]map[string]any{}
	for _, it := range res["items"].([]any) {
		m := it.(map[string]any)
		got[m["key"].(string)] = m
	}
	at := func(v any) time.Time {
		t.Helper()
		s, _ := v.(string)
		ts, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatalf("时间格式：%v", v)
		}
		return ts
	}
	want := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	if v := at(got[edited]["updatedAt"]); !v.Equal(want) {
		t.Fatalf("草稿保存时间：updatedAt = %v", v)
	}
	for _, k := range []string{fresh, noTable} {
		if v, c := at(got[k]["updatedAt"]), at(got[k]["createdAt"]); !v.Equal(c) {
			t.Fatalf("%s：没有 DSL 版本时 updatedAt 为创建时间：%v / %v", k, v, c)
		}
	}
	if r := e.mustInvoke(t, e.admin, "platform.app.get", map[string]any{"key": edited}); !at(r["updatedAt"]).Equal(want) {
		t.Fatalf("get: %v", r)
	}
}

// platform.assistant.status（平台级）：已登录用户；只返回 {configured}（第 10.13 节）。
func TestPlatformAssistantStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	if RequirementFor("platform.assistant.status") != RequireLoggedIn {
		t.Fatal("应对已登录用户开放")
	}
	e := newTestEnv(t)
	u := principal(e.seedUser(t, uniq("u")))
	// 输出 {configured, personal}（personal 为 ADR-203 的向后兼容扩展）
	if r := e.mustInvoke(t, u, "platform.assistant.status", map[string]any{}); r["configured"] != false || len(r) != 2 {
		t.Fatalf("未注入时 configured = false: %v", r)
	} else if p, _ := r["personal"].(map[string]any); p["available"] != false || p["reason"] != "not_configured" {
		t.Fatalf("模型未配置时个人助理不可用（not_configured）: %v", r)
	}
	configured := true
	e2 := newTestEnv(t, func(d *Deps) {
		d.AssistantConfigured = func(context.Context) (bool, error) { return configured, nil }
	})
	if r := e2.mustInvoke(t, u, "platform.assistant.status", map[string]any{}); r["configured"] != true || len(r) != 2 {
		t.Fatalf("status: %v", r)
	} else if p, _ := r["personal"].(map[string]any); p["available"] != true {
		t.Fatalf("已配置时个人助理可用: %v", r)
	}
	s, _ := e2.svc.Spec("platform.assistant.status")
	if s.Kind != contract.KindQuery || s.Risk != contract.RiskLow {
		t.Fatal("query / low")
	}
}
