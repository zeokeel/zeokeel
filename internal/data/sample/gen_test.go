package sample

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

func TestPatternStrings(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, p := range []string{`^[A-Z]{3}-\d{4}$`, `^1[3-9]\d{9}$`, `[a-z]+@example\.com`, `^(SO|PO)-\d{2,4}$`, `^\w+$`, `^[\p{Han}]{2,4}$`, `^.{3}x?$`} {
		re := regexp.MustCompile(p)
		for range 50 {
			s, ok := fromPattern(r, p, 0, 0)
			if !ok || !re.MatchString(s) {
				t.Fatalf("%s: %q (ok=%v)", p, s, ok)
			}
		}
	}
	// 长度约束：满足 minLength / maxLength。
	for range 50 {
		s, ok := fromPattern(r, `^[a-z]+$`, 5, 6)
		if !ok || len(s) < 5 || len(s) > 6 {
			t.Fatalf("%q %v", s, ok)
		}
	}
	if _, ok := fromPattern(r, `(?<=a)b`, 0, 0); ok {
		t.Fatal("无法解析的模式应返回 false")
	}
}

// allTypes 返回覆盖第 5.5.4 节全部逻辑类型的对象（含约束与 CEL 规则），以及引用目标对象 customer。
func allTypes() (*model.App, *model.Object) {
	cust := &model.Object{ID: "obj_c", Name: "customer", Title: "客户", TitleField: "name",
		Fields:   []*model.Field{{ID: "f_cn", Name: "name", Title: "客户名称", Type: model.TypeText}},
		Required: []string{"name"}}
	f := func(name, title string, t model.LogicalType) *model.Field {
		return &model.Field{ID: "fld_" + name, Name: name, Title: title, Type: t}
	}
	thing := &model.Object{ID: "obj_t", Name: "thing", Title: "事项", TitleField: "name", Fields: []*model.Field{
		func() *model.Field { x := f("name", "名称", model.TypeText); x.MaxLength = 20; return x }(),
		f("note", "备注", model.TypeLongtext),
		f("body", "正文", model.TypeRichtext),
		{ID: "fld_qty", Name: "qty", Title: "数量", Type: model.TypeInteger,
			Validations: []model.Validation{{Rule: "self <= 10", Message: "不超过 10"}}},
		{ID: "fld_price", Name: "price", Title: "单价", Type: model.TypeDecimal, Scale: 4},
		{ID: "fld_rate", Name: "rate", Title: "比率", Type: model.TypeDecimal, Scale: 6},
		{ID: "fld_amount", Name: "amount", Title: "金额", Type: model.TypeMoney, Scale: 2,
			Validations: []model.Validation{{Rule: "self >= 100.0", Message: "金额至少 100"}}},
		f("ratio", "占比", model.TypePercent),
		f("active", "启用", model.TypeBoolean),
		f("start_date", "开始日期", model.TypeDate),
		f("end_date", "结束日期", model.TypeDate),
		f("happened_at", "发生时间", model.TypeDatetime),
		f("at_time", "时刻", model.TypeTime),
		{ID: "fld_level", Name: "level", Title: "等级", Type: model.TypeEnum, Enum: []string{"A", "B", "C"}},
		{ID: "fld_tags", Name: "tags", Title: "标签", Type: model.TypeMultienum, Enum: []string{"x", "y", "z", "w"}, MaxItems: 2},
		f("owner_user", "负责人", model.TypeUser),
		f("watchers", "关注人", model.TypeMultiuser),
		f("dept", "部门", model.TypeDepartment),
		{ID: "fld_customer", Name: "customer", Title: "客户", Type: model.TypeRef, Ref: &model.Ref{Object: "customer"}},
		{ID: "fld_related", Name: "related", Title: "相关客户", Type: model.TypeMultiref, Ref: &model.Ref{Object: "customer"}},
		{ID: "fld_other", Name: "other", Title: "外部客户", Type: model.TypeRef, Ref: &model.Ref{Object: "customer", App: "crm2"}},
		f("contract_file", "合同", model.TypeFile),
		f("attachments", "附件", model.TypeMultifile),
		f("email", "邮箱", model.TypeEmail),
		f("phone", "电话", model.TypePhone),
		f("site", "网站", model.TypeURL),
		f("extra", "扩展", model.TypeJSON),
		{ID: "fld_code", Name: "code", Title: "编号", Type: model.TypeAutonumber, ReadOnly: true, Autonumber: &model.Autonumber{Format: "T-{seq:4}"}},
		{ID: "fld_double", Name: "double", Title: "双倍", Type: model.TypeMoney, ReadOnly: true, Formula: "self.amount * 2.0"},
		f("serial", "序列号", model.TypeText),
		f("status", "状态", model.TypeEnum),
	},
		Required:     []string{"name", "amount", "start_date"},
		StateMachine: &model.StateMachine{Field: "status", Initial: "draft"},
		Validations: []model.Validation{{Rule: "!has(self.end_date) || self.end_date >= self.start_date", Message: "结束日期不能早于开始日期",
			FieldPath: ".end_date"}},
	}
	thing.Fields[len(thing.Fields)-1].Enum = []string{"draft", "done"}
	thing.CreateInput = json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,
"required":["name","amount","start_date"],"properties":{
"name":{"type":"string","maxLength":20},
"note":{"type":"string"},
"body":{"type":"string"},
"qty":{"type":"integer","minimum":1,"maximum":50},
"price":{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"},
"rate":{"type":"number","minimum":0,"exclusiveMaximum":1},
"amount":{"type":"string","pattern":"^-?\\d+(\\.\\d+)?$"},
"ratio":{"type":"number","minimum":0,"maximum":1},
"active":{"type":"boolean"},
"start_date":{"type":"string","format":"date"},
"end_date":{"type":"string","format":"date"},
"happened_at":{"type":"string","format":"date-time"},
"at_time":{"type":"string","format":"time"},
"level":{"type":"string","enum":["A","B","C"]},
"tags":{"type":"array","items":{"type":"string","enum":["x","y","z","w"]},"maxItems":2,"uniqueItems":true},
"owner_user":{"type":"string","format":"uuid"},
"watchers":{"type":"array","items":{"type":"string","format":"uuid"}},
"dept":{"type":"string","format":"uuid"},
"customer":{"type":"string","format":"uuid"},
"related":{"type":"array","items":{"type":"string","format":"uuid"},"minItems":1},
"other":{"type":"string","format":"uuid"},
"contract_file":{"type":"string","format":"uuid"},
"attachments":{"type":"array","items":{"type":"string","format":"uuid"}},
"email":{"type":"string","format":"email"},
"phone":{"type":"string","pattern":"^1[3-9]\\d{9}$"},
"site":{"type":"string","format":"uri"},
"extra":{"type":"object"},
"serial":{"type":"string","pattern":"^[A-Z]{2}-\\d{3}$","minLength":6,"maxLength":6},
"idempotency_key":{"type":"string","maxLength":128}}}`)
	return &model.App{Key: "demo", TimeZone: "Asia/Shanghai", Objects: []*model.Object{cust, thing}}, thing
}

// validatingWriter 模拟写入管道：create 输入 Schema（format 断言）+ 必填、枚举与 CEL 规则（calc.Validate）。
type validatingWriter struct {
	t       *testing.T
	app     *model.App
	schemas map[string]*jsonschema.Schema
	calc    *calc.Calc
	records map[string][]map[string]any
	ids     map[string][]uuid.UUID
	updates int
	// fail 返回非 nil 时，create 直接返回该错误（注入失败）。
	fail  func(object string, attempt int) error
	calls map[string]int
}

func newValidatingWriter(t *testing.T, app *model.App) *validatingWriter {
	w := &validatingWriter{t: t, app: app, schemas: map[string]*jsonschema.Schema{}, calc: calc.New(expr.NewEngine(expr.EngineOptions{}), app.Location()),
		records: map[string][]map[string]any{}, ids: map[string][]uuid.UUID{}, calls: map[string]int{}}
	for _, o := range app.Objects {
		if len(o.CreateInput) == 0 {
			continue
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(o.CreateInput))
		if err != nil {
			t.Fatal(err)
		}
		c := jsonfmt.NewCompiler()
		if err := c.AddResource("urn:"+o.Name, doc); err != nil {
			t.Fatal(err)
		}
		if w.schemas[o.Name], err = c.Compile("urn:" + o.Name); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *validatingWriter) check(object string, values map[string]any) error {
	o := w.app.Object(object)
	if s := w.schemas[object]; s != nil {
		b, _ := json.Marshal(values)
		v, _ := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err := s.Validate(v); err != nil {
			return contract.Errorf(contract.CodeValidationFailed, "%v", err)
		}
	}
	rec := map[string]any{}
	// 写入管道第 7 步：先合并字段默认值（$today、$now、$me 与字面量），再覆盖为写入值。
	for _, f := range o.Fields {
		switch d := f.Default; d {
		case nil, "$my_department":
		case "$today":
			rec[f.Name] = time.Now().In(w.app.Location()).Format(time.DateOnly)
		case "$now":
			rec[f.Name] = time.Now().UTC().Format(time.RFC3339Nano)
		case "$me":
			rec[f.Name] = actor.String()
		default:
			rec[f.Name] = d
		}
	}
	for k, v := range values {
		rec[k] = v
	}
	if sm := o.StateMachine; sm != nil {
		rec[sm.Field] = sm.Initial
	}
	for _, f := range o.Fields {
		if f.Computed() {
			if _, ok := values[f.Name]; ok {
				w.t.Errorf("%s.%s 是计算字段，不应生成", object, f.Name)
			}
		}
	}
	if errs := w.calc.Validate(context.Background(), o, rec, nil, true, nil, time.Now()); len(errs) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "%s", errs[0].Message)
		e.FieldErrors = errs
		return e
	}
	return nil
}

func (w *validatingWriter) Create(_ context.Context, object string, values map[string]any) (uuid.UUID, error) {
	w.calls[object]++
	if w.fail != nil {
		if err := w.fail(object, w.calls[object]); err != nil {
			return uuid.Nil, err
		}
	}
	if err := w.check(object, values); err != nil {
		return uuid.Nil, err
	}
	id := uuid.Must(uuid.NewV7())
	w.records[object] = append(w.records[object], values)
	w.ids[object] = append(w.ids[object], id)
	return id, nil
}

func (w *validatingWriter) Update(_ context.Context, object string, id uuid.UUID, values map[string]any) error {
	for i, x := range w.ids[object] {
		if x == id {
			for k, v := range values {
				w.records[object][i][k] = v
			}
			w.updates++
			return nil
		}
	}
	return contract.Errorf(contract.CodeNotFound, "记录不存在")
}

func (w *validatingWriter) IDs(_ context.Context, object string, limit int) ([]uuid.UUID, error) {
	ids := w.ids[object]
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return append([]uuid.UUID(nil), ids...), nil
}

var (
	actor  = uuid.MustParse("01900000-0000-7000-8000-00000000aa01")
	member = uuid.MustParse("01900000-0000-7000-8000-00000000aa02")
	deptID = uuid.MustParse("01900000-0000-7000-8000-00000000dd01")
)

func testEnv(seed uint64) Env {
	return Env{Now: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), Users: []uuid.UUID{actor, member},
		Departments: []uuid.UUID{deptID}, Rand: rand.New(rand.NewPCG(seed, seed+1))}
}

// 属性测试（第 18.2 节 WP3 验收）：对第 5.5.4 节每种逻辑类型生成 1000 条记录，全部通过 JSON Schema 与 CEL 校验，
// 或在 5 次重试后计入 skipped；skipped 远低于 5%。
func TestGenerateAllLogicalTypes_Property(t *testing.T) {
	app, thing := allTypes()
	w := newValidatingWriter(t, app)
	res, err := Run(context.Background(), app, w, nil, testEnv(7), Options{PerObject: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["thing"]+res.Skipped["thing"] != 1000 || res.Created["customer"] != 1000 {
		t.Fatalf("%+v", res)
	}
	if res.Skipped["thing"] > 10 {
		t.Fatalf("跳过过多：%+v", res)
	}
	seen := map[string]bool{}
	for _, rec := range w.records["thing"] {
		for k, v := range rec {
			if v != nil {
				seen[k] = true
			}
		}
		for _, k := range []string{"contract_file", "attachments", "code", "double", "status", "other"} {
			if _, ok := rec[k]; ok {
				t.Fatalf("不应生成 %s：%v", k, rec)
			}
		}
		if d, ok := rec["start_date"].(string); ok {
			day, _ := time.Parse(time.DateOnly, d)
			now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
			if day.Before(now.AddDate(0, 0, -91)) || day.After(now.AddDate(0, 0, 31)) {
				t.Fatalf("日期应集中在最近 90 天与未来 30 天：%s", d)
			}
		}
		if u, ok := rec["owner_user"].(string); ok && u != actor.String() && u != member.String() {
			t.Fatalf("人员字段应取调用者与测试成员：%s", u)
		}
	}
	for _, f := range thing.Fields {
		switch f.Name {
		case "contract_file", "attachments", "code", "double", "status", "other":
			continue
		}
		if !seen[f.Name] {
			t.Errorf("字段 %s（%s）从未生成值", f.Name, f.Type)
		}
	}
	if n := len(w.records["thing"]); n > 0 {
		if s, _ := w.records["thing"][0]["name"].(string); s == "" || strings.HasPrefix(s, "0") {
			t.Errorf("名称应为可读文本：%q", s)
		}
	}
}

// 字段启发式：按字段名与 format 生成可读的中文值。
func TestHeuristicText(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	g := &gen{r: r}
	cases := []struct {
		name, title string
		check       func(string) bool
	}{
		{"contact_name", "联系人", func(s string) bool { return len([]rune(s)) >= 2 && len([]rune(s)) <= 4 }},
		{"company", "公司名称", func(s string) bool {
			return strings.Contains(s, "公司") || strings.Contains(s, "集团") || strings.Contains(s, "厂")
		}},
		{"mobile", "手机", func(s string) bool { return regexp.MustCompile(`^1[3-9]\d{9}$`).MatchString(s) }},
		{"address", "地址", func(s string) bool { return strings.ContainsAny(s, "市区路号") }},
		{"remark", "备注", func(s string) bool { return len([]rune(s)) >= 6 }},
	}
	for _, c := range cases {
		f := &model.Field{Name: c.name, Title: c.title, Type: model.TypeText}
		v, ok := g.value(f, constraint{}, nil)
		s, _ := v.(string)
		if !ok || !c.check(s) {
			t.Errorf("%s: %q", c.name, s)
		}
	}
}

// 日期顺序启发式（没有可识别的字段间规则时）：结束类日期不早于开始类日期。
func TestDateOrdering(t *testing.T) {
	app, _ := allTypes()
	noRules := *app.Object("thing")
	noRules.Validations = nil // 有 "end_date >= start_date" 规则时由生成时的序关系保证（pair_test.go）
	o := &noRules
	g := &gen{r: rand.New(rand.NewPCG(5, 6)), env: testEnv(5), app: app}
	for range 200 {
		rec := map[string]any{"start_date": g.date(constraint{}), "end_date": g.date(constraint{})}
		g.orderDates(o, rec, nil)
		if rec["end_date"].(string) < rec["start_date"].(string) {
			t.Fatalf("%v", rec)
		}
	}
}

var errBoom = errors.New("连接断开")

// 简单 CEL 比较规则收紧取值区间：数值常量、today()，以及 "!has(self.x) || (...)" 守卫与 && 连接。
func TestRuleBounds(t *testing.T) {
	o := &model.Object{Name: "ts", Fields: []*model.Field{
		{Name: "hours", Type: model.TypeDecimal, Scale: 1},
		{Name: "work_date", Type: model.TypeDate},
		{Name: "due", Type: model.TypeDate, Validations: []model.Validation{{Rule: "self >= today()", Message: "m"}}},
		{Name: "est", Type: model.TypeInteger},
		{Name: "other", Type: model.TypeInteger},
	}, Validations: []model.Validation{
		{Rule: "self.hours > 0.0 && self.hours <= 24.0", Message: "m"},
		{Rule: "self.work_date <= today()", Message: "m"},
		{Rule: "!has(self.est) || (self.est >= 5 && self.est <= 9)", Message: "m"},
		{Rule: "self.other > 3 || self.other < -3", Message: "析取不处理"},
		{Rule: "self.est >= oldSelf.est", Message: "状态转换规则不处理"},
	}}
	cons, _ := constraints(o)
	h := cons["hours"]
	if h.ExMin == nil || *h.ExMin != 0 || h.Max == nil || *h.Max != 24 {
		t.Fatalf("%+v", h)
	}
	if e := cons["est"]; e.Min == nil || *e.Min != 5 || e.Max == nil || *e.Max != 9 {
		t.Fatalf("%+v", e)
	}
	if x := cons["other"]; x.Min != nil || x.Max != nil || x.ExMin != nil || x.ExMax != nil {
		t.Fatalf("%+v", x)
	}
	g := &gen{r: rand.New(rand.NewPCG(9, 9)), env: testEnv(9)}
	today := testEnv(9).Now.Format(time.DateOnly)
	for range 300 {
		if d := g.date(cons["work_date"]); d > today {
			t.Fatalf("work_date 不能晚于今天：%s", d)
		}
		if d := g.date(cons["due"]); d < today {
			t.Fatalf("due 不能早于今天：%s", d)
		}
		v, _ := g.value(o.Fields[0], cons["hours"], nil)
		if f, _ := strconv.ParseFloat(v.(string), 64); f <= 0 || f > 24 {
			t.Fatalf("hours = %v", v)
		}
		iv, _ := g.value(o.Fields[3], cons["est"], nil)
		if n := iv.(int64); n < 5 || n > 9 {
			t.Fatalf("est = %d", n)
		}
	}
}

// 布尔字段有字面默认值时取默认值（例如 "在用" 默认 true），避免随机生成停用记录导致引用它的明细校验失败。
func TestBooleanUsesDefault(t *testing.T) {
	app, thing := allTypes()
	for _, f := range thing.Fields {
		if f.Name == "active" {
			f.Default = true
		}
	}
	w := newValidatingWriter(t, app)
	if _, err := Run(context.Background(), app, w, nil, testEnv(7), Options{PerObject: 50}); err != nil {
		t.Fatal(err)
	}
	for _, rec := range w.records["thing"] {
		if v, ok := rec["active"]; ok && v != true {
			t.Fatalf("有默认值 true 的布尔字段应取默认值：%v", rec["active"])
		}
	}
}
