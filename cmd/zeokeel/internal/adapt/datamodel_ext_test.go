package adapt

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// extSrc：一个外部对象（第 10.9.6 节）与一个含加密字段的普通对象（第 5.5.10 节）。
const extSrc = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400, title: 客户关系管理}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: cust
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E501
  title: 客户
  annotations:
    paas.example.com/external: local.erp.customer
    paas.example.com/external-key: cust_no
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E502}
      age: {type: integer, title: 年龄, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E503}
  capabilities:
    disabled: [create, update, assign, delete, restore, history, share, unshare, shares, bulk_update, bulk_transition, bulk_delete, import, export]
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: person, id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E511, title: 人员}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 姓名, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E512}
      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E513}
`

type fakeSources struct {
	calls [][2]string
	err   error
}

func (f *fakeSources) SourceTypes(_ context.Context, schema, table string) (string, map[string]string, error) {
	f.calls = append(f.calls, [2]string{schema, table})
	return "int8", map[string]string{"name": "varchar", "age": "int4"}, f.err
}

type fakeCrypto struct{ model.FieldCrypto }

func extModel(t *testing.T) (*dsl.App, *physical.Model) {
	t.Helper()
	r := dsl.ValidateSource([]byte(extSrc), dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: fixtureKey, Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatalf("DSL 不合法:\n%s", r.Diagnostics.Errors().Error())
	}
	docs, _ := dsl.Parse([]byte(extSrc))
	m, err := physical.Compile(r.App, physical.Options{Key: fixtureKey, Content: dsl.Content(docs), Policies: &PolicyCompiler{Engine: newChecker().Engine}})
	if err != nil {
		t.Fatal(err)
	}
	return r.App, m
}

func TestDataModelExternalObject(t *testing.T) {
	app, m := extModel(t)
	src := &fakeSources{}
	a, err := BuildDataModel(context.Background(), app, m, DataModelOptions{SnapshotNo: 3, APIGroup: dsl.ExampleAPIGroup, Sources: src,
		Crypto: func(string) (model.FieldCrypto, error) { return fakeCrypto{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	o := a.Object("cust")
	if o == nil || !o.IsExternal() {
		t.Fatalf("外部对象应填写 External: %+v", o)
	}
	want := &model.External{Connection: "local", Schema: "erp", Table: "customer", Key: "cust_no", KeyType: "int8",
		Columns: map[string]string{"name": "varchar", "age": "int4"}}
	if !reflect.DeepEqual(o.External, want) {
		t.Fatalf("External = %+v", o.External)
	}
	if !reflect.DeepEqual(src.calls, [][2]string{{"erp", "customer"}}) {
		t.Fatalf("来源表读取 = %v", src.calls)
	}
	// 记录 outputSchema：id 为字符串（不限定 uuid），没有其他系统列。
	var out struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(o.RecordOutput, &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out.Properties["created_at"]; ok {
		t.Fatalf("外部对象不应有系统列 created_at: %s", o.RecordOutput)
	}
	if _, ok := out.Properties["id"]; !ok {
		t.Fatalf("缺少 id: %s", o.RecordOutput)
	}
	if a.Object("person").IsExternal() {
		t.Fatal("普通对象不是外部对象")
	}
}

func TestDataModelExternalNeedsSources(t *testing.T) {
	app, m := extModel(t)
	if _, err := BuildDataModel(context.Background(), app, m, DataModelOptions{APIGroup: dsl.ExampleAPIGroup}); err == nil {
		t.Fatal("没有来源表读取器时外部对象应报错")
	}
	boom := errors.New("boom")
	if _, err := BuildDataModel(context.Background(), app, m, DataModelOptions{APIGroup: dsl.ExampleAPIGroup, Sources: &fakeSources{err: boom},
		Crypto: func(string) (model.FieldCrypto, error) { return fakeCrypto{}, nil }}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestDataModelEncryptedField(t *testing.T) {
	app, m := extModel(t)
	fc := fakeCrypto{}
	var asked string
	a, err := BuildDataModel(context.Background(), app, m, DataModelOptions{APIGroup: dsl.ExampleAPIGroup, Sources: &fakeSources{},
		Crypto: func(app string) (model.FieldCrypto, error) { asked = app; return fc, nil }})
	if err != nil {
		t.Fatal(err)
	}
	p := a.Object("person")
	if f := p.Field("phone"); !f.Encrypted || f.Crypto != fc {
		t.Fatalf("phone = %+v", f)
	}
	if f := p.Field("name"); f.Encrypted || f.Crypto != nil {
		t.Fatalf("name = %+v", f)
	}
	if asked != fixtureKey {
		t.Fatalf("Crypto 应按应用 key 取得编解码器: %q", asked)
	}
	// 含加密字段而未提供编解码器时报错（否则会以明文写入）。
	if _, err := BuildDataModel(context.Background(), app, m, DataModelOptions{APIGroup: dsl.ExampleAPIGroup, Sources: &fakeSources{}}); err == nil {
		t.Fatal("缺少编解码器应报错")
	}
}
