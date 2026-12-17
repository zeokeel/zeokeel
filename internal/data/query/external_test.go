package query

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// extEnv 是含外部对象 legacy（来源 erp.customer_master，主键 cust_no bigint）的环境（第 10.9.6 节）。
func extEnv(keyType string) (*Env, *model.Object) {
	env := testEnv()
	o := &model.Object{ID: "obj_legacy", Name: "legacy", Title: "旧客户", TitleField: "name",
		Fields: []*model.Field{
			{ID: "f1", Name: "name", Type: model.TypeText, NotNull: true},
			{ID: "f2", Name: "level", Type: model.TypeEnum, Enum: []string{"A", "B"}},
			{ID: "f3", Name: "qty", Type: model.TypeInteger},
			{ID: "f4", Name: "balance", Type: model.TypeDecimal, Scale: 2},
			{ID: "f5", Name: "ratio", Type: model.TypeDecimal},
			{ID: "f6", Name: "local_ts", Type: model.TypeDatetime},
			{ID: "f7", Name: "seen_at", Type: model.TypeDatetime},
			{ID: "f8", Name: "ref_no", Type: model.TypeText},
			{ID: "f9", Name: "extra", Type: model.TypeJSON},
		},
		External: &model.External{Connection: "local", Schema: "erp", Table: "customer_master", Key: "cust_no", KeyType: keyType,
			Columns: map[string]string{"name": "varchar", "level": "cust_level", "qty": "int4", "balance": "numeric", "ratio": "float8",
				"local_ts": "timestamp", "seen_at": "timestamptz", "ref_no": "uuid", "extra": "json"}},
	}
	env.App.Objects = append(env.App.Objects, o)
	env.Entries = func(_ context.Context, ob *model.Object, action, alias string) ([]model.Entry, error) {
		if ob.Name != "legacy" || action != "read" {
			return nil, nil
		}
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: alias + `."level" = $1`, Args: []any{"A"}}}}, nil
	}
	return env, o
}

const extSource = `(SELECT src."cust_no" AS "id", NULL::bigint AS "row_version", NULL::timestamptz AS "deleted_at",` +
	` src."name"::text AS "name", src."level"::text AS "level", src."qty"::bigint AS "qty", src."balance" AS "balance",` +
	` src."ratio"::numeric AS "ratio", (src."local_ts" AT TIME ZONE 'Asia/Shanghai') AS "local_ts", src."seen_at" AS "seen_at",` +
	` src."ref_no"::text AS "ref_no", src."extra"::jsonb AS "extra" FROM "erp"."customer_master" src) t`

func TestExternalQuerySQL(t *testing.T) {
	env, o := extEnv("int8")
	p, err := CompileQuery(context.Background(), env, o, &Request{Fields: []string{"name", "qty"}, Filter: &Filter{Field: "qty", Op: "gt", Value: json.RawMessage(`3`)}})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT to_jsonb(t."id"::text) AS "id", to_jsonb(t."row_version") AS "row_version", to_jsonb(t."name") AS "name", to_jsonb(t."qty") AS "qty"` +
		` FROM ` + extSource +
		` WHERE t."deleted_at" IS NULL AND ((t."level" = $1) OR false) AND (t."qty" > $2::bigint)` +
		` ORDER BY t."id" ASC LIMIT 51`
	if norm(p.SQL) != norm(want) {
		t.Fatalf("SQL\n got  %s\n want %s", norm(p.SQL), norm(want))
	}
	// 默认投影只有 id 与业务字段
	p, err = CompileQuery(context.Background(), env, o, &Request{})
	if err != nil {
		t.Fatal(err)
	}
	for _, sys := range []string{`"owner_id"`, `"created_at"`, `"updated_at"`, "record_share"} {
		if strings.Contains(p.SQL, sys) {
			t.Errorf("external query references %s: %s", sys, p.SQL)
		}
	}
	// 系统列不能用于排序、过滤或投影
	for _, req := range []*Request{
		{Sort: []SortItem{{Field: "updated_at"}}},
		{Fields: []string{"owner_id"}},
		{Filter: &Filter{Field: "created_at", Op: "is_null"}},
	} {
		if _, err := CompileQuery(context.Background(), env, o, req); contract.AsError(err).Code != contract.CodeInvalidInput {
			t.Errorf("%+v: err = %v", req, err)
		}
	}
}

func TestExternalKeysetUsesKeyType(t *testing.T) {
	env, o := extEnv("int8")
	c := &compiler{ctx: context.Background(), env: env, obj: o, b: &builder{}}
	got := c.keyset(nil, &cursor{ID: "1001"})
	if got != `t."id" > $1::bigint` {
		t.Fatalf("keyset = %s", got)
	}
}

func TestExternalGetSQL(t *testing.T) {
	env, o := extEnv("int8")
	p, err := CompileGet(context.Background(), env, o, &GetRequest{ID: "1001", Fields: []string{"name"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT to_jsonb(t."id"::text) AS "id", to_jsonb(t."row_version") AS "row_version", to_jsonb(t."name") AS "name"` +
		` FROM ` + extSource + ` WHERE t."id" = $1::bigint AND t."deleted_at" IS NULL AND ((t."level" = $2) OR false) LIMIT 1`
	if norm(p.SQL) != norm(want) {
		t.Fatalf("SQL\n got  %s\n want %s", norm(p.SQL), norm(want))
	}
	for _, bad := range []string{"abc", "", "1.5", "99999999999999999999"} {
		if _, err := CompileGet(context.Background(), env, o, &GetRequest{ID: bad}); contract.AsError(err).Code != contract.CodeInvalidInput {
			t.Errorf("id %q: err = %v", bad, err)
		}
	}
	env, o = extEnv("uuid")
	if _, err := CompileGet(context.Background(), env, o, &GetRequest{ID: "1001"}); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Errorf("uuid key with non-uuid id: %v", err)
	}
	env, o = extEnv("text")
	if p, err := CompileGet(context.Background(), env, o, &GetRequest{ID: "C-1"}); err != nil || !strings.Contains(p.SQL, `t."id" = $1::text`) {
		t.Errorf("text key: %v %v", p, err)
	}
	// includeDeleted 对外部对象无意义（没有 delete 条目）
	if _, err := CompileGet(context.Background(), env, o, &GetRequest{ID: "C-1", IncludeDeleted: true}); err == nil {
		t.Error("includeDeleted accepted on external object")
	}
}

func TestExternalAggregateSQL(t *testing.T) {
	env, o := extEnv("int8")
	p, err := CompileAggregate(context.Background(), env, o, &AggRequest{GroupBy: []GroupBy{{Field: "level"}}, Metrics: []Metric{{Fn: "count", As: "n"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(norm(p.SQL), " FROM "+extSource) || strings.Contains(p.SQL, `"app_crm"."legacy"`) {
		t.Fatalf("SQL = %s", p.SQL)
	}
}

func TestExternalSourceWithoutColumnTypes(t *testing.T) {
	env, o := extEnv("uuid")
	o.External.Columns = nil
	env.App.TimeZone = ""
	got := externalSource(env.App, o, "t")
	if !strings.Contains(got, `src."name" AS "name"`) || !strings.Contains(got, `src."local_ts" AS "local_ts"`) {
		t.Fatalf("source = %s", got)
	}
}
