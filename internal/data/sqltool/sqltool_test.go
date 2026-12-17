package sqltool

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

var testKey = bytes.Repeat([]byte{9}, crypto.KeySize)

func testSigner(t *testing.T) *crypto.Signer {
	t.Helper()
	s, err := crypto.NewSigner(testKey)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type provisionFunc func(ctx context.Context, app, password string) error

func (f provisionFunc) EnsureSQLLogin(ctx context.Context, app, password string) error {
	return f(ctx, app, password)
}

func testOptions(t *testing.T) Options {
	cfg, err := pgx.ParseConfig("postgres://localhost:5432/zeokeel")
	if err != nil {
		t.Fatal(err)
	}
	return Options{
		ConnConfig: cfg, MAC: testSigner(t),
		Provisioner: provisionFunc(func(context.Context, string, string) error { return nil }),
	}
}

func TestLoginPassword(t *testing.T) {
	s := testSigner(t)
	m := hmac.New(sha256.New, testKey)
	m.Write([]byte("sql_login:crm"))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if got := LoginPassword(s, "crm"); got != want {
		t.Fatalf("LoginPassword = %q，期望 %q", got, want)
	}
	if LoginPassword(s, "crm") == LoginPassword(s, "hr") {
		t.Fatal("不同应用的密码必须不同")
	}
	if PurposeSQLLogin != "sql_login" {
		t.Fatalf("用途标签 = %q", PurposeSQLLogin)
	}
}

func TestNewValidatesOptions(t *testing.T) {
	ok := testOptions(t)
	s, err := New(ok)
	if err != nil {
		t.Fatal(err)
	}
	if s.opts.StatementTimeout != DefaultStatementTimeout || s.opts.MaxConcurrent != DefaultMaxConcurrent {
		t.Fatalf("默认值不对：%+v", s.opts)
	}
	if DefaultStatementTimeout != 10*time.Second || DefaultMaxConcurrent != 2 {
		t.Fatal("默认值与规格第 10.4.5 节不一致")
	}
	for name, mut := range map[string]func(*Options){
		"ConnConfig":  func(o *Options) { o.ConnConfig = nil },
		"MAC":         func(o *Options) { o.MAC = nil },
		"Provisioner": func(o *Options) { o.Provisioner = nil },
	} {
		o := testOptions(t)
		mut(&o)
		if _, err := New(o); err == nil {
			t.Errorf("缺少 %s 应当失败", name)
		}
	}
}

func TestQueryValidatesInput(t *testing.T) {
	s, err := New(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cases := map[string]Query{
		"空 SQL":    {SQL: "  "},
		"SQL 过长":   {SQL: strings.Repeat("x", MaxSQLLength+1)},
		"limit 过大": {SQL: "SELECT 1", Limit: MaxLimit + 1},
		"limit 为负": {SQL: "SELECT 1", Limit: -1},
		"参数过多":     {SQL: "SELECT 1", Params: make([]any, MaxParams+1)},
		"参数是对象":    {SQL: "SELECT $1", Params: []any{map[string]any{"a": 1}}},
		"参数是数组":    {SQL: "SELECT $1", Params: []any{[]any{1}}},
	}
	for name, q := range cases {
		_, err := s.Query(ctx, "crm", q)
		if ce := contract.AsError(err); err == nil || ce.Code != contract.CodeInvalidInput {
			t.Errorf("%s: 期望 invalid_input，得到 %v", name, err)
		}
	}
	if _, err := s.Query(ctx, "Bad-Key", Query{SQL: "SELECT 1"}); err == nil {
		t.Error("非法应用 key 应当失败")
	}
}

func TestQueryConcurrencyLimit(t *testing.T) {
	s, err := New(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	for range s.opts.MaxConcurrent {
		s.sem <- struct{}{}
	}
	_, err = s.Query(context.Background(), "crm", Query{SQL: "SELECT 1"})
	ce := contract.AsError(err)
	if ce.Code != contract.CodeRateLimited || !ce.Retryable {
		t.Fatalf("并发已满应返回可重试的 rate_limited：%v", err)
	}
}

func TestJSONValue(t *testing.T) {
	tm := pgtype.NewMap()
	ts := time.Date(2026, 12, 11, 8, 30, 15, 123000000, time.FixedZone("CST", 8*3600))
	num := pgtype.Numeric{}
	if err := num.Scan("123.450"); err != nil {
		t.Fatal(err)
	}
	u := [16]byte{0x01, 0x90, 0, 0, 0, 0, 0x70, 0, 0x80, 0, 0, 0, 0, 0, 0, 0xff}
	cases := []struct {
		name string
		oid  uint32
		in   any
		want any
	}{
		{"null", pgtype.TextOID, nil, nil},
		{"int2", pgtype.Int2OID, int16(3), int64(3)},
		{"int4", pgtype.Int4OID, int32(-4), int64(-4)},
		{"int8", pgtype.Int8OID, int64(1) << 60, int64(1) << 60},
		{"oid", pgtype.OIDOID, uint32(7), int64(7)},
		{"float8", pgtype.Float8OID, 1.5, 1.5},
		{"float4", pgtype.Float4OID, float32(0.5), 0.5},
		{"NaN", pgtype.Float8OID, math.NaN(), "NaN"},
		{"+Inf", pgtype.Float8OID, math.Inf(1), "Infinity"},
		{"-Inf", pgtype.Float8OID, math.Inf(-1), "-Infinity"},
		{"numeric", pgtype.NumericOID, num, "123.450"},
		{"bool", pgtype.BoolOID, true, true},
		{"text", pgtype.TextOID, "中文", "中文"},
		{"date", pgtype.DateOID, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), "2026-01-02"},
		{"timestamptz", pgtype.TimestamptzOID, ts, "2026-12-11T00:30:15.123Z"},
		{"timestamp", pgtype.TimestampOID, time.Date(2026, 12, 11, 8, 30, 15, 0, time.UTC), "2026-12-11T08:30:15"},
		{"timestamp 微秒", pgtype.TimestampOID, time.Date(2026, 12, 11, 8, 30, 15, 500000, time.UTC), "2026-12-11T08:30:15.0005"},
		{"time", pgtype.TimeOID, pgtype.Time{Microseconds: (8*3600 + 5*60 + 9) * 1e6, Valid: true}, "08:05:09"},
		{"time 微秒", pgtype.TimeOID, pgtype.Time{Microseconds: 1, Valid: true}, "00:00:00.000001"},
		{"uuid", pgtype.UUIDOID, u, "01900000-0000-7000-8000-0000000000ff"},
		{"bytea", pgtype.ByteaOID, []byte{1, 2, 3}, "AQID"},
		{"jsonb", pgtype.JSONBOID, map[string]any{"a": []any{1.0}}, map[string]any{"a": []any{1.0}}},
		{"json 数组", pgtype.JSONOID, []any{"x"}, []any{"x"}},
		{"text[]", pgtype.TextArrayOID, []any{"a", nil}, []any{"a", nil}},
		{"date[]", pgtype.DateArrayOID, []any{time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}, []any{"2026-01-02"}},
		{"int4[]", pgtype.Int4ArrayOID, []any{int32(1)}, []any{int64(1)}},
		{"interval", pgtype.IntervalOID, pgtype.Interval{Days: 1, Microseconds: 3600e6, Valid: true}, "1 day 01:00:00"},
		{"未知类型", 999999, "abc", "abc"},
		{"Stringer", pgtype.TextOID, stringer("s"), "s"},
	}
	for _, tc := range cases {
		got := jsonValue(tm, tc.oid, tc.in)
		if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", tc.want) {
			t.Errorf("%s: 得到 %#v，期望 %#v", tc.name, got, tc.want)
		}
	}
}

type stringer string

func (s stringer) String() string { return string(s) }

func TestMapError(t *testing.T) {
	cases := []struct {
		code string
		want contract.Code
	}{
		{"42601", contract.CodeInvalidInput}, // 语法错误
		{"42P01", contract.CodeInvalidInput}, // 表不存在
		{"22012", contract.CodeInvalidInput}, // 除以零
		{"42501", contract.CodeForbidden},
		{"25006", contract.CodeForbidden},
		{"57014", contract.CodeInvalidInput},
		{"53300", contract.CodeInternal},
	}
	for _, tc := range cases {
		err := mapError(fmt.Errorf("x: %w", &pgconn.PgError{Code: tc.code, Message: "pg 消息"}), 10*time.Second)
		ce := contract.AsError(err)
		if ce.Code != tc.want {
			t.Errorf("%s: 得到 %s，期望 %s", tc.code, ce.Code, tc.want)
		}
	}
	if ce := contract.AsError(mapError(&pgconn.PgError{Code: "42P01", Message: "relation \"x\" does not exist"}, time.Second)); !strings.Contains(ce.Message, "relation \"x\" does not exist") {
		t.Errorf("invalid_input 应带 PG 错误消息：%q", ce.Message)
	}
	if ce := contract.AsError(mapError(&pgconn.PgError{Code: "57014"}, 10*time.Second)); !strings.Contains(ce.Message, "10 秒") {
		t.Errorf("超时消息应写明时长：%q", ce.Message)
	}
	if ce := contract.AsError(mapError(context.DeadlineExceeded, time.Second)); ce.Code != contract.CodeInvalidInput {
		t.Errorf("客户端截止时间兜底也按超时处理：%s", ce.Code)
	}
	if ce := contract.AsError(mapError(errors.New("网络错误"), time.Second)); ce.Code != contract.CodeInternal {
		t.Errorf("其他错误应为 internal：%s", ce.Code)
	}
}

func compile(t *testing.T, name string, raw json.RawMessage) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	c := jsonfmt.NewCompiler()
	if err := c.AddResource("urn:test:"+name, doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("urn:test:" + name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return s
}

func validate(s *jsonschema.Schema, raw string) error {
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return err
	}
	return s.Validate(v)
}

func TestSpec(t *testing.T) {
	s, err := New(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	sp := s.Spec("crm")
	if sp.ID != "crm.sql.query" || sp.Scope != contract.ScopeApp || sp.App != "crm" || sp.Kind != contract.KindQuery {
		t.Fatalf("基本属性不对：%+v", sp)
	}
	if sp.Tier != contract.TierExtended || sp.Risk != contract.RiskLow || sp.Confirm != contract.ConfirmNone {
		t.Fatalf("层级 / 风险 / 确认不对")
	}
	if len(sp.Scopes) != 1 || sp.Scopes[0] != "app:crm:admin" {
		t.Fatalf("scope 应为 app:crm:admin：%v", sp.Scopes)
	}
	if sp.Audit != contract.AuditReadAsync || sp.RateClass != contract.RateRead {
		t.Fatal("应为异步读审计、read 限流")
	}
	if !sp.Annotations.ReadOnly || sp.Annotations.OpenWorld || !sp.Expose.MCP || !sp.Expose.UI || sp.Handler == nil {
		t.Fatal("注解或暴露范围不对")
	}
	in := compile(t, "in", sp.Input)
	out := compile(t, "out", sp.Output)
	if len(sp.Examples) == 0 {
		t.Fatal("缺少示例")
	}
	for _, ex := range sp.Examples {
		if err := validate(in, string(ex.Input)); err != nil {
			t.Errorf("示例 %s 不符合 inputSchema: %v", ex.Title, err)
		}
	}
	for _, bad := range []string{`{}`, `{"sql":""}`, `{"sql":"x","limit":0}`, `{"sql":"x","limit":1001}`, `{"sql":"x","params":[{}]}`, `{"sql":"x","extra":1}`} {
		if validate(in, bad) == nil {
			t.Errorf("%s 应不符合 inputSchema", bad)
		}
	}
	good := `{"columns":[{"name":"n","type":"int4"}],"rows":[[1],[null]],"rowCount":2,"truncated":false}`
	if err := validate(out, good); err != nil {
		t.Errorf("输出示例不符合 outputSchema: %v", err)
	}
	if len(sp.Description) > 1024 {
		t.Error("描述超过 1024 字符")
	}
}

func TestHandlerRejectsBadArgs(t *testing.T) {
	s, err := New(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Spec("crm").Handler(context.Background(), &contract.Call{Args: json.RawMessage(`{"sql":`)})
	if ce := contract.AsError(err); ce.Code != contract.CodeInvalidInput {
		t.Fatalf("参数不是合法 JSON 应返回 invalid_input：%v", err)
	}
}
