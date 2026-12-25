package physical_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func compile(t *testing.T, src string) *physical.Model {
	t.Helper()
	app := st.App(t, src)
	m, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func colNames(t *physical.Table) []string {
	var out []string
	for _, c := range t.Columns {
		out = append(out, c.Name)
	}
	return out
}

func TestCompileTableAndSystemColumns(t *testing.T) {
	m := compile(t, st.Join(st.Application, st.Customer))
	if m.App != st.Key || m.FormatVer != physical.FormatVersion || physical.FormatVersion != 1 {
		t.Fatalf("模型头 = %q %d", m.App, m.FormatVer)
	}
	tb := m.Tables[st.CustomerID]
	if tb == nil || len(m.Tables) != 1 {
		t.Fatalf("表 = %v", m.Tables)
	}
	if tb.Name != "customer" || tb.ObjectID != st.CustomerID || !tb.RLS {
		t.Fatalf("表头 = %+v", tb)
	}
	want := append(append([]string{}, naming.SystemColumns...), "name", "level")
	if got := colNames(tb); !reflect.DeepEqual(got, want) {
		t.Fatalf("列 = %v，期望 %v", got, want)
	}
	byName := map[string]*physical.Column{}
	for _, c := range tb.Columns {
		byName[c.Name] = c
		if c.Transition != physical.TransitionActive {
			t.Errorf("%s Transition = %q", c.Name, c.Transition)
		}
	}
	id := byName["id"]
	if id.FieldID != "sys:id" || id.PGType != "uuid" || !id.NotNull || id.Default == nil || *id.Default != "uuidv7()" {
		t.Errorf("id = %+v", id)
	}
	if c := byName["row_version"]; c.PGType != "bigint" || !c.NotNull || *c.Default != "1" {
		t.Errorf("row_version = %+v", c)
	}
	if c := byName["_calc_rev"]; c.PGType != "integer" || !c.NotNull || *c.Default != "0" {
		t.Errorf("_calc_rev = %+v", c)
	}
	if c := byName["owner_id"]; c.NotNull || c.Default != nil {
		t.Errorf("owner_id = %+v", c)
	}
	for _, n := range []string{"created_at", "updated_at"} {
		if c := byName[n]; c.PGType != "timestamptz" || !c.NotNull {
			t.Errorf("%s = %+v", n, c)
		}
	}
	if c := byName["name"]; c.FieldID != st.CustNameID || c.PGType != "text" || c.NotNull || c.Default != nil {
		t.Errorf("name = %+v", c)
	}

	idx := map[string]*physical.Index{}
	for _, i := range tb.Indexes {
		idx[i.ID] = i
	}
	pk := idx["auto:pk:"+st.CustomerID]
	if pk == nil || pk.Name != "pk_t9q2w7e401" || !pk.Primary || !reflect.DeepEqual(pk.Columns, []string{"id"}) {
		t.Fatalf("主键 = %+v", pk)
	}
	// 非唯一 btree 索引末尾追加 id（方向同最后一列），排序 "<列>, id" 可以直接按索引顺序读（ADR-535）
	for id, wantCols := range map[string][]string{"sys_owner": {"owner_id", "id"}, "sys_upd": {"updated_at DESC", "id DESC"}, "sys_crt": {"created_at DESC", "id DESC"}} {
		i := idx["auto:"+id+":"+st.CustomerID]
		if i == nil || i.Name != "ix_t9q2w7e401_"+id || i.Unique || i.Method != "btree" || !reflect.DeepEqual(i.Columns, wantCols) {
			t.Errorf("%s = %+v", id, i)
		}
	}

	if len(tb.Policies) != 1 {
		t.Fatalf("策略 = %+v", tb.Policies)
	}
	p := tb.Policies[0]
	if p.Name != "rls_t9q2w7e401" || p.Command != "ALL" || !reflect.DeepEqual(p.Roles, []string{"zeokeel_app_crm_rw"}) || p.WithCheck != "true" {
		t.Fatalf("策略 = %+v", p)
	}
	if p.Using != "owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid" {
		t.Fatalf("USING 应取自 PolicyCompiler: %s", p.Using)
	}
}

func TestCompileReferencesDefaultsIndexes(t *testing.T) {
	m := compile(t, st.Join(st.Application, st.Customer, st.Opportunity))
	tb := m.Tables[st.OppID]
	cols := map[string]*physical.Column{}
	for _, c := range tb.Columns {
		cols[c.Name] = c
	}
	if c := cols["customer"]; c.PGType != "uuid" {
		t.Errorf("customer = %+v", c)
	}
	if c := cols["amount"]; c.PGType != "numeric(18,2)" {
		t.Errorf("amount = %+v", c)
	}
	if c := cols["quantity"]; c.PGType != "bigint" || c.Default == nil || *c.Default != "1" {
		t.Errorf("quantity = %+v", c)
	}
	if c := cols["stage"]; c.Default == nil || *c.Default != "'lead'::text" {
		t.Errorf("stage = %+v", c)
	}
	if len(tb.ForeignKeys) != 1 {
		t.Fatalf("FK = %+v", tb.ForeignKeys)
	}
	fk := tb.ForeignKeys[0]
	if fk.ID != "auto:fk:"+st.OppCustID || fk.Name != "fk_t9q2w7e410_t9q2w7e412" || fk.RefSchema != "app_crm" || fk.RefTable != "customer" ||
		!reflect.DeepEqual(fk.Columns, []string{"customer"}) || !reflect.DeepEqual(fk.RefColumns, []string{"id"}) || fk.OnDelete != "RESTRICT" {
		t.Fatalf("FK = %+v", fk)
	}
	idx := map[string]*physical.Index{}
	for _, i := range tb.Indexes {
		idx[i.ID] = i
	}
	if i := idx["auto:fk:"+st.OppCustID]; i == nil || i.Name != "ix_t9q2w7e410_t9q2w7e412" || !reflect.DeepEqual(i.Columns, []string{"customer", "id"}) {
		t.Errorf("FK 索引 = %+v", i)
	}
	if i := idx[st.OppIdxID]; i == nil || i.Name != "ix_t9q2w7e410_t9q2w7e420" || i.Unique || i.Where != "" ||
		!reflect.DeepEqual(i.Columns, []string{"customer", "stage", "id"}) {
		t.Errorf("普通索引 = %+v", i)
	}
	if i := idx[st.OppUniqIdxID]; i == nil || i.Name != "ux_t9q2w7e410_t9q2w7e421" || !i.Unique || i.Where != "deleted_at IS NULL" {
		t.Errorf("唯一索引 = %+v", i)
	}
}

func TestCompileNotNullAndRuntimeDefaults(t *testing.T) {
	cust := st.Replace(st.Customer, "maxLength: 200,", "maxLength: 200, default: \"无名\", x-zeokeel-db: {notNull: true},")
	cust = st.Replace(cust, "      level:", "      sales: {type: string, format: uuid, x-zeokeel-type: user, title: 销售, default: $me, x-zeokeel-id: "+st.CustPhoneID+"}\n      level:")
	m := compile(t, st.Join(st.Application, cust))
	tb := m.Tables[st.CustomerID]
	for _, c := range tb.Columns {
		switch c.Name {
		case "name":
			if !c.NotNull || c.NotNullConstraint != "nn_t9q2w7e401_t9q2w7e402" || c.Default == nil || *c.Default != "'无名'::text" {
				t.Errorf("name = %+v", c)
			}
		case "sales":
			if c.Default != nil {
				t.Errorf("运行时默认值不应生成 DB DEFAULT: %+v", c)
			}
		}
	}
}

func TestDefaultLiteral(t *testing.T) {
	cases := []struct {
		pg   string
		v    any
		want string
	}{
		{"text", "it's", "'it''s'::text"},
		{"bigint", json.Number("-5"), "'-5'::bigint"},
		{"bigint", json.Number("7"), "7"},
		{"numeric(18,2)", json.Number("1.50"), "1.50"},
		{"boolean", true, "true"},
		{"date", "2026-01-02", "'2026-01-02'::date"},
		{"text[]", []any{"a", "b"}, "'{a,b}'::text[]"},
		{"jsonb", map[string]any{"a": json.Number("1")}, `'{"a":1}'::jsonb`},
	}
	for _, c := range cases {
		got, ok := physical.DefaultLiteral(c.pg, c.v)
		if !ok || got != c.want {
			t.Errorf("DefaultLiteral(%s, %v) = %q %v，期望 %q", c.pg, c.v, got, ok, c.want)
		}
	}
	for _, v := range []any{"$me", "$today", "$now", nil} {
		if _, ok := physical.DefaultLiteral("text", v); ok {
			t.Errorf("%v 不应生成 DB 默认值", v)
		}
	}
}

func TestCompileOtherTypes(t *testing.T) {
	obj := `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: project
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E501
  title: 项目
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E502}
      members: {type: array, title: 成员, x-zeokeel-type: multiuser, items: {type: string, format: uuid}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E503}
      code: {type: string, title: 编号, readOnly: true, x-zeokeel-type: autonumber, x-zeokeel-autonumber: {format: "P-{seq:4}"}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E504}
      customers: {type: array, title: 客户, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E505}
      contract: {type: string, format: uuid, title: 合同, x-zeokeel-type: file, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E506}
      docs: {type: array, title: 附件, x-zeokeel-type: multifile, items: {type: string, format: uuid}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E507}
`
	m := compile(t, st.Join(st.Application, st.Customer, obj))
	tb := m.Tables["obj_01JF8Z6X3T8ZK4MNT9Q2W7E501"]
	names := strings.Join(colNames(tb), ",")
	if strings.Contains(names, "customers") || strings.Contains(names, "docs") {
		t.Errorf("multiref、multifile 不建列: %s", names)
	}
	idx := map[string]*physical.Index{}
	for _, i := range tb.Indexes {
		idx[i.ID] = i
	}
	if i := idx["auto:gin:fld_01JF8Z6X3T8ZK4MNT9Q2W7E503"]; i == nil || i.Method != "gin" || i.Name != "gx_t9q2w7e501_t9q2w7e503" {
		t.Errorf("GIN = %+v", i)
	}
	if i := idx["auto:autonumber:fld_01JF8Z6X3T8ZK4MNT9Q2W7E504"]; i == nil || !i.Unique || i.Where != "deleted_at IS NULL" || i.Name != "ux_t9q2w7e501_t9q2w7e504" {
		t.Errorf("自动编号 = %+v", i)
	}
	var fileFK *physical.ForeignKey
	for _, fk := range tb.ForeignKeys {
		if fk.ID == "auto:fk:fld_01JF8Z6X3T8ZK4MNT9Q2W7E506" {
			fileFK = fk
		}
	}
	if fileFK == nil || fileFK.RefSchema != "app_crm_sys" || fileFK.RefTable != "files" {
		t.Errorf("file FK = %+v", fileFK)
	}
	mm := m.M2M["fld_01JF8Z6X3T8ZK4MNT9Q2W7E505"]
	if mm == nil || mm.Name != "m2m_t9q2w7e501_t9q2w7e505" || !reflect.DeepEqual(colNames(mm), []string{"source_id", "target_id"}) || len(mm.ForeignKeys) != 2 {
		t.Fatalf("中间表 = %+v", mm)
	}
}

func TestCompilePolicyErrors(t *testing.T) {
	src := st.Join(st.Application, st.Customer)
	app := st.App(t, src)
	if _, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src)}); err == nil {
		t.Fatal("缺少 PolicyCompiler 应报错")
	}
	boom := errors.New("boom")
	_, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{Err: boom}})
	if !errors.Is(err, boom) {
		t.Fatalf("应传递 PolicyCompiler 的错误: %v", err)
	}
}

