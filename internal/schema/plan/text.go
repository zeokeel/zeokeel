package plan

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
)

// bounded: 只读常量表，初始化后不再写入。
var phaseLabel = map[Phase]string{
	PhasePreflight: "预检（只读）",
	PhaseExpand:    "expand（与旧运行时兼容的扩展）",
	PhaseOnline:    "online（不持有长时间锁）",
	PhaseSwitch:    "switch（切换并发布）",
	PhaseBackfill:  "backfill（发布后回填）",
	PhaseContract:  "contract（收缩）",
	PhasePurge:     "purge（物理删除回收站中的数据）",
}

// Describe 返回操作的中文说明。
func Describe(op diff.Op) string {
	col := op.Table + "." + op.Column
	switch op.Kind {
	case diff.CreateTable:
		return fmt.Sprintf("新建对象 %s（表 %s，%d 列）", op.Table, op.Table, len(op.Target.Columns))
	case diff.CreateM2M:
		return fmt.Sprintf("新建多对多中间表 %s", op.Table)
	case diff.AddForeignKey:
		return fmt.Sprintf("新增外键 %s → %s.%s", col, op.FK.RefSchema, op.FK.RefTable)
	case diff.DropForeignKey:
		return fmt.Sprintf("删除外键 %s", op.FK.Name)
	case diff.AddColumn:
		return fmt.Sprintf("新增字段 %s（%s，可空）", col, op.Col.PGType)
	case diff.AddColumnNotNull:
		return fmt.Sprintf("新增字段 %s（%s，notNull）", col, op.Col.PGType)
	case diff.SetDefault:
		return fmt.Sprintf("修改字段 %s 的默认值为 %s", col, *op.Col.Default)
	case diff.DropDefault:
		return fmt.Sprintf("去掉字段 %s 的默认值", col)
	case diff.RenameTable:
		return fmt.Sprintf("对象改名 %s → %s", op.OldName, op.NewName)
	case diff.RenameColumn:
		return fmt.Sprintf("字段改名 %s.%s → %s", op.Table, op.OldName, op.NewName)
	case diff.CreateIndex:
		return fmt.Sprintf("新增索引 %s（%s）", op.Index.Name, strings.Join(op.Index.Columns, ", "))
	case diff.CreateUniqueIndex:
		return fmt.Sprintf("新增唯一索引 %s（%s）", op.Index.Name, strings.Join(op.Index.Columns, ", "))
	case diff.DropIndex:
		return fmt.Sprintf("删除索引 %s", op.Index.Name)
	case diff.AddNotNull:
		return fmt.Sprintf("字段 %s 改为 notNull", col)
	case diff.DropNotNull:
		return fmt.Sprintf("字段 %s 取消 notNull", col)
	case diff.DropColumn:
		return fmt.Sprintf("删除字段 %s（进入回收站）", col)
	case diff.DropTable:
		return fmt.Sprintf("删除对象 %s（进入回收站）", op.Table)
	case diff.DropM2M:
		return fmt.Sprintf("删除多对多中间表 %s（进入回收站）", op.Table)
	case diff.AlterType:
		return fmt.Sprintf("字段 %s 类型变更 %s → %s", col, op.OldCol.PGType, op.Col.PGType)
	case diff.AlterPolicy:
		return fmt.Sprintf("对象 %s 的行级权限（RLS 策略 %s）变更", op.Table, op.Policy.Name)
	case diff.RemoveEnumOptions:
		return fmt.Sprintf("字段 %s 删除枚举选项 %s", col, strings.Join(op.Removed, ", "))
	case diff.NarrowType:
		return fmt.Sprintf("字段 %s 类型变更 %s → %s（列类型不变，预检存量数据）", col, op.OldLogical, op.NewLogical)
	case diff.RecalcTable:
		return fmt.Sprintf("对象 %s 的计算字段变化（CalcRev → %d），发布后回填", op.Table, op.CalcRev)
	case diff.CreateFunction:
		return fmt.Sprintf("生成汇总函数 %s（对象 %s）", op.Function.Name, op.Table)
	case diff.DropFunction:
		return fmt.Sprintf("删除汇总函数 %s（对象 %s）", op.Function.Name, op.Table)
	case diff.Unsupported:
		return fmt.Sprintf("%s：%s", op.Table, op.Message)
	}
	return string(op.Kind)
}

// Text 返回计划的中文说明（migration.plan_text）。
func (p *Plan) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "迁移计划（应用 %s）\n风险：%s（%s）\n", p.App, p.Risk.Label(), p.Risk)
	b.WriteString("\n变更：\n")
	if len(p.Ops) == 0 {
		if p.hasPublish() {
			b.WriteString("  无存储变更，只发布 DSL\n")
		} else {
			b.WriteString("  无模型变更（见说明）\n")
		}
	}
	for i, op := range p.Ops {
		fmt.Fprintf(&b, "  %d. [%s] %s\n", i+1, p.Risks[i].Label(), Describe(op))
	}
	b.WriteString("\n步骤：\n")
	var cur Phase
	for _, s := range p.Steps {
		if s.Phase != cur {
			cur = s.Phase
			fmt.Fprintf(&b, "  [%s", phaseLabel[cur])
			if s.TxnGroup != nil {
				fmt.Fprintf(&b, "，事务 %d", *s.TxnGroup)
			}
			b.WriteString("]\n")
		}
		fmt.Fprintf(&b, "    #%d %s", s.Seq, s.Kind)
		if s.Table != "" {
			b.WriteString(" " + s.Table)
		}
		if s.Kind == StepPublish {
			b.WriteString("：写入物理快照、发布 DSL 版本、通知各实例")
		}
		if !s.Supported {
			b.WriteString("（当前版本尚未支持执行）")
		}
		b.WriteString("\n")
		for _, st := range s.Statements {
			for _, line := range strings.Split(st, "\n") {
				b.WriteString("      " + line + "\n")
			}
		}
	}
	if len(p.Notes) > 0 {
		b.WriteString("\n说明：\n")
		for _, n := range p.Notes {
			b.WriteString("  - " + n + "\n")
		}
	}
	if len(p.Blocked) > 0 {
		b.WriteString("\n阻止执行：\n")
		for _, n := range p.Blocked {
			b.WriteString("  - " + n + "\n")
		}
	}
	return b.String()
}

func (p *Plan) hasPublish() bool {
	for _, s := range p.Steps {
		if s.Kind == StepPublish {
			return true
		}
	}
	return false
}
