package data

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 对象很多的应用（2000 个对象），评论能力的 inputSchema 仍不超过 8 KB：对象名不再全部列进 enum（ADR-511）。
func TestCommentCapabilitiesLargeApp(t *testing.T) {
	for _, n := range []int{3, 2000} {
		app := &model.App{Key: "crm"}
		for i := 0; i < n; i++ {
			app.Objects = append(app.Objects, &model.Object{Name: fmt.Sprintf("object_number_%d", i)})
		}
		specs := (&Service{}).commentCapabilities(app)
		if len(specs) != 3 {
			t.Fatalf("%d 个对象：能力数 %d", n, len(specs))
		}
		for _, sp := range specs {
			// 注册表的上限（第 10.4.3 节）；data 不能依赖 registry（第 3.3 节），这里直接比较大小
			if len(sp.Input) > 8<<10 || !json.Valid(sp.Input) {
				t.Errorf("%d 个对象：%s 的 inputSchema %d 字节", n, sp.ID, len(sp.Input))
			}
		}
	}
}
