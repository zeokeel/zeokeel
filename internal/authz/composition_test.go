package authz

import (
	"context"
	"strings"
	"testing"
)

const (
	roleClerk  = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4C1"
	roleReader = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4C2"
)

// orderApp 是含组成关系的测试应用：purchase_order（父）与 order_line（明细，FK = order）。
func orderApp() AppInput {
	return AppInput{
		Key: "crm",
		Objects: []ObjectInput{
			{Name: "purchase_order", ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4A1", Fields: []FieldInput{
				{Name: "title", Type: "text"}, {Name: "amount", Type: "money", Computed: true},
			}},
			{Name: "order_line", ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4A2", Fields: []FieldInput{
				{Name: "order", Type: "ref"}, {Name: "qty", Type: "decimal"}, {Name: "price", Type: "money"}, {Name: "cost", Type: "money"},
			}, Parent: &ParentInput{Object: "purchase_order", FK: "order"}},
		},
		Roles: []RoleInput{
			{Name: "clerk", ID: roleClerk, Permissions: []PermissionInput{
				{Objects: []string{"purchase_order"}, Actions: []string{"read", "create", "update"}, Rows: []RowInput{{Scope: "owner"}}},
				{Objects: []string{"order_line"}, Actions: []string{"read"}, Deny: []string{"cost"}},
			}},
			{Name: "reader", ID: roleReader, Permissions: []PermissionInput{
				{Objects: []string{"*"}, Actions: []string{"read"}},
			}},
		},
	}
}

func compileOrder(t *testing.T, in AppInput) *Policy {
	t.Helper()
	p, err := Compile(CompileInput{App: in, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// 明细的读谓词 = 父读谓词的 EXISTS 包装（含父的共享子句），参数按 argOffset 顺延（ADR-060、第 8.8 节）。
func TestCompositionReadPredicate(t *testing.T) {
	p := compileOrder(t, orderApp())
	f, err := p.ReadPredicate(Subject{UserID: userA, RoleIDs: []string{roleClerk}, DeptIDs: []string{deptA}}, "order_line", "t", 3)
	if err != nil {
		t.Fatal(err)
	}
	want := `EXISTS (SELECT 1 FROM "app_crm"."purchase_order" t_p WHERE t_p."id" = t."order" AND t_p."deleted_at" IS NULL AND ((t_p."owner_id" = $4::uuid) OR EXISTS (SELECT 1 FROM "app_crm_sys".record_share s WHERE s.object_id = 'obj_01JF8Z6X3T8ZK4MNT9Q2W7E4A1' AND s.record_id = t_p."id"`
	if !strings.HasPrefix(f.SQL, "("+want) {
		t.Fatalf("SQL = %s", f.SQL)
	}
	if strings.Contains(f.SQL, "$3") || len(f.Args) != 2 {
		t.Fatalf("参数编号：%s %v", f.SQL, f.Args)
	}
	// 父条目 rows = all：明细只要求父记录未删除
	f, err = p.ReadPredicate(Subject{UserID: userA, RoleIDs: []string{roleReader}}, "order_line", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.SQL, `(EXISTS (SELECT 1 FROM "app_crm"."purchase_order" t_p WHERE t_p."id" = t."order" AND t_p."deleted_at" IS NULL AND true)`) {
		t.Fatalf("SQL = %s", f.SQL)
	}
	// 无父读权限：false
	f, err = p.ReadPredicate(Subject{UserID: userA}, "order_line", "t", 0)
	if err != nil || f.SQL != "false" {
		t.Fatalf("SQL = %s %v", f.SQL, err)
	}
}

// 明细写权限 = 父 update（ADR-060）：create/update/delete/restore 都映射为父的 update 条目。
func TestCompositionWriteMapsToParentUpdate(t *testing.T) {
	p := compileOrder(t, orderApp())
	clerk := Subject{UserID: userA, RoleIDs: []string{roleClerk}}
	reader := Subject{UserID: userA, RoleIDs: []string{roleReader}}
	for _, a := range []string{"create", "update", "delete", "restore", "read"} {
		if !p.Allowed(clerk, "order_line", a) {
			t.Errorf("clerk 应可对明细 %s", a)
		}
	}
	for _, a := range []string{"create", "update", "delete"} {
		if p.Allowed(reader, "order_line", a) {
			t.Errorf("reader 不应可对明细 %s", a)
		}
	}
	if !p.Allowed(reader, "order_line", "read") {
		t.Error("reader 应可读明细")
	}
	c, err := p.ActionCheck(clerk, "order_line", "update", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Grants) != 1 || !strings.Contains(c.Columns[0], `t_p."owner_id" = $1::uuid`) || strings.Contains(c.Columns[0], "record_share") {
		t.Fatalf("columns = %v", c.Columns)
	}
	d, err := p.DecideCreate(context.Background(), "order_line", WriteInput{Subject: clerk})
	if err != nil || !d.Allowed || !d.Writable["qty"] || d.Writable["cost"] {
		t.Fatalf("DecideCreate = %+v %v", d, err)
	}
}

// 明细的角色条目只保留 fields 部分（deny / readOnly 作用于明细字段）。
func TestCompositionFieldRules(t *testing.T) {
	p := compileOrder(t, orderApp())
	rp, err := p.ReadPlan(Subject{UserID: userA, RoleIDs: []string{roleClerk}}, "order_line", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rp.Fields["cost"].Mode != FieldHidden || rp.Fields["qty"].Mode != FieldPlain {
		t.Fatalf("fields = %+v", rp.Fields)
	}
}

// 明细的角色条目写 rows 是编译错误；通配对象条目中的 rows 对明细忽略。
func TestCompositionRowsRejected(t *testing.T) {
	in := orderApp()
	in.Roles[0].Permissions[1].Rows = []RowInput{{Scope: "owner"}}
	if _, err := Compile(CompileInput{App: in, Engine: testEngine}); err == nil || !strings.Contains(err.Error(), "明细") {
		t.Fatalf("err = %v", err)
	}
	in = orderApp()
	in.Roles[1].Permissions[0].Rows = []RowInput{{Scope: "owner"}}
	compileOrder(t, in)
	// 嵌套组成（明细的父也是明细）是错误
	in = orderApp()
	in.Objects[0].Parent = &ParentInput{Object: "order_line", FK: "title"}
	if _, err := Compile(CompileInput{App: in, Engine: testEngine}); err == nil {
		t.Fatal("嵌套组成应报错")
	}
}

// 明细表的 RLS 策略：EXISTS 父记录（父表 RLS 在子查询中自动生效）。
func TestCompositionTablePolicy(t *testing.T) {
	p := compileOrder(t, orderApp())
	tp, err := p.TablePolicy("order_line")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tp.Using, `EXISTS (SELECT 1 FROM "app_crm"."purchase_order" p WHERE p."id" = "order")`) {
		t.Fatalf("Using = %s", tp.Using)
	}
}
