package adapt

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/adopt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

type adminSubjects struct{ admin uuid.UUID }

func (a adminSubjects) Subject(_ context.Context, _ string, u uuid.UUID) (authz.Subject, error) {
	if u == a.admin {
		return authz.Subject{UserID: u.String(), RoleIDs: []string{authz.AdminRoleID}}, nil
	}
	return authz.Subject{UserID: u.String()}, nil
}

// 迁入全流程（第 10.9.6 节）：adopt 生成外部对象 → 发布 → Takeover → 发布并执行迁移（复制来源表数据）
// → data 能查询迁入的行并写入新行；来源表保持不变。
func TestTakeoverEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	ctx := context.Background()
	env := storetest.New(t)
	engine := expr.NewEngine(expr.EngineOptions{})
	svc := schema.New(schema.Deps{
		Runtime: env.Runtime, Migrator: env.Migrator, APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll,
		LockConn: func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, env.MigratorDSN) },
		Expr:     NewExprChecker(engine), Policies: &PolicyCompiler{Engine: engine},
	})
	admin := uuid.Must(uuid.NewV7())
	key := "t" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'provisioning', $3, now())`,
			uuid.Must(uuid.NewV7()), key, admin)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Provision(ctx, key, admin, ""); err != nil {
		t.Fatal(err)
	}
	names, _ := store.AppNamesFor(key)

	// DBA 维护的来源表（主键为 uuid）；授予 rw（接入、外部查询）与 owner（迁入复制）SELECT。
	legacy := "legacy_" + key
	su, err := pgxpool.New(ctx, env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer su.Close()
	if _, err := su.Exec(ctx, `
CREATE SCHEMA `+legacy+`;
CREATE TABLE `+legacy+`.customer_master (
  cust_id uuid PRIMARY KEY,
  name    varchar(100) NOT NULL,
  level   text,
  balance numeric(12,2)
);
INSERT INTO `+legacy+`.customer_master VALUES
  ('01900000-0000-7000-8000-000000000001', '甲', 'A', 12.50),
  ('01900000-0000-7000-8000-000000000002', '乙', NULL, NULL);
