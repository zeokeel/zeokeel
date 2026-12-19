package fuzz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

const queryUser = "01900000-0000-7000-8000-0000000000aa"

// queryApp 是查询编译器的夹具：覆盖全部常用逻辑类型、引用、别名、正在回填的公式字段与无权限对象。
func queryApp() *model.App {
	opp := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", Name: "opportunity", Title: "商机", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_name", Name: "name", Type: model.TypeText, NotNull: true},
			{ID: "fld_stage", Name: "stage", Type: model.TypeEnum, Enum: []string{"quoting", "negotiating", "won", "lost"}},
			{ID: "fld_total", Name: "total", Type: model.TypeMoney, Scale: 2},
			{ID: "fld_customer", Name: "customer", Type: model.TypeRef, Ref: &model.Ref{Object: "customer"}},
			{ID: "fld_close", Name: "close_date", Type: model.TypeDate},
			{ID: "fld_tags", Name: "tags", Type: model.TypeMultienum, Enum: []string{"a", "b", "c"}},
			{ID: "fld_members", Name: "members", Type: model.TypeMultiuser},
			{ID: "fld_dept", Name: "dept", Type: model.TypeDepartment},
			{ID: "fld_note", Name: "note", Type: model.TypeLongtext},
			{ID: "fld_secret", Name: "secret", Type: model.TypeText},
			{ID: "fld_score", Name: "score", Type: model.TypeInteger},
			{ID: "fld_rate", Name: "rate", Type: model.TypePercent},
			{ID: "fld_active", Name: "active", Type: model.TypeBoolean},
			{ID: "fld_at", Name: "at_time", Type: model.TypeTime},
			{ID: "fld_closed_at", Name: "closed_at", Type: model.TypeDatetime},
			{ID: "fld_payload", Name: "payload", Type: model.TypeJSON},
			{ID: "fld_files", Name: "files", Type: model.TypeMultifile},
			{ID: "fld_contract", Name: "contract", Type: model.TypeRef, Ref: &model.Ref{Object: "contract"}},
			{ID: "fld_calc", Name: "calc", Type: model.TypeMoney, Formula: "self.total * 2.0", Backfilling: true},
		},
		Aliases:       map[string]string{"title": "name"},
		Indexes:       [][]string{{"close_date"}},
		EstimatedRows: 100,
	}
	cust := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4C1", Name: "customer", Title: "客户", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_cname", Name: "name", Type: model.TypeText},
			{ID: "fld_level", Name: "level", Type: model.TypeEnum, Enum: []string{"A", "B"}},
			{ID: "fld_vip", Name: "vip_note", Type: model.TypeText},
		},
	}
	secret := &model.Object{ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4S1", Name: "contract", TitleField: "code",
		Fields: []*model.Field{{ID: "fld_code", Name: "code", Type: model.TypeText}}}
	return &model.App{Key: "crm", SnapshotNo: 3, TimeZone: "Asia/Shanghai", Objects: []*model.Object{opp, cust, secret}}
}

func queryEntries(_ context.Context, o *model.Object, action, alias string) ([]model.Entry, error) {
	if action != "read" {
		return nil, nil
	}
	switch o.Name {
	case "opportunity":
		return []model.Entry{
			{Rows: sqlgen.Fragment{SQL: alias + `."owner_id" = $1`, Args: []any{queryUser}}, Deny: []string{"secret"}},
			{Rows: sqlgen.Fragment{SQL: alias + `."stage" = $1`, Args: []any{"won"}}},
		}, nil
	case "customer":
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}, Deny: []string{"vip_note"}}}, nil
	}
	return nil, nil
}

type fakeSigner struct{}

func (fakeSigner) Sign(_ query.Purpose, msg []byte) []byte {
	return []byte("sig:" + string(msg[:min(4, len(msg))]))
}
func (f fakeSigner) Verify(p query.Purpose, msg, mac []byte) bool {
	return string(f.Sign(p, msg)) == string(mac)
}

func queryEnv() *query.Env {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	return &query.Env{
		App:     queryApp(),
		User:    &model.Subject{UserID: queryUser, DeptIDs: []string{"01900000-0000-7000-8000-0000000000d1"}, PrimaryDept: "01900000-0000-7000-8000-0000000000d1"},
		Now:     time.Date(2026, 12, 10, 10, 0, 0, 0, loc),
		Entries: queryEntries,
		Signer:  fakeSigner{},
	}
}

