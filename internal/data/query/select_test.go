package query

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func compileQueryJSON(t *testing.T, src string) (*Plan, error) {
	t.Helper()
	env := testEnv()
	var req Request
	if err := json.Unmarshal([]byte(src), &req); err != nil {
		t.Fatal(err)
	}
	return CompileQuery(context.Background(), env, env.App.Object("opportunity"), &req)
}

const oppReadRows = `((t."owner_id" = $%d) OR (t."stage" = $%d) OR %s)`

func TestQuerySQLSnapshotBasic(t *testing.T) {
	p, err := compileQueryJSON(t, `{"fields":["name","total"],"sort":[{"field":"updated_at","dir":"desc"}],"limit":10}`)
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT to_jsonb(t."id") AS "id", to_jsonb(t."row_version") AS "row_version", to_jsonb(t."name") AS "name", to_jsonb(t."total") AS "total", to_jsonb(t."updated_at") AS "__k1"` +
		` FROM "app_crm"."opportunity" t` +
		` WHERE t."deleted_at" IS NULL AND ((t."owner_id" = $1) OR (t."stage" = $2) OR ` + shareSQL("t", 3) + `)` +
		` ORDER BY t."updated_at" DESC, t."id" DESC LIMIT 11`
	if norm(p.SQL) != norm(want) {
		t.Fatalf("SQL\n got  %s\n want %s", p.SQL, want)
	}
	wantArgs := []any{testUser, "won", "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", testUser, testUser, []string{"01900000-0000-7000-8000-0000000000d1"}}
	if !reflect.DeepEqual(p.Args, wantArgs) {
		t.Fatalf("args %#v", p.Args)
	}
}

func TestQuerySQLSnapshotFieldCaseExpandFilter(t *testing.T) {
	p, err := compileQueryJSON(t, `{"fields":["secret","customer"],"expand":["customer"],"filter":{"field":"stage","op":"eq","value":"won"}}`)
	if err != nil {
		t.Fatal(err)
	}
	vis1 := `((t."stage" = $1) OR ` + shareSQL("t", 2) + `)`
	vis2 := `((t."stage" = $6) OR ` + shareSQL("t", 7) + `)`
	want := `SELECT to_jsonb(t."id") AS "id", to_jsonb(t."row_version") AS "row_version",` +
		` CASE WHEN ` + vis1 + ` THEN to_jsonb(t."secret") END AS "secret", ` + vis2 + ` AS "secret.__visible",` +
		` to_jsonb(t."customer") AS "customer", to_jsonb(x1."name") AS "customer.__title", (x1."id" IS NOT NULL) AS "customer.__ok"` +
		` FROM "app_crm"."opportunity" t` +
		` LEFT JOIN "app_crm"."customer" x1 ON x1."id" = t."customer" AND ((true) OR ` + shareSQL("x1", 11) + `)` +
		` WHERE t."deleted_at" IS NULL AND ((t."owner_id" = $15) OR (t."stage" = $16) OR ` + shareSQL("t", 17) + `)` +
		` AND (t."stage" = $21::text)` +
		` ORDER BY t."id" ASC LIMIT 51`
	if norm(p.SQL) != norm(want) {
		t.Fatalf("SQL\n got  %s\n want %s", p.SQL, want)
	}
	if len(p.Args) != 21 || p.Args[20] != "won" {
		t.Fatalf("args %#v", p.Args)
	}
}

func TestQueryDefaultFieldsOmitHiddenAndNoColumn(t *testing.T) {
	env := testEnv()
	env.Entries = func(ctx context.Context, o *model.Object, action, alias string) ([]model.Entry, error) {
		es, err := fakeEntries(ctx, o, action, alias)
		for i := range es {
			es[i].Deny = append(es[i].Deny, "note")
		}
		return es, err
	}
	p, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`AS "name"`, `AS "created_at"`, `AS "owner_id"`, `AS "deleted_by"`, `AS "secret.__visible"`, `AS "calc"`} {
		if !strings.Contains(p.SQL, s) {
			t.Errorf("缺少 %s", s)
		}
	}
	// multifile 从 file_link 读取（升序 ID 数组）
	if !strings.Contains(p.SQL, `array_agg(l."file_id" ORDER BY l."file_id") FROM "app_crm_sys"."file_link" l`) {
		t.Errorf("multifile 投影: %s", p.SQL)
	}
	for _, s := range []string{`AS "note"`, `"_calc_rev"`} {
		if strings.Contains(p.SQL, s) {
			t.Errorf("不应投影 %s", s)
		}
	}
	// 明确请求不可读字段：forbidden
	_, err = CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Fields: []string{"note"}})
	assertCode(t, err, contract.CodeForbidden)
}

func TestQuerySortRules(t *testing.T) {
	// close_date 有索引；score 无索引但估算行数 100 ≤ 10000
	p, err := compileQueryJSON(t, `{"fields":["name"],"sort":[{"field":"close_date"},{"field":"score","dir":"desc"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.SQL, `ORDER BY t."close_date" ASC NULLS LAST, t."score" DESC NULLS LAST, t."id" DESC LIMIT 51`) {
		t.Fatal(p.SQL)
	}
	env := testEnv()
	env.App.Object("opportunity").EstimatedRows = 20000
	_, err = CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Sort: []SortItem{{Field: "score"}}})
	assertCode(t, err, contract.CodeInvalidInput)
	_, err = CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Sort: []SortItem{{Field: "close_date"}}})
	if err != nil {
		t.Fatal("有索引的字段可以排序", err)
	}
	for _, bad := range []string{
		`{"sort":[{"field":"secret"}]}`,
		`{"sort":[{"field":"a"},{"field":"b"},{"field":"c"},{"field":"d"}]}`,
		`{"sort":[{"field":"tags"}]}`,
		`{"sort":[{"field":"name","dir":"up"}]}`,
		`{"sort":[{"field":"customer.level"}]}`,
		`{"sort":[{"field":"calc"}]}`,
		`{"limit":201}`,
		`{"expand":["name"]}`,
		`{"expand":["customer","customer","customer","customer","customer","customer"]}`,
		`{"search":"华东"}`,
	} {
		if _, err := compileQueryJSON(t, bad); err == nil {
			t.Errorf("%s 应报错", bad)
		}
	}
	_, err = compileQueryJSON(t, `{"sort":[{"field":"secret"}]}`)
	assertCode(t, err, contract.CodeForbidden)
	_, err = compileQueryJSON(t, `{"sort":[{"field":"calc"}]}`)
	assertCode(t, err, contract.CodeUnavailable)
}

