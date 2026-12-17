package plan_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

var update = flag.Bool("update", false, "重写 testdata 中的期望计划")

func build(t *testing.T, oldSrc, newSrc string, opts plan.Options) *plan.Plan {
	t.Helper()
	in := diff.Input{Cur: physical.Empty(st.Key)}
	if oldSrc != "" {
		in.CurApp = st.App(t, oldSrc)
		m, err := physical.Compile(in.CurApp, physical.Options{Key: st.Key, Content: st.Content(t, oldSrc), Policies: st.RolePolicies{}})
		if err != nil {
			t.Fatal(err)
		}
		in.Cur = m
	}
	in.TargetApp = st.App(t, newSrc)
	var prev *physical.Model
	if oldSrc != "" {
		prev = in.Cur
	}
	m, err := physical.Compile(in.TargetApp, physical.Options{Key: st.Key, Content: st.Content(t, newSrc), Policies: st.RolePolicies{}, Prev: prev})
	if err != nil {
		t.Fatal(err)
	}
	in.Target = m
	opts.Key = st.Key
	if opts.MigrationID == "" {
		opts.MigrationID = "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C"
	}
	if opts.Timezone == "" {
		opts.Timezone = "Asia/Shanghai"
	}
	p, err := plan.Build(diff.Diff(in), m, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var (
	base    = st.Join(st.Application, st.Customer)
	withOpp = st.Join(st.Application, st.Customer, st.Opportunity)
	phone   = "      phone: {type: string, title: 电话, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	noIdx   = strings.Replace(withOpp, `  indexes:
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420, fields: [customer, stage]}
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E421, fields: [name], unique: true}
`, "", 1)
	withDefault = strings.Replace(base+phone, "title: 电话,", "title: 电话, default: x,", 1)
	withNN      = strings.Replace(base+phone, "title: 电话,", "title: 电话, default: x, x-zeokeel-db: {notNull: true},", 1)
	project     = `apiVersion: paas.example.com/v1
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
`
	note       = "      note: {type: string, title: 备注, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	formula    = "      score: {type: integer, title: 分, readOnly: true, x-zeokeel-formula: \"1\", x-zeokeel-id: " + st.CustPhoneID + "}\n"
	buddy      = "      buddy: {type: string, format: uuid, title: 关联, x-zeokeel-ref: {object: customer}, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	closeDate  = "      close_date: {type: string, format: date, title: 日期, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E415}\n"
	projectM2M = project + "      customers: {type: array, title: 客户, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E505}\n"
)

// 第 17.2 节第 1 条：第 6.6.2 节操作表的每一行有输入（旧 DSL、新 DSL）与期望计划（文本快照）。
var cases = []struct {
	name     string
	old, new string
	opts     plan.Options
}{
	{"create_app", "", base, plan.Options{}},
	{"create_object", base, withOpp, plan.Options{}},
	{"add_column", base, base + phone, plan.Options{}},
	{"add_column_not_null", base, withNN, plan.Options{}},
	{"add_ref_column", base, base + "      buddy: {type: string, format: uuid, title: 关联, x-zeokeel-ref: {object: customer}, x-zeokeel-id: " + st.CustPhoneID + "}\n", plan.Options{}},
	{"set_default", base + phone, withDefault, plan.Options{}},
	{"drop_default", withDefault, base + phone, plan.Options{}},
	{"rename_column", base + phone, strings.Replace(base+phone, "phone:", "mobile:", 1), plan.Options{}},
	{"rename_table", withOpp, strings.Replace(withOpp, "name: opportunity", "name: deal", 1), plan.Options{}},
	{"non_storage", base, strings.Replace(base, "title: 客户\n", "title: 顾客\n", 1), plan.Options{}},
	{"create_index", noIdx, withOpp, plan.Options{}},
	{"drop_index", withOpp, noIdx, plan.Options{}},
	{"add_not_null", withDefault, withNN, plan.Options{}},
	{"drop_not_null", withNN, withDefault, plan.Options{}},
	{"drop_column", base + phone, base, plan.Options{}},
	{"drop_table", withOpp, base, plan.Options{}},
	{"remove_enum_option", withOpp, strings.Replace(withOpp, "enum: [lead, won, lost]", "enum: [lead, won]", 1), plan.Options{}},
	{"remove_enum_option_mapped", withOpp, strings.Replace(withOpp, "enum: [lead, won, lost]", "enum: [lead, won]", 1),
		plan.Options{EnumMappings: map[string]map[string]*string{st.OppStageID: {"lost": ptr("won")}}}},
	{"alter_type_lossless", withOpp, strings.Replace(withOpp, "x-zeokeel-type: money,", "x-zeokeel-type: money, x-zeokeel-precision: 20,", 1), plan.Options{}},
	{"alter_type_lossy", withOpp, strings.Replace(withOpp, "quantity: {type: integer, title: 数量, default: 1,", "quantity: {type: string, title: 数量, default: \"1\",", 1), plan.Options{}},
	{"alter_type_large", withOpp, strings.Replace(withOpp, "x-zeokeel-type: money,", "x-zeokeel-type: money, x-zeokeel-precision: 20,", 1),
		plan.Options{Stats: map[string]plan.TableStats{"opportunity": {Rows: 5_000_000, Bytes: 2 << 30}}}},
	{"alter_policy", withOpp, st.Join(withOpp, st.RoleSales), plan.Options{}},
	{"create_m2m", st.Join(base, project), st.Join(base, projectM2M), plan.Options{}},
	{"ref_to_multiref", st.Join(base, project+"      customers: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E505}\n"),
		st.Join(base, projectM2M), plan.Options{}},
	{"add_formula", base, base + formula, plan.Options{}},
	{"change_formula", base + formula, strings.Replace(base+formula, `x-zeokeel-formula: "1"`, `x-zeokeel-formula: "2"`, 1), plan.Options{}},
	{"add_fk_existing_column", st.Join(st.Application, st.Customer+buddy, st.Opportunity), strings.Replace(st.Join(st.Application, st.Customer+buddy, st.Opportunity), "{object: customer}, x-zeokeel-id: "+st.CustPhoneID, "{object: opportunity}, x-zeokeel-id: "+st.CustPhoneID, 1), plan.Options{}},
	{"on_delete_change", withOpp, strings.Replace(withOpp, "x-zeokeel-ref: {object: customer}", "x-zeokeel-ref: {object: customer, onDelete: setNull}", 1), plan.Options{}},
	{"alter_type_lossy_using", withOpp, strings.Replace(withOpp, "quantity: {type: integer, title: 数量, default: 1,", "quantity: {type: string, title: 数量, default: \"1\",", 1),
		plan.Options{Using: map[string]string{st.OppQtyID: `"quantity"`}}},
	{"alter_type_lossy_null", base + note, strings.Replace(base+note, "note: {type: string,", "note: {type: integer,", 1),
		plan.Options{Using: map[string]string{st.CustPhoneID: `"note"`}, LossyChoices: map[string]string{st.CustPhoneID: plan.LossyNull}}},
	{"alter_type_date_datetime", base + closeDate, strings.Replace(base+closeDate, "format: date, title: 日期", "format: date-time, title: 日期", 1), plan.Options{}},
	{"narrow_text_enum", base + note, strings.Replace(base+note, "title: 备注,", "title: 备注, enum: [a, b],", 1), plan.Options{}},
	{"drop_m2m", st.Join(base, projectM2M), st.Join(base, project), plan.Options{}},
	{"rename_and_index", base + note, addIndex(strings.Replace(strings.Replace(base+note, "note:", "memo:", 1), "name: customer\n", "name: client\n", 1)), plan.Options{}},
}

// addIndex 在 customer（已改名为 client）上加一个引用改名后列的索引：online 步骤必须使用改名前的表名与列名。
func addIndex(src string) string {
	return strings.Replace(src, "  schema:\n", "  indexes:\n    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E499, fields: [memo]}\n  schema:\n", 1)
}

func ptr(s string) *string { return &s }

func TestPlanSnapshots(t *testing.T) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := build(t, c.old, c.new, c.opts)
			got := p.Text()
			path := filepath.Join("testdata", c.name+".txt")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读取期望计划（用 -update 生成）: %v", err)
			}
			if got != string(want) {
				t.Fatalf("计划与快照不一致：\n%s", got)
			}
		})
	}
}

func TestRiskAndSupport(t *testing.T) {
	want := map[string]struct {
		risk      plan.Risk
		supported bool
		blocked   bool
	}{
		"create_app":                {plan.RiskLow, true, false},
		"create_object":             {plan.RiskLow, true, false},
		"add_column":                {plan.RiskLow, true, false},
		"add_column_not_null":       {plan.RiskLow, true, false},
		"add_ref_column":            {plan.RiskLow, true, false},
		"set_default":               {plan.RiskLow, true, false},
		"drop_default":              {plan.RiskLow, true, false},
		"rename_column":             {plan.RiskMedium, true, false},
		"rename_table":              {plan.RiskMedium, true, false},
		"non_storage":               {plan.RiskLow, true, false},
		"create_index":              {plan.RiskMedium, true, false},
		"drop_index":                {plan.RiskLow, true, false},
		"add_not_null":              {plan.RiskMedium, true, false},
		"drop_not_null":             {plan.RiskLow, true, false},
		"drop_column":               {plan.RiskHigh, true, false},
		"drop_table":                {plan.RiskHigh, true, false},
		"remove_enum_option":        {plan.RiskMedium, true, false},
		"remove_enum_option_mapped": {plan.RiskMedium, true, false},
		"alter_type_lossless":       {plan.RiskMedium, true, false},
		"alter_type_lossy":          {plan.RiskHigh, true, true},
		"alter_type_large":          {plan.RiskHigh, true, true},
		"alter_policy":              {plan.RiskHigh, true, false},
		"create_m2m":                {plan.RiskLow, true, false},
		"ref_to_multiref":           {plan.RiskHigh, true, true},
		"add_formula":               {plan.RiskLow, true, false},
		"change_formula":            {plan.RiskLow, true, false},
		"add_fk_existing_column":    {plan.RiskMedium, true, false},
		"on_delete_change":          {plan.RiskLow, true, false},
		"alter_type_lossy_using":    {plan.RiskHigh, true, false},
		"alter_type_lossy_null":     {plan.RiskHigh, true, false},
		"alter_type_date_datetime":  {plan.RiskMedium, true, false},
		"narrow_text_enum":          {plan.RiskMedium, true, false},
		"drop_m2m":                  {plan.RiskHigh, true, false},
		"rename_and_index":          {plan.RiskMedium, true, false},
	}
	for _, c := range cases {
		if _, ok := want[c.name]; !ok {
			t.Errorf("用例 %s 没有期望的风险", c.name)
		}
	}
	for _, c := range cases {
		w, ok := want[c.name]
		if !ok {
			continue
		}
		p := build(t, c.old, c.new, c.opts)
		if p.Risk != w.risk || p.Supported() != w.supported || (len(p.Blocked) > 0) != w.blocked {
			t.Errorf("%s: risk=%s supported=%v blocked=%v，期望 %+v", c.name, p.Risk, p.Supported(), p.Blocked, w)
		}
	}
}

func TestStepStructure(t *testing.T) {
	p := build(t, base, withOpp, plan.Options{})
	if p.Target == nil || p.Target.Tables[st.OppID] == nil {
		t.Fatal("计划应携带目标物理模型")
	}
	last := p.Steps[len(p.Steps)-1]
	if last.Kind != plan.StepPublish || last.Phase != plan.PhaseSwitch || last.TxnGroup == nil {
		t.Fatalf("最后一步应为 switch 事务中的发布: %+v", last)
	}
	for i, s := range p.Steps {
		if s.Seq != i+1 {
			t.Fatalf("序号应连续: %+v", s)
		}
		if s.Phase == plan.PhaseExpand && (s.TxnGroup == nil || *s.TxnGroup != 1) {
			t.Fatalf("expand 步骤应在事务组 1: %+v", s)
		}
		if s.Phase == plan.PhaseOnline && s.TxnGroup != nil {
			t.Fatalf("online 步骤不在事务中: %+v", s)
		}
		if s.DoneCheck.Type == "" {
			t.Fatalf("每步都要有完成条件: %+v", s)
		}
	}
	// 已有表上新增索引：CIC，完成条件为索引有效。
	p = build(t, noIdx, withOpp, plan.Options{})
	var cic *plan.Step
	for i := range p.Steps {
		if p.Steps[i].Kind == plan.StepCIC {
			cic = &p.Steps[i]
			break
		}
	}
	if cic == nil || cic.DoneCheck.Type != plan.CheckIndexValid || cic.DoneCheck.Index != "ix_t9q2w7e410_t9q2w7e420" ||
		!strings.Contains(cic.Statements[0], "CONCURRENTLY") {
		t.Fatalf("CIC 步骤 = %+v", cic)
	}
	if !strings.Contains(p.Text(), "长事务") {
		t.Error("含 CIC 的计划说明应提示长事务")
	}
}

func TestRiskHelpers(t *testing.T) {
	if plan.MaxRisk(plan.RiskLow, plan.RiskHigh) != plan.RiskHigh || plan.MaxRisk(plan.RiskCritical, plan.RiskMedium) != plan.RiskCritical {
		t.Fatal("MaxRisk")
	}
	if plan.RiskHigh.Label() != "高" || plan.RiskLow.Label() != "低" {
		t.Fatal("Label")
	}
}
