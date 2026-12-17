package sample

import (
	"context"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 字段间比较规则的解析：a <= b、a < b、b >= a（反写）、"!has(b) ||" 守卫、与 today() 界限用 && 连接、
// daysBetween(a, b) >= N（按天）；字段与常量比较、析取、oldSelf 不是字段间序关系。
func TestOrderRuleParsing(t *testing.T) {
	o := &model.Object{Name: "x", Validations: []model.Validation{
		{Rule: "self.a <= self.b", Message: "m"},
		{Rule: "self.c < self.d", Message: "m"},
		{Rule: "self.f >= self.e", Message: "m"},
		{Rule: "!has(self.h) || self.h > self.g", Message: "m"},
		{Rule: "!has(self.i) || !has(self.j) || self.j >= self.i", Message: "m"},
		{Rule: "self.k >= today() && self.k <= self.l", Message: "m"},
		{Rule: "!has(self.n) || daysBetween(self.m, self.n) >= 0", Message: "m"},
		{Rule: "daysBetween(self.p, self.q) > 0", Message: "m"},
		{Rule: "self.r <= 10", Message: "常量"},
		{Rule: "self.s <= self.t || self.s > 3", Message: "析取"},
		{Rule: "self.u >= oldSelf.u", Message: "oldSelf"},
		{Rule: "self.v <= self.w", Message: "仅更新", When: "update"},
	}}
	got := orderRules(o)
	want := []orderRule{
		{lo: "a", hi: "b"},
		{lo: "c", hi: "d", strict: true},
		{lo: "e", hi: "f"},
		{lo: "g", hi: "h", strict: true},
		{lo: "i", hi: "j"},
		{lo: "k", hi: "l"},
		{lo: "m", hi: "n", days: true},
		{lo: "p", hi: "q", days: true, gap: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

// pairObject 覆盖 "字段 A 与字段 B 比较" 的各种组合：整数、JSON 数字、金额字符串（scale 0）、
// 与常量界限求交集的紧区间、date 与 datetime 混合、可选字段、与 today() / now / addDays 界限同时存在、
// 链式比较、默认值（$today）参与比较、被比较方有上界时须先压低前者。
func pairObject() *model.App {
	f := func(name, title string, t model.LogicalType) *model.Field {
		return &model.Field{ID: "fld_" + name, Name: name, Title: title, Type: t}
	}
	dec := func(name string, scale int, jsonNum bool) *model.Field {
		x := f(name, name, model.TypeDecimal)
		x.Scale, x.JSONNumber = scale, jsonNum
		return x
	}
	money0 := func(name, title string) *model.Field {
		x := f(name, title, model.TypeMoney)
		return x
	}
	applyOn := f("apply_on", "申请日期", model.TypeDate)
	applyOn.Default = "$today"
	o := &model.Object{ID: "obj_p", Name: "pairs", Title: "比较", Fields: []*model.Field{
		f("n_lo", "下限", model.TypeInteger), f("n_hi", "上限", model.TypeInteger),
		dec("p_lo", 2, true), dec("p_hi", 2, true),
		money0("salary_min", "月薪下限"), money0("salary_max", "月薪上限"),
		dec("q_a", 2, false), dec("q_b", 2, false),
		f("d_start", "开始日期", model.TypeDate), f("t_end", "结束时间", model.TypeDatetime),
		f("expected_at", "预计到达", model.TypeDatetime), f("expected_end", "预计离开", model.TypeDatetime),
		applyOn, f("paid_on", "付款日期", model.TypeDate),
		f("first_day", "首日", model.TypeDate), f("cap_day", "截止日", model.TypeDate),
		f("c1", "一", model.TypeDate), f("c2", "二", model.TypeDate), f("c3", "三", model.TypeDate),
		f("d_lo", "开始", model.TypeDate), f("dt_hi", "发生时间", model.TypeDatetime),
		f("end_first", "结束日期", model.TypeDate), f("start_second", "开始日期", model.TypeDate),
	}, Required: []string{"n_lo", "n_hi", "p_lo", "p_hi", "q_a", "q_b", "d_start", "t_end", "expected_at",
		"first_day", "cap_day", "c1", "c2", "c3", "d_lo", "dt_hi", "end_first", "start_second"},
		Validations: []model.Validation{
			{Rule: "self.n_lo <= self.n_hi", Message: "整数"},
			{Rule: "self.p_hi > self.p_lo", Message: "JSON 数字（严格）"},
			{Rule: "!has(self.salary_min) || !has(self.salary_max) || self.salary_max >= self.salary_min", Message: "月薪上限不能低于下限"},
			{Rule: "self.q_a >= 900.0 && self.q_b <= 1000.0", Message: "常量界限"},
			{Rule: "self.q_a < self.q_b", Message: "紧区间"},
			{Rule: "self.t_end > self.d_start", Message: "date 与 datetime 混合"},
			{Rule: "!has(self.expected_end) || self.expected_end > self.expected_at", Message: "预计离开应晚于预计到达"},
			{Rule: "self.expected_at >= addDays(today(), -30)", Message: "补登记最多 30 天", When: "create"},
			{Rule: "!has(self.paid_on) || !has(self.apply_on) || self.paid_on >= self.apply_on", Message: "付款日期不能早于申请日期"},
			{Rule: "self.cap_day <= today()", Message: "截止日不晚于今天"},
			{Rule: "self.cap_day > self.first_day", Message: "首日早于截止日（反写）"},
			{Rule: "self.c1 >= today() && self.c1 <= self.c2", Message: "链 1"},
			{Rule: "self.c2 <= self.c3 && self.c3 <= addDays(today(), 2)", Message: "链 2"},
			{Rule: "self.dt_hi <= now", Message: "不晚于现在"},
			{Rule: "self.d_lo < self.dt_hi", Message: "date 早于 datetime"},
			// 字段名启发式（"结束" 在 "开始" 之后）与规则相反时以规则为准。
			{Rule: "self.end_first <= self.start_second", Message: "与启发式相反"},
		}}
	return &model.App{Key: "pair", TimeZone: "Asia/Shanghai", Objects: []*model.Object{o}}
}

// 字段间比较规则在生成时一次满足（第 6.20.5 节）：2000 个固定种子，每条记录第一次写入就通过（不依赖重试），
// 没有跳过。
func TestFieldOrderRules_Seeds(t *testing.T) {
	app := pairObject()
	w := newValidatingWriter(t, app)
	paid, defaulted := 0, 0
	for seed := range uint64(2000) {
		env := testEnv(seed)
		env.Now = time.Now() // validatingWriter 以真实当前时间求值 today() / now
		res, err := Run(context.Background(), app, w, nil, env, Options{PerObject: 1})
		if err != nil {
			t.Fatal(err)
		}
		if res.Skipped["pairs"] != 0 {
			t.Fatalf("种子 %d：%+v", seed, res.Errors)
		}
	}
	if n := len(w.records["pairs"]); n != 2000 || w.calls["pairs"] != 2000 {
		t.Fatalf("应一次通过（不靠重试）：写入 %d 条，调用 %d 次", n, w.calls["pairs"])
	}
	for _, rec := range w.records["pairs"] {
		if _, ok := rec["paid_on"]; ok {
			paid++
		}
		if _, ok := rec["apply_on"]; !ok {
			defaulted++
		}
	}
	if paid == 0 {
		t.Fatal("付款日期应生成")
	}
	if defaulted == 0 {
		t.Fatal("参与比较的默认值字段仍应有一部分由默认值补齐（默认值作为已知值参与区间计算）")
	}
}

// 区间计算：被比较方已知（示例数据给出或默认值）时，另一方的区间与它自己的界限求交集。
func TestOrderBoundsFromKnownValues(t *testing.T) {
	app := pairObject()
	o := app.Object("pairs")
	cons, _ := constraints(o)
	env := testEnv(3)
	g := &gen{r: rand.New(rand.NewPCG(3, 3)), env: env, app: app, o: o}
	rules := orderRules(o)
	loc := app.Location()
	today := env.Now.In(loc).Format(time.DateOnly)
	for range 500 {
		// 已知上限 → 下限不超过它；已知 date → datetime 严格晚于其零点。
		known := map[string]any{"salary_max": "8000", "d_start": today, "paid_on": today}
		c := g.orderBounds(rules, "salary_min", known, cons)
		v, _ := g.value(o.Field("salary_min"), c, nil)
		if x, _ := numeric(v); x > 8000 {
			t.Fatalf("salary_min = %v", v)
		}
		dt, _ := g.value(o.Field("t_end"), g.orderBounds(rules, "t_end", known, cons), nil)
		tt, _ := time.Parse(time.RFC3339, dt.(string))
		mid, _ := time.ParseInLocation(time.DateOnly, today, loc)
		if !tt.After(mid) {
			t.Fatalf("t_end = %v", dt)
		}
		d, _ := g.value(o.Field("apply_on"), g.orderBounds(rules, "apply_on", known, cons), nil)
		if d.(string) > today {
			t.Fatalf("apply_on = %v", d)
		}
	}
}

// 上界早于默认区间（最近 90 天）时，日期时间仍在上界之内。
func TestDatetimeUpperBelowWindow(t *testing.T) {
	env := testEnv(4)
	g := &gen{r: rand.New(rand.NewPCG(4, 4)), env: env, app: &model.App{TimeZone: "Asia/Shanghai"}}
	limit := env.Now.AddDate(0, 0, -200)
	for range 200 {
		v := g.datetime(constraint{TMax: &limit})
		tt, _ := time.Parse(time.RFC3339, v)
		if tt.After(limit) {
			t.Fatalf("%s 晚于上界 %s", v, limit)
		}
	}
}