func TestQueryIncludeDeletedNeedsDelete(t *testing.T) {
	p, err := compileQueryJSON(t, `{"fields":["name"],"includeDeleted":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.SQL, `"deleted_at" IS NULL`) {
		t.Fatal(p.SQL)
	}
	env := testEnv()
	_, err = CompileQuery(context.Background(), env, env.App.Object("customer"), &Request{IncludeDeleted: true})
	assertCode(t, err, contract.CodeForbidden)
}

func TestQueryNoReadEntryForbidden(t *testing.T) {
	env := testEnv()
	_, err := CompileQuery(context.Background(), env, env.App.Object("contract"), &Request{})
	assertCode(t, err, contract.CodeForbidden)
}

func TestGetSQL(t *testing.T) {
	env := testEnv()
	p, err := CompileGet(context.Background(), env, env.App.Object("opportunity"), &GetRequest{ID: "01900000-0000-7000-8000-000000000001", Fields: []string{"name"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT to_jsonb(t."id") AS "id", to_jsonb(t."row_version") AS "row_version", to_jsonb(t."name") AS "name"` +
		` FROM "app_crm"."opportunity" t WHERE t."id" = $1::uuid AND t."deleted_at" IS NULL AND ((t."owner_id" = $2) OR (t."stage" = $3) OR ` + shareSQL("t", 4) + `) LIMIT 1`
	if norm(p.SQL) != norm(want) {
		t.Fatalf("SQL\n got  %s\n want %s", p.SQL, want)
	}
	if _, err := CompileGet(context.Background(), env, env.App.Object("opportunity"), &GetRequest{ID: "x"}); err == nil {
		t.Fatal("非 uuid 应报错")
	}
}

func assertCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}
