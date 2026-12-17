package schema_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// authzShapedPolicies 生成与 authz.TablePolicy 相同形状的 USING（第 8.10 节）。PostgreSQL 反解析后的文本
// 与生成文本差异很大（类型转换、括号、ANY/ARRAY、子查询中的列限定），漂移检测必须比较规范化后的形式。
type authzShapedPolicies struct{}

func (authzShapedPolicies) RowPolicyUsing(key string, _ json.RawMessage, _ string) (string, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return "", err
	}
	u := `nullif(current_setting('zeokeel.user_id', true), '')::uuid`
	r := `coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[]`
	d := `coalesce(nullif(current_setting('zeokeel.dept_ids', true), ''), '{}')::uuid[]`
	return strings.Join([]string{
		"'rol_admin' = ANY (" + r + ")",
		"('rol_01JF8Z6X3T8ZK4MNT9Q2W7E430' = ANY (" + r + `) AND ("owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = ` +
			u + ` AND uc.depth > 0) OR "created_by" = ` + u + "))",
		"(" + r + " && ARRAY['rol_01JF8Z6X3T8ZK4MNT9Q2W7E430']::text[] AND EXISTS (SELECT 1 FROM " + pgx.Identifier{n.SysSchema}.Sanitize() +
			`.record_share s WHERE s.object_id = 'obj_x' AND s.record_id = "id" AND (s.expires_at IS NULL OR s.expires_at > now())` +
			` AND ((s.subject_type = 'user' AND s.subject_id = ` + u + `) OR (s.subject_type = 'department' AND s.subject_id = ANY(` + d + `)))))`,
		`("updated_by" = ` + u + ` AND "updated_at" = transaction_timestamp())`,
	}, "\n   OR "), nil
}

// 首次发布后再次发布（同一 DSL 或小改动）不应报 RLS 策略漂移（第 6.14 节）。
func TestRepublishNoPolicyDrift(t *testing.T) {
	a := &svcApp{t: t, actor: uuid.Must(uuid.NewV7()), now: time.Now()}
	a.env, a.svc = newService(t, func(d *schema.Deps) {
		d.Now = func() time.Time { return a.now }
		d.Policies = authzShapedPolicies{}
	})
	a.key = newProvisioningApp(t, a.env, a.actor)
	a.names, _ = store.AppNamesFor(a.key)
	ctx := context.Background()
	if err := a.svc.Provision(ctx, a.key, a.actor, ""); err != nil {
		t.Fatal(err)
	}
	a.publish(v1Src, schema.PublishOptions{})
	r, err := a.svc.DriftCheck(ctx, a.key)
	if err != nil || r.Blocking || len(r.Differences) != 0 {
		t.Errorf("发布后不应有漂移: %+v %v", r, err)
	}
	v2 := st.Join(st.Application, st.Customer+phoneField+"      fax: {type: string, title: 传真, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4AC}\n")
	// 预演（第 6.6.5 节）同样比较策略：预演后的结构应与目标模型一致
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, v2)))
	if err != nil || !saved.Valid {
		t.Fatal(err)
	}
	for _, s := range a.svc.AppSpecs(a.key) {
		if s.ID == a.key+".dsl.draft.plan" {
			res, err := s.Handler(ctx, a.call("dsl.draft.plan", `{"rehearse":true}`))
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(res.Value)
			var m struct {
				Rehearsal map[string]any `json:"rehearsal"`
			}
			_ = json.Unmarshal(b, &m)
			if m.Rehearsal == nil || m.Rehearsal["ok"] != true {
				t.Fatalf("预演 = %v", m.Rehearsal)
			}
		}
	}
	// 小改动再次发布（发布前的漂移检查不应阻止）
	a.publish(v2, schema.PublishOptions{})
	if r, err = a.svc.DriftCheck(ctx, a.key); err != nil || r.Blocking || len(r.Differences) != 0 {
		t.Fatalf("再次发布后不应有漂移: %+v %v", r, err)
	}
}
