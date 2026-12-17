package data

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func balanceObject() *model.Object {
	return &model.Object{ID: "obj_bal", Name: "stock_balance", Fields: []*model.Field{
		{Name: "item", Type: model.TypeRef, Ref: &model.Ref{Object: "item"}},
		{Name: "batch_no", Type: model.TypeText},
		{Name: "qty", Type: model.TypeDecimal, Scale: 3},
		{Name: "amount", Type: model.TypeMoney, Scale: 2},
		{Name: "times", Type: model.TypeInteger},
		{Name: "last_in", Type: model.TypeDate},
	}}
}

// 过账 op 按（目标对象, key）排序，同一目标合并增量（十进制精确相加），保留每个源行的增量用于台账。
func TestMergePostingOps(t *testing.T) {
	bal := balanceObject()
	l1, l2, l3 := uuid.New(), uuid.New(), uuid.New()
	mk := func(item string, line uuid.UUID, qty string, set any) *postingOp {
		op := &postingOp{target: bal, key: map[string]any{"item": item, "batch_no": nil}, inc: map[string]string{"qty": qty},
			lines: []postingLine{{postingID: "pst_1", lineID: &line, deltas: map[string]string{"qty": qty}}}}
		if set != nil {
			op.set = map[string]any{"last_in": set}
		}
		op.keyText = keyText(op.key)
		return op
	}
	ops := mergePostingOps([]*postingOp{mk("B", l1, "1.500", "2026-01-01"), mk("A", l2, "2.000", nil), mk("B", l3, "-0.500", "2026-01-02")})
	if len(ops) != 2 {
		t.Fatalf("合并后 %d 个", len(ops))
	}
	if ops[0].key["item"] != "A" || ops[1].key["item"] != "B" {
		t.Fatalf("排序错误: %v %v", ops[0].key, ops[1].key)
	}
	b := ops[1]
	if b.inc["qty"] != "1.000" || len(b.lines) != 2 || b.set["last_in"] != "2026-01-02" {
		t.Fatalf("合并结果 %+v", b)
	}
	if b.lines[0].deltas["qty"] != "1.500" || b.lines[1].deltas["qty"] != "-0.500" {
		t.Fatalf("源行增量应保留: %+v", b.lines)
	}
}

// 冲销与转换的加锁顺序：按（目标对象稳定 ID, 记录 ID）排序，与台账查询的 ORDER BY 一致。
func TestSortPostingOpsByTargetID(t *testing.T) {
	a := &model.Object{ID: "obj_a"}
	b := &model.Object{ID: "obj_b"}
	id1 := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	id2 := uuid.MustParse("01900000-0000-7000-8000-000000000002")
	ops := []*postingOp{{target: b, id: id1}, {target: a, id: id2}, {target: a, id: id1}}
	sortByTargetID(ops)
	if ops[0].target != a || ops[0].id != id1 || ops[1].id != id2 || ops[2].target != b {
		t.Fatalf("顺序错误: %+v", ops)
	}
}

// 增量按目标字段的类型与小数位舍入（银行家舍入），整数字段拒绝小数，非有限数值报错。
func TestPostingDelta(t *testing.T) {
	bal := balanceObject()
	cases := []struct {
		field string
		v     any
		want  string
		err   bool
	}{
		{"amount", 0.1 + 0.2, "0.30", false},
		{"qty", int64(12), "12.000", false},
		{"qty", json.Number("12.3456"), "12.346", false},
		{"amount", "12.345", "12.34", false},
		{"amount", "-12.355", "-12.36", false},
		{"times", 3.0, "3", false},
		{"times", int64(-2), "-2", false},
		{"times", 2.5, "", true},
		{"qty", "abc", "", true},
		{"qty", nil, "", true},
	}
	for _, c := range cases {
		got, err := postingDelta(bal.Field(c.field), c.v)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("%s %v = %q, %v；期望 %q", c.field, c.v, got, err, c.want)
		}
	}
}

func TestDecimalHelpers(t *testing.T) {
	if got := negDecimal("12.50"); got != "-12.50" {
		t.Errorf("neg = %s", got)
	}
	if got := negDecimal("-3"); got != "3" {
		t.Errorf("neg = %s", got)
	}
	if got := negDecimal("0.000"); got != "0.000" {
		t.Errorf("neg 0 = %s", got)
	}
	if got := addDecimal("1.10", "-0.35", 2); got != "0.75" {
		t.Errorf("add = %s", got)
	}
	if c, err := cmpDecimal(int64(5), "4.999"); err != nil || c <= 0 {
		t.Errorf("cmp = %d %v", c, err)
	}
}

// 转换数量：不传时取剩余；超过剩余返回 rule_violated；剩余为 0 时跳过。
func TestConversionQuantity(t *testing.T) {
	q := func(req any, qty, conv any) (string, error) { return conversionQty(req, qty, conv, 3) }
	if got, err := q(nil, "10", "4"); err != nil || got != "6.000" {
		t.Fatalf("剩余 = %q %v", got, err)
	}
	if got, err := q(json.Number("2.5"), "10", nil); err != nil || got != "2.500" {
		t.Fatalf("指定 = %q %v", got, err)
	}
	if _, err := q(json.Number("7"), "10", "4"); contract.AsError(err).Code != contract.CodeRuleViolated {
		t.Fatalf("超过剩余应 rule_violated: %v", err)
	}
	if _, err := q(json.Number("0"), "10", "4"); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("数量须大于 0: %v", err)
	}
	if got, err := q(nil, int64(3), int64(3)); err != nil || got != "" {
		t.Fatalf("剩余为 0 应跳过: %q %v", got, err)
	}
}

func TestKeyTextStable(t *testing.T) {
	a := keyText(map[string]any{"b": nil, "a": "x"})
	b := keyText(map[string]any{"a": "x", "b": nil})
	if a != b || a != `{"a":"x","b":null}` {
		t.Fatalf("%s %s", a, b)
	}
}
