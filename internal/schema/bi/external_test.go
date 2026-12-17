package bi_test

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

const biExternal = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: legacy_customer
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E4E0
  title: 旧客户
  annotations:
    paas.example.com/external: local.erp.customer_master
    paas.example.com/external-key: cust_id
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4E1}
  capabilities:
    disabled: [create, update, assign, delete, restore, history, share, unshare, shares, bulk_update, bulk_transition, bulk_delete, import, export]
`

// 外部对象没有表，也不生成 BI 视图（第 10.9.6 节）。
func TestViewsSkipExternalObjects(t *testing.T) {
	app, m := compileModel(t, st.Join(biApplication, biCustomer(), biExternal))
	vs, err := bi.Views(app, m)
	if err != nil {
		t.Fatal(err)
	}
	if viewByName(vs, "legacy_customer") != nil || viewByName(vs, "customer") == nil {
		t.Fatalf("views = %v", vs)
	}
}
