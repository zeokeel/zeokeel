package schema

import (
	"fmt"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// biRebuild 为目标物理模型生成 BI 视图（Model.BIViews）并返回与当前模型比较得到的重建计划（第 6.18 节）。
func biRebuild(key string, app *dsl.App, cur, target *physical.Model) (*bi.Plan, error) {
	vs, err := bi.Views(app, target)
	if err != nil {
		return nil, fmt.Errorf("生成 BI 视图: %w", err)
	}
	target.BIViews = vs
	return bi.PlanRebuild(key, cur, target, bi.Enabled(app))
}