func TestModelJSONRoundTrip(t *testing.T) {
	m := compile(t, st.Join(st.Application, st.Customer, st.Opportunity))
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	back, err := physical.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m, back) {
		t.Fatalf("往返不一致:\n%s", b)
	}
	if _, err := physical.Unmarshal([]byte(`{"formatVer": 2}`)); err == nil {
		t.Fatal("未知格式版本应报错")
	}
	empty := physical.Empty(st.Key)
	if empty.App != st.Key || len(empty.Tables) != 0 || empty.FormatVer != 1 {
		t.Fatalf("空模型 = %+v", empty)
	}
	if m.TableByName("opportunity") == nil || m.TableByName("nope") != nil {
		t.Fatal("TableByName")
	}
}

// 汇总字段生成汇总函数（第 6.3 节、第 7.7 节）：函数名 rollup_<对象短码>_<字段短码>，
// 函数体为更新父记录的 UPDATE（子表带 schema 限定、过滤翻译自 CEL 可翻译子集、软删除的子记录不计入）。
func TestCompileRollupFunctions(t *testing.T) {
	m := compile(t, st.Join(st.Application, st.CustomerRollups(), st.Opportunity))
	if len(m.Functions) != 2 {
		t.Fatalf("函数 = %+v", m.Functions)
	}
	byField := map[string]*physical.Function{}
	for _, f := range m.Functions {
		byField[f.FieldID] = f
		if f.Kind != physical.FunctionRollup || f.ObjectID != st.CustomerID {
			t.Errorf("函数 = %+v", f)
		}
	}
	sum := byField[st.CustOppTotalID]
	name, _ := naming.RollupFunctionName(st.CustomerID, st.CustOppTotalID)
	if sum == nil || sum.Name != name {
		t.Fatalf("sum = %+v", sum)
	}
	want := `UPDATE "app_crm"."customer" SET "opp_total" = (SELECT coalesce(sum(c."amount"), 0) FROM "app_crm"."opportunity" c` +
		` WHERE c."customer" = $1 AND c."deleted_at" IS NULL AND ((c.stage = 'won'::text))) WHERE "id" = $1`
	if sum.Definition != want {
		t.Fatalf("sum 定义 =\n%s\n期望\n%s", sum.Definition, want)
	}
	cnt := byField[st.CustOppCountID]
	if cnt == nil || !strings.Contains(cnt.Definition, `SET "opp_count" = (SELECT count(*) FROM "app_crm"."opportunity" c WHERE c."customer" = $1 AND c."deleted_at" IS NULL)`) {
		t.Fatalf("count = %+v", cnt)
	}
	// 函数按名称排序，结果确定。
	if m.Functions[0].Name > m.Functions[1].Name {
		t.Fatal("函数未排序")
	}
}

