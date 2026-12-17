package query

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func compileFilterJSON(t *testing.T, src string) (string, []any, error) {
	t.Helper()
	env := testEnv()
	c, err := newCompiler(context.Background(), env, env.App.Object("opportunity"), "t")
	if err != nil {
		t.Fatal(err)
	}
	var f Filter
	if err := json.Unmarshal([]byte(src), &f); err != nil {
		t.Fatal(err)
	}
	sql, err := c.where(c.obj, "t", c.acc, &f)
	return sql, c.b.args, err
}

func TestFilterSQL(t *testing.T) {
	cases := []struct {
		name, filter, sql string
		args              []any
	}{
		{"eq", `{"field":"name","op":"eq","value":"甲"}`, `t."name" = $1::text`, []any{"甲"}},
		{"alias", `{"field":"title","op":"eq","value":"甲"}`, `t."name" = $1::text`, []any{"甲"}},
		{"ne", `{"field":"stage","op":"ne","value":"won"}`, `t."stage" IS DISTINCT FROM $1::text`, []any{"won"}},
		{"gte money", `{"field":"total","op":"gte","value":"100000"}`, `t."total" >= $1::numeric`, []any{"100000"}},
		{"lt int", `{"field":"score","op":"lt","value":5}`, `t."score" < $1::bigint`, []any{"5"}},
		{"gt percent", `{"field":"rate","op":"gt","value":0.5}`, `t."rate" > $1::numeric`, []any{"0.5"}},
		{"lte time", `{"field":"at_time","op":"lte","value":"08:30:00"}`, `t."at_time" <= $1::time`, []any{"08:30:00"}},
		{"between", `{"field":"total","op":"between","value":["1","2.5"]}`, `t."total" BETWEEN $1::numeric AND $2::numeric`, []any{"1", "2.5"}},
		{"in", `{"field":"stage","op":"in","value":["quoting","negotiating"]}`, `t."stage" = ANY($1::text[])`, []any{[]string{"quoting", "negotiating"}}},
		{"in uuid", `{"field":"owner_id","op":"in","value":["$me"]}`, `t."owner_id" = ANY($1::text[]::uuid[])`, []any{[]string{testUser}}},
		{"nin", `{"field":"stage","op":"nin","value":["won"]}`, `(t."stage" IS NULL OR t."stage" <> ALL($1::text[]))`, []any{[]string{"won"}}},
		{"contains", `{"field":"name","op":"contains","value":"50%_a\\b"}`, `t."name" ILIKE $1`, []any{`%50\%\_a\\b%`}},
		{"starts_with", `{"field":"name","op":"starts_with","value":"华"}`, `t."name" LIKE $1`, []any{`华%`}},
		{"is_null", `{"field":"customer","op":"is_null","value":true}`, `t."customer" IS NULL`, nil},
		{"not null", `{"field":"payload","op":"is_null","value":false}`, `t."payload" IS NOT NULL`, nil},
		{"has_any", `{"field":"tags","op":"has_any","value":["a","b"]}`, `t."tags" && $1::text[]`, []any{[]string{"a", "b"}}},
		{"has_all", `{"field":"members","op":"has_all","value":["$me"]}`, `t."members" @> $1::text[]::uuid[]`, []any{[]string{testUser}}},
		{"subordinate_of", `{"field":"owner_id","op":"subordinate_of","value":"$me"}`,
			`t."owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = $1::uuid AND uc.depth > 0)`, []any{testUser}},
		{"in_department user", `{"field":"owner_id","op":"in_department","value":"$my_department"}`,
			`t."owner_id" IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = $1::uuid)`,
			[]any{"01900000-0000-7000-8000-0000000000d1"}},
		{"in_department dept", `{"field":"dept","op":"in_department","value":"01900000-0000-7000-8000-0000000000d2"}`,
			`t."dept" IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = $1::uuid)`,
			[]any{"01900000-0000-7000-8000-0000000000d2"}},
		{"today date", `{"field":"close_date","op":"eq","value":"$today"}`, `t."close_date" = $1::date`, []any{"2026-12-10"}},
		{"this_year integer", `{"field":"score","op":"eq","value":"$this_year"}`, `t."score" = $1::bigint`, []any{"2026"}},
		{"rel today", `{"field":"close_date","op":"relative_date","value":"today"}`,
			`(t."close_date" >= $1::date AND t."close_date" < $2::date)`, []any{"2026-12-10", "2026-12-11"}},
		{"rel this_week datetime", `{"field":"closed_at","op":"relative_date","value":"this_week"}`,
			`(t."closed_at" >= $1::timestamptz AND t."closed_at" < $2::timestamptz)`,
			[]any{"2026-12-07T00:00:00+08:00", "2026-12-14T00:00:00+08:00"}},
		{"and/or/not", `{"and":[{"field":"stage","op":"eq","value":"won"},{"or":[{"field":"owner_id","op":"eq","value":"$me"},{"not":{"field":"active","op":"eq","value":true}}]}]}`,
			`(t."stage" = $1::text AND (t."owner_id" = $2::uuid OR NOT (t."active" = $3::boolean)))`, []any{"won", testUser, "true"}},
		{"empty and", `{"and":[]}`, `true`, nil},
		{"empty or", `{"or":[]}`, `false`, nil},
		{"cross object", `{"field":"customer.level","op":"eq","value":"A"}`,
			`EXISTS (SELECT 1 FROM "app_crm"."customer" x1 WHERE x1."id" = t."customer" AND x1."deleted_at" IS NULL AND (((true) OR ` + shareSQL("x1", 1) + `)) AND x1."level" = $5::text)`,
			[]any{"obj_01JF8Z6X3T8ZK4MNT9Q2W7E4C1", testUser, testUser, []string{"01900000-0000-7000-8000-0000000000d1"}, "A"}},
		{"sys datetime", `{"field":"updated_at","op":"gt","value":"2026-12-01T00:00:00Z"}`, `t."updated_at" > $1::timestamptz`, []any{"2026-12-01T00:00:00Z"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sql, args, err := compileFilterJSON(t, tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			if norm(sql) != norm(tc.sql) {
				t.Fatalf("SQL\n got  %s\n want %s", sql, tc.sql)
			}
			if !reflect.DeepEqual(args, tc.args) && !(len(args) == 0 && len(tc.args) == 0) {
				t.Fatalf("args got %#v want %#v", args, tc.args)
			}
		})
	}
}

func TestRelativeDateRanges(t *testing.T) {
	cases := map[string][2]string{
		"yesterday":     {"2026-12-09", "2026-12-10"},
		"this_week":     {"2026-12-07", "2026-12-14"},
		"last_week":     {"2026-11-30", "2026-12-07"},
		"this_month":    {"2026-12-01", "2027-01-01"},
		"last_month":    {"2026-11-01", "2026-12-01"},
		"this_quarter":  {"2026-10-01", "2027-01-01"},
		"this_year":     {"2026-01-01", "2027-01-01"},
		"last_n_days:7": {"2026-12-04", "2026-12-11"},
		"next_n_days:3": {"2026-12-10", "2026-12-13"},
	}
	for v, want := range cases {
		_, args, err := compileFilterJSON(t, `{"field":"close_date","op":"relative_date","value":"`+v+`"}`)
		if err != nil {
			t.Fatal(v, err)
		}
		if args[0] != want[0] || args[1] != want[1] {
			t.Errorf("%s: got %v want %v", v, args, want)
		}
	}
}

func TestFilterErrors(t *testing.T) {
	cases := []struct {
		name, filter string
		code         contract.Code
	}{
		{"unknown field", `{"field":"nope","op":"eq","value":1}`, contract.CodeInvalidInput},
		{"bad op for type", `{"field":"name","op":"gt","value":"a"}`, contract.CodeInvalidInput},
		{"decimal must be string", `{"field":"total","op":"eq","value":1}`, contract.CodeInvalidInput},
		{"bad decimal", `{"field":"total","op":"eq","value":"1e5"}`, contract.CodeInvalidInput},
		{"bad enum", `{"field":"stage","op":"eq","value":"x"}`, contract.CodeInvalidInput},
		{"bad date", `{"field":"close_date","op":"eq","value":"2026/1/1"}`, contract.CodeInvalidInput},
		{"bad uuid", `{"field":"owner_id","op":"eq","value":"bob"}`, contract.CodeInvalidInput},
		{"int not number", `{"field":"score","op":"eq","value":"1"}`, contract.CodeInvalidInput},
		{"between arity", `{"field":"total","op":"between","value":["1"]}`, contract.CodeInvalidInput},
		{"in not array", `{"field":"stage","op":"in","value":"won"}`, contract.CodeInvalidInput},
		{"contains on enum", `{"field":"stage","op":"contains","value":"w"}`, contract.CodeInvalidInput},
		{"multifile", `{"field":"files","op":"is_null","value":true}`, contract.CodeInvalidInput},
		{"both cond and group", `{"field":"name","op":"eq","value":"a","and":[]}`, contract.CodeInvalidInput},
		{"partially denied field", `{"field":"secret","op":"eq","value":"a"}`, contract.CodeForbidden},
		{"denied target field", `{"field":"customer.vip_note","op":"eq","value":"a"}`, contract.CodeForbidden},
		{"no read on target", `{"field":"customer.nope","op":"eq","value":"a"}`, contract.CodeInvalidInput},
		{"not a ref", `{"field":"name.level","op":"eq","value":"a"}`, contract.CodeInvalidInput},
		{"two levels", `{"field":"customer.level.x","op":"eq","value":"a"}`, contract.CodeInvalidInput},
		{"backfilling", `{"field":"calc","op":"eq","value":"1"}`, contract.CodeUnavailable},
		{"bad relative", `{"field":"close_date","op":"relative_date","value":"someday"}`, contract.CodeInvalidInput},
		{"depth", `{"and":[{"and":[{"and":[{"and":[{"and":[{"and":[{"field":"name","op":"eq","value":"a"}]}]}]}]}]}]}`, contract.CodeInvalidInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := compileFilterJSON(t, tc.filter)
			var ce *contract.Error
			if !errors.As(err, &ce) || ce.Code != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}

func TestFilterConditionLimit(t *testing.T) {
	src := `{"or":[`
	for i := 0; i < 51; i++ {
		if i > 0 {
			src += ","
		}
		src += `{"field":"name","op":"eq","value":"a"}`
	}
	src += `]}`
	_, _, err := compileFilterJSON(t, src)
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeInvalidInput {
		t.Fatal(err)
	}
}

func TestFilterInLimit(t *testing.T) {
	vals := make([]string, 501)
	for i := range vals {
		vals[i] = "won"
	}
	b, _ := json.Marshal(vals)
	_, _, err := compileFilterJSON(t, `{"field":"stage","op":"in","value":`+string(b)+`}`)
	if err == nil {
		t.Fatal("超过 500 项应报错")
	}
}

func TestCrossObjectWithoutReadEntryIsForbidden(t *testing.T) {
	_, _, err := compileFilterJSON(t, `{"field":"contract.code","op":"eq","value":"a"}`)
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeForbidden {
		t.Fatal(err)
	}
}
