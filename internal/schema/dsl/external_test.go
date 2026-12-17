package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

const extApp = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: legacy
  title: 旧系统
spec:
  timezone: Asia/Shanghai
---
`

// extObject 是 adopt 生成形状的外部对象；extra 追加到 spec 下（两个空格缩进）。
func extObject(props, extra string) string {
	return `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: cust
  title: 客户
  annotations:
    paas.example.com/external: local.erp.customer
    paas.example.com/external-key: cust_no
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
` + props + `  capabilities:
    disabled: [create, update, assign, delete, restore, history, share, unshare, shares, bulk_update, bulk_transition, bulk_delete, import, export]
` + extra
}

const plainObject = `---
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: deal
  title: 交易
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
`

func validateExt(t *testing.T, src string) *Result {
	t.Helper()
	return ValidateSource([]byte(extApp+src), Options{APIGroup: ExampleAPIGroup, Features: FeaturesAll})
}

func wantExtErr(t *testing.T, src, substr string) {
	t.Helper()
	r := validateExt(t, src)
	if r.OK() {
		t.Fatalf("expected error containing %q, got OK", substr)
	}
	if msg := r.Diagnostics.Error(); !strings.Contains(msg, substr) || !strings.Contains(msg, "外部") {
		t.Fatalf("expected error containing %q, got %v", substr, r.Diagnostics)
	}
}

func TestExternalOf(t *testing.T) {
	r := validateExt(t, extObject("", ""))
	if !r.OK() {
		t.Fatalf("valid external object rejected: %v", r.Diagnostics)
	}
	o := r.App.Object("cust")
	ext, ok, err := ExternalOf(o, ExampleAPIGroup)
	if err != nil || !ok || *ext != (External{Connection: "local", Schema: "erp", Table: "customer", Key: "cust_no"}) {
		t.Fatalf("ExternalOf = %+v %v %v", ext, ok, err)
	}
	if r.App.Group() != ExampleAPIGroup {
		t.Fatalf("Group = %q", r.App.Group())
	}
	if _, ok, err := ExternalOf(&Object{}, ExampleAPIGroup); ok || err != nil {
		t.Fatal("plain object reported external")
	}
}

func TestExternal_AnnotationFormat(t *testing.T) {
	src := strings.Replace(extObject("", ""), "local.erp.customer", "local.customer", 1)
	wantExtErr(t, src, "<连接名>.<schema>.<表>")
	src = strings.Replace(extObject("", ""), "    paas.example.com/external-key: cust_no\n", "", 1)
	wantExtErr(t, src, "external-key")
}

func TestExternal_ReadOnlyCapabilities(t *testing.T) {
	src := strings.Replace(extObject("", ""), "create, update, ", "", 1)
	wantExtErr(t, src, "create")
	// 额外禁用 aggregate 是允许的
	src = strings.Replace(extObject("", ""), "[create,", "[aggregate, create,", 1)
	if r := validateExt(t, src); !r.OK() {
		t.Fatalf("aggregate disabled rejected: %v", r.Diagnostics)
	}
	src = strings.Replace(extObject("", ""), "  capabilities:\n    disabled: [create, update, assign, delete, restore, history, share, unshare, shares, bulk_update, bulk_transition, bulk_delete, import, export]\n", "", 1)
	wantExtErr(t, src, "capabilities.disabled")
}

func TestExternal_ForbiddenFeatures(t *testing.T) {
	cases := map[string]struct{ props, extra, want string }{
		"formula": {"      total: {type: number, title: 合计, readOnly: true, x-zeokeel-formula: \"1.0\"}\n", "", "x-zeokeel-formula"},
		"db":      {"      code: {type: string, title: 编码, x-zeokeel-db: {notNull: true}, default: a}\n", "", "x-zeokeel-db"},
		"user":    {"      owner: {type: string, format: uuid, title: 人, x-zeokeel-type: user}\n", "", "user"},
		"auto":    {"      no: {type: string, title: 编号, readOnly: true, x-zeokeel-type: autonumber, x-zeokeel-autonumber: {format: \"N-{seq:4}\"}}\n", "", "x-zeokeel-autonumber"},
		"index":   {"", "  indexes:\n    - fields: [name]\n", "indexes"},
		"sm": {"      st: {type: string, title: 状态, oneOf: [{const: a, title: A}, {const: b, title: B}]}\n",
			"  stateMachine:\n    field: st\n    initial: a\n    transitions:\n      - {name: go, title: 走, from: [a], to: b}\n", "stateMachine"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) { wantExtErr(t, extObject(c.props, c.extra), c.want) })
	}
}

func TestExternal_NotReferenced(t *testing.T) {
	ref := `---
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: deal
  title: 交易
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      cust: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: cust}}
`
	wantExtErr(t, extObject("", "")+ref, "外部对象")
}

func TestExternal_RoleRows(t *testing.T) {
	role := func(objects, actions, rows string) string {
		return `---
apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: sales
  title: 销售
spec:
  permissions:
    - objects: ` + objects + `
      actions: ` + actions + `
` + rows
	}
	ok := []string{
		role("[cust]", "[read]", ""),
		role("[cust]", "[read]", "      rows: [{scope: all}, {filter: \"self.name == 'x'\"}]\n"),
		role("[\"*\"]", "[\"*\"]", ""),
		role("[deal]", "[\"*\"]", "      rows: [{scope: owner}]\n"),
	}
	for i, r := range ok {
		if res := validateExt(t, extObject("", "")+plainObject+r); !res.OK() {
			t.Errorf("ok %d rejected: %v", i, res.Diagnostics)
		}
	}
	wantExtErr(t, extObject("", "")+plainObject+role("[cust]", "[read, update]", ""), "只能授予 read")
	wantExtErr(t, extObject("", "")+plainObject+role("[cust]", "[read]", "      rows: [{scope: owner}]\n"), "owner")
	wantExtErr(t, extObject("", "")+plainObject+role("[\"*\"]", "[read]", "      rows: [{scope: created_by_me}]\n"), "created_by_me")
}

func TestExternalRecordOutputSchema(t *testing.T) {
	r := validateExt(t, extObject("      qty: {type: integer, title: 数量}\n", ""))
	if !r.OK() {
		t.Fatal(r.Diagnostics)
	}
	raw, err := ExternalRecordOutputSchema(r.App.Object("cust"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if id := s.Properties["id"]; id == nil || id["type"] != "string" || id["format"] != nil {
		t.Fatalf("id = %v", id)
	}
	for _, sys := range []string{"row_version", "owner_id", "created_at", "deleted_at"} {
		if _, ok := s.Properties[sys]; ok {
			t.Errorf("system column %s in external record schema", sys)
		}
	}
	for _, f := range []string{"name", "qty", "_truncated"} {
		if _, ok := s.Properties[f]; !ok {
			t.Errorf("missing %s", f)
		}
	}
}

// 本期只支持 local 连接（第 10.9.6 节）。
func TestExternalOnlyLocalConnection(t *testing.T) {
	wantExtErr(t, strings.Replace(extObject("", ""), "local.erp.customer", "erpdb.erp.customer", 1), "只支持 local 连接")
}
