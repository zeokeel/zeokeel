package query

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func compileAggJSON(t *testing.T, src string) (*AggPlan, error) {
	t.Helper()
	env := testEnv()
	var req AggRequest
	if err := json.Unmarshal([]byte(src), &req); err != nil {
		t.Fatal(err)
	}
	return CompileAggregate(context.Background(), env, env.App.Object("opportunity"), &req)
}

func TestAggregateSQLSnapshot(t *testing.T) {
	p, err := compileAggJSON(t, `{"filter":{"field":"stage","op":"ne","value":"lost"},"groupBy":["stage",{"field":"created_at","trunc":"month"}],
		"metrics":[{"fn":"count","as":"n"},{"fn":"sum","field":"total","as":"amount"}],
		"having":{"field":"n","op":"gt","value":0},"sort":[{"field":"amount","dir":"desc"}],"limit":10}`)
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT to_jsonb(t."stage") AS "stage", to_jsonb((date_trunc('month', t."created_at", $1) AT TIME ZONE $1)::date) AS "created_at",` +
		` to_jsonb(count(*)) AS "n", to_jsonb(sum(t."total")) AS "amount"` +
		` FROM "app_crm"."opportunity" t` +
		` WHERE t."deleted_at" IS NULL AND ((t."owner_id" = $2) OR (t."stage" = $3) OR ` + shareSQL("t", 4) + `) AND (t."stage" IS DISTINCT FROM $8::text)` +
		` GROUP BY 1, 2 HAVING count(*) > $9::bigint ORDER BY "amount" DESC NULLS LAST, 1, 2 LIMIT 10`
	if norm(p.SQL) != norm(want) {
		t.Fatalf("SQL\n got  %s\n want %s", p.SQL, want)
	}
	if p.Args[0] != "Asia/Shanghai" || p.Args[8] != "0" {
		t.Fatalf("args %#v", p.Args)
	}
}

func TestAggregateRefGroupAndDecode(t *testing.T) {
	p, err := compileAggJSON(t, `{"groupBy":["customer"],"metrics":[{"fn":"avg","field":"score","as":"avg_score"},{"fn":"max","field":"total","as":"top"},{"fn":"count_distinct","field":"owner_id","as":"owners"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := `SELECT to_jsonb(t."customer") AS "customer", to_jsonb(x1."name") AS "customer.__title", (x1."id" IS NOT NULL) AS "customer.__ok",` +
		` to_jsonb(avg(t."score")) AS "avg_score", to_jsonb(max(t."total")) AS "top", to_jsonb(count(DISTINCT t."owner_id")) AS "owners"` +
		` FROM "app_crm"."opportunity" t LEFT JOIN "app_crm"."customer" x1 ON x1."id" = t."customer" AND ((true) OR ` + shareSQL("x1", 1) + `)`
	if norm(p.SQL)[:len(norm(wantPrefix))] != norm(wantPrefix) {
		t.Fatalf("SQL\n got  %s\n want %s", p.SQL, wantPrefix)
	}
	if want := ` GROUP BY 1, 2, 3 ORDER BY 1, 2, 3 LIMIT 100`; norm(p.SQL)[len(norm(p.SQL))-len(want):] != want {
		t.Fatal(p.SQL)
	}
	out, err := p.decodeRows([][]any{{[]byte(`"01900000-0000-7000-8000-0000000000c1"`), []byte(`"某客户"`), true, []byte(`2.5000000000000000`), []byte(`10.00`), []byte(`2`)}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	want := `{"items":[{"avg_score":"2.5000000000000000","customer":{"id":"01900000-0000-7000-8000-0000000000c1","title":"某客户"},"owners":2,"top":"10.00"}]}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

func TestAggregateDateTruncOnDate(t *testing.T) {
	p, err := compileAggJSON(t, `{"groupBy":[{"field":"close_date","trunc":"week"}],"metrics":[{"fn":"count","as":"n"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if want := `SELECT to_jsonb(date_trunc('week', t."close_date"::timestamp)::date) AS "close_date", to_jsonb(count(*)) AS "n"`; norm(p.SQL)[:len(want)] != want {
		t.Fatal(p.SQL)
	}
}

func TestAggregateErrors(t *testing.T) {
	cases := []struct {
		src  string
		code contract.Code
	}{
		{`{"metrics":[]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"sum","as":"x"}]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"sum","field":"name","as":"x"}]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"median","field":"total","as":"x"}]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"count","as":"Bad Name"}]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"count","as":"n"},{"fn":"count","as":"n"}]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"max","field":"secret","as":"x"}]}`, contract.CodeForbidden},
		{`{"metrics":[{"fn":"count_distinct","field":"secret","as":"x"}]}`, contract.CodeForbidden},
		{`{"groupBy":["secret"],"metrics":[{"fn":"count","as":"n"}]}`, contract.CodeForbidden},
		{`{"groupBy":["name"],"metrics":[{"fn":"count","as":"n"}]}`, contract.CodeInvalidInput},
		{`{"groupBy":["close_date"],"metrics":[{"fn":"count","as":"n"}]}`, contract.CodeInvalidInput},
		{`{"groupBy":[{"field":"close_date","trunc":"hour"}],"metrics":[{"fn":"count","as":"n"}]}`, contract.CodeInvalidInput},
		{`{"groupBy":["stage","owner_id","dept","active"],"metrics":[{"fn":"count","as":"n"}]}`, contract.CodeInvalidInput},
		{`{"groupBy":["calc"],"metrics":[{"fn":"count","as":"n"}]}`, contract.CodeUnavailable},
		{`{"metrics":[{"fn":"sum","field":"calc","as":"x"}]}`, contract.CodeUnavailable},
		{`{"metrics":[{"fn":"count","as":"n"}],"having":{"field":"total","op":"gt","value":"1"}}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"count","as":"n"}],"having":{"field":"n","op":"in","value":[1]}}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"count","as":"n"}],"sort":[{"field":"total"}]}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"count","as":"n"}],"limit":5000}`, contract.CodeInvalidInput},
		{`{"metrics":[{"fn":"count","as":"n"}],"filter":{"field":"secret","op":"eq","value":"a"}}`, contract.CodeForbidden},
	}
	for _, tc := range cases {
		_, err := compileAggJSON(t, tc.src)
		assertCodeMsg(t, err, tc.code, tc.src)
	}
}

func TestAggregateHavingOnGroupAndBetween(t *testing.T) {
	p, err := compileAggJSON(t, `{"groupBy":["stage"],"metrics":[{"fn":"sum","field":"total","as":"amount"}],"having":{"and":[{"field":"amount","op":"between","value":["1","9"]},{"field":"stage","op":"ne","value":"won"}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := `HAVING (sum(t."total") BETWEEN $7::numeric AND $8::numeric AND t."stage" IS DISTINCT FROM $9::text)`
	if !contains(norm(p.SQL), want) {
		t.Fatal(p.SQL)
	}
}

func assertCodeMsg(t *testing.T, err error, code contract.Code, msg string) {
	t.Helper()
	ce, ok := err.(*contract.Error)
	if !ok || ce.Code != code {
		t.Errorf("%s: got %v, want %s", msg, err, code)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool { return indexOf(s, sub) >= 0 })()
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
