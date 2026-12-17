package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/run"
)

func (e *testEnv) row(t *testing.T, table string, id any) map[string]any {
	t.Helper()
	var b []byte
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT to_jsonb(t) FROM `+pgx.Identifier{"app_" + e.key, table}.Sanitize()+` t WHERE id = $1`, id).Scan(&b)
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	})
	if b == nil {
		return nil
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func (e *testEnv) sysRows(t *testing.T, sqlText string, args ...any) []map[string]any {
	t.Helper()
	var out []map[string]any
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, strings.ReplaceAll(sqlText, "SYS.", "app_"+e.key+"_sys."), args...)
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
	return out
}

func TestCreatePipeline(t *testing.T) {
	e := newTestEnv(t)
	res := e.mustInvoke(t, salesA, "opportunity", "create", `{"name":"新商机","total":"12.50","idempotency_key":"k1"}`)
	id := res["id"].(string)
	if res["row_version"] != float64(1) {
		t.Fatalf("%v", res)
	}
	r := e.row(t, "opportunity", id)
	year := time.Now().In(e.app.Location()).Format("2006")
	if r["owner_id"] != salesA.String() || r["created_by"] != salesA.String() || r["updated_by"] != salesA.String() ||
		r["stage"] != "quoting" || r["code"] != "OPP-"+year+"-0001" || r["double"] != 25.0 || r["total"] != 12.5 {
		t.Fatalf("%v", r)
	}
	h := e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1`, id)
	if len(h) != 1 || h[0]["action"] != "create" || h[0]["actor_id"] != salesA.String() || h[0]["object_id"] != e.app.Object("opportunity").ID {
		t.Fatalf("history %v", h)
	}
	ch := h[0]["changes"].(map[string]any)
	if fmt.Sprint(ch["fld_01JF8Z6X3T8ZK4MNT9Q2W7E001"]) != "[<nil> 新商机]" || ch["sys:owner_id"] == nil {
		t.Fatalf("changes %v", ch)
	}
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox`)
	if len(ev) != 1 || ev[0]["type"] != "com.example.paas.record.created" || ev[0]["subject"] != e.key+"/opportunity" ||
		ev[0]["source"] != "zeokeel://dep_test/"+e.key || ev[0]["specversion"] != "1.0" {
		t.Fatalf("event %v", ev)
	}
	data := ev[0]["data"].(map[string]any)
	if data["record"].(map[string]any)["id"] != id || data["record"].(map[string]any)["total"] != "12.50" || data["actor"] == nil {
		t.Fatalf("event data %v", data)
	}
	au := e.sysRows(t, `SELECT to_jsonb(a) FROM SYS.audit a`)
	if len(au) != 1 || au[0]["outcome"] != "ok" || au[0]["capability_id"] != e.key+".opportunity.create" ||
		fmt.Sprint(au[0]["record_ids"]) != "["+id+"]" || au[0]["object_id"] != e.app.Object("opportunity").ID ||
		au[0]["chain_seq"] == nil || au[0]["hash"] == nil { // 接入应用审计哈希链（第 10.8.1 节）
		t.Fatalf("audit %v", au)
	}
	idem := e.sysRows(t, `SELECT to_jsonb(i) FROM SYS.idempotency i`)
	if len(idem) != 1 || idem[0]["status"] != "done" || idem[0]["result"].(map[string]any)["id"] != id {
		t.Fatalf("idempotency %v", idem)
	}
	res2 := e.mustInvoke(t, salesA, "opportunity", "create", `{"name":"第二个"}`)
	if r := e.row(t, "opportunity", res2["id"]); r["code"] != "OPP-"+year+"-0002" || r["double"] != 0.0 {
		t.Fatalf("%v", r)
	}
}

func TestCreateRejections(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.invoke(t, salesA, "opportunity", "create", `{"name":"x","total":"-1"}`)
	ce := contract.AsError(err)
	if ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "total" || ce.FieldErrors[0].Message != "金额不能为负" {
		t.Fatalf("%+v", ce)
	}
	_, err = e.invoke(t, salesA, "opportunity", "create", `{"name":""}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Reason != "FieldValueRequired" {
		t.Fatalf("%+v", ce)
	}
	_, err = e.invoke(t, salesA, "opportunity", "create", `{"name":"x","secret":"s"}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeForbidden || !strings.Contains(ce.Message, "secret") {
		t.Fatalf("%+v", ce)
	}
	_, err = e.invoke(t, salesA, "customer", "update", `{"id":"`+uuid.NewString()+`","row_version":1,"name":"x"}`)
	if codeOf(err) != contract.CodeNotFound {
		t.Fatal(err)
	}
	if n := len(e.sysRows(t, `SELECT to_jsonb(o) FROM app_`+e.key+`.opportunity o`)); n != 0 {
		t.Fatalf("失败的写入不应留下记录: %d", n)
	}
	if n := len(e.sysRows(t, `SELECT to_jsonb(o) FROM SYS.outbox o`)); n != 0 {
		t.Fatal("失败的写入不应留下事件")
	}
}

func TestUpdatePipeline(t *testing.T) {
	e := newTestEnv(t)
	id := e.seed(t, "opportunity", salesA, rec{"name": "旧名", "total": "1.00"})
	res := e.mustInvoke(t, salesA, "opportunity", "update", `{"id":"`+id.String()+`","row_version":1,"name":"新名","total":"3.30"}`)
	if res["row_version"] != float64(2) {
		t.Fatalf("%v", res)
	}
	r := e.row(t, "opportunity", id)
	if r["name"] != "新名" || r["double"] != 6.6 || r["row_version"] != float64(2) {
		t.Fatalf("%v", r)
	}
	h := e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1`, id)
	ch := h[0]["changes"].(map[string]any)
	if h[0]["action"] != "update" || fmt.Sprint(ch["fld_01JF8Z6X3T8ZK4MNT9Q2W7E001"]) != "[旧名 新名]" || fmt.Sprint(ch["fld_01JF8Z6X3T8ZK4MNT9Q2W7E003"]) != "[1.00 3.30]" {
		t.Fatalf("%v", h)
	}
	if _, ok := ch["fld_01JF8Z6X3T8ZK4MNT9Q2W7E005"]; ok {
		t.Fatal("未变化的字段不记入历史")
	}
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox`)
	data := ev[0]["data"].(map[string]any)
	if ev[0]["type"] != "com.example.paas.record.updated" || fmt.Sprint(data["changes"].(map[string]any)["name"]) != "[旧名 新名]" {
		t.Fatalf("%v", ev)
	}
	_, err := e.invoke(t, salesA, "opportunity", "update", `{"id":"`+id.String()+`","row_version":1,"name":"x"}`)
	if codeOf(err) != contract.CodeConflict {
		t.Fatalf("row_version 不符: %v", err)
	}
	other := e.seed(t, "opportunity", salesB, rec{"name": "B"})
	_, err = e.invoke(t, salesA, "opportunity", "update", `{"id":"`+other.String()+`","row_version":1,"name":"x"}`)
	if codeOf(err) != contract.CodeNotFound {
		t.Fatalf("不可读: %v", err)
	}
	// 可读（read 共享）但无权修改：403；row_version 错也是 403（第 3 步先于第 4 步）
	share := func(level string) {
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`_sys.record_share VALUES ($1, $2, 'user', $3, $4, $5, NULL, now())
				ON CONFLICT (object_id, record_id, subject_type, subject_id) DO UPDATE SET level = EXCLUDED.level`,
				e.app.Object("opportunity").ID, other, salesA, level, salesB)
			return err
		})
	}
	share("read")
	_, err = e.invoke(t, salesA, "opportunity", "update", `{"id":"`+other.String()+`","row_version":9,"name":"x"}`)
	if codeOf(err) != contract.CodeForbidden {
		t.Fatalf("可读不可写: %v", err)
	}
	share("edit")
	e.mustInvoke(t, salesA, "opportunity", "update", `{"id":"`+other.String()+`","row_version":1,"name":"共享修改"}`)
	if r := e.row(t, "opportunity", other); r["name"] != "共享修改" || r["owner_id"] != salesB.String() {
		t.Fatalf("%v", r)
	}
	_, err = e.invoke(t, salesA, "opportunity", "update", `{"id":"`+other.String()+`","row_version":2,"secret":"x"}`)
	if codeOf(err) != contract.CodeForbidden {
		t.Fatalf("共享不能写 deny 字段: %v", err)
	}
	// readOnly 字段
	e.svc.d.Decider = fakeDecider{readOnly: []string{"score"}}
	_, err = e.invoke(t, salesA, "opportunity", "update", `{"id":"`+id.String()+`","row_version":2,"score":1}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeForbidden || !strings.Contains(ce.Message, "score") {
		t.Fatalf("readOnly: %v", err)
	}
}