// 有损类型变更的 USING（第 6.6.2 节、第 8.6 节 USING 列）：CEL 中的 self 是迁移前的记录（当前发布版本的字段名与类型），
// 翻译为不带表别名、字面量内联的 SQL；列名取 switch 时（改名之后）的名字。
func TestTranslateUsing(t *testing.T) {
	cur := st.App(t, st.Join(st.Application, st.Customer+"      note: {type: string, title: 备注, x-zeokeel-id: "+st.CustPhoneID+"}\n"))
	next := st.App(t, st.Join(st.Application, st.Replace(st.Customer, "      level:\n", "      grade:\n")+
		"      note: {type: integer, title: 备注, x-zeokeel-id: "+st.CustPhoneID+"}\n"))
	got, err := physical.TranslateUsing(cur, next, st.Key, st.CustPhoneID, "size(self.note) + size(self.level)", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "char_length(note)") || !strings.Contains(got, "char_length(grade)") {
		t.Fatalf("USING = %s", got)
	}
	if got, err := physical.TranslateUsing(cur, next, st.Key, st.CustPhoneID, "self.note == 'x' ? 1 : 2", nil); err == nil {
		t.Fatalf("不在可翻译子集中的结构应报错: %s", got)
	}
	if _, err := physical.TranslateUsing(cur, next, st.Key, st.CustPhoneID, "user.id", nil); err == nil {
		t.Fatal("USING 禁止 user")
	}
	if _, err := physical.TranslateUsing(cur, next, st.Key, "fld_01JF8Z6X3T8ZK4MNT9Q2W7E4ZZ", "1", nil); err == nil {
		t.Fatal("字段不存在应报错")
	}
}

