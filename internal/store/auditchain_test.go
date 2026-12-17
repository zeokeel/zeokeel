package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCanonicalJSON(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"b": 1.50, "a": [1, {"d": null, "c": "<x>&"}]}`, `{"a":[1,{"c":"<x>&","d":null}],"b":1.50}`},
		{`"中文A"`, `"中文A"`},
		{` [ ] `, `[]`},
		{`{"z":{},"aa":true,"a":false}`, `{"a":false,"aa":true,"z":{}}`},
		{`12345678901234567890.123`, `12345678901234567890.123`},
	}
	for _, c := range cases {
		got, err := CanonicalJSON([]byte(c.in))
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if string(got) != c.want {
			t.Errorf("%s: got %s want %s", c.in, got, c.want)
		}
	}
	for _, bad := range []string{``, `{`, `{"a":1} x`} {
		if _, err := CanonicalJSON([]byte(bad)); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}
}

func sampleEntry() AuditEntry {
	uid := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	client, ch, trace := "cli", "mcp", "req-1"
	dur := 12
	obj := "obj_1"
	return AuditEntry{
		ID:            uuid.MustParse("22222222-2222-2222-2222-222222222222"),
		At:            time.Date(2026, 12, 10, 8, 0, 0, 123456789, time.FixedZone("CST", 8*3600)),
		UserID:        &uid,
		ClientID:      &client,
		Channel:       &ch,
		CapabilityID:  "crm.customer.create",
		Outcome:       "ok",
		Args:          json.RawMessage(`{"name": "甲", "n": 1}`),
		ResultSummary: json.RawMessage(`{"id": "x"}`),
		TraceID:       &trace,
		DurationMS:    &dur,
		ObjectID:      &obj,
		RecordIDs:     []uuid.UUID{uuid.MustParse("33333333-3333-3333-3333-333333333333")},
		FieldReads:    []string{"fld_a"},
	}
}

// TestAuditHashAlgorithm 固定第 10.8.1 节的算法：SHA-256 over 规范化 JSON。
func TestAuditHashAlgorithm(t *testing.T) {
	e := sampleEntry()
	prev := GenesisHash
	payload, err := AuditHashPayload("app:crm", 1, prev, e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"args":{"n":1,"name":"甲"},"at":"2026-12-10T00:00:00.123456Z","capability_id":"crm.customer.create",` +
		`"chain":"app:crm","channel":"mcp","client_id":"cli","duration_ms":12,"field_reads":["fld_a"],` +
		`"id":"22222222-2222-2222-2222-222222222222","object_id":"obj_1","outcome":"ok",` +
		`"prev_hash":"` + strings.Repeat("0", 64) + `","record_ids":["33333333-3333-3333-3333-333333333333"],` +
		`"result_summary":{"id":"x"},"seq":1,"trace_id":"req-1","user_id":"11111111-1111-1111-1111-111111111111","v":1}`
	if string(payload) != want {
		t.Fatalf("payload:\n got %s\nwant %s", payload, want)
	}
	h, err := AuditHash("app:crm", 1, prev, e)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(want))
	if h != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash = %s", h)
	}

	// 空值：可选字段为空、空切片与 nil 等价，均输出 null。
	min := AuditEntry{ID: e.ID, At: e.At, CapabilityID: "platform.user.create", Outcome: "ok", RecordIDs: []uuid.UUID{}}
	p2, err := AuditHashPayload("platform", 7, h, min)
	if err != nil {
		t.Fatal(err)
	}
	want2 := `{"args":null,"at":"2026-12-10T00:00:00.123456Z","capability_id":"platform.user.create","chain":"platform",` +
		`"channel":null,"client_id":null,"duration_ms":null,"field_reads":null,"id":"22222222-2222-2222-2222-222222222222",` +
		`"object_id":null,"outcome":"ok","prev_hash":"` + h + `","record_ids":null,"result_summary":null,"seq":7,` +
		`"trace_id":null,"user_id":null,"v":1}`
	if string(p2) != want2 {
		t.Fatalf("payload:\n got %s\nwant %s", p2, want2)
	}
}

