package sample

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 示例数据的业务可信度（第 6.20.5 节第 2 条“按字段名启发式生成可读取值”）：编码像真实编码、词表不跨领域、
// 城市与区县对应、初始状态的记录不填写办结类字段。

func runRecords(t *testing.T, app *model.App, object string, per int, seed uint64) []map[string]any {
	t.Helper()
	w := newValidatingWriter(t, app)
	res, err := Run(context.Background(), app, w, nil, testEnv(seed), Options{PerObject: per})
	if err != nil {
		t.Fatal(err)
	}
	for obj, n := range res.Skipped {
		if n != 0 {
			t.Fatalf("%s 跳过 %d 条：%v", obj, n, res.Errors)
		}
	}
	return w.records[object]
}

func textField(name, title string) *model.Field {
	return &model.Field{ID: "fld_" + name, Name: name, Title: title, Type: model.TypeText}
}

// 编码字段：前缀 + 数字（如 AC-0123），并满足字段的 pattern 与长度；不再是按模式随机拼出的乱码。
func TestCodeLooksReal(t *testing.T) {
	cat := &model.Object{ID: "obj_ac", Name: "asset_category", Title: "资产类别", TitleField: "name",
		Fields: []*model.Field{
			func() *model.Field { f := textField("code", "类别代码"); f.MaxLength = 20; return f }(),
			textField("name", "类别名称"),
			textField("serial_no", "序列号"),
			textField("invoice_no", "发票号"),
			textField("credit_code", "统一社会信用代码"),
			textField("phone", "联系电话"),
			textField("badge_no", "访客证号"),
		},
		Required: []string{"code", "name"},
		Validations: []model.Validation{
			{Rule: "self.code.matches('^[A-Z0-9-]+$')", Message: "代码只能包含大写字母、数字和连字符", FieldPath: ".code"},
			{Rule: "!has(self.credit_code) || self.credit_code.matches('^[0-9A-Z]{18}$')", Message: "信用代码", FieldPath: ".credit_code"},
			{Rule: "!has(self.phone) || self.phone.matches('^1[0-9]{10}$')", Message: "手机号", FieldPath: ".phone"},
		}}
	app := &model.App{Key: "asset", TimeZone: "Asia/Shanghai", Objects: []*model.Object{cat}}
	codeRe := regexp.MustCompile(`^[A-Z]{1,4}-?\d{2,12}$`)
	phoneRe := regexp.MustCompile(`^1[3-9]\d{9}$`)
	seen := map[string]bool{}
	for _, rec := range runRecords(t, app, "asset_category", 60, 11) {
		for _, k := range []string{"code", "serial_no", "invoice_no", "badge_no"} {
			s, ok := rec[k].(string)
			if !ok {
				continue
			}
			if !codeRe.MatchString(s) {
				t.Errorf("%s 应为前缀 + 数字：%q", k, s)
			}
		}
		code := rec["code"].(string)
		if seen[code] {
			t.Errorf("编码重复：%s", code)
		}
		seen[code] = true
		if s, ok := rec["credit_code"].(string); ok && !regexp.MustCompile(`^91\d{6}[0-9A-Z]{10}$`).MatchString(s) {
			t.Errorf("统一社会信用代码应以 91 + 行政区划开头：%q", s)
		}
		if s, ok := rec["phone"].(string); ok && !phoneRe.MatchString(s) {
			t.Errorf("手机号应为真实号段：%q", s)
		}
	}
}

