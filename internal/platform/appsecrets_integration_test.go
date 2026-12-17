package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// addSecretTable 按第 4.6.2 节建 app_<key>_sys.secret（正式环境由 sysdb 创建）。
func (e *testEnv) addSecretTable(t *testing.T, key string) {
	t.Helper()
	names, err := store.AppNamesFor(key)
	if err != nil {
		t.Fatal(err)
	}
	sys := pgx.Identifier{names.SysSchema}.Sanitize()
	rw := pgx.Identifier{names.RWRole}.Sanitize()
	err = store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, s := range []string{
			`CREATE TABLE ` + sys + `.secret (name text PRIMARY KEY, purpose text NOT NULL, ciphertext text NOT NULL,
  created_by uuid NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL)`,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.secret TO ` + rw,
		} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func fakeEncrypt(p string) (string, error) {
	return "v1:dek_platform_secrets:n:" + strings.ToUpper(p), nil
}

func newSecretsEnv(t *testing.T) (*testEnv, *AppSecrets, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	app := e.newAppWithSysTables(t)
	e.addSecretTable(t, app)
	return e, NewAppSecrets(AppSecretsOptions{DB: e.env.Runtime, Encrypt: fakeEncrypt}), app
}

func (e *testEnv) appScalar(t *testing.T, app, sql string, args ...any) string {
	t.Helper()
	names, _ := store.AppNamesFor(app)
	var s string
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t"), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, strings.ReplaceAll(sql, "{{sys}}", pgx.Identifier{names.SysSchema}.Sanitize()), args...).Scan(&s)
		})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAppSecretSpecs(t *testing.T) {
	s := NewAppSecrets(AppSecretsOptions{})
	specs := s.Specs("crm")
	want := map[string]contract.Kind{"crm.secret.list": contract.KindQuery, "crm.secret.set": contract.KindMutation, "crm.secret.delete": contract.KindMutation}
	if len(specs) != len(want) {
		t.Fatalf("能力数 %d", len(specs))
	}
	for _, sp := range specs {
		k, ok := want[sp.ID]
		if !ok || sp.Kind != k || sp.Scope != contract.ScopeApp || sp.App != "crm" {
			t.Fatalf("能力 %s: %+v", sp.ID, sp)
		}
		if sp.Expose.MCP || !sp.Expose.UI || sp.Tier != contract.TierHidden {
			t.Fatalf("%s 应仅界面（第 10.12 节）", sp.ID)
		}
		if sp.Kind == contract.KindMutation && (sp.Risk != contract.RiskHigh || sp.Confirm != contract.ConfirmHuman) {
			t.Fatalf("%s 应为 high、human（第 10.4.2 节）", sp.ID)
		}
		if err := sp.Authorize(context.Background(), &contract.Principal{Channel: contract.ChannelMCP}, nil); contract.AsError(err).Code != contract.CodeNotFound {
			t.Fatalf("%s 非界面通道应视为不存在: %v", sp.ID, err)
		}
	}
}

func TestAppSecretSetListDelete(t *testing.T) {
	e, s, app := newSecretsEnv(t)
	specs := s.Specs(app)
	p := e.admin
	out := mustJSON(t, mustResult(t)(e.invokeSpec(t, specs, p, app+".secret.set", map[string]any{"name": "erp_key", "purpose": "webhook", "value": "s3cret"})))
	if out["name"] != "erp_key" || out["created"] != true {
		t.Fatalf("set 输出: %v", out)
	}
	if ct := e.appScalar(t, app, `SELECT ciphertext FROM {{sys}}.secret WHERE name = 'erp_key'`); ct != "v1:dek_platform_secrets:n:S3CRET" {
		t.Fatalf("应以信封加密保存: %q", ct)
	}
	if a := e.appScalar(t, app, `SELECT args::text FROM {{sys}}.audit WHERE capability_id = $1`, app+".secret.set"); strings.Contains(a, "s3cret") || !strings.Contains(a, `"***"`) {
		t.Fatalf("审计中密钥值应为 ***: %s", a)
	}
	// 替换：同名再次设置，created = false，purpose 可改
	out = mustJSON(t, mustResult(t)(e.invokeSpec(t, specs, p, app+".secret.set", map[string]any{"name": "erp_key", "purpose": "connector", "value": "v2"})))
	if out["created"] != false {
		t.Fatalf("替换: %v", out)
	}
	if ct := e.appScalar(t, app, `SELECT ciphertext || '|' || purpose FROM {{sys}}.secret WHERE name = 'erp_key'`); ct != "v1:dek_platform_secrets:n:V2|connector" {
		t.Fatalf("替换后: %q", ct)
	}
	mustResult(t)(e.invokeSpec(t, specs, p, app+".secret.set", map[string]any{"name": "a_token", "purpose": "connector", "value": "x"}))
	list := mustJSON(t, mustResult(t)(e.invokeSpec(t, specs, p, app+".secret.list", nil)))
	items := list["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["name"] != "a_token" {
		t.Fatalf("list 按名称排序: %v", items)
	}
	first := items[1].(map[string]any)
	if first["purpose"] != "connector" || first["updatedAt"] == nil || first["createdBy"] != p.UserID.String() {
		t.Fatalf("list 项: %v", first)
	}
	if _, has := first["value"]; has {
		t.Fatal("list 不得返回密钥值")
	}
	del := mustJSON(t, mustResult(t)(e.invokeSpec(t, specs, p, app+".secret.delete", map[string]any{"name": "erp_key"})))
	if del["name"] != "erp_key" || del["deleted"] != true {
		t.Fatalf("delete 输出: %v", del)
	}
	if _, err := e.invokeSpec(t, specs, p, app+".secret.delete", map[string]any{"name": "erp_key"}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("删除不存在的密钥: %v", err)
	}
}

func TestAppSecretValidation(t *testing.T) {
	e, s, app := newSecretsEnv(t)
	specs := s.Specs(app)
	for _, args := range []map[string]any{
		{"name": "Bad-Name", "purpose": "webhook", "value": "x"},
		{"name": "a__b", "purpose": "webhook", "value": "x"},
		{"name": "ok", "purpose": "other", "value": "x"},
		{"name": "ok", "purpose": "webhook", "value": ""},
		{"name": "ok", "purpose": "webhook", "value": strings.Repeat("x", MaxAppSecretBytes+1)},
	} {
		if _, err := e.invokeSpec(t, specs, e.admin, app+".secret.set", args); err == nil {
			t.Fatalf("应拒绝 %v", args["name"])
		}
	}
}

func TestAppSecretIdempotentReplay(t *testing.T) {
	e, s, app := newSecretsEnv(t)
	sp := specByID(t, s.Specs(app), app+".secret.set")
	c := call(e.admin, sp.ID, map[string]any{"name": "k1", "purpose": "webhook", "value": "x"}, "idem-1")
	if _, err := sp.Handler(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	res, err := sp.Handler(context.Background(), c)
	if err != nil || !res.Replayed {
		t.Fatalf("重复请求应重放: %v %v", res, err)
	}
}

func TestAppSecretEncryptUnavailable(t *testing.T) {
	e, _, app := newSecretsEnv(t)
	s := NewAppSecrets(AppSecretsOptions{DB: e.env.Runtime})
	if _, err := e.invokeSpec(t, s.Specs(app), e.admin, app+".secret.set", map[string]any{"name": "k", "purpose": "webhook", "value": "x"}); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("缺少加密时应为 unavailable: %v", err)
	}
}

func specByID(t *testing.T, specs []contract.CapabilitySpec, id string) contract.CapabilitySpec {
	t.Helper()
	for _, sp := range specs {
		if sp.ID == id {
			return sp
		}
	}
	t.Fatalf("能力 %s 不存在", id)
	return contract.CapabilitySpec{}
}

func mustResult(t *testing.T) func(*contract.Result, error) any {
	return func(r *contract.Result, err error) any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return r.Value
	}
}

type fakeSecretRefs map[string][]string

func (f fakeSecretRefs) SecretReferences(_ context.Context, _, name string) ([]string, error) {
	return f[name], nil
}

// 删除仍被已发布 DSL 引用的密钥返回 conflict，并列出引用位置（第 4.6.2 节）。
func TestAppSecretDeleteReferenced(t *testing.T) {
	e, _, app := newSecretsEnv(t)
	s := NewAppSecrets(AppSecretsOptions{DB: e.env.Runtime, Encrypt: fakeEncrypt,
		Refs: fakeSecretRefs{"erp_key": {"Application.spec.webhooks[erp_sync]", "Connector erp"}}})
	specs := s.Specs(app)
	mustResult(t)(e.invokeSpec(t, specs, e.admin, app+".secret.set", map[string]any{"name": "erp_key", "purpose": "webhook", "value": "x"}))
	_, err := e.invokeSpec(t, specs, e.admin, app+".secret.delete", map[string]any{"name": "erp_key"})
	ce := contract.AsError(err)
	if ce == nil || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "webhooks[erp_sync]") || !strings.Contains(ce.Message, "Connector erp") {
		t.Fatalf("应为 conflict 并列出引用位置: %+v", ce)
	}
	if n := e.appScalar(t, app, `SELECT count(*)::text FROM {{sys}}.secret WHERE name = 'erp_key'`); n != "1" {
		t.Fatal("被引用的密钥不应删除")
	}
}
