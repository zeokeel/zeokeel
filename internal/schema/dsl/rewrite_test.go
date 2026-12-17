package dsl

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

func TestParseAPIVersion(t *testing.T) {
	g, v, ok := ParseAPIVersion("paas.example.com/v1")
	if !ok || g != "paas.example.com" || v != "v1" {
		t.Fatal(g, v, ok)
	}
	for _, s := range []string{"v1", "/v1", "a.b/", "a.b/v1/x"} {
		if _, _, ok := ParseAPIVersion(s); ok {
			t.Errorf("%q 应非法", s)
		}
	}
	if APIVersion("x.y", VersionV1) != "x.y/v1" {
		t.Fatal("APIVersion")
	}
}

const foreignGroupSrc = `apiVersion: corp.acme.io/v1
kind: Application
metadata:
  name: crm
  title: CRM
  annotations:
    corp.acme.io/external: "true"
    "corp.acme.io/other": x
    keep.me/x: y
spec:
  timezone: Asia/Shanghai
  webhooks:
    - name: erp
      url: https://erp.example.com/h
      events: [io.acme.corp.record.created, "io.acme.corp.record.updated"]
      secretRef: k
---
apiVersion: "corp.acme.io/v1alpha1"   # 带注释
kind: Workflow
metadata:
  name: on_won
  title: 赢单
  annotations: {corp.acme.io/run-as: initiator}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-won, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    on:
      one:
        with:
          type: io.acme.corp.record.transitioned
  do:
    - wait4:
        listen:
          to:
            one:
              with: {type: 'io.acme.corp.approval.completed'}
`

func TestRewriteAPIGroup(t *testing.T) {
	out, ds := RewriteAPIGroup([]byte(foreignGroupSrc), "paas.example.com")
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	s := string(out)
	for _, want := range []string{
		"apiVersion: paas.example.com/v1\n",
		"paas.example.com/external: \"true\"",
		"\"paas.example.com/other\": x",
		"keep.me/x: y",
		"events: [com.example.paas.record.created, \"com.example.paas.record.updated\"]",
		"apiVersion: \"paas.example.com/v1alpha1\"   # 带注释",
		"annotations: {paas.example.com/run-as: initiator}",
		"type: com.example.paas.record.transitioned",
		"with: {type: 'com.example.paas.approval.completed'}",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %q\n%s", want, s)
		}
	}
	if strings.Contains(s, "acme") {
		t.Errorf("仍有旧组名:\n%s", s)
	}
	// 已是本部署组名时不变
	out2, _ := RewriteAPIGroup(out, "paas.example.com")
	if string(out2) != s {
		t.Fatal("幂等")
	}
}

func TestRewriteAPIGroupInvalid(t *testing.T) {
	if _, ds := RewriteAPIGroup([]byte(foreignGroupSrc), "bad"); !ds.HasErrors() {
		t.Fatal("非法目标组名")
	}
	_, ds := RewriteAPIGroup([]byte("apiVersion: v1\nkind: Role\n"), "paas.example.com")
	if !ds.HasErrors() || ds[0].Code != CodeAPIVersion {
		t.Fatalf("%v", ds)
	}
}

const idSrc = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: opportunity
  title: 商机
spec:
  titleField: name
  schema:
    type: object
    properties:
      name:
        type: string   # 名称
        title: 名称
        maxLength: 200
      flag: {type: boolean, title: 标志}
      done:
        type: boolean
        title: 已有
        x-zeokeel-id: fld_01JF8Z7A00000000A1B2C3D4E5
      stage:
        title: 阶段
        type: string
        enum: [a, b]
  stateMachine:
    field: stage
    initial: a
    transitions:
      - name: go
        title: 前进
        from: [a]
        to: b
  indexes:
    - fields: [name]
    - {fields: [stage], unique: true}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: sales, title: 销售}
spec: {}
`

func TestAssignIDs(t *testing.T) {
	out, assigned, ds := AssignIDs([]byte(idSrc))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	if len(assigned) != 8 {
		t.Fatalf("应生成 8 个 ID（2 资源 + 3 字段 + 1 流转 + 2 索引），实际 %d: %+v", len(assigned), assigned)
	}
	docs, ds := Parse(out)
	if len(ds) != 0 {
		t.Fatalf("改写后无法解析: %v\n%s", ds, out)
	}
	obj := docs[0].Resource.(*Object)
	if naming.CheckID(obj.Metadata.ID, naming.PrefixObject) != nil {
		t.Fatalf("对象 id = %q\n%s", obj.Metadata.ID, out)
	}
	for _, p := range obj.Spec.Schema.Properties {
		if naming.CheckID(p.Schema.XID, naming.PrefixField) != nil {
			t.Errorf("字段 %s id = %q", p.Name, p.Schema.XID)
		}
	}
	if obj.Field("done").XID != "fld_01JF8Z7A00000000A1B2C3D4E5" {
		t.Error("已有 ID 不得修改")
	}
	if naming.CheckID(obj.Spec.StateMachine.Transitions[0].ID, naming.PrefixTransition) != nil {
		t.Error("流转 id")
	}
	for _, ix := range obj.Spec.Indexes {
		if naming.CheckID(ix.ID, naming.PrefixIndex) != nil {
			t.Error("索引 id")
		}
	}
	if !obj.Spec.Indexes[1].Unique {
		t.Error("flow 映射改写后内容丢失")
	}
	role := docs[1].Resource.(*Role)
	if naming.CheckID(role.Metadata.ID, naming.PrefixRole) != nil {
		t.Errorf("角色 id = %q", role.Metadata.ID)
	}
	s := string(out)
	if !strings.Contains(s, "type: string   # 名称") {
		t.Error("注释应保留")
	}
	// metadata.id 紧跟 name
	if !strings.Contains(s, "  name: opportunity\n  id: obj_") {
		t.Errorf("metadata.id 位置:\n%s", s)
	}
	// 字段 id 紧跟 title
	if !strings.Contains(s, "        title: 名称\n        x-zeokeel-id: fld_") {
		t.Errorf("字段 id 位置:\n%s", s)
	}
	// 再次执行不再生成
	out2, assigned2, _ := AssignIDs(out)
	if len(assigned2) != 0 || string(out2) != s {
		t.Fatal("幂等")
	}
	for _, a := range assigned {
		if a.Path == "" || a.ID == "" {
			t.Errorf("%+v", a)
		}
	}
}

// AssignIDsWith：ID 由调用方给出（zeokeel dsl apply --write-ids 把服务端分配的 ID 写回文件），保留注释与键顺序；pick 返回空串时跳过。
func TestAssignIDsWith(t *testing.T) {
	src := `# 客户对象
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: customer  # 名称
spec:
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      level:
        type: string
        title: 级别
`
	ids := map[string]string{
		"Object/customer/metadata/id":                              "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401",
		"Object/customer/spec/schema/properties/name/x-zeokeel-id": "fld_01JF8Z6X3T8ZK4MNT9Q2W7E402",
	}
	out, assigned, ds := AssignIDsWith([]byte(src), func(kind Kind, name, path, _ string) string {
		return ids[string(kind)+"/"+name+path]
	})
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	got := string(out)
	for _, want := range []string{"# 客户对象\n", "  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E401\n  name: customer  # 名称\n",
		"x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402", "      level:\n        type: string\n        title: 级别\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺少 %q:\n%s", want, got)
		}
	}
	if len(assigned) != 2 || strings.Contains(got, "fld_") && strings.Count(got, "x-zeokeel-id") != 1 {
		t.Fatalf("level 没有给出 ID 时应跳过: %v\n%s", assigned, got)
	}
}
