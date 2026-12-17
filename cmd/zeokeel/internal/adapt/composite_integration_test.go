package adapt

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 组成写的全链路（ADR-060～064）：DSL 发布 → 迁移（含明细表 RLS）→ 权限编译（明细条目派生自父对象）→ data。
const compositeDSL = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: product, title: 产品}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称, maxLength: 100}
      status: {type: string, title: 状态, enum: [active, stopped]}
      list_price: {type: string, title: 标价, x-zeokeel-type: money}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase_order, title: 采购单}
spec:
  titleField: title
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 标题, maxLength: 100}
      budget: {type: string, title: 预算, x-zeokeel-type: money}
      total: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-rollup: {relation: lines, aggregate: sum, field: subtotal}}
      state: {type: string, title: 状态, x-zeokeel-type: enum, oneOf: [{const: draft, title: 草稿}, {const: submitted, title: 已提交}]}
  relations:
    lines:
      object: order_line
      field: order
      title: 采购明细
      composition: true
      minItems: 1
      maxItems: 200
      editableWhen: "self.state == 'draft'"
  constraints:
    - name: within_budget
      rule: "!has(self.budget) || self.total <= self.budget"
      message: 超出预算
  stateMachine:
    field: state
    initial: draft
    transitions:
      - {name: submit, title: 提交, from: [draft], to: submitted}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order_line, title: 采购明细}
spec:
  titleField: product
  schema:
    type: object
    x-zeokeel-validations:
      - rule: "!has(ref.product.status) || ref.product.status == 'active'"
        message: 该产品已停售
    properties:
      order: {type: string, format: uuid, title: 采购单, x-zeokeel-ref: {object: purchase_order, onDelete: cascade}}
      product: {type: string, format: uuid, title: 产品, x-zeokeel-ref: {object: product}}
      qty: {type: string, title: 数量, x-zeokeel-type: decimal, x-zeokeel-scale: 2}
      price: {type: string, title: 单价, x-zeokeel-type: money, x-zeokeel-lookup: {ref: product, field: list_price}}
      cost: {type: string, title: 成本, x-zeokeel-type: money}
      subtotal: {type: string, title: 小计, readOnly: true, x-zeokeel-type: money, x-zeokeel-formula: "has(self.qty) && has(self.price) ? self.qty * self.price : 0.0"}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: clerk, title: 采购员}
spec:
  permissions:
    - objects: [purchase_order]
      actions: [read, create, update, delete, restore, submit]
      rows: [{scope: owner}]
    - objects: [product]
      actions: [read]
    - objects: [order_line]
      actions: [read]
      fields: {deny: [cost]}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: viewer, title: 查看}
spec:
  permissions:
    - objects: ["*"]
      actions: [read]
