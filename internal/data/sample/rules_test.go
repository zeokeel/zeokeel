package sample

import (
	"context"
	"math/rand/v2"
	"regexp"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// templateLike 返回仿照内置模板写法的对象（第 14.8.2 节）：CEL matches() 约束字符集、与 today() / now 比较的日期、
// 数值不超过两个日期之差。生成器应一次通过这些规则（不依赖重试碰运气）。
func templateLike() *model.App {
	cat := &model.Object{ID: "obj_cat", Name: "asset_category", Title: "资产类别", TitleField: "name", Fields: []*model.Field{
		{ID: "f1", Name: "code", Title: "类别代码", Type: model.TypeText, MaxLength: 20},
		{ID: "f2", Name: "name", Title: "类别名称", Type: model.TypeText, MaxLength: 100},
		{ID: "f3", Name: "credit_code", Title: "统一社会信用代码", Type: model.TypeText, MaxLength: 18},
		{ID: "f4", Name: "id_number", Title: "证件号码", Type: model.TypeText, MaxLength: 32,
			Validations: []model.Validation{{Rule: `self.matches("^[0-9]{17}[0-9X]$")`, Message: "证件号码应为 18 位身份证号"}}},
	}, Required: []string{"code", "name"}, Validations: []model.Validation{
		{Rule: "self.code.matches('^[A-Z0-9-]+$')", Message: "代码只能包含大写字母、数字和连字符", FieldPath: ".code"},
		{Rule: "!has(self.credit_code) || self.credit_code.matches('^[0-9A-Z]{18}$')", Message: "统一社会信用代码应为 18 位数字或大写字母"},
	}}
	asg := &model.Object{ID: "obj_asg", Name: "asset_assignment", Title: "领用单", Fields: []*model.Field{
		{ID: "g1", Name: "reason", Title: "领用事由", Type: model.TypeText},
		{ID: "g2", Name: "expected_return", Title: "预计归还日期", Type: model.TypeDate},
		{ID: "g3", Name: "returned_on", Title: "归还日期", Type: model.TypeDate},
	}, Required: []string{"reason"}, Validations: []model.Validation{
		{Rule: "!has(self.expected_return) || self.expected_return >= today()", Message: "预计归还日期不能早于今天", When: "create"},
		{Rule: "!has(self.returned_on) || self.returned_on <= now", Message: "归还日期不能晚于今天"},
	}}
	nc := &model.Object{ID: "obj_nc", Name: "nonconformance", Title: "不合格项", Fields: []*model.Field{
		{ID: "h1", Name: "title", Title: "标题", Type: model.TypeText},
		{ID: "h2", Name: "due_date", Title: "整改期限", Type: model.TypeDate},
		{ID: "h3", Name: "rectified_on", Title: "整改完成日期", Type: model.TypeDate},
		{ID: "h4", Name: "expected_at", Title: "预计到达", Type: model.TypeDate},
		{ID: "h5", Name: "checkin_at", Title: "签到时间", Type: model.TypeDatetime},
		{ID: "h6", Name: "planned_at", Title: "计划时间", Type: model.TypeDatetime},
	}, Required: []string{"title"}, Validations: []model.Validation{
		{Rule: "!has(self.due_date) || self.due_date >= today()", Message: "整改期限不能早于今天", When: "create"},
		{Rule: "self.expected_at >= addDays(today(), 3)", Message: "至少三天后"},
		{Rule: "!has(self.checkin_at) || self.checkin_at <= now + duration('10m')", Message: "签到时间不能晚于现在"},
		{Rule: "!has(self.planned_at) || self.planned_at > now", Message: "计划时间应晚于现在"},
	}}
	leave := &model.Object{ID: "obj_lv", Name: "leave_request", Title: "请假申请", Fields: []*model.Field{
		{ID: "l1", Name: "start_date", Title: "开始日期", Type: model.TypeDate},
		{ID: "l2", Name: "end_date", Title: "结束日期", Type: model.TypeDate},
		{ID: "l3", Name: "days", Title: "请假天数", Type: model.TypeDecimal, Scale: 1},
		{ID: "l4", Name: "hours", Title: "加班小时", Type: model.TypeInteger},
	}, Required: []string{"start_date", "end_date", "days"}, Validations: []model.Validation{
		{Rule: "self.end_date >= self.start_date", Message: "结束日期不能早于开始日期"},
		{Rule: "self.days > 0.0 && self.days <= double(daysBetween(self.start_date, self.end_date) + 1)", Message: "请假天数必须大于 0，且不超过起止日期之间的天数"},
		{Rule: "!has(self.hours) || self.hours < daysBetween(self.start_date, self.end_date) * 8", Message: "小时数不超过区间"},
	}}
	return &model.App{Key: "tpl", TimeZone: "Asia/Shanghai", Objects: []*model.Object{cat, asg, nc, leave}}
}

func TestTemplateStyleRules(t *testing.T) {
	app := templateLike()
	w := newValidatingWriter(t, app)
	env := testEnv(11)
	env.Now = time.Now() // validatingWriter 以真实当前时间求值 today() / now
	res, err := Run(context.Background(), app, w, nil, env, Options{PerObject: 300})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range app.Objects {
		if res.Skipped[o.Name] != 0 || res.Created[o.Name] != 300 {
			t.Fatalf("%s：%+v", o.Name, res)
		}
	}
	re := regexp.MustCompile(`^[A-Z0-9-]+$`)
	for _, rec := range w.records["asset_category"] {
		if !re.MatchString(rec["code"].(string)) {
			t.Fatalf("code = %q", rec["code"])
		}
	}
}

// 规则解析：matches() 正则（单双引号、守卫）、today() / now 比较、数值与日期差的上界。
func TestRuleParsing(t *testing.T) {
	app := templateLike()
	cons, _ := constraints(app.Object("asset_category"))
	if cons["code"].Pattern != "^[A-Z0-9-]+$" || cons["credit_code"].Pattern != "^[0-9A-Z]{18}$" || cons["id_number"].Pattern != "^[0-9]{17}[0-9X]$" {
		t.Fatalf("%+v", cons)
	}
	cons, _ = constraints(app.Object("asset_assignment"))
	if c := cons["returned_on"]; c.DateMax == nil || *c.DateMax != 0 {
		t.Fatalf("returned_on <= now：%+v", c)
	}
	cons, _ = constraints(app.Object("nonconformance"))
	if c := cons["expected_at"]; c.DateMin == nil || *c.DateMin != 3 {
		t.Fatalf("addDays：%+v", c)
	}
	if c := cons["checkin_at"]; c.DateMax == nil || *c.DateMax != 0 {
		t.Fatalf("now + duration：%+v", c)
	}
	spans := spanRules(app.Object("leave_request"))
	if len(spans) != 2 || spans[0].field != "days" || spans[0].from != "start_date" || spans[0].to != "end_date" ||
		spans[0].offset != 1 || spans[0].strict || spans[1].field != "hours" || !spans[1].strict || spans[1].factor != 8 {
		t.Fatalf("%+v", spans)
	}
	// 日期顺序不能破坏相对今天的界限。
	g := &gen{r: rand.New(rand.NewPCG(1, 1)), env: testEnv(1), app: app}
	o := app.Object("nonconformance")
	cons, _ = constraints(o)
	today := testEnv(1).Now.Format(time.DateOnly)
	for range 200 {
		rec := map[string]any{"due_date": g.date(cons["due_date"]), "rectified_on": g.date(cons["rectified_on"])}
		g.orderDates(o, rec, cons)
		if rec["due_date"].(string) < today {
			t.Fatalf("%v", rec)
		}
	}
}

// "条件必填附件" 一类规则（A || B || has(self.<生成器不填的字段>)）：生成器优先让其他条件成立
// （数值上界、换枚举值），一次通过，不靠重试；条件中的枚举值仍会出现（不整体排除）。
func TestConditionalRequiredRules(t *testing.T) {
	leave := &model.Object{ID: "obj_lv2", Name: "leave_request", Title: "请假申请", Fields: []*model.Field{
		{ID: "m1", Name: "leave_type", Title: "请假类型", Type: model.TypeEnum, Enum: []string{"annual", "sick", "personal"}},
		{ID: "m2", Name: "start_date", Title: "开始日期", Type: model.TypeDate},
		{ID: "m3", Name: "end_date", Title: "结束日期", Type: model.TypeDate},
		{ID: "m4", Name: "days", Title: "请假天数", Type: model.TypeDecimal, Scale: 1},
		{ID: "m5", Name: "attachments", Title: "证明材料", Type: model.TypeMultifile},
		{ID: "m6", Name: "level", Title: "级别", Type: model.TypeEnum, Enum: []string{"high", "low"}},
		{ID: "m7", Name: "proof", Title: "证明", Type: model.TypeFile},
	}, Required: []string{"leave_type", "start_date", "end_date", "days", "level"}, Validations: []model.Validation{
		{Rule: "self.end_date >= self.start_date", Message: "结束日期不能早于开始日期"},
		{Rule: "self.days > 0.0 && self.days <= double(daysBetween(self.start_date, self.end_date) + 1)", Message: "天数"},
		{Rule: "self.leave_type != 'sick' || self.days <= 1.0 || has(self.attachments)", Message: "病假超过 1 天需要证明材料", FieldPath: ".attachments"},
		{Rule: `(self.level != "high") || has(self.proof)`, Message: "高级别需要证明", FieldPath: ".proof"},
	}}
	app := &model.App{Key: "tpl2", TimeZone: "Asia/Shanghai", Objects: []*model.Object{leave}}
	w := newValidatingWriter(t, app)
	env := testEnv(5)
	env.Now = time.Now()
	res, err := Run(context.Background(), app, w, nil, env, Options{PerObject: 300})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["leave_request"] != 300 || w.calls["leave_request"] != 300 {
		t.Fatalf("应一次通过（不靠重试）：%+v，调用 %d 次", res, w.calls["leave_request"])
	}
	sick := 0
	for _, rec := range w.records["leave_request"] {
		if rec["leave_type"] == "sick" {
			sick++
		}
		if rec["level"] == "high" {
			t.Fatalf("没有数值条件可满足时应换枚举值：%v", rec)
		}
	}
	if sick == 0 {
		t.Fatal("病假记录应保留（改为天数 ≤ 1），而不是整体排除")
	}
}

// "下次跟进日期不能早于本次跟进时间"：date 与 date-time 之间按天比较（daysBetween(a, b) >= 0），
// orderDates 只排同类型字段，这类跨类型规则要在生成时一次满足，不靠重试（重试用尽会跳过记录）。
func TestDaysBetweenNonNegativeAcrossTypes(t *testing.T) {
	fu := &model.Object{ID: "obj_fu", Name: "followup", Title: "跟进", Fields: []*model.Field{
		{ID: "f1", Name: "followed_at", Title: "跟进时间", Type: model.TypeDatetime},
		{ID: "f2", Name: "next_followup_date", Title: "下次跟进日期", Type: model.TypeDate},
	}, Required: []string{"followed_at", "next_followup_date"}, Validations: []model.Validation{
		{Rule: "!has(self.next_followup_date) || daysBetween(self.followed_at, self.next_followup_date) >= 0", Message: "下次跟进日期不能早于本次跟进时间"},
	}}
	app := &model.App{Key: "tpl3", TimeZone: "Asia/Shanghai", Objects: []*model.Object{fu}}
	w := newValidatingWriter(t, app)
	env := testEnv(7)
	env.Now = time.Now()
	res, err := Run(context.Background(), app, w, nil, env, Options{PerObject: 300})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["followup"] != 300 || w.calls["followup"] != 300 {
		t.Fatalf("应一次通过（不靠重试）：%+v，调用 %d 次", res, w.calls["followup"])
	}
}

// 一般的析取规则（不限于 "条件必填附件"）：A || B 中各项都不成立时让其中一项成立，不靠重试。
// 形如 self.f != '常量' / self.f == '常量'、self.f op 数字（含 ==）、!self.f、!has(self.f)、(has(self.f) && self.f > 0)。
func TestDisjunctiveRules(t *testing.T) {
	o := &model.Object{ID: "obj_dj", Name: "deal", Title: "合同", Fields: []*model.Field{
		{ID: "d1", Name: "type", Title: "类型", Type: model.TypeEnum, Enum: []string{"sales", "nda"}},
		{ID: "d2", Name: "amount", Title: "金额", Type: model.TypeMoney, Scale: 2},
		{ID: "d3", Name: "group", Title: "分组", Type: model.TypeEnum, Enum: []string{"network", "app"}},
		{ID: "d4", Name: "sla_hours", Title: "时限", Type: model.TypeInteger},
		{ID: "d5", Name: "kind", Title: "方式", Type: model.TypeEnum, Enum: []string{"onsite", "remote"}},
		{ID: "d6", Name: "spent_minutes", Title: "耗时分钟", Type: model.TypeInteger},
		{ID: "d7", Name: "in_warranty", Title: "保内", Type: model.TypeBoolean},
		{ID: "d8", Name: "cost", Title: "费用", Type: model.TypeMoney, Scale: 2},
	}, Required: []string{"type", "amount", "group", "sla_hours", "kind", "in_warranty", "cost"}, Validations: []model.Validation{
		{Rule: "self.amount >= 0.0", Message: "非负"},
		{Rule: "self.type != 'nda' || self.amount == 0.0", Message: "保密协议的合同金额应为 0"},
		{Rule: "self.sla_hours <= 72 || self.group != 'network'", Message: "网络类时限不超过 72 小时"},
		{Rule: "self.sla_hours >= 1 && self.sla_hours <= 200", Message: "时限范围"},
		{Rule: "self.kind != 'onsite' || (has(self.spent_minutes) && self.spent_minutes > 0)", Message: "现场处理请填写耗时"},
		{Rule: "!has(self.in_warranty) || !self.in_warranty || !has(self.cost) || self.cost == 0.0", Message: "保内维修不应产生费用"},
	}}
	app := &model.App{Key: "dj", TimeZone: "Asia/Shanghai", Objects: []*model.Object{o}}
	w := newValidatingWriter(t, app)
	env := testEnv(13)
	env.Now = time.Now()
	res, err := Run(context.Background(), app, w, nil, env, Options{PerObject: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["deal"] != 1000 || w.calls["deal"] != 1000 {
		t.Fatalf("应一次通过（不靠重试）：%+v，调用 %d 次", res, w.calls["deal"])
	}
	nda := 0
	for _, rec := range w.records["deal"] {
		if rec["type"] == "nda" {
			nda++
		}
	}
	if nda == 0 {
		t.Fatal("保密协议记录应保留（金额改为 0），而不是整体排除")
	}
}
