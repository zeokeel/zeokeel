package schema

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

func TestPublishSummary(t *testing.T) {
	cases := []struct {
		name    string
		changes []ResourceChange
		ops     []diff.Op
		blocked []string
		want    string
	}{
		{
			name: "新增字段并改表单与视图",
			changes: []ResourceChange{{Change: "modified", Kind: "Form", Name: "f"}, {Change: "modified", Kind: "Object", Name: "o"},
				{Change: "modified", Kind: "View", Name: "v"}},
			ops:  []diff.Op{{Kind: diff.AddColumn, FieldID: "fld1", Table: "o", Column: "grade"}},
			want: "本次发布：新增 1 个字段、修改 1 个表单、修改 1 个视图，不影响已有数据。",
		},
		{
			name: "新建应用：对象自带字段不重复计数",
			changes: []ResourceChange{{Change: "added", Kind: "Object"}, {Change: "added", Kind: "Object"},
				{Change: "added", Kind: "Navigation"}, {Change: "added", Kind: "Form"}},
			ops:  []diff.Op{{Kind: diff.CreateTable, Table: "a"}, {Kind: diff.CreateTable, Table: "b"}, {Kind: diff.AddForeignKey, Table: "a"}},
			want: "本次发布：新增 2 个对象、新增 1 个表单、新增 1 个导航，不影响已有数据。",
		},
		{
			name:    "删除字段进入回收站",
			changes: []ResourceChange{{Change: "modified", Kind: "Object"}},
			ops:     []diff.Op{{Kind: diff.DropColumn, FieldID: "x", Table: "o", Column: "c"}},
			want:    "本次发布：删除 1 个字段，删除的数据进入回收站，可恢复。",
		},
		{
			name:    "改类型会检查已有数据",
			changes: []ResourceChange{{Change: "modified", Kind: "Object"}},
			ops: []diff.Op{{Kind: diff.AlterType, FieldID: "x", Table: "o", Column: "c"},
				{Kind: diff.AddNotNull, FieldID: "x", Table: "o", Column: "c"}, {Kind: diff.RenameColumn, FieldID: "y", Table: "o"}},
			want: "本次发布：修改 2 个字段，会检查并转换已有数据。",
		},
		{
			name:    "只改对象标题",
			changes: []ResourceChange{{Change: "modified", Kind: "Object"}, {Change: "removed", Kind: "Role"}},
			want:    "本次发布：修改 1 个对象、删除 1 个角色，不影响已有数据。",
		},
		{
			name:    "计算字段回填",
			changes: []ResourceChange{{Change: "modified", Kind: "Object"}},
			ops:     []diff.Op{{Kind: diff.AddColumn, FieldID: "a", Table: "o"}, {Kind: diff.RecalcTable, Table: "o"}},
			want:    "本次发布：新增 1 个字段，不影响已有数据；发布后在后台重新计算已有记录的计算字段。",
		},
		{
			name:    "阻止执行",
			changes: []ResourceChange{{Change: "modified", Kind: "Object"}},
			ops:     []diff.Op{{Kind: diff.AlterType, FieldID: "x", Table: "o"}},
			blocked: []string{"缺少转换表达式"},
			want:    "本次发布：修改 1 个字段，会检查并转换已有数据。当前有 1 项问题阻止发布，详见技术详情。",
		},
		{
			name: "没有变更",
			want: "本次发布：没有变更。",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &plan.Plan{Ops: c.ops, Blocked: c.blocked}
			if got := publishSummary(c.changes, p); got != c.want {
				t.Fatalf("摘要\n got: %s\nwant: %s", got, c.want)
			}
		})
	}
}

// 确认页预览：第一段是摘要，空行之后是技术详情（第 12.4 节，ADR-040）。
func TestConfirmPreviewStartsWithSummary(t *testing.T) {
	got := confirmPreview(&PlanResult{Summary: "本次发布：没有变更。", Text: "迁移计划（应用 crm）\n风险：低（low）\n"})
	first, rest, ok := strings.Cut(got, "\n\n")
	if !ok || first != "本次发布：没有变更。" || !strings.HasPrefix(rest, "迁移计划") {
		t.Fatalf("预览格式不对：%q", got)
	}
}
