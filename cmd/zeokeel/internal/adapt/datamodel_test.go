package adapt

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/snapshot"
)

func fixtureModel(t *testing.T, app *dsl.App) *physical.Model {
	t.Helper()
	m, err := physical.Compile(app, physical.Options{Key: fixtureKey, Content: fixtureContent(t),
		Policies: &PolicyCompiler{Engine: newChecker().Engine}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func fixtureDataModel(t *testing.T) *model.App {
	t.Helper()
	app := fixtureApp(t, nil)
	a, err := DataModel(app, fixtureModel(t, app), 7, "paas.example.com", "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDataModelApp(t *testing.T) {
	a := fixtureDataModel(t)
	if a.Key != fixtureKey || a.SnapshotNo != 7 || a.TimeZone != "Asia/Shanghai" || a.APIGroup != "paas.example.com" || a.DeploymentID != "dep_1" {
		t.Fatalf("App = %+v", a)
	}
	if len(a.Objects) != 2 || a.Objects[0].Name != "customer" || a.Objects[1].Name != "opportunity" {
		t.Fatalf("Objects = %v", a.Objects)
	}
}

func TestDataModelCustomer(t *testing.T) {
	c := fixtureDataModel(t).Object("customer")
	if c.ID != "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401" || c.Title != "客户" || c.Description != "客户档案" || c.TitleField != "name" {
		t.Fatalf("customer = %+v", c)
	}
	if c.History || c.Tier != contract.TierCore || c.Descriptions["query"] != "查询客户" {
		t.Fatalf("History/Tier/Descriptions = %v %v %v", c.History, c.Tier, c.Descriptions)
	}
	if !reflect.DeepEqual(c.Required, []string{"name"}) {
		t.Fatalf("Required = %v", c.Required)
	}
	// 未声明 search 的对象以标题字段兜底参与全文检索（ADR-103）
	if !reflect.DeepEqual(c.SearchFields, []string{"name"}) {
		t.Fatalf("SearchFields = %v", c.SearchFields)
	}
	name := c.Field("name")
	if name.ID != "fld_01JF8Z6X3T8ZK4MNT9Q2W7E402" || name.Title != "客户名称" || name.Type != model.TypeText || name.MaxLength != 200 || name.NotNull {
		t.Fatalf("name = %+v", name)
	}
	if lv := c.Field("level"); lv.Type != model.TypeEnum || !reflect.DeepEqual(lv.Enum, []string{"A", "B"}) || lv.NotNull {
		t.Fatalf("level = %+v", lv)
	}
	dt := c.Field("deal_total")
	want := &model.Rollup{Child: "opportunity", ChildRef: "customer", Aggregate: "sum", Field: "amount",
		FilterFields: []string{"won"}, Filter: "child.won == true"}
	if dt.Rollup == nil || !strings.HasPrefix(dt.Rollup.Function, "rollup_") {
		t.Fatalf("deal_total.Rollup = %+v", dt.Rollup)
	}
	want.Function = dt.Rollup.Function
	if !reflect.DeepEqual(dt.Rollup, want) || !dt.ReadOnly || dt.Scale != 2 || dt.Type != model.TypeMoney {
		t.Fatalf("deal_total = %+v %+v", dt, dt.Rollup)
	}
	if len(c.CreateInput) == 0 || len(c.UpdateInput) == 0 || len(c.RecordOutput) == 0 {
		t.Fatal("缺少 inputSchema / outputSchema")
	}
	// 汇总字段不在 create 输入中
	if strings.Contains(string(c.CreateInput), "deal_total") {
		t.Fatalf("CreateInput = %s", c.CreateInput)
	}
}

func TestDataModelOpportunity(t *testing.T) {
	o := fixtureDataModel(t).Object("opportunity")
	if !o.History || o.Tier != contract.TierExtended || !reflect.DeepEqual(o.Disabled, []string{"export"}) ||
		!reflect.DeepEqual(o.SearchFields, []string{"name"}) || !reflect.DeepEqual(o.Indexes, [][]string{{"customer", "stage"}}) {
		t.Fatalf("opportunity = %+v", o)
	}
	if !reflect.DeepEqual(o.Required, []string{"name", "customer"}) || len(o.Fields) != 16 || o.Fields[0].Name != "name" {
		t.Fatalf("Required/Fields = %v %d", o.Required, len(o.Fields))
	}
	f := func(n string) *model.Field {
		x := o.Field(n)
		if x == nil {
			t.Fatalf("缺少字段 %s", n)
		}
		return x
	}
	if c := f("customer"); c.Type != model.TypeRef || !reflect.DeepEqual(c.Ref, &model.Ref{Object: "customer", OnDelete: "cascade"}) || c.NotNull {
		t.Fatalf("customer = %+v", c)
	}
	if c := f("amount"); c.Type != model.TypeMoney || c.Scale != 2 ||
		!reflect.DeepEqual(c.Validations, []model.Validation{{Rule: "self >= 0.0", Message: "金额不能为负"}}) {
		t.Fatalf("amount = %+v", c)
	}
	if c := f("rate"); c.Type != model.TypeDecimal || c.Scale != 4 {
		t.Fatalf("rate = %+v", c)
	}
	if c := f("quantity"); c.Type != model.TypeInteger || !c.NotNull || !reflect.DeepEqual(c.Default, json.Number("1")) && c.Default != float64(1) {
		t.Fatalf("quantity = %+v (%T)", c, c.Default)
	}
	if c := f("stage"); c.Type != model.TypeEnum || c.Default != "lead" || !reflect.DeepEqual(c.Enum, []string{"lead", "quoting", "won", "lost"}) {
		t.Fatalf("stage = %+v", c)
	}
	for n, want := range map[string]model.LogicalType{"close_date": model.TypeDate, "won": model.TypeBoolean,
		"reviewer": model.TypeUser, "note": model.TypeLongtext, "contract_file": model.TypeFile} {
		if f(n).Type != want {
			t.Errorf("%s.Type = %s", n, f(n).Type)
		}
	}
	if c := f("watchers"); c.Type != model.TypeMultiuser || c.MaxItems != 5 {
		t.Fatalf("watchers = %+v", c)
	}
	if c := f("contacts"); c.Type != model.TypeMultiref || c.Ref.Object != "customer" || !strings.HasPrefix(c.M2MTable, "m2m_") {
		t.Fatalf("contacts = %+v", c)
	}
	if c := f("double"); c.Formula != "has(self.amount) ? self.amount * 2.0 : 0.0" || !c.ReadOnly || !c.Computed() {
		t.Fatalf("double = %+v", c)
	}
	if c := f("code"); !reflect.DeepEqual(c.Autonumber, &model.Autonumber{Format: "OPP-{yyyy}-{seq:4}", Reset: "yearly"}) {
		t.Fatalf("code = %+v", c)
	}
	if c := f("secret"); !c.Sensitive {
		t.Fatalf("secret = %+v", c)
	}
	if c := f("note"); !c.ReadOnly || c.Computed() {
		t.Fatalf("note = %+v", c)
	}
	if c := f("contract_file"); c.MaxSize != 20<<20 || !reflect.DeepEqual(c.Accept, []string{"application/pdf"}) {
		t.Fatalf("contract_file = %+v", c)
	}
	if !reflect.DeepEqual(o.Validations, []model.Validation{{Rule: "!has(self.quantity) || self.quantity > 0",
		Message: "数量必须为正", FieldPath: ".quantity", When: "create"}}) {
		t.Fatalf("Validations = %+v", o.Validations)
	}
	sm := o.StateMachine
	if sm == nil || sm.Field != "stage" || sm.Initial != "lead" || len(sm.Transitions) != 2 {
		t.Fatalf("StateMachine = %+v", sm)
	}
	q := o.Transition("quote")
	if q.ID != "trn_01JF8Z6X3T8ZK4MNT9Q2W7E421" || q.Title != "报价" || !reflect.DeepEqual(q.From, []string{"lead"}) ||
		q.To != "quoting" || q.Guard == "" || q.GuardMessage != "需要金额" || q.Input != nil {
		t.Fatalf("quote = %+v", q)
	}
	l := o.Transition("lose")
	if !reflect.DeepEqual(l.Roles, []string{"sales"}) || !strings.Contains(string(l.Input), `"reason"`) {
		t.Fatalf("lose = %+v", l)
	}
	if strings.Contains(string(o.CreateInput), `"stage"`) || !strings.Contains(string(o.UpdateInput), `"row_version"`) ||
		!strings.Contains(string(o.RecordOutput), `"owner_id"`) {
		t.Fatalf("schema: %s\n%s\n%s", o.CreateInput, o.UpdateInput, o.RecordOutput)
	}
}

func TestDataModelMissingTable(t *testing.T) {
	app := fixtureApp(t, nil)
	if _, err := DataModel(app, physical.Empty(fixtureKey), 1, "g", "d"); err == nil {
		t.Fatal("物理模型缺少表时应报错")
	}
}

func TestParseSize(t *testing.T) {
	for s, want := range map[string]int64{"": 0, "10B": 10, "2KB": 2000, "2KiB": 2048, "3MB": 3e6, "20MiB": 20 << 20, "1GB": 1e9, "1GiB": 1 << 30} {
		got, err := parseSize(s)
		if err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v", s, got, err)
		}
	}
	if _, err := parseSize("5TB"); err == nil {
		t.Fatal("非法单位应报错")
	}
}

func buildWith(t *testing.T, arts map[string]any, no int64) *snapshot.Build {
	t.Helper()
	var compilers []snapshot.Compiler
	for k, v := range arts {
		compilers = append(compilers, constCompiler{k, v})
	}
	var out *snapshot.Build
	compilers = append(compilers, captureCompiler{&out})
	if _, err := snapshot.Compile(context.Background(), snapshot.Base{App: fixtureKey, No: no}, compilers...); err != nil {
		t.Fatal(err)
	}
	return out
}

type constCompiler struct {
	key string
	v   any
}

func (c constCompiler) Key() string                                           { return c.key }
func (c constCompiler) Compile(context.Context, *snapshot.Build) (any, error) { return c.v, nil }

type captureCompiler struct{ out **snapshot.Build }

func (captureCompiler) Key() string { return "test.capture" }
func (c captureCompiler) Compile(_ context.Context, b *snapshot.Build) (any, error) {
	*c.out = b
	return nil, nil
}

func TestSnapshotCompilers(t *testing.T) {
	app := fixtureApp(t, nil)
	b := buildWith(t, map[string]any{schema.ArtifactDSL: app, schema.ArtifactModel: fixtureModel(t, app)}, 9)
	ac := AuthzCompiler{Engine: newChecker().Engine}
	if ac.Key() != ArtifactPolicy || ArtifactPolicy != "authz.policy" {
		t.Fatal(ac.Key())
	}
	v, err := ac.Compile(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	if p := v.(interface{ ObjectNames() []string }); !reflect.DeepEqual(p.ObjectNames(), []string{"customer", "opportunity"}) {
		t.Fatalf("ObjectNames = %v", p.ObjectNames())
	}
	dc := DataModelCompiler{APIGroup: "g", DeploymentID: "d"}
	if dc.Key() != ArtifactDataModel || ArtifactDataModel != "data.model" {
		t.Fatal(dc.Key())
	}
	v, err = dc.Compile(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	m := v.(*model.App)
	if m.SnapshotNo != 9 || m.APIGroup != "g" || m.DeploymentID != "d" || len(m.Objects) != 2 {
		t.Fatalf("model = %+v", m)
	}
	// 缺少 schema 产物时报错
	empty := buildWith(t, map[string]any{}, 1)
	if _, err := ac.Compile(context.Background(), empty); err == nil {
		t.Fatal("缺少 DSL 产物应报错")
	}
	if _, err := dc.Compile(context.Background(), empty); err == nil {
		t.Fatal("缺少 DSL 产物应报错")
	}
}

// 尚未发布 DSL 的应用（快照 0）：空 DSL 与空模型。
func TestSnapshotCompilersEmptyApp(t *testing.T) {
	b := buildWith(t, map[string]any{schema.ArtifactDSL: &dsl.App{Key: fixtureKey}, schema.ArtifactModel: physical.Empty(fixtureKey)}, 0)
	if _, err := (AuthzCompiler{Engine: newChecker().Engine}).Compile(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	v, err := (DataModelCompiler{}).Compile(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	if m := v.(*model.App); m.Key != fixtureKey || len(m.Objects) != 0 {
		t.Fatalf("%+v", m)
	}
}

// TestDataModelAliases：物理模型中列的别名（改名前的旧列名，别名保留期内）进入 model.Object.Aliases（旧名 → 新字段名），
// 注册表据此在第 ④ 步把旧名归一化为新名（第 6.5 节第 5 条、第 10.4.3 节）；已过期的别名不进入。
func TestDataModelAliases(t *testing.T) {
	app := fixtureApp(t, nil)
	m := fixtureModel(t, app)
	ob := app.Object("opportunity")
	tbl := m.Tables[ob.Metadata.ID]
	var col *physical.Column
	for _, c := range tbl.Columns {
		if c.Name == "name" {
			col = c
		}
	}
	if col == nil {
		t.Fatal("商机表没有 name 列")
	}
	now := time.Now()
	col.Aliases = []physical.Alias{{Name: "title_old", Until: now.Add(24 * time.Hour)}, {Name: "gone", Until: now.Add(-time.Hour)}}
	a, err := DataModel(app, m, 7, "paas.example.com", "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Object("opportunity").Aliases; !reflect.DeepEqual(got, map[string]string{"title_old": "name"}) {
		t.Fatalf("Aliases = %v", got)
	}
	if got := a.Object("customer").Aliases; len(got) != 0 {
		t.Fatalf("customer Aliases = %v", got)
	}
}

// 跨应用引用（第 5.5.3 节）：model.Ref.App 为目标应用 key；app 等于本应用 key 时视为同应用引用。
func TestDataFieldCrossAppRef(t *testing.T) {
	o := &dsl.Object{}
	mk := func(app string) dsl.Property {
		return dsl.Property{Name: "contact", Schema: &dsl.Schema{Type: "string", Format: "uuid", XID: "fld_x",
			XRef: &dsl.RefSpec{Object: "employee", App: app}}}
	}
	f, err := dataField(fixtureKey, o, mk("hr"), &physical.Table{}, physical.Empty(fixtureKey))
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != model.TypeRef || !reflect.DeepEqual(f.Ref, &model.Ref{Object: "employee", App: "hr"}) || !f.Ref.CrossApp() {
		t.Fatalf("跨应用 Ref = %+v", f.Ref)
	}
	f, err = dataField(fixtureKey, o, mk(fixtureKey), &physical.Table{}, physical.Empty(fixtureKey))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Ref, &model.Ref{Object: "employee"}) || f.Ref.CrossApp() {
		t.Fatalf("本应用 Ref = %+v", f.Ref)
	}
}

// 第 5.5.4 节：type: number（无 x-zeokeel-type）推断为 decimal，JSON 表示为数字（model.Field.JSONNumber）。
func TestDataFieldInferredNumber(t *testing.T) {
	o := &dsl.Object{}
	f, err := dataField(fixtureKey, o, dsl.Property{Name: "amount", Schema: &dsl.Schema{Type: "number", XID: "fld_n"}}, &physical.Table{}, physical.Empty(fixtureKey))
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != model.TypeDecimal || !f.JSONNumber {
		t.Fatalf("type: number → decimal 且 JSONNumber：%+v", f)
	}
	f, err = dataField(fixtureKey, o, dsl.Property{Name: "amount", Schema: &dsl.Schema{Type: "string", XType: dsl.TypeMoney, XID: "fld_m"}}, &physical.Table{}, physical.Empty(fixtureKey))
	if err != nil {
		t.Fatal(err)
	}
	if f.JSONNumber {
		t.Fatal("money 为十进制字符串")
	}
}

// 唯一业务字段（第 7.12.1 节，ADR-053）：只含一个字段的 unique 索引进入 UniqueKeys；多字段唯一索引、普通索引不进入。
func TestDataModelUniqueKeys(t *testing.T) {
	app := fixtureApp(t, nil)
	m := fixtureModel(t, app)
	for _, o := range app.Objects {
		if o.Metadata.Name == "customer" {
			o.Spec.Indexes = append(o.Spec.Indexes, dsl.Index{Fields: []string{"name"}, Unique: true},
				dsl.Index{Fields: []string{"name", "level"}, Unique: true}, dsl.Index{Fields: []string{"level"}})
		}
	}
	a, err := DataModel(app, m, 7, "paas.example.com", "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Object("customer").UniqueKeys; !reflect.DeepEqual(got, []string{"name"}) {
		t.Fatalf("UniqueKeys = %v", got)
	}
	if got := a.Object("opportunity").UniqueKeys; len(got) != 0 {
		t.Fatalf("UniqueKeys = %v", got)
	}
}
