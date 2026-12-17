package plan

import (
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// blindIndexBackfill 为恢复的加密字段追加盲索引回填步骤（第 5.5.10、6.12 节）：删除字段时盲索引列被直接删除，
// 恢复时重建为空列，发布后读取密文、解密并重算。回填完成前按该字段的等值过滤可能漏掉存量行。
func (b *builder) blindIndexBackfill(i int, op diff.Op) {
	prefix := naming.AutoID(naming.AutoBlindIndex, "")
	if op.Col == nil || op.TargetT == nil || !strings.HasPrefix(op.Col.FieldID, prefix) {
		return
	}
	fid := strings.TrimPrefix(op.Col.FieldID, prefix)
	c := op.TargetT.ColumnByField(fid)
	if c == nil {
		return
	}
	t := b.qual(op.TargetT.Name)
	bidx, col := ddl.Ident(op.Col.Name), ddl.Ident(c.Name)
	b.add(i, PhaseBackfill, Step{Kind: StepBackfillBlindIndex, Table: op.TargetT.Name, FieldID: fid,
		Statements: []string{
			`SELECT "id", ` + col + ` FROM ` + t + ` WHERE ` + bidx + ` IS NULL AND ` + col + ` IS NOT NULL AND "id" > $1 ORDER BY "id" LIMIT $2`,
			// 密文未变且仍为空时才写入：回填期间被新实例改写的行已有正确的盲索引。
			`UPDATE ` + t + ` SET ` + bidx + ` = $2 WHERE "id" = $1 AND ` + bidx + ` IS NULL AND ` + col + ` = $3`,
		},
		DoneCheck: DoneCheck{Type: CheckProgress}})
	b.note("恢复的加密字段在发布后重算盲索引：回填完成前按该字段的等值过滤可能漏掉存量行")
}
