package model

import (
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func testObject() *Object {
	return &Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", Name: "opportunity", Title: "商机", TitleField: "name",
		Fields: []*Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E4A1", Name: "name", Type: TypeText, NotNull: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E4A2", Name: "total", Type: TypeMoney},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E4A3", Name: "customer", Type: TypeRef, Ref: &Ref{Object: "customer"}},
		},
		Aliases: map[string]string{"title": "name"},
		Indexes: [][]string{{"total", "name"}},
	}
}

func TestObjectFieldIncludesSystemColumnsAndAliases(t *testing.T) {
	o := testObject()
	if f := o.Field("name"); f == nil || f.Name != "name" {
		t.Fatalf("name: %+v", f)
	}
	if f := o.Field("title"); f == nil || f.Name != "name" {
		t.Fatalf("别名 title 应解析为 name: %+v", f)
	}
	f := o.Field("updated_at")
	if f == nil || !f.System || f.Type != TypeDatetime || !f.NotNull {
		t.Fatalf("updated_at: %+v", f)
	}
	if f := o.Field("owner_id"); f == nil || f.Type != TypeUser || f.NotNull {
		t.Fatalf("owner_id: %+v", f)
	}
	if f := o.Field("_calc_rev"); f != nil {
		t.Fatalf("_calc_rev 不对外: %+v", f)
	}
	if o.Field("nope") != nil {
		t.Fatal("不存在的字段应为 nil")
	}
}

func TestIndexedFirstColumn(t *testing.T) {
	o := testObject()
	for name, want := range map[string]bool{"total": true, "name": false, "customer": true, "id": true,
		"owner_id": true, "updated_at": true, "created_at": true, "row_version": false} {
		if got := o.Indexed(name); got != want {
			t.Errorf("Indexed(%s) = %v, want %v", name, got, want)
		}
	}
}

func TestPGCastType(t *testing.T) {
	cases := map[LogicalType]string{TypeText: "text", TypeInteger: "bigint", TypeDecimal: "numeric", TypeMoney: "numeric",
		TypePercent: "numeric", TypeBoolean: "boolean", TypeDate: "date", TypeDatetime: "timestamptz", TypeTime: "time",
		TypeEnum: "text", TypeUser: "uuid", TypeRef: "uuid", TypeMultienum: "text[]", TypeMultiuser: "uuid[]", TypeJSON: "jsonb",
		TypeAutonumber: "text"}
	for lt, want := range cases {
		if got := lt.CastType(); got != want {
			t.Errorf("%s: %q want %q", lt, got, want)
		}
	}
	if TypeMultiref.HasColumn() || TypeMultifile.HasColumn() || !TypeFile.HasColumn() {
		t.Error("HasColumn")
	}
}

func TestAppNamesAndLocation(t *testing.T) {
	a := &App{Key: "crm", TimeZone: "Asia/Shanghai", Objects: []*Object{testObject()}}
	if a.Schema() != "app_crm" || a.SysSchema() != "app_crm_sys" || a.RWRole() != "zeokeel_app_crm_rw" {
		t.Fatal(a.Schema(), a.SysSchema(), a.RWRole())
	}
	if a.Object("opportunity") == nil || a.Object("x") != nil {
		t.Fatal("Object")
	}
	if a.ObjectByID("obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5") == nil {
		t.Fatal("ObjectByID")
	}
	loc := a.Location()
	if loc.String() != "Asia/Shanghai" {
		t.Fatal(loc)
	}
	if (&App{}).Location() != time.UTC {
		t.Fatal("默认 UTC")
	}
}

func TestReferencing(t *testing.T) {
	cust := &Object{ID: "obj_c", Name: "customer", TitleField: "name", Fields: []*Field{{Name: "name", Type: TypeText}}}
	opp := testObject()
	a := &App{Key: "crm", Objects: []*Object{opp, cust}}
	refs := a.Referencing("customer")
	if len(refs) != 1 || refs[0].Object != opp || refs[0].Field.Name != "customer" {
		t.Fatalf("%+v", refs)
	}
	// 跨应用引用指向的是其他应用的同名对象，不计入（第 5.5.3 节：无 FK、删除时不处理）。
	opp.Fields = append(opp.Fields, &Field{Name: "hr_customer", Type: TypeRef, Ref: &Ref{Object: "customer", App: "hr"}})
	if refs := a.Referencing("customer"); len(refs) != 1 {
		t.Fatalf("跨应用引用不应计入：%+v", refs)
	}
	if (&Ref{Object: "x"}).CrossApp() || !(&Ref{Object: "x", App: "hr"}).CrossApp() || (*Ref)(nil).CrossApp() {
		t.Fatal("CrossApp")
	}
}

