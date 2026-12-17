package physical_test

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 加密字段（第 5.5.10 节）：密文列为 text，另有盲索引列 _bidx_<字段短码>（bytea）与索引 bx_<对象短码>_<字段短码>。
func TestCompileEncryptedField(t *testing.T) {
	obj := `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: contact
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E601
  title: 联系人
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 姓名, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E602}
      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E603}
`
	m := compile(t, st.Join(st.Application, st.Customer, obj))
	tb := m.Tables["obj_01JF8Z6X3T8ZK4MNT9Q2W7E601"]
	var phone, bidx *physical.Column
	for _, c := range tb.Columns {
		switch c.Name {
		case "phone":
			phone = c
		case "_bidx_t9q2w7e603":
			bidx = c
		}
	}
	if phone == nil || phone.PGType != "text" {
		t.Fatalf("密文列 = %+v", phone)
	}
	if bidx == nil || bidx.PGType != "bytea" || bidx.FieldID != "auto:bidx:fld_01JF8Z6X3T8ZK4MNT9Q2W7E603" || bidx.NotNull || bidx.Default != nil {
		t.Fatalf("盲索引列 = %+v", bidx)
	}
	ix := tb.Index("auto:bidx:fld_01JF8Z6X3T8ZK4MNT9Q2W7E603")
	if ix == nil || ix.Name != "bx_t9q2w7e601_t9q2w7e603" || ix.Columns[0] != "_bidx_t9q2w7e603" || ix.Where != "deleted_at IS NULL" || ix.Unique || ix.Method != "btree" {
		t.Fatalf("盲索引 = %+v", ix)
	}
}
