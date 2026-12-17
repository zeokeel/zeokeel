package schema_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

var appSeq = 0

func newService(t *testing.T, opts ...func(*schema.Deps)) (*storetest.Env, *schema.Service) {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	d := schema.Deps{
		Runtime:  env.Runtime,
		Migrator: env.Migrator,
		LockConn: func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, env.MigratorDSN) },
		APIGroup: dsl.ExampleAPIGroup,
		Features: dsl.FeaturesAll,
		Policies: st.RolePolicies{},
	}
	for _, o := range opts {
		o(&d)
	}
	return env, schema.New(d)
}

// newProvisioningApp 插入 provisioning 状态的 platform.app 行（等同 platform.app.create 的写入部分）。
func newProvisioningApp(t *testing.T, env *storetest.Env, creator uuid.UUID) string {
	t.Helper()
	appSeq++
	key := "s" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'provisioning', $3, now())`,
			uuid.Must(uuid.NewV7()), key, creator)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestProvisionAndPublishLifecycle(t *testing.T) {
	env, svc := newService(t)
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	names, _ := store.AppNamesFor(key)

	ln, err := pgx.Connect(ctx, env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close(ctx)
	if _, err := ln.Exec(ctx, "LISTEN "+store.ChannelEvents); err != nil {
		t.Fatal(err)
	}

	// 创建应用：可续跑（第二次执行为无操作）。
	for i := 0; i < 2; i++ {
		if err := svc.Provision(ctx, key, creator, ""); err != nil {
			t.Fatalf("第 %d 次 Provision: %v", i+1, err)
		}
	}
	var status string
	_ = store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM platform.app WHERE key = $1`, key).Scan(&status)
	})
	if status != "active" {
		t.Fatalf("应用状态 = %s", status)
	}
	sawActive := false
	for !sawActive {
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		n, err := ln.WaitForNotification(wctx)
		cancel()
		if err != nil {
			t.Fatal("应收到 app_status active")
		}
		ev, _ := store.DecodeEvent(n.Payload)
		sawActive = ev.Type == store.EventAppStatus && ev.App == key && ev.Status == "active"
	}
	vs, err := svc.Versions(ctx, key, 10)
	if err != nil || len(vs) != 1 || *vs[0].VersionNo != 1 || vs[0].PublishedBy == nil || *vs[0].PublishedBy != creator {
		t.Fatalf("首次发布 = %+v %v", vs, err)
	}
	if !strings.HasPrefix(vs[0].Summary, "本次发布：") || strings.Contains(vs[0].Summary, "_") {
		t.Fatalf("版本历史应带业务语言摘要：%q", vs[0].Summary)
	}
	var bound int
	_ = store.InTx(ctx, env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM `+names.SysSchema+`.role_binding WHERE role_id = 'rol_admin' AND subject_id = $1`, creator).Scan(&bound)
	})
	if bound != 1 {
		t.Fatal("创建者应绑定 rol_admin")
	}

	// 保存草稿：改写组名、分配缺失的 ID；校验错误不阻止保存但返回诊断。
	actor := uuid.Must(uuid.NewV7())
	src := appSource(t, svc, key, st.Join(st.Application, st.Customer))
	src = strings.ReplaceAll(src, "apiVersion: paas.example.com/v1", "apiVersion: other.example.org/v1")
	src = strings.Replace(src, ", x-zeokeel-id: "+st.CustNameID, "", 1)
	saved, err := svc.SaveDraft(ctx, key, actor, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Valid || len(saved.AssignedIDs) != 1 || saved.ContentHash == "" {
		t.Fatalf("保存结果 = %+v", saved)
	}
	d, err := svc.GetDraft(ctx, key)
	if err != nil || !strings.Contains(d.Source, "apiVersion: "+dsl.ExampleAPIGroup+"/v1") || !strings.Contains(d.Source, "x-zeokeel-id: fld_") ||
		d.ParentNo == nil || *d.ParentNo != 1 {
		t.Fatalf("草稿 = %+v %v", d, err)
	}
	bad, err := svc.SaveDraft(ctx, key, actor, []byte(src+"      x: {type: string, x-zeokeel-ref: {object: nope}}\n"))
	if err != nil || bad.Valid || len(bad.Diagnostics) == 0 {
		t.Fatalf("语义错误的草稿也保存并返回诊断: %+v %v", bad, err)
	}
	if v, _ := svc.Validate(ctx, key); v.Valid {
		t.Fatal("校验应失败")
	}
	if _, err := svc.Publish(ctx, key, actor, ""); !isCode(err, contract.CodeValidationFailed) {
		t.Fatalf("校验失败时发布应返回 validation_failed: %v", err)
	}
	if _, err := svc.SaveDraft(ctx, key, actor, []byte("a: [")); !isCode(err, contract.CodeValidationFailed) {
		t.Fatalf("语法错误不保存: %v", err)
	}

	saved, err = svc.SaveDraft(ctx, key, actor, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Plan(ctx, key)
	if err != nil || p.Risk != "low" || !strings.Contains(p.Text, "customer") || !p.Executable ||
		!strings.HasPrefix(p.Summary, "本次发布：") {
		t.Fatalf("计划 = %+v %v", p, err)
	}
	if _, err := svc.Publish(ctx, key, actor, "stale"); !isCode(err, contract.CodeConflict) {
		t.Fatalf("内容哈希不符应返回 conflict: %v", err)
	}
	pub, err := svc.Publish(ctx, key, actor, saved.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if pub.MigrationID == "" || pub.Status != "approved" || !strings.HasPrefix(pub.Summary, "本次发布：") {
		t.Fatalf("发布 = %+v", pub)
	}
	// 迁移由 migration.run 任务执行。
	payload, _ := json.Marshal(exec.Payload{App: key, MigrationID: pub.MigrationID})
	if err := svc.HandleMigrationJob(ctx, payload); err != nil {
		t.Fatal(err)
	}
	m, err := svc.GetMigration(ctx, key, pub.MigrationID)
	if err != nil || m.Status != "completed" || m.PlanText == "" {
		t.Fatalf("迁移 = %+v %v", m, err)
	}
	if ms, err := svc.ListMigrations(ctx, key, 10); err != nil || len(ms) != 2 {
		t.Fatalf("迁移列表 = %d %v", len(ms), err)
	}
	cur, err := svc.GetDSL(ctx, key, 0)
	if err != nil || *cur.VersionNo != 2 || !strings.Contains(cur.Source, "name: customer") {
		t.Fatalf("当前 DSL = %+v %v", cur, err)
	}
	if _, err := svc.GetDSL(ctx, key, 9); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("不存在的版本: %v", err)
	}
	if _, err := svc.GetDraft(ctx, key); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("发布后没有草稿: %v", err)
	}

	// 快照：加载并编译 DSL、物理模型与对象校验器。
	mgr := snapshot.NewManager(svc, svc.Compilers()...)
	snap, err := mgr.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if snap.No != 2 || snap.DSLVersion != 2 {
		t.Fatalf("快照 = %+v", snap.Base)
	}
	app, err := snapshot.ArtifactOf[*dsl.App](snap, schema.ArtifactDSL)
	if err != nil || app.Object("customer") == nil {
		t.Fatalf("DSL 产物: %v", err)
	}
	model, err := snapshot.ArtifactOf[*physical.Model](snap, schema.ArtifactModel)
	if err != nil || model.TableByName("customer") == nil {
		t.Fatalf("物理模型产物: %v", err)
	}
	vals, err := snapshot.ArtifactOf[schema.Validators](snap, schema.ArtifactValidators)
	if err != nil {
		t.Fatal(err)
	}
	if err := vals["customer"].Create.Validate(map[string]any{"name": "张三"}); err != nil {
		t.Fatalf("合法输入: %v", err)
	}
	if err := vals["customer"].Create.Validate(map[string]any{"level": "A"}); err == nil {
		t.Fatal("缺少必填字段应失败")
	}
}

func TestPublishConflictWhileMigrationOpen(t *testing.T) {
	env, svc := newService(t)
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	if err := svc.Provision(ctx, key, creator, ""); err != nil {
		t.Fatal(err)
	}
	src := appSource(t, svc, key, st.Join(st.Application, st.Customer))
	saved, err := svc.SaveDraft(ctx, key, creator, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, key, creator, saved.ContentHash); err != nil {
		t.Fatal(err)
	}
	// 迁移尚未执行：再次发布返回 conflict（已有迁移进行中）。
	if _, err := svc.Publish(ctx, key, creator, saved.ContentHash); !isCode(err, contract.CodeConflict) {
		t.Fatalf("应返回 conflict: %v", err)
	}
}

// appSource 把夹具换成本应用：key 与创建时分配的 Application 稳定 ID。
func appSource(t *testing.T, svc *schema.Service, key, src string) string {
	t.Helper()
	cur, err := svc.GetDSL(context.Background(), key, 0)
	if err != nil {
		t.Fatal(err)
	}
	id := regexp.MustCompile(`app_[0-9A-Z]{26}`).FindString(cur.Source)
	if id == "" {
		t.Fatalf("首次发布的 DSL 中没有 Application ID:\n%s", cur.Source)
	}
	return strings.ReplaceAll(st.ForKey(src, key), st.AppID, id)
}

func isCode(err error, code contract.Code) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && ce.Code == code
}
