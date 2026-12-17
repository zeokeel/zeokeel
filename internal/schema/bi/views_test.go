package bi_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// biApp 是开启 BI 的应用：客户带敏感字段 phone（未列入 includeSensitive）与 secret_note（列入），
// 商机带 multiref 字段 partners。
const biApplication = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400
  title: 客户关系管理
spec:
  timezone: Asia/Shanghai
  bi: {enabled: true}
`

const (
	phoneID   = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E404"
	noteID    = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E407"
	partnerID = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E415"
)

func biCustomer() string {
	c := st.Replace(st.Customer, "  titleField: name\n", "  titleField: name\n  bi: {includeSensitive: [secret_note]}\n")
	return c + `      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-id: ` + phoneID + `}
      secret_note: {type: string, title: 备注, x-zeokeel-sensitive: true, x-zeokeel-id: ` + noteID + `}
`
}

func biOpportunity() string {
	return st.Opportunity[:strings.Index(st.Opportunity, "  indexes:")] +
		`      partners: {type: array, title: 伙伴, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer}, x-zeokeel-id: ` + partnerID + "}\n"
}

func biSource() string { return st.Join(biApplication, biCustomer(), biOpportunity()) }

func compileModel(t *testing.T, src string) (*dsl.App, *physical.Model) {
	t.Helper()
	app := st.App(t, src)
	m, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}})
	if err != nil {
		t.Fatal(err)
	}
	return app, m
}

func viewByName(vs []*physical.View, name string) *physical.View {
	for _, v := range vs {
		if v.Name == name {
			return v
		}
	}
	return nil
}

func TestViewsColumnsAndSensitive(t *testing.T) {
	app, m := compileModel(t, biSource())
	vs, err := bi.Views(app, m)
	if err != nil {
		t.Fatal(err)
	}
	c := viewByName(vs, "customer")
	if c == nil || c.Source != st.CustomerID {
		t.Fatalf("customer 视图 = %+v", c)
	}
	want := []string{"id", "created_at", "created_by", "updated_at", "updated_by", "owner_id", "name", "level", "secret_note"}
	if !reflect.DeepEqual(c.Columns, want) {
		t.Errorf("customer 列 = %v，want %v（敏感字段 phone 排除、includeSensitive 保留、无 deleted_at 等系统列）", c.Columns, want)
	}
	o := viewByName(vs, "opportunity")
	if o == nil || strings.Contains(strings.Join(o.Columns, ","), "partners") {
		t.Errorf("opportunity 视图 = %+v（multiref 不出现在对象视图中）", o)
	}
	mm := viewByName(vs, "opportunity__partners")
	if mm == nil || mm.Source != partnerID || !reflect.DeepEqual(mm.Columns, []string{"source_id", "target_id"}) {
		t.Errorf("M2M 视图 = %+v", mm)
	}
	if len(vs) != 3 {
		t.Errorf("视图数 = %d", len(vs))
	}
	// 顺序稳定：按 DSL 中对象顺序，对象视图后紧跟其中间表视图。
	var names []string
	for _, v := range vs {
		names = append(names, v.Name)
	}
	if !reflect.DeepEqual(names, []string{"customer", "opportunity", "opportunity__partners"}) {
		t.Errorf("视图顺序 = %v", names)
	}
}

func TestViewsDisabled(t *testing.T) {
	app, m := compileModel(t, st.Join(st.Application, st.Customer))
	vs, err := bi.Views(app, m)
	if err != nil || vs == nil || len(vs) != 0 {
		t.Fatalf("未开启 BI：%v, %v", vs, err)
	}
}

func TestViewsTrashColumnsExcluded(t *testing.T) {
	app, m := compileModel(t, biSource())
	tb := m.Tables[st.CustomerID]
	tb.Columns = append(tb.Columns, &physical.Column{FieldID: "fld_x", Name: "_trash_abc", PGType: "text"})
	vs, err := bi.Views(app, m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(viewByName(vs, "customer").Columns, ","), "_trash_") {
		t.Error("_trash_ 列不得出现")
	}
}

func TestViewsNameTooLong(t *testing.T) {
	app, m := compileModel(t, biSource())
	// DSL 校验第 4 步应已拒绝；这里绕过校验直接改名，Views 必须报错而不是让 PG 截断。
	app.Objects[1].Metadata.Name = strings.Repeat("o", 60)
	if _, err := bi.Views(app, m); err == nil || !strings.Contains(err.Error(), "63") {
		t.Fatalf("超长视图名应报错，got %v", err)
	}
}

func TestViewsObjectNameTooLong(t *testing.T) {
	app, m := compileModel(t, biSource())
	app.Objects[0].Metadata.Name = strings.Repeat("c", 64)
	if _, err := bi.Views(app, m); err == nil || !strings.Contains(err.Error(), "63") {
		t.Fatalf("超长视图名应报错，got %v", err)
	}
}

func TestViewsMissingTable(t *testing.T) {
	app, m := compileModel(t, biSource())
	delete(m.Tables, st.CustomerID)
	if _, err := bi.Views(app, m); err == nil {
		t.Fatal("缺表应报错")
	}
	app, m = compileModel(t, biSource())
	delete(m.M2M, partnerID)
	if _, err := bi.Views(app, m); err == nil {
		t.Fatal("缺中间表应报错")
	}
}