var querySeeds = []string{
	`{}`,
	`{"filter":{"field":"name","op":"eq","value":"甲"},"limit":20}`,
	`{"filter":{"and":[{"field":"total","op":"between","value":["1","2.5"]},{"not":{"field":"stage","op":"in","value":["won","lost"]}}]}}`,
	`{"filter":{"or":[{"field":"tags","op":"has_any","value":["a"]},{"field":"members","op":"has_all","value":["01900000-0000-7000-8000-0000000000aa"]}]}}`,
	`{"filter":{"field":"close_date","op":"relative_date","value":"this_month"},"sort":[{"field":"close_date","dir":"desc"}]}`,
	`{"filter":{"field":"owner_id","op":"subordinate_of","value":"$me"}}`,
	`{"filter":{"field":"dept","op":"in_department","value":"$my_department"}}`,
	`{"filter":{"field":"customer.level","op":"eq","value":"A"},"expand":["customer"],"fields":["name","customer"]}`,
	`{"filter":{"field":"name","op":"contains","value":"%_\\'; DROP TABLE x; --"}}`,
	`{"filter":{"field":"note","op":"starts_with","value":"a'b"},"search":"关键字"}`,
	`{"filter":{"field":"score","op":"gte","value":9223372036854775807}}`,
	`{"filter":{"field":"closed_at","op":"lt","value":"2026-01-01T00:00:00Z"},"includeDeleted":true}`,
	`{"filter":{"field":"payload","op":"is_null","value":true}}`,
	`{"filter":{"field":"secret","op":"eq","value":"x"}}`,
	`{"sort":[{"field":"total"},{"field":"name","dir":"asc"}],"limit":200,"cursor":"abc"}`,
	`{"filter":{"field":"at_time","op":"lte","value":"08:30:00"},"fields":["name","at_time","calc"]}`,
}

// FuzzQueryFilter：任意 JSON 作为 <object>.query 的输入（filter、sort、fields、expand、limit、cursor）。不变式：
//  1. 编译不崩溃；
//  2. 成功时 SQL 词法封闭（字面量、括号、无分号与注释），$n 恰好覆盖全部绑定参数；
//  3. 调用方给出的含引号或分号的字符串值不会原样出现在 SQL 中（值只经绑定参数进入，第 16 章）。
func FuzzQueryFilter(f *testing.F) {
	for _, s := range querySeeds {
		f.Add([]byte(s))
	}
	env := queryEnv()
	obj := env.App.Object("opportunity")
	f.Fuzz(func(t *testing.T, in []byte) {
		var req query.Request
		if err := json.Unmarshal(in, &req); err != nil {
			return
		}
		plan, err := query.CompileQuery(context.Background(), env, obj, &req)
		if err != nil {
			return
		}
		if _, err := checkSQLLexical(plan.SQL); err != nil {
			t.Fatalf("%s：SQL 词法错误：%v\n%s", in, err, plan.SQL)
		}
		if err := checkPlaceholders(plan.SQL, 0, len(plan.Args)); err != nil {
			t.Fatalf("%s：%v\n%s\n%v", in, err, plan.SQL, plan.Args)
		}
		for _, v := range stringValues(req.Filter) {
			// 太短的值（如单个 "'"）必然和 SQL 自带的引号、分号重合，无法据此判断是否拼接；只看 4 个字符以上的值
			if len([]rune(v)) >= 4 && strings.ContainsAny(v, `'";`) && strings.Contains(plan.SQL, v) {
				t.Fatalf("%s：值 %q 原样出现在 SQL 中：\n%s", in, v, plan.SQL)
			}
		}
	})
}

// stringValues 收集过滤树中全部字符串值（含数组中的）。
func stringValues(f *query.Filter) []string {
	if f == nil {
		return nil
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	var v any
	if len(f.Value) > 0 && json.Unmarshal(f.Value, &v) == nil {
		walk(v)
	}
	for i := range f.And {
		out = append(out, stringValues(&f.And[i])...)
	}
	for i := range f.Or {
		out = append(out, stringValues(&f.Or[i])...)
	}
	return append(out, stringValues(f.Not)...)
}

// TestQuerySeedsCompile 防止模糊目标空转：多数种子能编译成功。
func TestQuerySeedsCompile(t *testing.T) {
	env := queryEnv()
	ok := 0
	for _, s := range querySeeds {
		var req query.Request
		if err := json.Unmarshal([]byte(s), &req); err != nil {
			t.Fatalf("%s：%v", s, err)
		}
		if _, err := query.CompileQuery(context.Background(), env, env.App.Object("opportunity"), &req); err == nil {
			ok++
		}
	}
	if ok < len(querySeeds)/2 {
		t.Fatalf("只有 %d/%d 个种子能编译", ok, len(querySeeds))
	}
}

func TestStringValues(t *testing.T) {
	var f query.Filter
	_ = json.Unmarshal([]byte(`{"and":[{"field":"a","op":"in","value":["x","y"]},{"not":{"field":"b","op":"eq","value":{"k":"z"}}}],"or":[{"field":"c","op":"eq","value":1}]}`), &f)
	got := stringValues(&f)
	if strings.Join(got, ",") != "x,y,z" {
		t.Fatalf("stringValues = %v", got)
	}
}
