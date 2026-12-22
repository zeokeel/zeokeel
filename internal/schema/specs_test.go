package schema_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/store"
)

// TestAppSpecsContract：按顺序执行全部示例（第 17.2 节能力契约测试）：输入符合 inputSchema、handler 成功、输出符合 outputSchema。
func TestAppSpecsContract(t *testing.T) {
	calls := 0
	env, svc := newService(t, func(d *schema.Deps) {
		// 第二个迁移（dsl.publish 示例）使用示例中的迁移 ID，供 migration.get 示例读取。
		d.NewMigrationID = func() string {
			calls++
			switch calls {
			case 2:
				return schema.ExampleMigrationID
			case 3:
				return schema.ExampleAbortMigrationID
			}
			return naming.NewID(naming.PrefixMigration)
		}
	})
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	if err := svc.Provision(ctx, key, creator, schema.ExampleTemplate(key)); err != nil {
		t.Fatal(err)
	}
	specs := svc.AppSpecs(key)
	want := []string{"dsl.get", "dsl.schema", "dsl.versions", "dsl.draft.save", "dsl.draft.revert", "dsl.draft.get", "dsl.draft.validate", "dsl.draft.plan",
		"dsl.publish", "dsl.rollback", "migration.list", "migration.get", "dsl.outline", "dsl.read", "dsl.search", "dsl.refs", "migration.resume", "migration.abort", "migration.drift_check",
		"migration.drift_accept", "migration.drift_repair", "dsl.alias.expire", "trash.list", "trash.restore", "trash.purge", "dsl.load_status"}
	if len(specs) != len(want) {
		t.Fatalf("能力数 = %d", len(specs))
	}
	p := &contract.Principal{UserID: creator, Channel: contract.ChannelUI}
	for i, s := range specs {
		if s.ID != key+"."+want[i] {
			t.Fatalf("第 %d 个能力 = %s", i, s.ID)
		}
		if s.Authorize == nil {
			t.Fatalf("%s 必须校验应用管理员", s.ID)
		}
		if s.ID == key+".dsl.refs" {
			// 查引用示例：草稿中要有客户对象。
			cur, _ := svc.GetDSL(ctx, key, 0)
			obj := "---\napiVersion: zeokeel.com/v1\nkind: Object\nmetadata:\n  name: customer\n  title: 客户\nspec:\n  titleField: name\n  schema:\n    type: object\n" +
				"    properties:\n      name: {type: string, title: 客户名称}\n"
			src := cur.Source
			if !strings.Contains(src, "name: customer\n") {
				src += obj
			}
			if saved, err := svc.SaveDraft(ctx, key, creator, []byte(src)); err != nil || !saved.Valid {
				t.Fatal(err, saved.Diagnostics)
			}
		}
		if s.ID == key+".migration.abort" {
			// 中止示例：先发布一个新草稿（迁移 ID 为 ExampleAbortMigrationID）但不执行。
			cur, _ := svc.GetDSL(ctx, key, 0)
			saved, err := svc.SaveDraft(ctx, key, creator, []byte(strings.Replace(cur.Source, "title: 客户\n", "title: 顾客\n", 1)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Publish(ctx, key, creator, saved.ContentHash); err != nil {
				t.Fatal(err)
			}
		}
		if s.ID == key+".trash.restore" {
			// 恢复示例：先加一个字段再删除，把回收站登记的 ID 改为 ExampleTrashID。
			cur, _ := svc.GetDSL(ctx, key, 0)
			note := strings.TrimRight(cur.Source, "\n") + "\n      note: {type: string, title: 备注, x-zeokeel-id: fld_01JG2K8M4N6P8R0T2V4X6Z8B03}\n"
			for _, src := range []string{note, cur.Source} {
				saved, err := svc.SaveDraft(ctx, key, creator, []byte(src))
				if err != nil || !saved.Valid {
					t.Fatal(err, saved.Diagnostics)
				}
				pub, err := svc.Publish(ctx, key, creator, saved.ContentHash)
				if err != nil {
					t.Fatal(err)
				}
				if err := svc.RunMigration(ctx, key, pub.MigrationID); err != nil {
					t.Fatal(err)
				}
			}
			names, _ := store.AppNamesFor(key)
			err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE `+names.SysSchema+`.trash SET id = $1 WHERE kind = 'column'`, schema.ExampleTrashID)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		contracttest.CheckExamples(t, s, contracttest.WithPrincipal(p))
		if s.ID == key+".trash.restore" {
			ms, err := svc.ListMigrations(ctx, key, 1)
			if err != nil || len(ms) == 0 || ms[0].Kind != "trash_restore" {
				t.Fatal(err, ms)
			}
			if err := svc.RunMigration(ctx, key, ms[0].ID); err != nil {
				t.Fatal(err)
			}
		}
		if s.ID == key+".dsl.publish" {
			// 迁移由任务执行；之后 migration.get 的示例读取它。
			ms, err := svc.ListMigrations(ctx, key, 1)
			if err != nil || len(ms) == 0 {
				t.Fatal(err)
			}
			if err := svc.RunMigration(ctx, key, ms[0].ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	other := &contract.Principal{UserID: uuid.Must(uuid.NewV7()), Channel: contract.ChannelUI}
	if err := specs[0].Authorize(ctx, other, nil); !isCode(err, contract.CodeForbidden) {
		t.Errorf("非应用管理员应被拒绝: %v", err)
	}
	byID := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		byID[strings.TrimPrefix(s.ID, key+".")] = s
	}
	// 输入字段为 contentHash（camelCase）：指定了不匹配的哈希必须冲突。
	cur, _ := svc.GetDSL(ctx, key, 0)
	if _, err := svc.SaveDraft(ctx, key, creator, []byte(cur.Source)); err != nil {
		t.Fatal(err)
	}
	_, err := byID["dsl.publish"].Handler(ctx, &contract.Call{Principal: p, Args: json.RawMessage(`{"contentHash":"bad"}`)})
	if !isCode(err, contract.CodeConflict) {
		t.Errorf("dsl.publish contentHash 不匹配应冲突: %v", err)
	}
	if s := byID["dsl.publish"]; s.Risk < contract.RiskMedium || s.Confirm != contract.ConfirmHuman || s.DryRun == nil {
		t.Errorf("dsl.publish 风险 = %v %v", s.Risk, s.Confirm)
	}
	if s := byID["dsl.draft.save"]; s.Risk != contract.RiskMedium || !s.Annotations.Destructive {
		t.Errorf("dsl.draft.save = %+v", s.Annotations)
	}
	if s := byID["migration.drift_repair"]; s.Risk != contract.RiskCritical || !s.Reauth || s.Confirm != contract.ConfirmHuman {
		t.Errorf("drift_repair = %v %v", s.Risk, s.Reauth)
	}
	if s := byID["migration.drift_accept"]; s.Risk != contract.RiskHigh || s.Confirm != contract.ConfirmHuman {
		t.Errorf("drift_accept = %v", s.Risk)
	}
	if s := byID["trash.purge"]; s.Risk != contract.RiskHigh || s.Confirm != contract.ConfirmHuman {
		t.Errorf("trash.purge = %v", s.Risk)
	}
	for _, id := range []string{"migration.resume", "migration.abort"} {
		if s := byID[id]; s.Risk != contract.RiskMedium || s.Confirm != contract.ConfirmHuman {
			t.Errorf("%s = %v", id, s.Risk)
		}
	}
	if s := byID["dsl.alias.expire"]; s.Risk != contract.RiskLow || s.Confirm != contract.ConfirmNone || !s.Idempotent {
		t.Errorf("dsl.alias.expire = %v %v", s.Risk, s.Confirm)
	}
	if s := byID["trash.restore"]; s.Risk != contract.RiskMedium || s.Confirm != contract.ConfirmNone {
		t.Errorf("trash.restore = %v %v", s.Risk, s.Confirm)
	}
	if s := byID["trash.list"]; !s.Annotations.ReadOnly {
		t.Errorf("trash.list 应为只读")
	}
	if s := byID["dsl.get"]; !s.Annotations.ReadOnly || s.Tier != contract.TierExtended {
		t.Errorf("dsl.get = %+v", s.Annotations)
	}
}

// TestCapabilityFieldsCamelCase：schema 能力的输入输出字段一律 camelCase（idempotency_key 为平台统一约定，第 10.3 节）。
func TestCapabilityFieldsCamelCase(t *testing.T) {
	svc := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	for _, s := range svc.AppSpecs("crm") {
		for _, raw := range []json.RawMessage{s.Input, s.Output} {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatalf("%s: %v", s.ID, err)
			}
			for _, name := range propertyNames(v) {
				if strings.Contains(name, "_") && name != "idempotency_key" {
					t.Errorf("%s 的字段 %s 不是 camelCase", s.ID, name)
				}
			}
		}
	}
}

// propertyNames 递归收集 JSON Schema 中 properties 的键。
func propertyNames(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		if props, ok := x["properties"].(map[string]any); ok {
			for k := range props {
				out = append(out, k)
			}
		}
		for _, c := range x {
			out = append(out, propertyNames(c)...)
		}
	case []any:
		for _, c := range x {
			out = append(out, propertyNames(c)...)
		}
	}
	return out
}
