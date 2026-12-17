package physical_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

const extObjectID = "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4E0"

// ExternalCustomer 是外部对象（第 10.9.6 节）；takeover 为 true 时去掉外部注解与只读限制（迁入后的 DSL）。
func externalCustomer(takeover bool) string {
	head := `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: legacy_customer
  id: ` + extObjectID + `
  title: 旧客户
`
	if !takeover {
		head += `  annotations:
    paas.example.com/external: local.erp.customer_master
    paas.example.com/external-key: cust_id
`
	}
	body := `spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称, maxLength: 100, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4E1}
      level: {type: integer, title: 等级, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4E2}
`
	if !takeover {
		body += `  capabilities:
    disabled: [create, update, assign, delete, restore, history, share, unshare, shares, bulk_update, bulk_transition, bulk_delete, import, export]
`
	}
	return head + body
}

func TestCompileExternalObject(t *testing.T) {
	m := compile(t, st.Join(st.Application, st.Customer, externalCustomer(false)))
	if _, ok := m.Tables[extObjectID]; ok {
		t.Fatal("external object must not have a physical table")
	}
	if m.TableByName("customer") == nil {
		t.Fatal("ordinary object table missing")
	}
	want := physical.ExternalTable{ObjectID: extObjectID, Name: "legacy_customer", Connection: "local", Schema: "erp",
		Table: "customer_master", Key: "cust_id"}
	if got := m.External[extObjectID]; got == nil || *got != want {
		t.Fatalf("External = %+v", got)
	}
	// JSON 往返保留外部对象
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := physical.Unmarshal(b)
	if err != nil || m2.External[extObjectID] == nil || *m2.External[extObjectID] != want {
		t.Fatalf("round trip: %+v %v", m2.External, err)
	}
	// 没有外部对象的旧模型解码后 External 非 nil
	m3, err := physical.Unmarshal([]byte(`{"app":"crm","formatVer":1}`))
	if err != nil || m3.External == nil {
		t.Fatalf("empty External: %v %v", m3, err)
	}
	if physical.Empty("crm").External == nil {
		t.Fatal("Empty().External is nil")
	}
}

func TestCompileTakeoverMarksAdoptSource(t *testing.T) {
	prev := compile(t, st.Join(st.Application, st.Customer, externalCustomer(false)))
	src := st.Join(st.Application, st.Customer, externalCustomer(true))
	app := st.App(t, src)
	m, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}, Prev: prev})
	if err != nil {
		t.Fatal(err)
	}
	tb := m.Tables[extObjectID]
	if tb == nil || tb.Name != "legacy_customer" || !tb.RLS {
		t.Fatalf("taken-over table = %+v", tb)
	}
	if tb.AdoptFrom == nil || *tb.AdoptFrom != *prev.External[extObjectID] {
		t.Fatalf("AdoptFrom = %+v", tb.AdoptFrom)
	}
	if len(m.External) != 0 {
		t.Fatalf("External = %v", m.External)
	}
	// 再次编译（已迁入）不再标记来源
	m2, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}, Prev: m})
	if err != nil {
		t.Fatal(err)
	}
	if m2.Tables[extObjectID].AdoptFrom != nil {
		t.Fatal("AdoptFrom kept after takeover")
	}
}

// 普通对象不能直接改为外部对象（否则会生成 DropTable 丢数据，第 10.9.6 节）。
func TestCompileRejectsOrdinaryToExternal(t *testing.T) {
	prev := compile(t, st.Join(st.Application, st.Customer, externalCustomer(true)))
	src := st.Join(st.Application, st.Customer, externalCustomer(false))
	_, err := physical.Compile(st.App(t, src), physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}, Prev: prev})
	if err == nil || !strings.Contains(err.Error(), "不能改为外部对象") || !strings.Contains(err.Error(), "回收站") {
		t.Fatalf("err = %v", err)
	}
	// 上一快照中已是外部对象：照常
	prev = compile(t, st.Join(st.Application, st.Customer, externalCustomer(false)))
	if _, err := physical.Compile(st.App(t, src), physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}, Prev: prev}); err != nil {
		t.Fatal(err)
	}
}
