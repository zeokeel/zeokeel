package data

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 流转 guard 可用跨对象变量 ref / children（规格第 7.5 节第 8 步、第 7.5.1 节，ADR-062）；children 的成本上界取组成关系的 maxItems。
func TestTransitionGuardCrossObject(t *testing.T) {
	f := newStockFixture(t)
	out := f.app.Object("stock_out")
	confirm := out.Transition("confirm")
	confirm.Guard = "children.lines.size() > 0 && children.lines.all(l, has(l.qty) && l.qty > 0.0 && has(l.item)) && !(has(ref.warehouse.allow_negative) && ref.warehouse.allow_negative)"
	confirm.GuardMessage = "出库明细数量必须大于 0，且不能从寄售仓出库"
	out.RefDeps = map[string][]string{"warehouse": {"allow_negative"}}
	out.ChildDeps = map[string][]string{"lines": {"qty"}}

	// 先入库，保证库存足够
	in, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "IN-1", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "10"})
	if err := f.transition(t, adminUser, "stock_in", in, "confirm"); err != nil {
		t.Fatal(err)
	}

	// 没有明细：guard 为假
	empty, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT-0", "warehouse": f.wh})
	if err := f.transition(t, adminUser, "stock_out", empty, "confirm"); codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "寄售仓") {
		t.Fatalf("无明细应被 guard 拒绝：%v", err)
	}
	// 明细数量为 0：children.all 为假
	zero, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT-1", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "0"})
	if err := f.transition(t, adminUser, "stock_out", zero, "confirm"); codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("数量 0 应被拒绝：%v", err)
	}
	// ref.warehouse.allow_negative 为真：拒绝
	neg, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT-2", "warehouse": f.whNeg}, rec{"item": f.itemA, "qty": "1"})
	if err := f.transition(t, adminUser, "stock_out", neg, "confirm"); codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("寄售仓应被拒绝：%v", err)
	}
	// 满足：通过并过账
	ok, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT-3", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "3"})
	if err := f.transition(t, adminUser, "stock_out", ok, "confirm"); err != nil {
		t.Fatalf("应通过：%v", err)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "7.000" {
		t.Fatalf("余额 = %s", got)
	}
}
