package schema

import (
	"context"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

type fakeDataKeys struct {
	apps []string
	err  error
}

func (f *fakeDataKeys) EnsureAppDataKey(_ context.Context, app string) error {
	f.apps = append(f.apps, app)
	return f.err
}

func modelWith(cols ...*physical.Column) *physical.Model {
	m := physical.Empty("crm")
	m.Tables["obj_1"] = &physical.Table{ObjectID: "obj_1", Name: "customer", Columns: cols}
	return m
}

// 目标模型含加密字段（盲索引列）时发布前确保应用数据密钥 dek_app_<key> 存在（第 5.5.10 节）。
func TestEnsureDataKey(t *testing.T) {
	ctx := context.Background()
	plain := modelWith(&physical.Column{FieldID: "fld_1", Name: "name", PGType: "text"})
	enc := modelWith(&physical.Column{FieldID: "fld_1", Name: "phone", PGType: "text"},
		&physical.Column{FieldID: "auto:bidx:fld_1", Name: "_bidx_x", PGType: "bytea"})

	f := &fakeDataKeys{}
	s := New(Deps{DataKeys: f})
	if err := s.ensureDataKey(ctx, "crm", plain); err != nil || len(f.apps) != 0 {
		t.Fatalf("无加密字段不应生成密钥：%v %v", err, f.apps)
	}
	if err := s.ensureDataKey(ctx, "crm", enc); err != nil || len(f.apps) != 1 || f.apps[0] != "crm" {
		t.Fatalf("应生成密钥：%v %v", err, f.apps)
	}
	f.err = errors.New("kek 不可用")
	if err := s.ensureDataKey(ctx, "crm", enc); err == nil {
		t.Fatal("错误应返回")
	}
	if err := New(Deps{}).ensureDataKey(ctx, "crm", enc); err == nil {
		t.Fatal("未注入 DataKeys 时含加密字段的发布应失败")
	}
	if err := New(Deps{}).ensureDataKey(ctx, "crm", plain); err != nil {
		t.Fatal(err)
	}
}
