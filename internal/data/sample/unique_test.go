package sample

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// uniqueWriter 模拟唯一索引：同一对象中 UniqueKeys 字段的值重复时返回冲突（写入管道的唯一约束冲突）。
type uniqueWriter struct {
	app  *model.App
	seen map[string]bool
}

func (w *uniqueWriter) Create(_ context.Context, object string, values map[string]any) (uuid.UUID, error) {
	for _, k := range w.app.Object(object).UniqueKeys {
		key := fmt.Sprintf("%s.%s=%v", object, k, values[k])
		if w.seen[key] {
			return uuid.Nil, contract.Errorf(contract.CodeConflict, "数据已存在（唯一约束冲突）")
		}
	}
	for _, k := range w.app.Object(object).UniqueKeys {
		w.seen[fmt.Sprintf("%s.%s=%v", object, k, values[k])] = true
	}
	return uuid.New(), nil
}

func (w *uniqueWriter) Update(context.Context, string, uuid.UUID, map[string]any) error { return nil }
func (w *uniqueWriter) IDs(context.Context, string, int) ([]uuid.UUID, error)           { return nil, nil }

// 唯一字段（只含一个字段的 unique 索引）取值池很小（如 itsm 的 "类别名称" 只有 8 个候选，示例数据已用掉一部分）时，
// 生成的记录不与已写入的值重复：池用尽后加序号区分，不因唯一约束冲突而跳过（第 6.20.5 节）。
func TestUniqueKeyValuesDoNotCollide(t *testing.T) {
	names := []string{"电脑故障", "打印机与外设", "新电脑领用", "办公软件", "业务系统", "软件安装申请", "网络连接", "VPN", "账号开通", "密码重置", "权限申请", "会议室设备", "其他问题"}
	for seed := uint64(1); seed <= 20; seed++ {
		o := &model.Object{Name: "service_category", Title: "服务类别", UniqueKeys: []string{"name"},
			Fields: []*model.Field{{ID: "fld_name", Name: "name", Title: "类别名称", Type: model.TypeText}}}
		app := &model.App{Key: "tp09", Objects: []*model.Object{o}}
		var recs []Record
		for i, n := range names {
			recs = append(recs, Record{ID: fmt.Sprintf("sc%d", i), Fields: map[string]any{"name": n}})
		}
		w := &uniqueWriter{app: app, seen: map[string]bool{}}
		res, err := Run(context.Background(), app, w, map[string][]Record{"service_category": recs}, testEnv(seed), Options{PerObject: 40})
		if err != nil {
			t.Fatal(err)
		}
		if res.Skipped["service_category"] != 0 || res.Created["service_category"] != 40 {
			t.Fatalf("seed %d：%+v", seed, res)
		}
	}
}