func TestAssignDeleteRestore(t *testing.T) {
	e := newTestEnv(t)
	id := e.seed(t, "opportunity", salesA, rec{"name": "转移"})
	res := e.mustInvoke(t, salesA, "opportunity", "assign", `{"id":"`+id.String()+`","row_version":1,"owner_id":"`+salesB.String()+`"}`)
	if res["row_version"] != float64(2) {
		t.Fatal(res)
	}
	if _, err := e.invoke(t, salesA, "opportunity", "get", `{"id":"`+id.String()+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("转移后 salesA 不可读: %v", err)
	}
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox ORDER BY id`)
	if ev[0]["type"] != "com.example.paas.record.updated" || ev[0]["data"].(map[string]any)["changes"].(map[string]any)["owner_id"] == nil {
		t.Fatalf("%v", ev)
	}
	if h := e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h`); h[0]["action"] != "assign" {
		t.Fatal(h)
	}
	e.mustInvoke(t, salesB, "opportunity", "delete", `{"id":"`+id.String()+`","row_version":2}`)
	r := e.row(t, "opportunity", id)
	if r["deleted_at"] == nil || r["deleted_by"] != salesB.String() || r["row_version"] != float64(3) {
		t.Fatal(r)
	}
	if got := items(e.mustInvoke(t, salesB, "opportunity", "query", `{}`)); len(got) != 0 {
		t.Fatal(got)
	}
	if _, err := e.invoke(t, salesB, "opportunity", "delete", `{"id":"`+id.String()+`","row_version":3}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("重复删除: %v", err)
	}
	e.mustInvoke(t, salesB, "opportunity", "restore", `{"id":"`+id.String()+`"}`)
	if r := e.row(t, "opportunity", id); r["deleted_at"] != nil || r["row_version"] != float64(4) {
		t.Fatal(r)
	}
	types := []string{}
	for _, ev := range e.sysRows(t, `SELECT event FROM SYS.outbox ORDER BY id`) {
		types = append(types, ev["type"].(string))
	}
	if strings.Join(types, ",") != "com.example.paas.record.updated,com.example.paas.record.deleted,com.example.paas.record.restored" {
		t.Fatal(types)
	}
	if _, err := e.invoke(t, salesB, "opportunity", "restore", `{"id":"`+id.String()+`"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("未删除的记录不能恢复: %v", err)
	}
}

