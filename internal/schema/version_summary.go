package schema

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// versionSummary 生成版本历史中一个已发布版本的业务语言摘要（ADR-040、ADR-043）：与上一版本的资源级差异，
// 加上该版本迁移计划中的字段操作；计划缺失或无法解析时只按资源差异计数。历史计划中的阻止项不计入。
func versionSummary(prev, cur, planJSON json.RawMessage) string {
	var p *plan.Plan
	if len(planJSON) > 0 {
		var x plan.Plan
		if json.Unmarshal(planJSON, &x) == nil {
			x.Blocked = nil
			p = &x
		}
	}
	return publishSummary(resourceChanges(prev, cur), p)
}

// summarizeVersions 为版本历史的每一项填入 summary（读取该版本与上一版本的内容、迁移计划）。
func summarizeVersions(ctx context.Context, tx store.DBTX, n store.AppNames, vs []*Version) error {
	for _, v := range vs {
		if v.VersionNo == nil {
			continue
		}
		full, err := sysdb.GetVersion(ctx, tx, n, *v.VersionNo)
		if err != nil {
			return fmt.Errorf("读取版本 %d: %w", *v.VersionNo, err)
		}
		var prev json.RawMessage
		parent := *v.VersionNo - 1
		if v.ParentNo != nil {
			parent = *v.ParentNo
		}
		if parent > 0 {
			if pv, err := sysdb.GetVersion(ctx, tx, n, parent); err == nil {
				prev = pv.Content
			}
		}
		var pj json.RawMessage
		if v.MigrationID != nil {
			if m, err := sysdb.GetMigration(ctx, tx, n, *v.MigrationID); err == nil {
				pj = m.Plan
			}
		}
		v.Summary = versionSummary(prev, full.Content, pj)
	}
	return nil
}