// 词表按应用与对象的语义选取：资产应用的类别不会是“餐饮”“培训”，维修记录的描述不会出现客户 / 报价一类 CRM 文案。
func TestDomainWordPools(t *testing.T) {
	cat := &model.Object{ID: "obj_ac", Name: "asset_category", Title: "资产类别", TitleField: "name",
		Fields:   []*model.Field{textField("name", "类别名称"), {ID: "fld_desc", Name: "description", Title: "说明", Type: model.TypeLongtext}},
		Required: []string{"name"}}
	mnt := &model.Object{ID: "obj_m", Name: "maintenance", Title: "维修保养记录", TitleField: "fault",
		Fields: []*model.Field{
			{ID: "fld_fault", Name: "fault", Title: "故障描述", Type: model.TypeLongtext},
			{ID: "fld_result", Name: "result", Title: "处理结果", Type: model.TypeLongtext},
			textField("remark", "备注"),
		}}
	asset := &model.Object{ID: "obj_a", Name: "asset", Title: "资产", TitleField: "name",
		Fields: []*model.Field{textField("name", "资产名称"), textField("location", "存放地点")}, Required: []string{"name"}}
	app := &model.App{Key: "asset", TimeZone: "Asia/Shanghai", Objects: []*model.Object{cat, mnt, asset}}
	banned := []string{"餐饮", "培训", "差旅", "交通", "通讯费", "客户", "报价", "价格", "招聘", "会议纪要"}
	check := func(object string, recs []map[string]any) {
		for _, rec := range recs {
			for k, v := range rec {
				s, ok := v.(string)
				if !ok {
					continue
				}
				for _, b := range banned {
					if strings.Contains(s, b) {
						t.Errorf("资产应用 %s.%s 出现其他领域的词“%s”：%q", object, k, b, s)
					}
				}
			}
		}
	}
	for _, o := range []string{"asset_category", "maintenance", "asset"} {
		check(o, runRecords(t, app, o, 80, 5))
	}
	for _, rec := range runRecords(t, app, "asset_category", 80, 6) {
		if n := rec["name"].(string); !slices.Contains(domains["asset"].categories, n) {
			t.Errorf("资产类别名称应取资产领域的类别：%q", n)
		}
	}
	for _, rec := range runRecords(t, app, "asset", 80, 7) {
		if n := rec["name"].(string); !slices.Contains(domains["asset"].things, n) {
			t.Errorf("资产名称应为具体设备：%q", n)
		}
	}

	// 报销应用中“餐饮”“差旅”是合理的费用类别。
	ec := &model.Object{ID: "obj_ec", Name: "expense_category", Title: "费用类别", TitleField: "name",
		Fields: []*model.Field{textField("name", "类别名称")}, Required: []string{"name"}}
	app2 := &model.App{Key: "expense", TimeZone: "Asia/Shanghai", Objects: []*model.Object{ec}}
	for _, rec := range runRecords(t, app2, "expense_category", 50, 8) {
		if n := rec["name"].(string); !slices.Contains(domains["expense"].categories, n) {
			t.Errorf("费用类别应取报销领域的类别：%q", n)
		}
	}
}

// 地址中的城市与区县对应（不会出现“武汉市南山区”）。
func TestAddressCityDistrictCoherent(t *testing.T) {
	r := testEnv(9).Rand
	g := &gen{r: r}
	addrRe := regexp.MustCompile(`^(.+?)市(.+?[区县])`)
	for range 500 {
		s, _ := g.value(textField("address", "地址"), constraint{}, nil)
		m := addrRe.FindStringSubmatch(s.(string))
		if m == nil {
			t.Fatalf("地址格式：%q", s)
		}
		if !slices.Contains(cityDistricts[m[1]], m[2]) {
			t.Fatalf("城市与区县不对应：%q", s)
		}
	}
}