func TestDeleteSemantics(t *testing.T) {
	e := newTestEnv(t)
	ref := e.app.Object("opportunity").Field("customer").Ref
	cust := e.seed(t, "customer", adminUser, rec{"name": "C"})
	opp := e.seed(t, "opportunity", salesA, rec{"name": "O", "customer": cust})
	_, err := e.invoke(t, adminUser, "customer", "delete", `{"id":"`+cust.String()+`","row_version":1}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeRuleViolated || !strings.Contains(ce.Message, "opportunity") {
		t.Fatalf("restrict: %v", err)
	}
	ref.OnDelete = "setNull"
	e.mustInvoke(t, adminUser, "customer", "delete", `{"id":"`+cust.String()+`","row_version":1}`)
	r := e.row(t, "opportunity", opp)
	if r["customer"] != nil || r["row_version"] != float64(2) || r["updated_by"] != contract.SystemUserID.String() {
		t.Fatalf("setNull: %v", r)
	}
	// 父记录已删除时不能恢复子记录引用的父…… 先恢复 customer，再测 cascade
	e.mustInvoke(t, adminUser, "customer", "restore", `{"id":"`+cust.String()+`"}`)
	ref.OnDelete = "cascade"
	opp2 := e.seed(t, "opportunity", salesA, rec{"name": "O2", "customer": cust})
	res := e.mustInvoke(t, adminUser, "customer", "delete", `{"id":"`+cust.String()+`","row_version":3}`)
	if r := e.row(t, "opportunity", opp2); r["deleted_at"] == nil {
		t.Fatalf("cascade: %v", r)
	}
	if c, _ := res["cascaded"].([]any); len(c) != 1 {
		t.Fatalf("响应列出级联删除的记录: %v", res)
	}
	_, err = e.invoke(t, salesA, "opportunity", "restore", `{"id":"`+opp2.String()+`"}`)
	if codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("父记录已删除时拒绝恢复: %v", err)
	}
}

type fakeApprovals struct{ locked bool }

func (f fakeApprovals) Locked(context.Context, pgx.Tx, *model.App, string, uuid.UUID) (bool, error) {
	return f.locked, nil
}

func (fakeApprovals) StartTransition(context.Context, pgx.Tx, *TransitionApproval) (uuid.UUID, error) {
	return uuid.New(), nil
}

func TestApprovalLockAndSnapshotCheck(t *testing.T) {
	e := newTestEnv(t)
	id := e.seed(t, "opportunity", salesA, rec{"name": "x"})
	e.svc.d.Approvals = fakeApprovals{locked: true}
	_, err := e.invoke(t, salesA, "opportunity", "update", `{"id":"`+id.String()+`","row_version":1,"name":"y"}`)
	if codeOf(err) != contract.CodeRecordLocked {
		t.Fatalf("审批锁: %v", err)
	}
	e.svc.d.Approvals = fakeApprovals{}
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`_sys.current_state SET snapshot_no = 2`)
		return err
	})
	_, err = e.invoke(t, salesA, "opportunity", "update", `{"id":"`+id.String()+`","row_version":1,"name":"y"}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeUnavailable || !ce.Retryable {
		t.Fatalf("快照号不一致: %v", err)
	}
	var reloads atomic.Int32
	e.svc.d.Reload = func(_ context.Context, key string) (*model.App, error) {
		reloads.Add(1)
		a := testModel(key)
		a.SnapshotNo = 2
		return a, nil
	}
	e.mustInvoke(t, salesA, "opportunity", "update", `{"id":"`+id.String()+`","row_version":1,"name":"y"}`)
	if reloads.Load() != 1 {
		t.Fatal(reloads.Load())
	}
}

func TestIdempotencyAndConcurrency(t *testing.T) {
	e := newTestEnv(t)
	spec := e.spec(t, "create")
	call := func(args string) (*contract.Result, error) {
		return spec.Handler(context.Background(), normalizedCall(principal(salesA), spec.ID, []byte(args)))
	}
	r1, err := call(`{"name":"幂等","idempotency_key":"same"}`)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := call(`{"name":"幂等","idempotency_key":"same"}`)
	if err != nil || !r2.Replayed || r2.Text == "" {
		t.Fatalf("%+v %v", r2, err)
	}
	b1, _ := json.Marshal(r1.Value)
	b2, _ := json.Marshal(r2.Value)
	var m1, m2 map[string]any
	_ = json.Unmarshal(b1, &m1)
	_ = json.Unmarshal(b2, &m2)
	if m1["id"] != m2["id"] {
		t.Fatalf("%s %s", b1, b2)
	}
	if _, err := call(`{"name":"不同参数","idempotency_key":"same"}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("相同 key 不同参数: %v", err)
	}
	// 并发：同一幂等键只执行一次
	g, ctx := run.WithContext(context.Background())
	ids := make([]string, 8)
	for i := range ids {
		g.Go(fmt.Sprintf("idem-%d", i), func(context.Context) error {
			res, err := spec.Handler(ctx, normalizedCall(principal(salesA), spec.ID, []byte(`{"name":"并发","idempotency_key":"race"}`)))
			if err != nil {
				return err
			}
			b, _ := json.Marshal(res.Value)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			ids[i] = m["id"].(string)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("%v", ids)
		}
	}
	if n := len(e.sysRows(t, `SELECT to_jsonb(o) FROM app_`+e.key+`.opportunity o WHERE name = '并发'`)); n != 1 {
		t.Fatalf("并发幂等只应写入一条: %d", n)
	}
	// 并发更新同一 row_version：只有一个成功，其余 409
	id := e.seed(t, "opportunity", salesA, rec{"name": "抢"})
	upd := e.spec(t, "update")
	var ok, conflict atomic.Int32
	g, ctx = run.WithContext(context.Background())
	for i := 0; i < 6; i++ {
		g.Go(fmt.Sprintf("upd-%d", i), func(context.Context) error {
			_, err := upd.Handler(ctx, normalizedCall(principal(salesA), upd.ID, []byte(fmt.Sprintf(`{"id":"%s","row_version":1,"name":"v%d"}`, id, i))))
			switch codeOf(err) {
			case "":
				ok.Add(1)
			case contract.CodeConflict:
				conflict.Add(1)
			default:
				return err
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if ok.Load() != 1 || conflict.Load() != 5 {
		t.Fatalf("ok=%d conflict=%d", ok.Load(), conflict.Load())
	}
	// 并发新建：自动编号不重复、不跳号
	g, ctx = run.WithContext(context.Background())
	for i := 0; i < 10; i++ {
		g.Go(fmt.Sprintf("create-%d", i), func(context.Context) error {
			_, err := spec.Handler(ctx, normalizedCall(principal(salesA), spec.ID, []byte(fmt.Sprintf(`{"name":"批量%d"}`, i))))
			return err
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	codes := e.sysRows(t, `SELECT to_jsonb(code) FROM app_`+e.key+`.opportunity WHERE code IS NOT NULL ORDER BY code`)
	_ = codes
	var n, max int
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(DISTINCT code), max(right(code, 4)::int) FROM app_`+e.key+`.opportunity WHERE code IS NOT NULL`).Scan(&n, &max)
	})
	if n != max {
		t.Fatalf("编号数 %d，最大号 %d", n, max)
	}
}

