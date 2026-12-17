package data

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

func externalModel(key string) *model.App {
	app := testModel(key)
	o := &model.Object{ID: "obj_legacy", Name: "legacy", Title: "旧客户", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_l1", Name: "name", Title: "名称", Type: model.TypeText, NotNull: true},
			{ID: "fld_l2", Name: "level", Title: "等级", Type: model.TypeEnum, Enum: []string{"A", "B", "C"}},
			{ID: "fld_l3", Name: "balance", Title: "余额", Type: model.TypeDecimal, Scale: 2},
			{ID: "fld_l4", Name: "local_ts", Title: "本地时间", Type: model.TypeDatetime},
			{ID: "fld_l5", Name: "qty", Title: "数量", Type: model.TypeInteger},
		},
		Disabled: []string{"create", "update", "assign", "delete", "restore", "history", "share", "unshare", "shares",
			"bulk_update", "bulk_transition", "bulk_delete", "import", "export"},
		RecordOutput: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},` +
			`"level":{"type":"string"},"balance":{"type":"string"},"local_ts":{"type":"string","format":"date-time"},"qty":{"type":"integer"},` +
			`"_truncated":{"type":"array","items":{"type":"string"}}}}`),
		External: &model.External{Connection: "local", Schema: "legacy_" + key, Table: "customer_master", Key: "cust_no", KeyType: "int8",
			Columns: map[string]string{"name": "varchar", "level": "cust_level", "balance": "numeric", "local_ts": "timestamp", "qty": "int4"}},
	}
	app.Objects = append(app.Objects, o)
	return app
}

// 外部对象只生成只读能力；get 的 id 不限定为 uuid；示例不引用外部对象没有的系统列（第 10.9.6 节）。
func TestExternalObjectCapabilities(t *testing.T) {
	svc := New(Deps{})
	app := externalModel("crm")
	specs, err := svc.ObjectCapabilities(app, app.Object("legacy"))
	if err != nil {
		t.Fatal(err)
	}
	if got := specIDs(specs); !slices.Equal(got, []string{"crm.legacy.query", "crm.legacy.get", "crm.legacy.aggregate"}) {
		t.Fatalf("specs = %v", got)
	}
	for _, s := range specs {
		for _, ex := range s.Examples {
			mustValidate(t, s.Input, string(ex.Input))
		}
	}
	mustValidate(t, specs[1].Input, `{"id":"1001"}`)
}