GRANT USAGE ON SCHEMA `+legacy+` TO `+names.RWRole+`, zeokeel_app_`+key+`_owner;
GRANT SELECT ON `+legacy+`.customer_master TO `+names.RWRole+`, zeokeel_app_`+key+`_owner;`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = su.Exec(context.Background(), "DROP SCHEMA "+legacy+" CASCADE") })
	digest := func() string {
		var d string
		if err := su.QueryRow(ctx, `SELECT count(*) || ':' || md5(string_agg(concat_ws('|', cust_id, name, level, balance), ';' ORDER BY cust_id)) FROM `+legacy+`.customer_master`).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := digest()

	// 1. adopt：以 rw 角色只读读取来源表结构
	var rep *adopt.Report
	err = store.InTx(ctx, env.Runtime, store.TxOptions{Role: names.RWRole, ReadOnly: true, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rep, err = adopt.Adopt(ctx, tx, adopt.Request{APIGroup: dsl.ExampleAPIGroup, Connection: adopt.ConnLocal, Schema: legacy, Names: map[string]string{"customer_master": "legacy_customer"}})
		return err
	})
	if err != nil || len(rep.Objects) != 1 {
		t.Fatalf("adopt: %+v %v", rep, err)
	}
	extYAML := rep.Objects[0].YAML

	publish := func(obj []byte) string {
		t.Helper()
		cur, err := svc.GetDSL(ctx, key, 1)
		if err != nil {
			t.Fatal(err)
		}
		src := strings.TrimRight(cur.Source, "\n") + "\n---\n" + string(obj)
		saved, err := svc.SaveDraft(ctx, key, admin, []byte(src))
		if err != nil || !saved.Valid {
			t.Fatalf("草稿: %+v %v", saved, err)
		}
		pub, err := svc.Publish(ctx, key, admin, saved.ContentHash)
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(exec.Payload{App: key, MigrationID: pub.MigrationID})
		if err := svc.HandleMigrationJob(ctx, payload); err != nil {
			t.Fatal(err)
		}
		if m, err := svc.GetMigration(ctx, key, pub.MigrationID); err != nil || m.Status != "completed" {
			t.Fatalf("迁移 = %+v %v", m, err)
		}
		d, err := svc.GetDSL(ctx, key, 0)
		if err != nil {
			t.Fatal(err)
		}
		return d.Source
	}

	// 2. 发布外部对象：不建表
	published := publish(extYAML)
	mgr := snapshot.NewManager(svc, svc.Compilers()...)
	snap, err := mgr.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	pm, _ := snapshot.ArtifactOf[*physical.Model](snap, schema.ArtifactModel)
	if pm.TableByName("legacy_customer") != nil || len(pm.External) != 1 {
		t.Fatalf("外部对象不应建表: %+v", pm.External)
	}

	// 3. Takeover：取已发布 DSL 中的对象文档（含分配的 ID），去掉外部注解后发布
	i := strings.Index(published, "name: legacy_customer")
	start := strings.LastIndex(published[:i], "apiVersion:")
	objDoc := published[start:]
	if j := strings.Index(objDoc, "\n---"); j >= 0 {
		objDoc = objDoc[:j+1]
	}
	taken, err := adopt.Takeover([]byte(objDoc), dsl.ExampleAPIGroup)
	if err != nil {
		t.Fatal(err)
	}
	publish(taken)

	// 4. data：迁入的行可查询，可写入新行
	full := snapshot.NewManager(svc, append(svc.Compilers(), AuthzCompiler{Engine: engine}, DataModelCompiler{APIGroup: dsl.ExampleAPIGroup})...)
	snap, err = full.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	app, err := snapshot.ArtifactOf[*model.App](snap, ArtifactDataModel)
	if err != nil {
		t.Fatal(err)
	}
	pol, err := snapshot.ArtifactOf[*authz.Policy](snap, ArtifactPolicy)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := crypto.NewSigner([]byte(strings.Repeat("k", 32)))
	ds := data.New(data.Deps{DB: env.Runtime, Signer: signer, Expr: engine,
		Decider:  &DataDecider{Policies: func(string) (*authz.Policy, bool) { return pol, true }, Subjects: adminSubjects{admin}},
		Snapshot: func(context.Context, string) (*model.App, error) { return app, nil }})
	o := app.Object("legacy_customer")
	if o == nil || o.IsExternal() {
		t.Fatalf("迁入后应为普通对象: %+v", o)
	}
	specs, err := ds.ObjectCapabilities(app, o)
	if err != nil {
		t.Fatal(err)
	}
	call := func(verb, args string) map[string]any {
		t.Helper()
		for _, s := range specs {
			if s.Verb == contract.Verb(verb) {
				res, err := s.Handler(ctx, &contract.Call{CapabilityID: s.ID, Principal: &contract.Principal{UserID: admin},
					Args: json.RawMessage(args), IdempotencyKey: uuid.NewString(), ArgsHash: uuid.NewString(), RequestID: uuid.NewString()})
				if err != nil {
					t.Fatalf("%s %s: %v", verb, args, err)
				}
				b, _ := json.Marshal(res.Value)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				return m
			}
		}
		t.Fatalf("没有能力 %s", verb)
		return nil
	}
	got := call("get", `{"id":"01900000-0000-7000-8000-000000000001"}`)
	if got["name"] != "甲" || got["level"] != "A" || got["created_by"] != contract.SystemUserID.String() || got["row_version"] != float64(1) {
		t.Fatalf("迁入的行 = %v", got)
	}
	call("create", `{"name":"丙"}`)
	list := call("query", `{"limit":10}`)
	if items := list["items"].([]any); len(items) != 3 {
		t.Fatalf("迁入后查询 = %v", list)
	}
	if after := digest(); after != before {
		t.Fatalf("来源表被修改: %s → %s", before, after)
	}
}
