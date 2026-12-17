package physical

import "github.com/zeokeel/zeokeel/internal/schema/naming"

// BlindIndexColumnPrefix 是加密字段盲索引列的名称前缀（第 5.5.10、6.4 节）。
const BlindIndexColumnPrefix = "_bidx_"

// addBlindIndex 为加密字段追加盲索引列 _bidx_<字段短码>（bytea，可空）与索引 bx_<对象短码>_<字段短码>
// （WHERE deleted_at IS NULL）。列与索引的稳定 ID 为 auto:bidx:<字段 ID>。
func addBlindIndex(t *Table, objectID, fieldID string) error {
	col, err := naming.BlindIndexColumnName(fieldID)
	if err != nil {
		return err
	}
	ix, err := naming.BlindIndexName(objectID, fieldID)
	if err != nil {
		return err
	}
	id := naming.AutoID(naming.AutoBlindIndex, fieldID)
	t.Columns = append(t.Columns, &Column{FieldID: id, Name: col, PGType: "bytea", Transition: TransitionActive})
	t.Indexes = append(t.Indexes, &Index{ID: id, Name: ix, Columns: []string{col}, Where: UniqueWhere, Method: "btree"})
	return nil
}
