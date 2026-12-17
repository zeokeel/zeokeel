package diff_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func find(ops []diff.Op, k diff.Kind) *diff.Op {
	for i := range ops {
		if ops[i].Kind == k {
			return &ops[i]
		}
	}
	return nil
}

// text → enum、longtext → text：列类型不变，只需预检（第 6.6.2 节无损白名单）。
func TestNarrowType(t *testing.T) {
	base := st.Join(st.Application, st.Customer)
	old := base + "      note: {type: string, title: 备注, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	ops := diff.Diff(input(t, old, strings.Replace(old, "title: 备注,", "title: 备注, enum: [a, b],", 1)))
	op := find(ops, diff.NarrowType)
	if op == nil || strings.Join(op.Allowed, ",") != "a,b" || op.NewLogical != "enum" {
		t.Fatalf("text → enum: %+v", ops)
	}
	lt := strings.Replace(old, "title: 备注,", "title: 备注, x-zeokeel-type: longtext,", 1)
	ops = diff.Diff(input(t, lt, strings.Replace(old, "title: 备注,", "title: 备注, maxLength: 20,", 1)))
	if op := find(ops, diff.NarrowType); op == nil || op.MaxLength != 20 {
		t.Fatalf("longtext → text: %+v", ops)
	}
	// enum → text 不需要预检。
	if ops := diff.Diff(input(t, strings.Replace(old, "title: 备注,", "title: 备注, enum: [a, b],", 1), old)); find(ops, diff.NarrowType) != nil {
		t.Fatalf("enum → text: %+v", ops)
	}
}

// 计算字段新增或定义变化：CalcRev 增加的表产生 recalc_table（发布后回填，第 6.11.1 节）。
func TestRecalcTable(t *testing.T) {
	base := st.Join(st.Application, st.Customer)
	in := input(t, base, base+"      score: {type: integer, title: 分, readOnly: true, x-zeokeel-formula: \"1\", x-zeokeel-id: "+st.CustPhoneID+"}\n")
	m, err := physical.Compile(in.TargetApp, physical.Options{Key: st.Key, Content: st.Content(t, base), Policies: st.RolePolicies{}, Prev: in.Cur})
	if err != nil {
		t.Fatal(err)
	}
	in.Target = m
	op := find(diff.Diff(in), diff.RecalcTable)
	if op == nil || op.Table != "customer" || op.CalcRev != 1 {
		t.Fatalf("recalc = %+v", op)
	}
}

// 删除字段、对象时携带 DSL 片段（trash.definition，用于恢复）。
func TestDropDefinitions(t *testing.T) {
	base := st.Join(st.Application, st.Customer)
	old := base + "      note: {type: string, title: 备注, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	op := find(diff.Diff(input(t, old, base)), diff.DropColumn)
	var def struct {
		Object, Field string
		Schema        map[string]any
	}
	if op == nil || json.Unmarshal(op.Definition, &def) != nil || def.Object != "customer" || def.Field != "note" || def.Schema["title"] != "备注" {
		t.Fatalf("drop column definition = %s", op.Definition)
	}
	withOpp := st.Join(st.Application, st.Customer, st.Opportunity)
	op = find(diff.Diff(input(t, withOpp, base)), diff.DropTable)
	var tdef struct{ Source string }
	if op == nil || json.Unmarshal(op.Definition, &tdef) != nil || !strings.Contains(tdef.Source, "name: opportunity") {
		t.Fatalf("drop table definition = %s", op.Definition)
	}
}

// onDelete 只影响运行时（物理 FK 一律 RESTRICT）：不产生存储变更。
func TestOnDeleteNonStorage(t *testing.T) {
	withOpp := st.Join(st.Application, st.Customer, st.Opportunity)
	ops := diff.Diff(input(t, withOpp, strings.Replace(withOpp, "x-zeokeel-ref: {object: customer}", "x-zeokeel-ref: {object: customer, onDelete: cascade}", 1)))
	if len(ops) != 0 {
		t.Fatalf("ops = %v", kinds(ops))
	}
}

// 汇总函数（第 7.7 节）：新增或定义变化 → create_function（CREATE OR REPLACE），删除 → drop_function；排在其他操作之后。
func TestRollupFunctionOps(t *testing.T) {
	plain := st.Join(st.Application, st.Customer, st.Opportunity)
	rolled := st.Join(st.Application, st.CustomerRollups(), st.Opportunity)
	ops := diff.Diff(input(t, plain, rolled))
	var creates []string
	for _, op := range ops {
		if op.Kind == diff.CreateFunction {
			creates = append(creates, op.FieldID)
			if op.Function == nil || op.Table != "customer" || op.ObjectID != st.CustomerID {
				t.Fatalf("op = %+v", op)
			}
		}
	}
	if len(creates) != 2 || ops[len(ops)-1].Kind != diff.CreateFunction {
		t.Fatalf("新增汇总字段应创建函数且排在最后: %+v", ops)
	}
	if ops := diff.Diff(input(t, rolled, rolled)); len(ops) != 0 {
		t.Fatalf("定义不变时没有操作: %+v", ops)
	}
	changed := strings.Replace(rolled, "child.stage == 'won'", "child.stage == 'lost'", 1)
	ops = diff.Diff(input(t, rolled, changed))
	if op := find(ops, diff.CreateFunction); op == nil || op.FieldID != st.CustOppTotalID || !strings.Contains(op.Function.Definition, "'lost'") {
		t.Fatalf("定义变化应重建函数: %+v", ops)
	}
	// 父对象改名：函数体中的表名变化，重建函数。
	renamed := strings.Replace(strings.Replace(rolled, "name: customer\n", "name: client\n", 1), "x-zeokeel-ref: {object: customer}", "x-zeokeel-ref: {object: client}", 1)
	if op := find(diff.Diff(input(t, rolled, renamed)), diff.CreateFunction); op == nil || !strings.Contains(op.Function.Definition, `"client"`) {
		t.Fatalf("改名应重建函数")
	}
	ops = diff.Diff(input(t, rolled, plain))
	var drops int
	for _, op := range ops {
		if op.Kind == diff.DropFunction {
			drops++
			if op.Function == nil || op.Table != "customer" {
				t.Fatalf("op = %+v", op)
			}
		}
	}
	if drops != 2 {
		t.Fatalf("删除汇总字段应删除函数: %+v", ops)
	}
}
