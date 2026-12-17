package adopt

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

const group = "paas.example.com"

const appDoc = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: legacy
  title: 旧系统
spec:
  timezone: Asia/Shanghai
---
`

func col(name, typ string, mod ...func(*Column)) Column {
	c := Column{Name: name, TypeName: typ, TypeKind: 'b', Length: -1, Precision: -1, Scale: -1}
	for _, m := range mod {
		m(&c)
	}
	return c
}

func notNull(c *Column)              { c.NotNull = true }
func comment(s string) func(*Column) { return func(c *Column) { c.Comment = s } }

func customerTable() *Table {
	return &Table{
		Schema:     "erp",
		Name:       "customer_master",
		Comment:    "客户主数据\n来自 ERP 的客户档案",
		PrimaryKey: []string{"cust_no"},
		Columns: []Column{
			col("cust_no", "int8", notNull),
			col("code", "varchar", notNull, func(c *Column) { c.Length = 20 }, comment("客户编码")),
			col("name", "varchar", notNull, func(c *Column) { c.Length = 100 }, comment("客户名称\n工商注册名")),
			col("level", "cust_level", func(c *Column) { c.TypeKind = 'e'; c.EnumLabels = []string{"A", "B", "C"} }),
			col("balance", "numeric", func(c *Column) { c.Precision = 12; c.Scale = 2 }),
			col("ratio", "float8"),
			col("raw_amount", "numeric"),
			col("active", "bool"),
			col("signed_on", "date"),
			col("last_visit", "timestamptz"),
			col("local_ts", "timestamp"),
			col("open_at", "time"),
			col("extra", "jsonb"),
			col("external_ref", "uuid"),
			col("country", "bpchar", func(c *Column) { c.Length = 2 }),
			col("qty", "int4"),
			col("small", "int2"),
			col("created_at", "timestamptz"),
			col("Bad Name", "text"),
			col("tags", "_text", func(c *Column) { c.IsArray = true; c.Type = "text[]" }),
			col("photo", "bytea", func(c *Column) { c.Type = "bytea" }),
			col("_hidden", "text"),
		},
	}
}

func generate(t *testing.T, tb *Table, opts Options) *Result {
	t.Helper()
	if opts.APIGroup == "" {
		opts.APIGroup = group
	}
	if opts.Connection == "" {
		opts.Connection = ConnLocal
	}
	r, err := Generate(tb, opts)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	return r
}

func TestGenerate_Mapping(t *testing.T) {
	r := generate(t, customerTable(), Options{})
	o := r.Object
	if r.Name != "customer_master" || o.Metadata.Name != "customer_master" || o.Kind != dsl.KindObject || o.APIVersion != group+"/v1" {
		t.Fatalf("header = %+v", o.Header)
	}
	if o.Metadata.Title != "客户主数据" || o.Metadata.Description != "来自 ERP 的客户档案" {
		t.Fatalf("title/description = %q / %q", o.Metadata.Title, o.Metadata.Description)
	}
	if got := o.Metadata.Annotations[group+"/external"]; got != "local.erp.customer_master" {
		t.Fatalf("external annotation = %q", got)
	}
	if got := o.Metadata.Annotations[group+"/external-key"]; got != "cust_no" {
		t.Fatalf("external-key annotation = %q", got)
	}
	props := o.Spec.Schema.Properties
	wantNames := []string{"code", "name", "level", "balance", "ratio", "raw_amount", "active", "signed_on", "last_visit",
		"local_ts", "open_at", "extra", "external_ref", "country", "qty", "small"}
	if !slices.Equal(props.Names(), wantNames) {
		t.Fatalf("fields = %v", props.Names())
	}
	type want struct {
		typ   dsl.LogicalType
		jtype string
	}
	for name, w := range map[string]want{
		"code": {dsl.TypeText, "string"}, "level": {dsl.TypeEnum, "string"}, "balance": {dsl.TypeDecimal, "string"},
		"ratio": {dsl.TypeDecimal, "number"}, "raw_amount": {dsl.TypeDecimal, "number"}, "active": {dsl.TypeBoolean, "boolean"},
		"signed_on": {dsl.TypeDate, "string"}, "last_visit": {dsl.TypeDatetime, "string"}, "local_ts": {dsl.TypeDatetime, "string"},
		"open_at": {dsl.TypeTime, "string"}, "extra": {dsl.TypeJSON, "object"}, "external_ref": {dsl.TypeText, "string"},
		"qty": {dsl.TypeInteger, "integer"}, "small": {dsl.TypeInteger, "integer"}, "country": {dsl.TypeText, "string"},
	} {
		f := props.Get(name)
		lt, ok := f.LogicalType()
		if !ok || lt != w.typ || f.Type != w.jtype {
			t.Errorf("%s: type %s / %s (ok=%v), want %s / %s", name, lt, f.Type, ok, w.typ, w.jtype)
		}
	}
	if f := props.Get("code"); f.Title != "客户编码" || f.MaxLength == nil || *f.MaxLength != 20 {
		t.Errorf("code = %+v", f)
	}
	if f := props.Get("name"); f.Title != "客户名称" || f.Description != "工商注册名" {
		t.Errorf("name = %+v", f)
	}
	if f := props.Get("qty"); f.Title != "qty" {
		t.Errorf("title defaults to column name: %q", f.Title)
	}
	if f := props.Get("country"); f.MaxLength == nil || *f.MaxLength != 2 {
		t.Errorf("country = %+v", f)
	}
	if f := props.Get("balance"); f.XPrecision == nil || *f.XPrecision != 12 || f.XScale == nil || *f.XScale != 2 {
		t.Errorf("balance = %+v", f)
	}
	if f := props.Get("level"); !slices.Equal(f.EnumValues(), []string{"A", "B", "C"}) || f.OneOf[0].Title != "A" {
		t.Errorf("level = %+v", f.OneOf)
	}
	if !slices.Equal(o.Spec.Schema.Required, []string{"code", "name"}) {
		t.Errorf("required = %v", o.Spec.Schema.Required)
	}
	if o.Spec.TitleField != "name" {
		t.Errorf("titleField = %q", o.Spec.TitleField)
	}
	wantDisabled := []string{"create", "update", "assign", "delete", "restore", "history", "share", "unshare", "shares",
		"bulk_update", "bulk_transition", "bulk_delete", "import", "export"}
	if o.Spec.Capabilities == nil || !slices.Equal(o.Spec.Capabilities.Disabled, wantDisabled) {
		t.Errorf("disabled = %+v", o.Spec.Capabilities)
	}
	if o.Metadata.ID != "" || props.Get("code").XID != "" {
		t.Error("stable IDs must not be generated")
	}
	if o.Spec.Indexes != nil || o.Spec.StateMachine != nil || o.Spec.Relations != nil {
		t.Error("external object must not have indexes / state machine / relations")
	}

	skipped := map[string]string{}
	for _, s := range r.Skipped {
		skipped[s.Name] = s.Reason
	}
	for _, n := range []string{"created_at", "Bad Name", "tags", "photo", "_hidden"} {
		if skipped[n] == "" {
			t.Errorf("column %q not reported as skipped: %v", n, r.Skipped)
		}
	}
	if len(r.Skipped) != 5 {
		t.Errorf("skipped = %v", r.Skipped)
	}
	if !strings.Contains(strings.Join(r.Warnings, "\n"), "local_ts") {
		t.Errorf("warnings = %v", r.Warnings)
	}
}

func TestGenerate_YAMLValidates(t *testing.T) {
	r := generate(t, customerTable(), Options{})
	docs, ds := dsl.Parse(r.YAML)
	if ds.HasErrors() || len(docs) != 1 {
		t.Fatalf("parse: %v\n%s", ds, r.YAML)
	}
	if !strings.HasPrefix(string(r.YAML), "apiVersion: paas.example.com/v1\nkind: Object\n") {
		t.Fatalf("key order not kept:\n%s", r.YAML)
	}
	res := dsl.ValidateSource(append([]byte(appDoc), r.YAML...), dsl.Options{APIGroup: group, Features: dsl.FeaturesAll})
	if !res.OK() {
		t.Fatalf("generated DSL invalid: %v\n%s", res.Diagnostics, r.YAML)
	}
	if res.App == nil || res.App.Object("customer_master") == nil || res.LastStep < 6 {
		t.Fatalf("validation did not reach the object: step %d", res.LastStep)
	}
}

func TestGenerate_ObjectName(t *testing.T) {
	tb := customerTable()
	tb.Name = "CustomerMaster"
	if _, err := Generate(tb, Options{APIGroup: group, Connection: ConnLocal}); !errors.Is(err, ErrNotAdoptable) {
		t.Fatalf("invalid table name: err = %v", err)
	}
	r := generate(t, tb, Options{ObjectName: "customer"})
	if r.Name != "customer" || r.Object.Metadata.Annotations[group+"/external"] != "local.erp.CustomerMaster" {
		t.Fatalf("name = %q, annotation = %q", r.Name, r.Object.Metadata.Annotations[group+"/external"])
	}
	tb.Name = "file" // 保留领域名
	if _, err := Generate(tb, Options{APIGroup: group, Connection: ConnLocal}); !errors.Is(err, ErrNotAdoptable) {
		t.Fatalf("reserved name: err = %v", err)
	}
	if _, err := Generate(tb, Options{APIGroup: group, Connection: ConnLocal, ObjectName: "Bad"}); !errors.Is(err, ErrNotAdoptable) {
		t.Fatalf("invalid override: err = %v", err)
	}
	tb.Name = "a.b" // 注解以 "." 分隔
	if _, err := Generate(tb, Options{APIGroup: group, Connection: ConnLocal, ObjectName: "ab"}); !errors.Is(err, ErrNotAdoptable) {
		t.Fatalf("dotted table name: err = %v", err)
	}
}

func TestGenerate_PrimaryKey(t *testing.T) {
	base := func(pk []string, typ string) *Table {
		return &Table{Schema: "erp", Name: "t", PrimaryKey: pk, Columns: []Column{col("k", typ, notNull), col("j", "int4", notNull), col("title", "text")}}
	}
	for _, typ := range []string{"uuid", "int2", "int4", "int8", "text", "varchar"} {
		if _, err := Generate(base([]string{"k"}, typ), Options{APIGroup: group, Connection: ConnLocal}); err != nil {
			t.Errorf("pk %s: %v", typ, err)
		}
	}
	for name, tb := range map[string]*Table{
		"none":      base(nil, "int8"),
		"composite": base([]string{"k", "j"}, "int8"),
		"numeric":   base([]string{"k"}, "numeric"),
		"array":     {Schema: "erp", Name: "t", PrimaryKey: []string{"k"}, Columns: []Column{col("k", "_int4", func(c *Column) { c.IsArray = true }), col("x", "text")}},
		"only pk":   {Schema: "erp", Name: "t", PrimaryKey: []string{"k"}, Columns: []Column{col("k", "int8"), col("tags", "_text", func(c *Column) { c.IsArray = true })}},
	} {
		if _, err := Generate(tb, Options{APIGroup: group, Connection: ConnLocal}); !errors.Is(err, ErrNotAdoptable) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// 主键列名为 id 时同样不声明为字段
	tb := &Table{Schema: "erp", Name: "t", PrimaryKey: []string{"id"}, Columns: []Column{col("id", "uuid"), col("title", "text")}}
	r := generate(t, tb, Options{})
	if !slices.Equal(r.Object.Spec.Schema.Properties.Names(), []string{"title"}) || len(r.Skipped) != 0 {
		t.Fatalf("fields = %v skipped = %v", r.Object.Spec.Schema.Properties.Names(), r.Skipped)
	}
	if r.Object.Spec.TitleField != "title" {
		t.Fatalf("titleField = %q", r.Object.Spec.TitleField)
	}
}

func TestGenerate_TitleField(t *testing.T) {
	cases := []struct {
		cols []Column
		want string
	}{
		{[]Column{col("k", "int8"), col("note", "text"), col("subject", "text")}, "subject"},
		{[]Column{col("k", "int8"), col("qty", "int4"), col("note", "text"), col("memo", "text")}, "note"},
		{[]Column{col("k", "int8"), col("qty", "int4"), col("price", "float8")}, "qty"},
		{[]Column{col("k", "int8"), col("name", "int4"), col("label", "varchar")}, "label"}, // name 不是 text
	}
	for _, c := range cases {
		r := generate(t, &Table{Schema: "s", Name: "t", PrimaryKey: []string{"k"}, Columns: c.cols}, Options{})
		if r.Object.Spec.TitleField != c.want {
			t.Errorf("%v: titleField = %q, want %q", c.cols, r.Object.Spec.TitleField, c.want)
		}
	}
}

func TestGenerate_NoTitleUsesTableName(t *testing.T) {
	r := generate(t, &Table{Schema: "s", Name: "orders", PrimaryKey: []string{"k"}, Columns: []Column{col("k", "int8"), col("x", "text")}}, Options{})
	if r.Object.Metadata.Title != "orders" || r.Object.Metadata.Description != "" {
		t.Fatalf("metadata = %+v", r.Object.Metadata)
	}
}

func TestGenerate_Options(t *testing.T) {
	tb := customerTable()
	if _, err := Generate(tb, Options{Connection: ConnLocal}); err == nil {
		t.Error("missing APIGroup accepted")
	}
	if _, err := Generate(tb, Options{APIGroup: group}); err == nil {
		t.Error("missing connection accepted")
	}
	if _, err := Generate(tb, Options{APIGroup: group, Connection: "a.b"}); err == nil {
		t.Error("dotted connection accepted")
	}
	r := generate(t, tb, Options{Connection: "erpdb"})
	if r.Object.Metadata.Annotations[group+"/external"] != "erpdb.erp.customer_master" {
		t.Fatalf("annotation = %v", r.Object.Metadata.Annotations)
	}
}

func TestDecodeTypmod(t *testing.T) {
	// varchar(20) 的 atttypmod = 24；numeric(12,2) = ((12 << 16) | 2) + 4
	if l := varcharLength(24); l != 20 {
		t.Errorf("varcharLength = %d", l)
	}
	if l := varcharLength(-1); l != -1 {
		t.Errorf("varcharLength(-1) = %d", l)
	}
	if p, s := numericPrecisionScale((12<<16 | 2) + 4); p != 12 || s != 2 {
		t.Errorf("numeric = %d,%d", p, s)
	}
	if p, s := numericPrecisionScale(-1); p != -1 || s != -1 {
		t.Errorf("numeric(-1) = %d,%d", p, s)
	}
	// numeric(5,-2)（PG 15 起允许负 scale）：scale 为 11 位有符号数
	if p, s := numericPrecisionScale((5<<16 | (0x7ff & -2)) + 4); p != 5 || s != -2 {
		t.Errorf("negative scale = %d,%d", p, s)
	}
}

func TestGenerate_NumericOddScaleFallsBackToNumber(t *testing.T) {
	tb := &Table{Schema: "s", Name: "t", PrimaryKey: []string{"k"}, Columns: []Column{col("k", "int8"),
		col("a", "numeric", func(c *Column) { c.Precision = 5; c.Scale = -2 })}}
	r := generate(t, tb, Options{})
	if f := r.Object.Spec.Schema.Properties.Get("a"); f.Type != "number" || f.XPrecision != nil {
		t.Fatalf("a = %+v", f)
	}
}

func TestExternalOf(t *testing.T) {
	r := generate(t, customerTable(), Options{})
	ext, ok, err := ExternalOf(r.Object, group)
	if err != nil || !ok {
		t.Fatalf("ExternalOf: %v %v", ok, err)
	}
	if *ext != (External{Connection: "local", Schema: "erp", Table: "customer_master", Key: "cust_no"}) {
		t.Fatalf("ext = %+v", ext)
	}
	plain := &dsl.Object{}
	if _, ok, err := ExternalOf(plain, group); ok || err != nil {
		t.Fatalf("plain object: %v %v", ok, err)
	}
	bad := &dsl.Object{}
	bad.Metadata.Annotations = map[string]string{group + "/external": "a.b"}
	if _, _, err := ExternalOf(bad, group); err == nil {
		t.Fatal("malformed annotation accepted")
	}
	bad.Metadata.Annotations = map[string]string{group + "/external": "a.b.c"}
	if _, _, err := ExternalOf(bad, group); err == nil {
		t.Fatal("missing external-key accepted")
	}
}

func TestTakeover(t *testing.T) {
	r := generate(t, customerTable(), Options{})
	// 管理员补充的内容（标题、额外禁用的动词以外的设置）保留
	out, err := Takeover(r.YAML, group)
	if err != nil {
		t.Fatalf("Takeover: %v", err)
	}
	docs, ds := dsl.Parse(out)
	if ds.HasErrors() {
		t.Fatalf("parse: %v", ds)
	}
	o := docs[0].Resource.(*dsl.Object)
	if _, ok := o.Metadata.Annotations[group+"/external"]; ok {
		t.Fatal("external annotation kept")
	}
	if _, ok := o.Metadata.Annotations[group+"/external-key"]; ok {
		t.Fatal("external-key annotation kept")
	}
	if o.Spec.Capabilities != nil && len(o.Spec.Capabilities.Disabled) > 0 {
		t.Fatalf("disabled kept: %v", o.Spec.Capabilities.Disabled)
	}
	if !slices.Equal(o.Spec.Schema.Properties.Names(), r.Object.Spec.Schema.Properties.Names()) || o.Metadata.Title != "客户主数据" {
		t.Fatal("fields or title changed")
	}
	res := dsl.ValidateSource(append([]byte(appDoc), out...), dsl.Options{APIGroup: group, Features: dsl.FeaturesAll})
	if !res.OK() {
		t.Fatalf("taken-over DSL invalid: %v\n%s", res.Diagnostics, out)
	}

	// 外部连接不能直接迁入；普通对象不需要迁入
	r2 := generate(t, customerTable(), Options{Connection: "erpdb"})
	if _, err := Takeover(r2.YAML, group); err == nil {
		t.Fatal("takeover from external connection accepted")
	}
	if _, err := Takeover(out, group); err == nil {
		t.Fatal("takeover of a non-external object accepted")
	}
	if _, err := Takeover(append(append([]byte{}, r.YAML...), []byte("---\n"+string(r.YAML))...), group); err == nil {
		t.Fatal("multiple documents accepted")
	}
}

func TestTakeover_KeepsAdminDisabledVerbs(t *testing.T) {
	r := generate(t, customerTable(), Options{})
	// 管理员在 query / get / aggregate 之外没有可额外禁用的；只验证非接入生成的条目（如 aggregate）保留
	src := strings.Replace(string(r.YAML), "    - create\n", "    - aggregate\n    - create\n", 1)
	out, err := Takeover([]byte(src), group)
	if err != nil {
		t.Fatalf("Takeover: %v\n%s", err, src)
	}
	docs, _ := dsl.Parse(out)
	o := docs[0].Resource.(*dsl.Object)
	if o.Spec.Capabilities == nil || !slices.Equal(o.Spec.Capabilities.Disabled, []string{"aggregate"}) {
		t.Fatalf("disabled = %+v\n%s", o.Spec.Capabilities, out)
	}
}

func TestSourceTypes(t *testing.T) {
	keyType, cols := SourceTypes(customerTable())
	if keyType != "int8" || cols["name"] != "varchar" || cols["level"] != "cust_level" || cols["tags"] != "_text" {
		t.Fatalf("SourceTypes = %s %v", keyType, cols)
	}
	if _, ok := cols["cust_no"]; ok {
		t.Fatal("primary key listed as column")
	}
	if k, _ := SourceTypes(&Table{}); k != "" {
		t.Fatalf("no pk: %q", k)
	}
}
