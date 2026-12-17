package schema_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 导出→导入往返：导出包中的 DSL 改写为新 key 后作为初始 DSL 创建新应用，对象与稳定 ID 保持（第 10.13 节）。
func TestExportBundleRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	a := newSvcApp(t)
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	ctx := context.Background()
	b, err := a.svc.ExportBundle(ctx, a.key, "客户管理")
	if err != nil {
		t.Fatal(err)
	}
	if b.Format != bundle.Format || b.App.Key != a.key || b.App.Name != "客户管理" || b.APIGroup != dsl.ExampleAPIGroup || b.VersionNo != 2 {
		t.Fatalf("导出包: %+v", b)
	}
	if !strings.Contains(b.DSL, st.CustomerID) {
		t.Fatalf("导出包应含发布版本的原始 DSL（带稳定 ID）:\n%s", b.DSL)
	}
	raw, _ := bundle.Encode(b)
	got, err := bundle.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	key := newProvisioningApp(t, a.env, a.actor)
	src, err := got.Source(key, dsl.ExampleAPIGroup)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.Provision(ctx, key, a.actor, string(src)); err != nil {
		t.Fatal(err)
	}
	cur, err := a.svc.GetDSL(ctx, key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cur.Source, st.CustomerID) || !strings.Contains(cur.Source, "name: "+key+"\n") {
		t.Fatalf("导入后的 DSL:\n%s", cur.Source)
	}
	names, _ := store.AppNamesFor(key)
	err = store.InTx(ctx, a.env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT count(*) FROM `+pgx.Identifier{names.Schema, "customer"}.Sanitize())
		return err
	})
	if err != nil {
		t.Fatalf("导入的应用应建出业务表: %v", err)
	}
}

// 导出任务在平台事务中入队（app.export，maintenance 队列）。
func TestEnqueueExport(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env, _ := newService(t)
	user := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, user)
	var id uuid.UUID
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = schema.EnqueueExport(ctx, tx, uuid.Must(uuid.NewV7()), key, "名称", user)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var kind, payload string
	err = store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind, payload::text FROM platform.job WHERE id = $1 AND app_key = $2 AND created_by = $3`, id, key, user).Scan(&kind, &payload)
	})
	if err != nil || kind != schema.ExportJobKind || !strings.Contains(payload, `"name": "名称"`) && !strings.Contains(payload, `"name":"名称"`) {
		t.Fatalf("入队: %v %s %s", err, kind, payload)
	}
}