`

type mapSubjects struct {
	roles map[uuid.UUID][]string // 用户 → 角色 ID
}

func (m mapSubjects) Subject(_ context.Context, _ string, u uuid.UUID) (authz.Subject, error) {
	return authz.Subject{UserID: u.String(), RoleIDs: m.roles[u], DeptIDs: []string{}}, nil
}

func TestCompositeEndToEnd(t *testing.T) {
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
	admin, clerkA, clerkB, viewer := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	key := "t" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	if err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'provisioning', $3, now())`,
			uuid.Must(uuid.NewV7()), key, admin)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Provision(ctx, key, admin, ""); err != nil {
		t.Fatal(err)
	}
	cur, err := svc.GetDSL(ctx, key, 1)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := svc.SaveDraft(ctx, key, admin, []byte(strings.TrimRight(cur.Source, "\n")+"\n---\n"+compositeDSL))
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
	full := snapshot.NewManager(svc, append(svc.Compilers(), AuthzCompiler{Engine: engine}, DataModelCompiler{APIGroup: dsl.ExampleAPIGroup})...)
	snap, err := full.Get(ctx, key)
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
	clerkRole, _ := pol.RoleIDByName("clerk")
	viewerRole, _ := pol.RoleIDByName("viewer")
	subs := mapSubjects{roles: map[uuid.UUID][]string{admin: {authz.AdminRoleID}, clerkA: {clerkRole}, clerkB: {clerkRole}, viewer: {viewerRole}}}
	signer, _ := crypto.NewSigner([]byte(strings.Repeat("k", 32)))
	ds := data.New(data.Deps{DB: env.Runtime, Signer: signer, Expr: engine,
		Decider:  &DataDecider{Policies: func(string) (*authz.Policy, bool) { return pol, true }, Subjects: subs},
		Snapshot: func(context.Context, string) (*model.App, error) { return app, nil }})
	call := func(u uuid.UUID, object, verb, args string) (map[string]any, error) {
		t.Helper()
		specs, err := ds.ObjectCapabilities(app, app.Object(object))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range specs {
			if string(s.Verb) == verb || strings.HasSuffix(s.ID, "."+verb) {
				res, err := s.Handler(ctx, &contract.Call{CapabilityID: s.ID, Principal: &contract.Principal{UserID: u, ClientID: "test", Channel: contract.ChannelUI},
					Args: json.RawMessage(args), RequestID: uuid.NewString()})
				if err != nil {
					return nil, err
				}
				b, _ := json.Marshal(res.Value)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				return m, nil
			}
		}
		t.Fatalf("没有能力 %s.%s", object, verb)
		return nil, nil
	}
	must := func(u uuid.UUID, object, verb, args string) map[string]any {
		t.Helper()
		m, err := call(u, object, verb, args)
		if err != nil {
			t.Fatalf("%s.%s %s: %v", object, verb, args, err)
		}
		return m
	}
	code := func(err error) contract.Code {
		if err == nil {
			return ""
		}
		return contract.AsError(err).Code
	}

	// 产品（admin 建）
	pen := must(admin, "product", "create", `{"name":"笔","status":"active","list_price":"3.50"}`)["id"].(string)
	old := must(admin, "product", "create", `{"name":"旧笔","status":"stopped","list_price":"1.00"}`)["id"].(string)

	// 1. 组成创建：父 + 3 行，带值单价，汇总；父只有 1 条历史
	po := must(clerkA, "purchase_order", "create", `{"title":"办公用品","lines":[{"product":"`+pen+`","qty":"1"},{"product":"`+pen+`","qty":"2"},{"product":"`+pen+`","qty":"3","price":"1.00"}]}`)["id"].(string)
	got := must(clerkA, "purchase_order", "get", `{"id":"`+po+`","expand":["lines"]}`)
	if got["total"] != "13.50" || len(got["lines"].([]any)) != 3 {
		t.Fatalf("组成创建 = %v", got)
	}
	if _, denied := got["lines"].([]any)[0].(map[string]any)["cost"]; denied {
		t.Fatal("明细字段 deny 应生效")
	}
	// 2. 第 3 行停售产品：整体回滚，错误路径 lines[2]
	_, err = call(clerkA, "purchase_order", "create", `{"title":"x","lines":[{"product":"`+pen+`","qty":"1"},{"product":"`+pen+`","qty":"1"},{"product":"`+old+`","qty":"1"}]}`)
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "lines[2]" || !strings.Contains(ce.Message, "该产品已停售") {
		t.Fatalf("停售产品 = %+v", ce)
	}
	// 3. 约束：超出预算
	if _, err := call(clerkA, "purchase_order", "create", `{"title":"x","budget":"5.00","lines":[{"product":"`+pen+`","qty":"2"}]}`); code(err) != contract.CodeRuleViolated {
		t.Fatalf("超出预算：%v", err)
	}
	// 4. 读：clerkB 看不到 clerkA 的单据与明细；RLS 同样拦截
	if items := must(clerkB, "order_line", "query", `{}`)["items"].([]any); len(items) != 0 {
		t.Fatalf("clerkB 不应看到明细：%v", items)
	}
	if items := must(viewer, "order_line", "query", `{}`)["items"].([]any); len(items) != 3 {
		t.Fatalf("viewer 应看到明细：%d", len(items))
	}
	names, _ := store.AppNamesFor(key)
	var n int
	if err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.Session{UserID: clerkB.String(), RoleIDs: []string{clerkRole}, DeptIDs: []string{}}},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{names.Schema, "order_line"}.Sanitize()).Scan(&n)
		}); err != nil || n != 0 {
		t.Fatalf("RLS：%d %v", n, err)
	}
	// 5. 写：viewer 无父 update，不能写明细；clerkB 看不到父单
	lineID := got["lines"].([]any)[0].(map[string]any)["id"].(string)
	if _, err := call(viewer, "order_line", "update", `{"id":"`+lineID+`","row_version":1,"qty":"9"}`); code(err) != contract.CodeForbidden {
		t.Fatalf("viewer 改明细：%v", err)
	}
	if _, err := call(clerkB, "order_line", "create", `{"order":"`+po+`","product":"`+pen+`","qty":"1"}`); code(err) != contract.CodeNotFound {
		t.Fatalf("clerkB 建明细：%v", err)
	}
	// 6. 独立写明细：父 row_version + 1
	must(clerkA, "order_line", "update", `{"id":"`+lineID+`","row_version":1,"qty":"10"}`)
	got = must(clerkA, "purchase_order", "get", `{"id":"`+po+`"}`)
	if got["row_version"] != 2.0 || got["total"] != "45.00" {
		t.Fatalf("独立写明细后父 = %v", got)
	}
	// 7. update 补丁：增、删
	ls := must(clerkA, "purchase_order", "get", `{"id":"`+po+`","expand":["lines"]}`)["lines"].([]any)
	must(clerkA, "purchase_order", "update", `{"id":"`+po+`","row_version":2,"lines":[{"id":"`+ls[1].(map[string]any)["id"].(string)+`","_delete":true},{"product":"`+pen+`","qty":"1"}]}`)
	got = must(clerkA, "purchase_order", "get", `{"id":"`+po+`","fields":["title","total"],"expand":["lines"]}`)
	if got["total"] != "41.50" || len(got["lines"].([]any)) != 3 {
		t.Fatalf("补丁后 = %v", got)
	}
	// 8. 投影：order_line 查询带 product.name
	items := must(clerkA, "order_line", "query", `{"fields":["qty","product.name"],"limit":1}`)["items"].([]any)
	if items[0].(map[string]any)["product.name"] != "笔" {
		t.Fatalf("投影 = %v", items)
	}
	// 9. 删除与恢复
	must(clerkA, "purchase_order", "delete", `{"id":"`+po+`","row_version":3}`)
	if items := must(viewer, "order_line", "query", `{}`)["items"].([]any); len(items) != 0 {
		t.Fatalf("删除后明细应软删：%v", items)
	}
	must(clerkA, "purchase_order", "restore", `{"id":"`+po+`"}`)
	got = must(clerkA, "purchase_order", "get", `{"id":"`+po+`","expand":["lines"]}`)
	if len(got["lines"].([]any)) != 3 || got["total"] != "41.50" {
		t.Fatalf("恢复后 = %v", got)
	}
}