func TestRollupsOverAndTransition(t *testing.T) {
	line := &Object{ID: "obj_l", Name: "line", Fields: []*Field{
		{Name: "opportunity", Type: TypeRef, Ref: &Ref{Object: "opportunity"}},
		{Name: "subtotal", Type: TypeMoney},
	}}
	opp := testObject()
	sum := &Field{ID: "fld_sum", Name: "lines_total", Type: TypeMoney,
		Rollup: &Rollup{Child: "line", ChildRef: "opportunity", Aggregate: "sum", Field: "subtotal", Function: "rollup_x_y"}}
	opp.Fields = append(opp.Fields, sum)
	opp.StateMachine = &StateMachine{Field: "stage", Initial: "lead", Transitions: []*Transition{{Name: "win", From: []string{"quoting"}, To: "won"},
		{Name: "lose", From: []string{"*"}, To: "lost"}}}
	a := &App{Key: "crm", Objects: []*Object{opp, line}}
	rs := a.RollupsOver("line")
	if len(rs) != 1 || rs[0].Object != opp || rs[0].Field != sum {
		t.Fatalf("%+v", rs)
	}
	if len(a.RollupsOver("opportunity")) != 0 {
		t.Fatal("opportunity 没有被汇总")
	}
	if !sum.Computed() {
		t.Fatal("汇总字段是计算字段")
	}
	if opp.Transition("win") == nil || opp.Transition("nope") != nil {
		t.Fatal("Transition")
	}
	win, lose := opp.Transition("win"), opp.Transition("lose")
	if !win.AllowsFrom("quoting") || win.AllowsFrom("lead") || !lose.AllowsFrom("won") || lose.AllowsFrom("lost") {
		t.Fatal("AllowsFrom")
	}
	if (&Field{Type: TypeMultifile}).FileMaxCount() != 20 || (&Field{Type: TypeMultifile, MaxCount: 3}).FileMaxCount() != 3 {
		t.Fatal("FileMaxCount")
	}
}

// 测试环境（第 6.20 节）：存储键 <sk> = <key>_test。
func TestAppTestEnvNames(t *testing.T) {
	a := &App{Key: "crm", Env: contract.EnvTest}
	if a.SK() != "crm_test" || a.Schema() != "app_crm_test" || a.SysSchema() != "app_crm_test_sys" || a.RWRole() != "zeokeel_app_crm_test_rw" {
		t.Fatalf("%s %s %s %s", a.SK(), a.Schema(), a.SysSchema(), a.RWRole())
	}
	if a.Ref() != "crm@test" {
		t.Fatalf("Ref = %q", a.Ref())
	}
	p := &App{Key: "crm"}
	if p.Ref() != "crm" {
		t.Fatalf("Ref = %q", p.Ref())
	}
	if p.SK() != "crm" || p.Schema() != "app_crm" || p.RWRole() != "zeokeel_app_crm_rw" {
		t.Fatal(p.Schema())
	}
}

// BusinessKeys：自动编号字段与单字段 unique 索引字段（去重，按字段顺序；标题字段除外不受影响），用于导入时按编号解析关联（第 7.12.1 节）。
func TestBusinessKeys(t *testing.T) {
	o := &Object{Name: "customer", TitleField: "name", Fields: []*Field{
		{Name: "name", Type: TypeText},
		{Name: "code", Type: TypeAutonumber, Autonumber: &Autonumber{Format: "C{seq:4}"}},
		{Name: "tax_no", Type: TypeText},
		{Name: "gone", Type: TypeText},
	}, UniqueKeys: []string{"tax_no", "code", "missing"}}
	if got := o.BusinessKeys(); len(got) != 2 || got[0].Name != "code" || got[1].Name != "tax_no" {
		t.Fatalf("%v", got)
	}
	if got := (&Object{Fields: []*Field{{Name: "a", Type: TypeText}}}).BusinessKeys(); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}