func TestAuditHashSensitivity(t *testing.T) {
	base, _ := AuditHash("platform", 3, GenesisHash, sampleEntry())
	mut := []func(e *AuditEntry){
		func(e *AuditEntry) { e.Outcome = "error" },
		func(e *AuditEntry) { e.At = e.At.Add(time.Microsecond) },
		func(e *AuditEntry) { e.Args = json.RawMessage(`{"name":"乙","n":1}`) },
		func(e *AuditEntry) { e.RecordIDs = nil },
		func(e *AuditEntry) { e.FieldReads = append(e.FieldReads, "x") },
		func(e *AuditEntry) { e.UserID = nil },
	}
	for i, m := range mut {
		e := sampleEntry()
		m(&e)
		h, err := AuditHash("platform", 3, GenesisHash, e)
		if err != nil {
			t.Fatal(err)
		}
		if h == base {
			t.Errorf("变更 %d 未改变哈希", i)
		}
	}
	for _, alt := range []struct {
		chain string
		seq   int64
		prev  string
	}{{"app:crm", 3, GenesisHash}, {"platform", 4, GenesisHash}, {"platform", 3, strings.Repeat("1", 64)}} {
		h, _ := AuditHash(alt.chain, alt.seq, alt.prev, sampleEntry())
		if h == base {
			t.Errorf("%+v 未改变哈希", alt)
		}
	}
	// 亚微秒部分与时区不影响（PG timestamptz 精度为微秒）。
	e := sampleEntry()
	e.At = e.At.Truncate(time.Microsecond).UTC()
	if h, _ := AuditHash("platform", 3, GenesisHash, e); h != base {
		t.Error("同一微秒时刻的哈希应相同")
	}
	// args 的键顺序与空白不影响。
	e = sampleEntry()
	e.Args = json.RawMessage(`{"n":1,"name":"甲"}`)
	if h, _ := AuditHash("platform", 3, GenesisHash, e); h != base {
		t.Error("args 规范化后相同时哈希应相同")
	}
	e.Args = json.RawMessage(`{`)
	if _, err := AuditHash("platform", 3, GenesisHash, e); err == nil {
		t.Error("非法 args 应报错")
	}
}

func TestAuditChainNames(t *testing.T) {
	p := PlatformAuditChain()
	if p.Name != "platform" || p.Table != "platform.audit" || p.Head != "platform.audit_chain" || p.RWRole != RolePlatformRW || p.App {
		t.Fatalf("%+v", p)
	}
	a, err := AppAuditChain("crm")
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "app:crm" || a.Table != `"app_crm_sys".audit` || a.Head != `"app_crm_sys".audit_chain` || a.RWRole != "zeokeel_app_crm_rw" || !a.App {
		t.Fatalf("%+v", a)
	}
	if _, err := AppAuditChain("Bad-Key"); err == nil {
		t.Fatal("非法 key 应报错")
	}
}

func TestAuditChainDDL(t *testing.T) {
	a, _ := AppAuditChain("crm")
	ddl := strings.Join(a.DDL(), ";\n")
	for _, s := range []string{
		`ALTER TABLE "app_crm_sys".audit ADD COLUMN IF NOT EXISTS chain_seq bigint, ADD COLUMN IF NOT EXISTS prev_hash text, ADD COLUMN IF NOT EXISTS hash text`,
		`CREATE INDEX IF NOT EXISTS ix_audit_chain_seq ON "app_crm_sys".audit (chain_seq)`,
		`CREATE TABLE IF NOT EXISTS "app_crm_sys".audit_chain`,
		`GRANT SELECT, INSERT, UPDATE ON "app_crm_sys".audit_chain TO "zeokeel_app_crm_rw"`,
	} {
		if !strings.Contains(ddl, s) {
			t.Errorf("DDL 缺少 %s\n%s", s, ddl)
		}
	}
}

// TestPlatformAuditChainMigration：平台库迁移 0004 与 PlatformAuditChain().DDL() 一致（第 15.4 节：只增不改）。
func TestPlatformAuditChainMigration(t *testing.T) {
	ms, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var sql string
	for _, m := range ms {
		if m.Name == "audit_hash_chain" {
			sql = m.SQL
		}
	}
	if sql == "" {
		t.Fatal("缺少平台库迁移 audit_hash_chain")
	}
	for _, s := range PlatformAuditChain().DDL() {
		if !strings.Contains(sql, s+";") {
			t.Errorf("迁移缺少语句 %s", s)
		}
	}
}

func TestChainCheckStatus(t *testing.T) {
	cases := []struct {
		r    ChainReport
		want Status
	}{
		{ChainReport{}, StatusInfo},
		{ChainReport{Enabled: true, Checked: 3, HeadSeq: 3}, StatusOK},
		{ChainReport{Enabled: true, Unchained: 2}, StatusWarning},
		{ChainReport{Enabled: true, Unchained: 2, Problems: []ChainProblem{{Kind: ProblemHash, Seq: 1}}}, StatusError},
	}
	for i, c := range cases {
		if got := chainCheck(&c.r); got.Status != c.want {
			t.Errorf("%d: %+v", i, got)
		}
	}
	r := &ChainReport{}
	for i := 0; i < maxProblems+5; i++ {
		r.add(ChainProblem{Kind: ProblemSeq, Seq: int64(i)})
	}
	if len(r.Problems) != maxProblems || !r.Truncated {
		t.Fatalf("问题数上限: %d %v", len(r.Problems), r.Truncated)
	}
}
