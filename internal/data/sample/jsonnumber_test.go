package sample

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// type: number 推断的 decimal（model.Field.JSONNumber）以数字收发：生成值与示例值都应是数字；
// 十进制字符串表示的 decimal / money 仍为字符串（第 5.5.4、10.4.3 节）。
func TestDecimalJSONRepresentation(t *testing.T) {
	obj := func(withInput bool) *model.Object {
		o := &model.Object{Name: "item", Fields: []*model.Field{text("name"),
			{ID: "fld_weight", Name: "weight", Title: "重量", Type: model.TypeDecimal, Scale: 2, JSONNumber: true},
			{ID: "fld_price", Name: "price", Title: "单价", Type: model.TypeDecimal, Scale: 2},
			{ID: "fld_amount", Name: "amount", Title: "金额", Type: model.TypeMoney, Scale: 2}},
			Required: []string{"name", "weight", "price", "amount"}}
		if withInput {
			o.CreateInput = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["name","weight","price","amount"],"properties":{
"name":{"type":"string"},"weight":{"type":"number","minimum":0},
"price":{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"},"amount":{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"},
"idempotency_key":{"type":"string"}}}`)
		}
		return o
	}
	for _, withInput := range []bool{true, false} {
		o := obj(withInput)
		app := &model.App{Key: "n", Objects: []*model.Object{o}}
		samples := map[string][]Record{"item": {
			{Fields: map[string]any{"name": "样例一", "weight": "12.5", "price": 3.5, "amount": 100}},
			{Fields: map[string]any{"name": "样例二", "weight": 7, "price": "8.00", "amount": "20.00"}},
		}}
		w := newValidatingWriter(t, app)
		res, err := Run(context.Background(), app, w, samples, testEnv(3), Options{PerObject: 20})
		if err != nil {
			t.Fatal(err)
		}
		if res.Created["item"] != 20 || res.Skipped["item"] != 0 {
			t.Fatalf("withInput=%v：%+v", withInput, res)
		}
		for i, rec := range w.records["item"] {
			if _, ok := rec["weight"].(float64); !ok {
				t.Fatalf("withInput=%v 第 %d 条：weight 应为数字，得到 %T %v", withInput, i, rec["weight"], rec["weight"])
			}
			for _, k := range []string{"price", "amount"} {
				if _, ok := rec[k].(string); !ok {
					t.Fatalf("withInput=%v 第 %d 条：%s 应为十进制字符串，得到 %T %v", withInput, i, k, rec[k], rec[k])
				}
			}
		}
		if r := w.records["item"][0]; r["weight"] != 12.5 || r["price"] != "3.50" || r["amount"] != "100.00" {
			t.Fatalf("示例值应按字段表示转换：%v", r)
		}
	}
}
