package data

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// memFiles 是内存中的 FileStore。
type memFiles struct {
	mu    sync.Mutex
	files map[uuid.UUID]memFile
}

type memFile struct {
	name, mime string
	owner      uuid.UUID
	data       []byte
}

func (m *memFiles) put(owner uuid.UUID, name string, data []byte) uuid.UUID {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = map[uuid.UUID]memFile{}
	}
	id := uuid.New()
	m.files[id] = memFile{name: name, owner: owner, data: data}
	return id
}

func (m *memFiles) Open(_ context.Context, _ string, id, user uuid.UUID) (io.ReadCloser, *FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.files[id]
	if !ok || f.owner != user {
		return nil, nil, contract.Errorf(contract.CodeNotFound, "文件不存在")
	}
	return io.NopCloser(bytes.NewReader(f.data)), &FileInfo{Name: f.name, MIME: f.mime, Size: int64(len(f.data))}, nil
}

func (m *memFiles) SaveExport(_ context.Context, _ string, user uuid.UUID, name, mime string, r io.Reader) (uuid.UUID, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return uuid.Nil, err
	}
	id := m.put(user, name, b)
	m.mu.Lock()
	f := m.files[id]
	f.mime = mime
	m.files[id] = f
	m.mu.Unlock()
	return id, nil
}

// platformRows 以 zeokeel_platform_rw 读取平台表。
func (e *testEnv) platformRows(t *testing.T, sqlText string, args ...any) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// runJob 读取 handler 入队的任务并执行（模拟 worker）。
func (e *testEnv) runJob(t *testing.T, jobID string, progress func(done, total int64) bool) (map[string]any, error) {
	t.Helper()
	jobs := e.platformRows(t, `SELECT to_jsonb(j) FROM platform.job j WHERE id = $1`, jobID)
	if len(jobs) != 1 {
		t.Fatalf("任务 %s 未入队", jobID)
	}
	j := jobs[0]
	if j["app_key"] != e.key || j["status"] != "queued" {
		t.Fatalf("%v", j)
	}
	payload, _ := json.Marshal(j["payload"])
	job := Job{ID: uuid.MustParse(jobID), Kind: j["kind"].(string), Payload: payload,
		Progress: func(_ context.Context, done, total int64) (bool, error) {
			if progress == nil {
				return true, nil
			}
			return progress(done, total), nil
		}}
	raw, err := e.svc.RunJob(context.Background(), e.app, job)
	var m map[string]any
	if raw != nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m, err
}

