package model

import "testing"

func extObject() *Object {
	return &Object{ID: "obj_x", Name: "legacy", TitleField: "name",
		Fields:   []*Field{{ID: "fld_name", Name: "name", Type: TypeText}},
		External: &External{Schema: "erp", Table: "customer_master", Key: "cust_no", KeyType: "int8", Columns: map[string]string{"name": "varchar"}}}
}

// 外部对象只有 id 一个系统列（第 10.9.6 节）。
func TestExternalObjectSystemFields(t *testing.T) {
	o := extObject()
	if f := o.Field("id"); f == nil || !f.System {
		t.Fatal("id missing")
	}
	for _, n := range []string{"owner_id", "created_at", "updated_at", "row_version", "deleted_at"} {
		if o.Field(n) != nil {
			t.Errorf("system field %s visible on external object", n)
		}
	}
	var names []string
	for _, f := range o.AllFields() {
		names = append(names, f.Name)
	}
	if len(names) != 2 || names[0] != "id" || names[1] != "name" {
		t.Fatalf("AllFields = %v", names)
	}
	if !o.Indexed("id") || o.Indexed("updated_at") || o.Indexed("owner_id") {
		t.Fatal("Indexed must only report the primary key for external objects")
	}
	if !o.IsExternal() || (&Object{}).IsExternal() {
		t.Fatal("IsExternal")
	}
	// 普通对象不受影响
	p := &Object{Name: "p"}
	if p.Field("owner_id") == nil || len(p.AllFields()) != len(SystemFields()) || !p.Indexed("updated_at") {
		t.Fatal("ordinary object changed")
	}
}

func TestExternalKeyCast(t *testing.T) {
	for typ, want := range map[string]string{"uuid": "uuid", "int2": "smallint", "int4": "integer", "int8": "bigint", "text": "text", "varchar": "text", "": "text"} {
		e := &External{KeyType: typ}
		if got := e.KeyCast(); got != want {
			t.Errorf("KeyCast(%s) = %s, want %s", typ, got, want)
		}
	}
}