// 有状态机的对象新建时处于初始状态（草稿），不填写只有后续环节才有的字段：后续流转的 requiredFields
// （归还日期、归还状况）与按字段名识别的办结类字段（实际完成时间、关闭原因）；计划类字段（预计归还日期）照常填写。
func TestInitialStateNoCompletionFields(t *testing.T) {
	date := func(name, title string) *model.Field {
		return &model.Field{ID: "fld_" + name, Name: name, Title: title, Type: model.TypeDate}
	}
	asg := &model.Object{ID: "obj_asg", Name: "asset_assignment", Title: "领用单", TitleField: "reason",
		Fields: []*model.Field{
			textField("reason", "领用事由"),
			date("expected_return", "预计归还日期"),
			date("returned_on", "归还日期"),
			{ID: "fld_rc", Name: "return_condition", Title: "归还状况", Type: model.TypeEnum, Enum: []string{"good", "damaged"}},
			{ID: "fld_done", Name: "completed_at", Title: "完成时间", Type: model.TypeDatetime},
			{ID: "fld_close", Name: "close_reason", Title: "关闭原因", Type: model.TypeLongtext},
			date("apply_date", "申请日期"),
			date("done_on", "完成日期"),
			{ID: "fld_status", Name: "status", Title: "状态", Type: model.TypeEnum, Enum: []string{"draft", "approved", "issued", "returned"}},
		},
		Required: []string{"reason"},
		StateMachine: &model.StateMachine{Field: "status", Initial: "draft", Transitions: []*model.Transition{
			{Name: "submit", From: []string{"draft"}, To: "approved", RequiredFields: []string{"apply_date"}},
			{Name: "issue", From: []string{"approved"}, To: "issued", RequiredFields: []string{"apply_date"}},
			{Name: "finish", From: []string{"draft"}, To: "returned", RequiredFields: []string{"done_on"}},
			{Name: "return_asset", From: []string{"issued"}, To: "returned", RequiredFields: []string{"returned_on", "return_condition"}},
		}}}
	app := &model.App{Key: "asset", TimeZone: "Asia/Shanghai", Objects: []*model.Object{asg}}
	seen := map[string]bool{}
	for _, rec := range runRecords(t, app, "asset_assignment", 100, 3) {
		for k := range rec {
			seen[k] = true
		}
		for _, k := range []string{"returned_on", "return_condition", "completed_at", "close_reason", "done_on"} {
			if v, ok := rec[k]; ok {
				b, _ := json.Marshal(rec)
				t.Fatalf("草稿记录不应填写 %s=%v：%s", k, v, b)
			}
		}
	}
	for _, k := range []string{"expected_return", "apply_date"} {
		if !seen[k] {
			t.Errorf("%s 应照常生成", k)
		}
	}

	// 必填的办结类字段照常生成；没有状态机的对象不受影响。
	asg.Required = append(asg.Required, "returned_on")
	if recs := runRecords(t, app, "asset_assignment", 20, 4); recs[0]["returned_on"] == nil {
		t.Errorf("必填字段应生成：%v", recs[0])
	}
	asg.Required, asg.StateMachine = []string{"reason"}, nil
	found := false
	for _, rec := range runRecords(t, app, "asset_assignment", 50, 5) {
		if rec["returned_on"] != nil {
			found = true
		}
	}
	if !found {
		t.Error("没有状态机的对象不应省略字段")
	}
}

// 长度规则 size(self.x) >= N（第 6.20.5 节：生成的值应一次通过校验）：说明类文本不足时再接一句，而不是补“0”。
func TestSizeRulesOnText(t *testing.T) {
	kb := &model.Object{ID: "obj_kb", Name: "kb_article", Title: "知识库文章", TitleField: "title",
		Fields: []*model.Field{
			textField("title", "标题"),
			{ID: "fld_content", Name: "content", Title: "正文", Type: model.TypeRichtext},
			{ID: "fld_desc", Name: "description", Title: "说明", Type: model.TypeLongtext,
				Validations: []model.Validation{{Rule: "size(self) >= 40", Message: "说明至少 40 字"}}},
		},
		Required:    []string{"title", "content"},
		Validations: []model.Validation{{Rule: "size(self.content) >= 30", Message: "正文至少 30 字", FieldPath: ".content"}}}
	app := &model.App{Key: "itsm", TimeZone: "Asia/Shanghai", Objects: []*model.Object{kb}}
	w := newValidatingWriter(t, app)
	if _, err := Run(context.Background(), app, w, nil, testEnv(2), Options{PerObject: 50}); err != nil {
		t.Fatal(err)
	}
	if w.calls["kb_article"] != 50 || len(w.records["kb_article"]) != 50 {
		t.Fatalf("应一次通过：写入 %d 次，成功 %d 条", w.calls["kb_article"], len(w.records["kb_article"]))
	}
	for _, rec := range w.records["kb_article"] {
		for _, k := range []string{"content", "description"} {
			if s, ok := rec[k].(string); ok && strings.HasSuffix(s, "0") {
				t.Errorf("%s 不应以补位的 0 结尾：%q", k, s)
			}
		}
	}
}