func TestBulkJobs(t *testing.T) {
	e := newTestEnv(t)
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, e.seed(t, "deal", salesA, rec{"name": fmt.Sprintf("b%d", i), "stage": "lead"}).String())
	}
	other := e.seed(t, "deal", salesB, rec{"name": "他人", "stage": "lead"}).String()
	all := append(append([]string{}, ids...), other, uuid.NewString())
	idsJSON, _ := json.Marshal(all)
	res := e.mustInvoke(t, salesA, "deal", "bulk_update", `{"ids":`+string(idsJSON)+`,"values":{"reason":"批量"},"idempotency_key":"bu1"}`)
	jobID := res["jobId"].(string)
	if res["matched"] != 7.0 {
		t.Fatalf("%v", res)
	}
	job := e.platformRows(t, `SELECT to_jsonb(j) FROM platform.job j WHERE id = $1`, jobID)[0]
	if job["kind"] != KindBulkUpdate || job["created_by"] != salesA.String() || job["queue"] != "default" {
		t.Fatalf("%v", job)
	}
	var calls int
	out, err := e.runJob(t, jobID, func(done, total int64) bool { calls++; return true })
	if err != nil {
		t.Fatal(err)
	}
	if out["succeeded"] != 5.0 || len(out["failed"].([]any)) != 2 || calls == 0 {
		t.Fatalf("%v", out)
	}
	f := out["failed"].([]any)[0].(map[string]any)
	if f["code"] != string(contract.CodeNotFound) {
		t.Fatalf("%v", f)
	}
	for _, id := range ids {
		if r := e.row(t, "deal", id); r["reason"] != "批量" || r["row_version"] != 2.0 {
			t.Fatalf("%v", r)
		}
	}
	// 任务重复执行：每条记录的幂等键保证不重复写入
	if out, err = e.runJob(t, jobID, nil); err != nil || out["succeeded"] != 5.0 {
		t.Fatalf("%v %v", out, err)
	}
	if r := e.row(t, "deal", ids[0]); r["row_version"] != 2.0 {
		t.Fatalf("重放: %v", r)
	}
	// 不可写字段：提交时拒绝
	e.svc.d.Decider = fakeDecider{writeDeny: []string{"reason"}}
	if _, err := e.invoke(t, salesA, "deal", "bulk_update", `{"ids":`+string(idsJSON)+`,"values":{"reason":"x"}}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
	e.svc.d.Decider = fakeDecider{}
	// filter 与上限
	e.svc.d.BulkMax = 3
	if _, err := e.invoke(t, salesA, "deal", "bulk_delete", `{"filter":{"field":"stage","op":"eq","value":"lead"}}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("上限: %v", err)
	}
	e.svc.d.BulkMax = 0
	if _, err := e.invoke(t, salesA, "deal", "bulk_delete", `{}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("ids 或 filter 必须给出: %v", err)
	}
	// bulk_transition：分批（每批 2 条）、取消
	e.svc.batch = 2
	res = e.mustInvoke(t, salesA, "deal", "bulk_transition", `{"filter":{"field":"stage","op":"eq","value":"lead"},"transition":"lose","input":{"lost_reason":"批量输单"}}`)
	if res["matched"] != 5.0 {
		t.Fatalf("filter 按当前用户的读权限计数: %v", res)
	}
	out, err = e.runJob(t, res["jobId"].(string), func(done, total int64) bool { return done < 2 })
	if !errorsIsCancelled(err) || out["succeeded"] != 2.0 {
		t.Fatalf("取消: %v %v", out, err)
	}
	// 重新执行：filter 重新求值，只剩 3 条
	out, err = e.runJob(t, res["jobId"].(string), nil)
	if err != nil || out["succeeded"] != 3.0 {
		t.Fatalf("%v %v", out, err)
	}
	if r := e.row(t, "deal", ids[4]); r["stage"] != "lost" {
		t.Fatalf("%v", r)
	}
	if ev := e.sysRows(t, `SELECT event->'data'->'input' FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.record.transitioned'`); len(ev) != 5 {
		t.Fatalf("%v", ev)
	}
	res = e.mustInvoke(t, salesA, "deal", "bulk_delete", `{"filter":{"field":"stage","op":"eq","value":"lost"}}`)
	if out, err = e.runJob(t, res["jobId"].(string), nil); err != nil || out["succeeded"] != 5.0 {
		t.Fatalf("%v %v", out, err)
	}
	if r := e.row(t, "deal", ids[0]); r["deleted_at"] == nil {
		t.Fatalf("%v", r)
	}
	// 没有授予该动作的条目：提交时拒绝
	e.svc.d.Decider = fakeDecider{noExtra: map[string]bool{"lose": true}}
	if _, err := e.invoke(t, salesA, "deal", "bulk_transition", `{"ids":`+string(idsJSON)+`,"transition":"lose"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
}

func readCSV(t *testing.T, b []byte) [][]string {
	t.Helper()
	b = bytes.TrimPrefix(b, []byte("\uFEFF"))
	rows, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestExportImportRoundTrip(t *testing.T) {
	e := newTestEnv(t)
	// 导出额度按用户、天累计在 platform.quota_usage：清掉 salesA 当天的用量，共享部署中可重复运行（-count>1）
	if err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.quota_usage WHERE user_id = $1 AND kind = 'export_rows'`, salesA)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fs := &memFiles{}
	e.svc.d.Files = fs
	c1 := e.seed(t, "customer", salesA, rec{"name": "c1"})
	for i := 0; i < 3; i++ {
		id := e.seed(t, "deal", salesA, rec{"name": fmt.Sprintf("导出%d", i), "stage": "lead", "amount": fmt.Sprintf("%d.50", i), "reason": "含,逗号\"引号"})
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`.m2m_deal_contacts VALUES ($1, $2)`, id, c1)
			return err
		})
	}
	e.seed(t, "deal", salesB, rec{"name": "他人", "stage": "lead"})
	fields := `["name","amount","reason","contacts"]`
	for _, format := range []string{"csv", "xlsx"} {
		res := e.mustInvoke(t, salesA, "deal", "export", `{"fields":`+fields+`,"sort":[{"field":"name"}],"format":"`+format+`"}`)
		if res["matched"] != 3.0 {
			t.Fatalf("%v", res)
		}
		out, err := e.runJob(t, res["jobId"].(string), nil)
		if err != nil || out["rows"] != 3.0 {
			t.Fatalf("%v %v", out, err)
		}
		f := fs.files[uuid.MustParse(out["fileId"].(string))]
		if f.owner != salesA {
			t.Fatal("导出文件属于提交人")
		}
		var rows [][]string
		if format == "csv" {
			rows = readCSV(t, f.data)
		} else {
			x, err := excelize.OpenReader(bytes.NewReader(f.data))
			if err != nil {
				t.Fatal(err)
			}
			if rows, err = x.GetRows(x.GetSheetName(0)); err != nil {
				t.Fatal(err)
			}
		}
		if len(rows) != 4 || strings.Join(rows[0], "|") != "名称|金额|理由|相关客户" || rows[1][0] != "导出0" || rows[2][1] != "1.50" ||
			rows[1][2] != "含,逗号\"引号" || rows[1][3] != "c1" {
			t.Fatalf("%s: %q", format, rows)
		}
		// 导入：先预检（不写入），再执行
		in := fs.put(salesA, "deals."+format, f.data)
		res = e.mustInvoke(t, salesA, "deal", "import", `{"file_id":"`+in.String()+`"}`)
		out, err = e.runJob(t, res["jobId"].(string), nil)
		if err != nil || out["mode"] != "precheck" || out["succeeded"] != 3.0 || len(out["failed"].([]any)) != 0 {
			t.Fatalf("precheck: %v %v", out, err)
		}
		if n := len(e.sysRows(t, `SELECT to_jsonb(d) FROM app_`+e.key+`.deal d`)); n != 4 {
			t.Fatalf("预检不写入: %d", n)
		}
		res = e.mustInvoke(t, salesA, "deal", "import", `{"file_id":"`+in.String()+`","mode":"execute","upsert_key":"name"}`)
		out, err = e.runJob(t, res["jobId"].(string), nil)
		if err != nil || out["updated"] != 3.0 || out["created"] != 0.0 {
			t.Fatalf("upsert: %v %v", out, err)
		}
	}
	// 新建 + 失败隔离：第 3 行金额非法
	bad := fs.put(salesA, "new.csv", []byte("\uFEFF名称,amount,why\n新1,1.00,导入\n新2,abc,x\n新3,,\n"))
	res := e.mustInvoke(t, salesA, "deal", "import", `{"file_id":"`+bad.String()+`","mode":"execute","trigger_automation":false}`)
	out, err := e.runJob(t, res["jobId"].(string), nil)
	if err != nil || out["created"] != 2.0 || len(out["failed"].([]any)) != 1 || out["failed"].([]any)[0].(map[string]any)["row"] != 3.0 {
		t.Fatalf("%v %v", out, err)
	}
	got := e.sysRows(t, `SELECT to_jsonb(d) FROM app_`+e.key+`.deal d WHERE name = '新1'`)
	if len(got) != 1 || got[0]["reason"] != "导入" || got[0]["amount"] != 1.0 {
		t.Fatalf("别名映射与类型转换: %v", got)
	}
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.record.created' AND event->'data'->'record'->>'name' = '新1'`)
	if len(ev) != 1 || ev[0]["zeokeelnoautomation"] != true {
		t.Fatalf("不触发自动化: %v", ev)
	}
	// 导出额度：预扣后按实际行数退回
	q := e.platformRows(t, `SELECT to_jsonb(q) FROM platform.quota_usage q WHERE user_id = $1 AND kind = 'export_rows'`, salesA)
	if len(q) != 1 || q[0]["used"] != 6.0 {
		t.Fatalf("额度: %v", q)
	}
	e.svc.d.ExportRowsPerDay = 7
	// 超额：rate_limited（429），retryAfterMs 为距应用时区次日 0 点的毫秒数（第 8.12、10.5.1 节）
	if _, err := e.invoke(t, salesA, "deal", "export", `{}`); codeOf(err) != contract.CodeRateLimited ||
		contract.AsError(err).RetryAfterMs <= 0 || contract.AsError(err).RetryAfterMs > 24*3600*1000 {
		t.Fatalf("超额: %v", err)
	}
	// 按角色覆盖（quota.export_rows_per_day.roles）：sales 在本应用的覆盖值高于全局值时可以导出；其他应用的覆盖不生效
	e.svc.SetExportRoleQuotas(map[string]map[string]int{"other": {"sales": 100000}})
	if _, err := e.invoke(t, salesA, "deal", "export", `{}`); codeOf(err) != contract.CodeRateLimited {
		t.Fatalf("其他应用的覆盖: %v", err)
	}
	e.svc.SetExportRoleQuotas(map[string]map[string]int{e.key: {"sales": 100000}})
	if _, err := e.invoke(t, salesA, "deal", "export", `{}`); err != nil {
		t.Fatalf("按角色覆盖: %v", err)
	}
	e.svc.SetExportRoleQuotas(nil)
	// 没有 export 权限
	e.svc.d.ExportRowsPerDay = 0
	e.svc.d.Decider = fakeDecider{noExtra: map[string]bool{"export": true}}
	if _, err := e.invoke(t, salesA, "deal", "export", `{}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
	_ = sort.Strings
}
