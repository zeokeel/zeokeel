package adapt

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// TestDataModelTrashDays：retention.trashDays 进入数据模型（软删除记录清理，第 7.8 节），默认 30。
func TestDataModelTrashDays(t *testing.T) {
	if a := fixtureDataModel(t); a.TrashDays != 30 {
		t.Fatalf("默认 TrashDays = %d", a.TrashDays)
	}
	app := fixtureApp(t, nil)
	days := 90
	app.Application.Spec.Retention = &dsl.Retention{TrashDays: &days}
	a, err := DataModel(app, fixtureModel(t, app), 1, "paas.example.com", "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	if a.TrashDays != 90 {
		t.Fatalf("TrashDays = %d", a.TrashDays)
	}
}
