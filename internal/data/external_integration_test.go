package data

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// extDecider：adminUser 读全部；其他用户只能读 level = 'A' 的行（外部对象的行级谓词照常拼接，第 10.9.6 节）。
type extDecider struct{ fakeDecider }

func (extDecider) Entries(_ context.Context, _ string, s *model.Subject, object, action, alias string) ([]model.Entry, error) {
	if action != "read" {
		return nil, nil
	}
	if s.Admin {
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}}}, nil
	}
	return []model.Entry{{Rows: sqlgen.Fragment{SQL: alias + `."level" = $1`, Args: []any{"A"}}}}, nil
}

// newExternalEnv 在平台库中建一个由 DBA 维护的业务表（local 连接），只授予应用 rw 角色 SELECT；
// 模型中的外部对象与 cmd/zeokeel 由 adopt 生成并发布的 DSL 转换得到的一致。
func newExternalEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	schema := "legacy_" + key
	su, err := pgxpool.New(t.Context(), env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer su.Close()
	_, err = su.Exec(t.Context(), `
CREATE SCHEMA `+schema+`;
CREATE TYPE `+schema+`.cust_level AS ENUM ('A', 'B', 'C');
CREATE TABLE `+schema+`.customer_master (
  cust_no    bigint PRIMARY KEY,
  name       varchar(100) NOT NULL,
  level      `+schema+`.cust_level,
  balance    numeric(12,2),
  local_ts   timestamp,
  qty        int4,
  created_at timestamptz
);
INSERT INTO `+schema+`.customer_master VALUES
  (1003, '丙', 'A', 3.00, NULL, 30, now()),
  (1001, '甲', 'A', 12.50, '2026-01-02 08:00:00', 10, now()),
  (1002, '乙', 'B', NULL, NULL, 20, now());
GRANT USAGE ON SCHEMA `+schema+` TO zeokeel_app_`+key+`_rw;
GRANT SELECT ON `+schema+`.customer_master TO zeokeel_app_`+key+`_rw;`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if su, err := pgxpool.New(context.Background(), env.SuperuserDSN); err == nil {
			_, _ = su.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
			su.Close()
		}
	})
	app := externalModel(key)
	signer, err := crypto.NewSigner([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: env.Runtime, Decider: extDecider{}, Signer: signer})
	return &testEnv{env: env, key: key, app: app, svc: svc}
}

func TestExternalObjectQueryAndGet(t *testing.T) {
	e := newExternalEnv(t)

	page := e.mustInvoke(t, adminUser, "legacy", "query", `{"limit":2}`)
	got := items(page)
	if len(got) != 2 || got[0]["id"] != "1001" || got[1]["id"] != "1002" || page["hasMore"] != true {
		t.Fatalf("page 1 = %v", page)
	}
	first := got[0]
	if first["name"] != "甲" || first["level"] != "A" || first["balance"] != "12.50" || first["qty"] != float64(10) {
		t.Fatalf("record = %v", first)
	}
	// 不带时区的 timestamp 按应用时区（Asia/Shanghai）解释
	if ts, _ := first["local_ts"].(string); !strings.HasPrefix(ts, "2026-01-02T00:00:00") && !strings.HasPrefix(ts, "2026-01-02T08:00:00+08") {
		t.Fatalf("local_ts = %v", first["local_ts"])
	}
	for _, sys := range []string{"row_version", "owner_id", "created_at", "updated_at"} {
		if _, ok := first[sys]; ok {
			t.Errorf("external record has %s: %v", sys, first)
		}
	}
	cur, _ := page["nextCursor"].(string)
	page = e.mustInvoke(t, adminUser, "legacy", "query", `{"limit":2,"cursor":"`+cur+`"}`)
	if got := items(page); len(got) != 1 || got[0]["id"] != "1003" || page["hasMore"] != false {
		t.Fatalf("page 2 = %v", page)
	}

	// 过滤与排序
	got = items(e.mustInvoke(t, adminUser, "legacy", "query", `{"filter":{"field":"qty","op":"gte","value":20},"sort":[{"field":"name","dir":"desc"}]}`))
	if len(got) != 2 || got[0]["name"] != "乙" || got[1]["name"] != "丙" {
		t.Fatalf("filtered = %v", got)
	}
	if _, err := e.invoke(t, adminUser, "legacy", "query", `{"sort":[{"field":"updated_at"}]}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("sort by system column: %v", err)
	}

	// 行级谓词：salesA 只能看到 level = A
	got = items(e.mustInvoke(t, salesA, "legacy", "query", `{}`))
	if len(got) != 2 || got[0]["id"] != "1001" || got[1]["id"] != "1003" {
		t.Fatalf("row-level = %v", got)
	}

	// get
	rec := e.mustInvoke(t, adminUser, "legacy", "get", `{"id":"1002"}`)
	if rec["id"] != "1002" || rec["name"] != "乙" || rec["level"] != "B" {
		t.Fatalf("get = %v", rec)
	}
	if _, ok := rec["balance"]; ok {
		t.Fatalf("NULL value must be omitted: %v", rec)
	}
	if _, err := e.invoke(t, salesA, "legacy", "get", `{"id":"1002"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("get outside row scope: %v", err)
	}
	if _, err := e.invoke(t, adminUser, "legacy", "get", `{"id":"9999"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("get missing: %v", err)
	}
	if _, err := e.invoke(t, adminUser, "legacy", "get", `{"id":"abc"}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("get bad id: %v", err)
	}

	// aggregate
	agg := e.mustInvoke(t, adminUser, "legacy", "aggregate", `{"groupBy":["level"],"metrics":[{"fn":"count","as":"n"},{"fn":"sum","field":"qty","as":"q"}]}`)
	if rows := agg["items"].([]any); len(rows) != 2 {
		t.Fatalf("aggregate = %v", agg)
	}
}