// 跨应用引用（第 6.3 节、第 5.5.3 节）：uuid 列，不建 FK；app 为本应用 key 时与同应用引用相同。
func TestCompileCrossAppRef(t *testing.T) {
	src := strings.Replace(st.Join(st.Application, st.Customer, st.Opportunity), "x-zeokeel-ref: {object: customer}",
		"x-zeokeel-ref: {object: customer, app: hr}", 1)
	tb := compile(t, src).Tables[st.OppID]
	var col *physical.Column
	for _, c := range tb.Columns {
		if c.Name == "customer" {
			col = c
		}
	}
	if col == nil || col.PGType != "uuid" {
		t.Fatalf("customer = %+v", col)
	}
	if len(tb.ForeignKeys) != 0 {
		t.Fatalf("跨应用引用不应建 FK：%+v", tb.ForeignKeys)
	}
	src = strings.Replace(st.Join(st.Application, st.Customer, st.Opportunity), "x-zeokeel-ref: {object: customer}",
		"x-zeokeel-ref: {object: customer, app: "+st.Key+"}", 1)
	if tb := compile(t, src).Tables[st.OppID]; len(tb.ForeignKeys) != 1 {
		t.Fatalf("app 为本应用时应建 FK：%+v", tb.ForeignKeys)
	}
}

// nullsNotDistinct（ADR-065）：唯一索引的空值视为相同。
func TestCompileNullsNotDistinct(t *testing.T) {
	src := strings.Replace(st.Join(st.Application, st.Customer, st.Opportunity), "fields: [name], unique: true}",
		"fields: [name], unique: true, nullsNotDistinct: true}", 1)
	tb := compile(t, src).Tables[st.OppID]
	for _, i := range tb.Indexes {
		if i.ID == st.OppUniqIdxID {
			if !i.NullsNotDistinct || !i.Unique || i.Where != physical.UniqueWhere {
				t.Fatalf("索引 = %+v", i)
			}
			return
		}
	}
	t.Fatal("缺少唯一索引")
}