func TestWriteContractExamples(t *testing.T) {
	e := newTestEnv(t)
	exID := uuid.MustParse(ExampleRecordID)
	reset := func(deleted bool) {
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM app_`+e.key+`.opportunity WHERE id = $1`, exID)
			return err
		})
		vals := rec{"id": exID, "name": "示例"}
		if deleted {
			vals["deleted_at"] = time.Now()
		}
		e.seed(t, "opportunity", adminUser, vals)
	}
	for _, v := range []string{"create", "update", "assign", "delete", "restore"} {
		reset(v == "restore")
		checkExamples(context.Background(), t, e.spec(t, v), principal(adminUser))
	}
}

// 第 6.20.3 节：以角色视角（ZeoKeel-Act-As）调用时审计 args 记录 actAs。
func TestWriteAuditActAs(t *testing.T) {
	e := newTestEnv(t)
	s := e.specOf(t, "opportunity", "create")
	c := normalizedCall(principal(salesA), s.ID, []byte(`{"name":"视角"}`))
	c.Principal.ActAs = "sales"
	if _, err := s.Handler(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	au := e.sysRows(t, `SELECT to_jsonb(a) FROM SYS.audit a`)
	if len(au) != 1 || au[0]["args"].(map[string]any)["actAs"] != "sales" {
		t.Fatalf("audit %v", au)
	}
}

// 第 10 步：规则访问值为空（NULL）的字段时跳过；空的必填字段只报"必填"（第 5.5.5 节）。
func TestValidationSkipsNullFieldAccess(t *testing.T) {
	e := newTestEnv(t)
	deal := e.app.Object("deal")
	deal.Validations = []model.Validation{
		{Rule: "self.amount >= 0.0", Message: "金额不能为负", FieldPath: ".amount"},
		{Rule: "size(self.name) >= 2", Message: "名称至少 2 个字", FieldPath: ".name"},
		{Rule: "self.amount >= oldSelf.amount", Message: "金额不能调低", FieldPath: ".amount"},
	}
	// 非必填的 amount 为空：不报规则错误
	res := e.mustInvoke(t, salesA, "deal", "create", `{"name":"甲乙"}`)
	// 必填的 amount 为空：只报必填，不叠加"金额不能为负"
	deal.Required = []string{"name", "amount"}
	_, err := e.invoke(t, salesA, "deal", "create", `{"name":"甲乙"}`)
	if got := fieldErrs(err); got != "amount:FieldValueRequired:字段 amount 必填" {
		t.Fatalf("%v", got)
	}
	deal.Required = []string{"name"}
	// 服务端不把 "" 归一化为 NULL：空串仍出现在 self 中，规则照常执行（必填把 "" 视为未填）
	_, err = e.invoke(t, salesA, "deal", "create", `{"name":""}`)
	if got := fieldErrs(err); got != "name:FieldValueRequired:字段 name 必填;name:FieldValueInvalid:名称至少 2 个字" {
		t.Fatalf("%v", got)
	}
	// 有值时规则照常执行
	_, err = e.invoke(t, salesA, "deal", "create", `{"name":"甲乙","amount":"-1"}`)
	if ce := contract.AsError(err); ce == nil || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Message != "金额不能为负" {
		t.Fatalf("%v", err)
	}
	// 更新：旧记录 amount 为 NULL，状态转换规则访问 oldSelf.amount 时跳过
	id := res["id"].(string)
	res = e.mustInvoke(t, salesA, "deal", "update", `{"id":"`+id+`","row_version":1,"amount":"5"}`)
	_, err = e.invoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":%v,"amount":"3"}`, id, res["row_version"]))
	if ce := contract.AsError(err); ce == nil || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Message != "金额不能调低" {
		t.Fatalf("%v", err)
	}
}

func fieldErrs(err error) string {
	ce := contract.AsError(err)
	if ce == nil || ce.Code != contract.CodeValidationFailed {
		return fmt.Sprint(err)
	}
	var out []string
	for _, fe := range ce.FieldErrors {
		out = append(out, fe.Field+":"+fe.Reason+":"+fe.Message)
	}
	return strings.Join(out, ";")
}
