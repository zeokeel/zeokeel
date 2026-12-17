package dsl

import (
	"strings"
	"testing"
)

const inheritBase = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: customer
  id: obj_01JG2K8M4N6P8R0T2V4X6Z8B01
  title: 客户
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JG2K8M4N6P8R0T2V4X6Z8B02}
      level: {type: string, title: 等级, enum: [a, b], x-zeokeel-id: fld_01JG2K8M4N6P8R0T2V4X6Z8B03}
  stateMachine:
    field: level
    initial: a
    transitions:
      - {name: up, id: trn_01JG2K8M4N6P8R0T2V4X6Z8B04, title: 升级, from: [a], to: b}
`

// InheritIDs 为没有稳定 ID 的资源、字段、流转沿用基线中同名元素的 ID（AI 候选只改内容，不改 ID）。
func TestInheritIDs(t *testing.T) {
	base, ds := Parse([]byte(inheritBase))
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	next := `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: customer
  title: 客户（改）
spec:
  titleField: name
  schema:
    type: object
    properties:
      name:
        type: string
        title: 名称
      phone: {type: string, title: 电话}
      level: {type: string, title: 等级, enum: [a, b, c], x-zeokeel-id: fld_01JG2K8M4N6P8R0T2V4X6Z8B03}
  stateMachine:
    field: level
    initial: a
    transitions:
      - name: up
        title: 升级
        from: [a]
        to: b
      - {name: top, title: 顶级, from: [b], to: c}
`
	out, ds := InheritIDs(next, base[0])
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	docs, ds := Parse([]byte(out))
	if ds.HasErrors() {
		t.Fatal(ds, out)
	}
	o := docs[0].Resource.(*Object)
	if o.Metadata.ID != "obj_01JG2K8M4N6P8R0T2V4X6Z8B01" {
		t.Fatalf("资源 ID 未沿用：%s", out)
	}
	if got := o.Field("name").XID; got != "fld_01JG2K8M4N6P8R0T2V4X6Z8B02" {
		t.Fatalf("字段 ID 未沿用：%q\n%s", got, out)
	}
	if o.Field("phone").XID != "" {
		t.Fatal("新字段不应得到 ID")
	}
	if o.Field("level").XID != "fld_01JG2K8M4N6P8R0T2V4X6Z8B03" {
		t.Fatal("已有 ID 不变")
	}
	if o.Spec.StateMachine.Transitions[0].ID != "trn_01JG2K8M4N6P8R0T2V4X6Z8B04" || o.Spec.StateMachine.Transitions[1].ID != "" {
		t.Fatalf("流转 ID：%s", out)
	}
	if !strings.Contains(out, "title: 客户（改）") {
		t.Fatal("内容应保持")
	}
	// 种类或名称不同：原样返回
	if out, _ := InheritIDs(strings.Replace(next, "name: customer", "name: client", 1), base[0]); strings.Contains(out, "obj_01JG2K8M4N6P8R0T2V4X6Z8B01") {
		t.Fatal("不同资源不应沿用 ID")
	}
}
