package schema

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// 摘要中各资源种类的中文名与顺序（对象、字段在最前）。
var summaryKinds = []struct{ kind, label string }{
	{"Form", "表单"}, {"View", "视图"}, {"Navigation", "导航"}, {"Role", "角色"}, {"Workflow", "流程"},
	{"Approval", "审批"}, {"Action", "操作"}, {"Script", "脚本"}, {"Prompt", "提示词"}, {"Connector", "连接器"},
	{"Application", "应用设置"},
}

var changeVerbs = []struct{ change, verb string }{{"added", "新增"}, {"modified", "修改"}, {"removed", "删除"}}

// publishSummary 生成面向业务用户的一句话发布摘要（第 6.6 节、第 12.4 节，ADR-040）：变更数量来自资源级差异与计划中的字段操作，
// 对已有数据的影响来自操作种类。不含表名、列名、SQL 与内部 ID；无法可靠估计耗时，不给出时间。
func publishSummary(changes []ResourceChange, p *plan.Plan) string {
	count := map[string]map[string]int{} // kind → change → 数量
	for _, c := range changes {
		if count[c.Kind] == nil {
			count[c.Kind] = map[string]int{}
		}
		count[c.Kind][c.Change]++
	}
	var ops []diff.Op
	if p != nil {
		ops = p.Ops
	}
	fields := fieldChanges(ops)
	var parts []string
	add := func(m map[string]int, label string) {
		for _, v := range changeVerbs {
			if n := m[v.change]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d 个%s", v.verb, n, label))
			}
		}
	}
	obj := map[string]int{"added": count["Object"]["added"], "removed": count["Object"]["removed"]}
	if fields["added"]+fields["modified"]+fields["removed"] == 0 {
		obj["modified"] = count["Object"]["modified"] // 字段没有变化时对象的修改（标题、权限等）单独计数
	}
	add(obj, "对象")
	add(fields, "字段")
	for _, k := range summaryKinds {
		add(count[k.kind], k.label)
	}
	if len(parts) == 0 {
		return "本次发布：没有变更。"
	}
	var trash, convert, recalc bool
	for _, op := range ops {
		switch op.Kind {
		case diff.DropColumn, diff.DropTable, diff.DropM2M:
			trash = true
		case diff.AlterType, diff.NarrowType, diff.AddNotNull, diff.RemoveEnumOptions:
			convert = true
		case diff.RecalcTable:
			recalc = true
		}
	}
	var impact []string
	if trash {
		impact = append(impact, "删除的数据进入回收站，可恢复")
	}
	if convert {
		impact = append(impact, "会检查并转换已有数据")
	}
	if len(impact) == 0 {
		impact = append(impact, "不影响已有数据")
	}
	s := "本次发布：" + strings.Join(parts, "、") + "，" + strings.Join(impact, "；")
	if recalc {
		s += "；发布后在后台重新计算已有记录的计算字段"
	}
	s += "。"
	if p != nil && len(p.Blocked) > 0 {
		s += fmt.Sprintf("当前有 %d 项问题阻止发布，详见技术详情。", len(p.Blocked))
	}
	return s
}

// fieldChanges 按字段（稳定 ID，缺少时按表与列）统计新增、修改、删除的字段数；新建对象的字段不单独计数。
func fieldChanges(ops []diff.Op) map[string]int {
	state := map[string]string{}
	for _, op := range ops {
		var ch string
		switch op.Kind {
		case diff.AddColumn, diff.AddColumnNotNull:
			ch = "added"
		case diff.DropColumn:
			ch = "removed"
		case diff.RenameColumn, diff.SetDefault, diff.DropDefault, diff.AlterType, diff.AddNotNull, diff.DropNotNull,
			diff.RemoveEnumOptions, diff.NarrowType:
			ch = "modified"
		default:
			continue
		}
		key := op.FieldID
		if key == "" {
			key = op.Table + "." + op.Column
		}
		if prev := state[key]; prev == "" || prev == "modified" {
			state[key] = ch // 新增、删除优先于修改
		}
	}
	out := map[string]int{}
	for _, ch := range state {
		out[ch]++
	}
	return out
}

// confirmPreview 是 dsl.publish 确认页的预览：第一段为摘要，空行之后为技术详情（迁移计划说明，第 12.4 节）。
func confirmPreview(r *PlanResult) string {
	return r.Summary + "\n\n" + r.Text
}
