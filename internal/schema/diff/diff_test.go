package diff_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func input(t *testing.T, oldSrc, newSrc string) diff.Input {
	t.Helper()
	in := diff.Input{Cur: physical.Empty(st.Key)}
	if oldSrc != "" {
		in.CurApp = st.App(t, oldSrc)
		m, err := physical.Compile(in.CurApp, physical.Options{Key: st.Key, Content: st.Content(t, oldSrc), Policies: st.RolePolicies{}})
		if err != nil {
			t.Fatal(err)
		}
		in.Cur = m
	}
	in.TargetApp = st.App(t, newSrc)
	m, err := physical.Compile(in.TargetApp, physical.Options{Key: st.Key, Content: st.Content(t, newSrc), Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	in.Target = m
	return in
}

func kinds(ops []diff.Op) []string {
	var out []string
	for _, o := range ops {
		s := string(o.Kind) + " " + o.Table
		if o.Column != "" {
			s += "." + o.Column
		}
		if o.Index != nil {
			s += " " + o.Index.Name
		}
		out = append(out, s)
	}
	return out
}

func check(t *testing.T, oldSrc, newSrc string, want ...string) []diff.Op {
	t.Helper()
	ops := diff.Diff(input(t, oldSrc, newSrc))
	if got := kinds(ops); !reflect.DeepEqual(got, want) {
		t.Fatalf("操作:\n%s\n期望:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	return ops
}

var base = st.Join(st.Application, st.Customer)
var withOpp = st.Join(st.Application, st.Customer, st.Opportunity)

func TestCreateObjects(t *testing.T) {
	check(t, "", base, "create_table customer")
	ops := check(t, base, withOpp, "create_table opportunity", "add_foreign_key opportunity.customer")
	if !ops[1].NewTable || ops[1].FK == nil || ops[1].FK.RefTable != "customer" {
		t.Fatalf("新表的外键 = %+v", ops[1])
	}
	if ops[0].ObjectID != st.OppID || ops[0].Target == nil || ops[0].Target.Name != "opportunity" {
		t.Fatalf("create_table = %+v", ops[0])
	}
}

func TestNoStorageChange(t *testing.T) {
	check(t, base, st.Replace(base, "title: 客户\n", "title: 顾客\n"))
}

func TestColumns(t *testing.T) {
	phone := "      phone: {type: string, title: 电话, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	withPhone := base + phone
	ops := check(t, base, withPhone, "add_column customer.phone")
	if ops[0].Col == nil || ops[0].Col.FieldID != st.CustPhoneID {
		t.Fatalf("add_column = %+v", ops[0])
	}
	nn := base + "      phone: {type: string, title: 电话, default: x, x-zeokeel-db: {notNull: true}, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	check(t, base, nn, "add_column_not_null customer.phone")
	check(t, withPhone, base, "drop_column customer.phone")
	ops = check(t, withPhone, strings.Replace(withPhone, "phone:", "mobile:", 1), "rename_column customer.mobile")
	if ops[0].OldName != "phone" || ops[0].NewName != "mobile" {
		t.Fatalf("rename = %+v", ops[0])
	}
	check(t, withPhone, strings.Replace(withPhone, "title: 电话,", "title: 电话, default: x,", 1), "set_default customer.phone")
	check(t, strings.Replace(withPhone, "title: 电话,", "title: 电话, default: x,", 1), withPhone, "drop_default customer.phone")
	check(t, withPhone, strings.Replace(withPhone, "title: 电话,", "title: 电话, default: x, x-zeokeel-db: {notNull: true},", 1), "set_default customer.phone", "add_not_null customer.phone")
	check(t, strings.Replace(withPhone, "title: 电话,", "title: 电话, x-zeokeel-db: {notNull: true},", 1), withPhone, "drop_not_null customer.phone")
}

func TestTypeChange(t *testing.T) {
	old := withOpp
	ops := check(t, old, strings.Replace(old, "x-zeokeel-type: money,", "x-zeokeel-type: money, x-zeokeel-precision: 20,", 1),
		"alter_type opportunity.amount")
	if ops[0].OldCol.PGType != "numeric(18,2)" || ops[0].Col.PGType != "numeric(20,2)" || ops[0].OldLogical != dsl.TypeMoney || ops[0].NewLogical != dsl.TypeMoney {
		t.Fatalf("alter_type = %+v", ops[0])
	}
	// text → longtext 物理类型不变：不是存储变更。
	check(t, base, strings.Replace(base, "maxLength: 200,", "maxLength: 200, x-zeokeel-type: longtext,", 1))
}

func TestRenameAndDropObject(t *testing.T) {
	ops := check(t, withOpp, strings.Replace(withOpp, "name: opportunity", "name: deal", 1), "rename_table deal")
	if ops[0].OldName != "opportunity" || ops[0].NewName != "deal" {
		t.Fatalf("rename_table = %+v", ops[0])
	}
	check(t, withOpp, base, "drop_table opportunity")
}

func TestIndexes(t *testing.T) {
	noIdx := strings.Replace(withOpp, `  indexes:
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420, fields: [customer, stage]}
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E421, fields: [name], unique: true}
`, "", 1)
	check(t, noIdx, withOpp, "create_index opportunity ix_t9q2w7e410_t9q2w7e420", "create_unique_index opportunity ux_t9q2w7e410_t9q2w7e421")
	check(t, withOpp, noIdx, "drop_index opportunity ix_t9q2w7e410_t9q2w7e420", "drop_index opportunity ux_t9q2w7e410_t9q2w7e421")
	changed := strings.Replace(withOpp, "fields: [customer, stage]}", "fields: [stage]}", 1)
	check(t, withOpp, changed, "drop_index opportunity ix_t9q2w7e410_t9q2w7e420", "create_index opportunity ix_t9q2w7e410_t9q2w7e420")
}

func TestNewRefColumnOnExistingTable(t *testing.T) {
	ref := "      owner2: {type: string, format: uuid, title: 关联, x-zeokeel-ref: {object: customer}, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	ops := check(t, base, base+ref, "add_column customer.owner2", "create_index customer ix_t9q2w7e401_t9q2w7e404", "add_foreign_key customer.owner2")
	if ops[2].NewTable || !ops[2].NewColumn {
		t.Fatalf("新列上的外键 = %+v", ops[2])
	}
}

func TestPolicyAndEnum(t *testing.T) {
	check(t, withOpp, st.Join(withOpp, st.RoleSales), "alter_policy customer", "alter_policy opportunity")
	ops := check(t, withOpp, strings.Replace(withOpp, "enum: [lead, won, lost], default: lead", "enum: [lead, won], default: lead", 1),
		"remove_enum_options opportunity.stage")
	if !reflect.DeepEqual(ops[0].Removed, []string{"lost"}) {
		t.Fatalf("removed = %v", ops[0].Removed)
	}
}

// 已有表新增引用字段、指向本次新建的对象时，外键必须排在新表建表之后（demo 测试版同步失败：
// supplier.onboarding → 新建的 supplier_onboarding，外键排在建表之前，执行时报 relation does not exist）。
func TestExistingTableFKToNewTableAfterCreate(t *testing.T) {
	ref := "      latest_opp: {type: string, format: uuid, title: 最近商机, x-zeokeel-ref: {object: opportunity}, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	ops := diff.Diff(input(t, base, st.Join(st.Application, st.Customer+ref, st.Opportunity)))
	created, fk := -1, -1
	for i, o := range ops {
		if o.Kind == diff.CreateTable && o.Table == "opportunity" {
			created = i
		}
		if o.Kind == diff.AddForeignKey && o.Table == "customer" {
			fk = i
		}
	}
	if created < 0 || fk < 0 {
		t.Fatalf("应有建表与外键：%v", kinds(ops))
	}
	if fk < created {
		t.Fatalf("customer 上指向新表的外键应在 opportunity 建表之后：%v", kinds(ops))
	}
}

// 被引用的表改名时，引用它的外键不算变化（按对象稳定 ID 比较，PG 中外键引用随改名自动跟随，ADR-466）；
// 外键改为指向另一个对象时仍是变化。
func TestRenamedRefTableKeepsForeignKey(t *testing.T) {
	renamed := strings.ReplaceAll(strings.Replace(withOpp, "  name: customer\n", "  name: client\n", 1), "{object: customer}", "{object: client}")
	check(t, withOpp, renamed, "rename_table client")
	buddy := "      buddy: {type: string, format: uuid, title: 关联, x-zeokeel-ref: {object: customer}, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	old := st.Join(st.Application, st.Customer+buddy, st.Opportunity)
	check(t, old, strings.Replace(old, "{object: customer}, x-zeokeel-id: "+st.CustPhoneID, "{object: opportunity}, x-zeokeel-id: "+st.CustPhoneID, 1),
		"drop_foreign_key customer.buddy", "add_foreign_key customer.buddy")
}
