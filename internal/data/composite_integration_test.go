package data

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 组成写（主从单据）、跨对象取值、约束的集成测试（ADR-060～064）。
//
// 模型：po（采购单，父）—组成关系 lines→ po_line（明细，FK po，onDelete cascade）；po_line.product → product。
// 授权（compDecider）：po 按负责人；明细的读 = EXISTS 父可读，写 = 父 update（与 authz 编译结果同形）。

var readOnlyUser = uuid.MustParse("01900000-0000-7000-8000-0000000000c1")

// compDecider 在 fakeDecider 之上实现组成明细的权限：readOnlyUser 对 po 只有读权限。
type compDecider struct{ fakeDecider }

func (d compDecider) Subject(ctx context.Context, app string, p *contract.Principal) (*model.Subject, error) {
	return d.fakeDecider.Subject(ctx, app, p)
}

func (d compDecider) Entries(ctx context.Context, app string, s *model.Subject, object, action, alias string) ([]model.Entry, error) {
	if s.Admin {
		return d.fakeDecider.Entries(ctx, app, s, object, action, alias)
	}
	ro := s.UserID == readOnlyUser.String()
	write := action != "read"
	if ro && write && (object == "po" || object == "po_line") {
		return nil, nil
	}
	if object == "po_line" {
		pa := alias + "_p"
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: `EXISTS (SELECT 1 FROM "app_` + strings.TrimSuffix(app, "@test") + `"."po" ` + pa + ` WHERE ` + pa + `."id" = ` + alias +
			`."po" AND ` + pa + `."deleted_at" IS NULL AND ` + pa + `."owner_id" = $1::uuid)`, Args: []any{s.UserID}}, Deny: []string{"secret"}}}, nil
	}
	if ro && object == "po" {
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}}}, nil
	}
	if object == "product" && !write { // 产品目录对所有人可读；名称为 "机密" 的产品除外（越权测试，ADR-523）
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: alias + `."name" IS DISTINCT FROM '机密'`}}}, nil
	}
	return d.fakeDecider.Entries(ctx, app, s, object, action, alias)
}

type lockedApprovals struct{ locked map[uuid.UUID]bool }

func (a lockedApprovals) Locked(_ context.Context, _ pgx.Tx, _ *model.App, _ string, id uuid.UUID) (bool, error) {
	return a.locked[id], nil
}

func (lockedApprovals) StartTransition(context.Context, pgx.Tx, *TransitionApproval) (uuid.UUID, error) {
	return uuid.Nil, fmt.Errorf("不支持")
}

func newCompositeEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	app, sys, rw := "app_"+e.key, "app_"+e.key+"_sys", "zeokeel_app_"+e.key+"_rw"
	u := sqlgen.SessionUserID
	e.owner(t,
		`CREATE TABLE `+app+`.product (`+sysColumns()+`, name text NOT NULL, status text, list_price numeric(18,2))`,
		`CREATE TABLE `+app+`.po (`+sysColumns()+`, title text NOT NULL, state text, limit_amount numeric(18,2), discount numeric(18,2),
		  total numeric(18,2) DEFAULT 0, line_count bigint DEFAULT 0, with_tax numeric(18,2))`,
		`CREATE TABLE `+app+`.po_line (`+sysColumns()+`, po uuid REFERENCES `+app+`.po (id) ON DELETE RESTRICT,
		  product uuid REFERENCES `+app+`.product (id) ON DELETE RESTRICT, qty numeric(18,2), price numeric(18,2), subtotal numeric(18,2), discount numeric(18,2), secret text)`,
		fmt.Sprintf(`ALTER TABLE %[1]s.product ENABLE ROW LEVEL SECURITY; ALTER TABLE %[1]s.product FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_product ON %[1]s.product AS PERMISSIVE FOR ALL TO %[2]s USING (true) WITH CHECK (true)`, app, rw),
		fmt.Sprintf(`ALTER TABLE %[1]s.po ENABLE ROW LEVEL SECURITY; ALTER TABLE %[1]s.po FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_po ON %[1]s.po AS PERMISSIVE FOR ALL TO %[2]s USING (
  'rol_admin' = ANY (coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[]) OR owner_id = %[3]s OR %[3]s = '`+readOnlyUser.String()+`'::uuid
  OR (updated_by = %[3]s AND updated_at = transaction_timestamp())) WITH CHECK (true)`, app, rw, u),
		// 明细表的 RLS：父记录对当前会话可见即可见（第 8.10 节）
		fmt.Sprintf(`ALTER TABLE %[1]s.po_line ENABLE ROW LEVEL SECURITY; ALTER TABLE %[1]s.po_line FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_po_line ON %[1]s.po_line AS PERMISSIVE FOR ALL TO %[2]s USING (
  EXISTS (SELECT 1 FROM %[1]s.po p WHERE p."id" = "po") OR (updated_by = %[3]s AND updated_at = transaction_timestamp())) WITH CHECK (true)`, app, rw, u),
	)
	rollup := func(name, body string) string {
		return `CREATE FUNCTION ` + sys + `.` + name + `(p uuid) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$ ` +
			body + ` $f$; REVOKE ALL ON FUNCTION ` + sys + `.` + name + `(uuid) FROM PUBLIC; GRANT EXECUTE ON FUNCTION ` + sys + `.` + name + `(uuid) TO ` + rw
	}
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{
			rollup("rollup_po_total", `UPDATE `+app+`.po SET total = (SELECT coalesce(sum(subtotal), 0) FROM `+app+`.po_line WHERE po = p AND deleted_at IS NULL) WHERE id = p;`),
			rollup("rollup_po_count", `UPDATE `+app+`.po SET line_count = (SELECT count(*) FROM `+app+`.po_line WHERE po = p AND deleted_at IS NULL) WHERE id = p;`),
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	})
	product := &model.Object{ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7P000", Name: "product", Title: "产品", TitleField: "name", Tier: contract.TierCore,
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P001", Name: "name", Title: "名称", Type: model.TypeText, NotNull: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P002", Name: "status", Title: "状态", Type: model.TypeText},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7P003", Name: "list_price", Title: "标价", Type: model.TypeMoney, Scale: 2},
		}, Required: []string{"name"}}
	po := &model.Object{ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7Q000", Name: "po", Title: "采购单", TitleField: "title", Tier: contract.TierCore, History: true,
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q001", Name: "title", Title: "标题", Type: model.TypeText, NotNull: true},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q002", Name: "state", Title: "状态", Type: model.TypeText, Default: "draft"},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q003", Name: "limit_amount", Title: "额度", Type: model.TypeMoney, Scale: 2},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q004", Name: "discount", Title: "默认折扣", Type: model.TypeDecimal, Scale: 2},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q005", Name: "total", Title: "合计", Type: model.TypeMoney, Scale: 2, ReadOnly: true,
				Rollup: &model.Rollup{Child: "po_line", ChildRef: "po", Aggregate: "sum", Field: "subtotal", Function: "rollup_po_total"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q006", Name: "line_count", Title: "行数", Type: model.TypeInteger, ReadOnly: true,
				Rollup: &model.Rollup{Child: "po_line", ChildRef: "po", Aggregate: "count", Function: "rollup_po_count"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7Q007", Name: "with_tax", Title: "含税", Type: model.TypeMoney, Scale: 2, ReadOnly: true, Formula: "self.total * 1.1"},
		}, Required: []string{"title"},
		Validations: []model.Validation{{Rule: "self.line_count >= 1", Message: "表头校验看到的应是最终行数"}},
		Constraints: []model.Validation{{Rule: "!has(self.limit_amount) || self.total <= self.limit_amount", Message: "超出采购额度", FieldPath: "within_limit", Reason: "Constraint"}},
	}
	line := &model.Object{ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7R000", Name: "po_line", Title: "采购明细", Tier: contract.TierCore, History: true,
		Fields: []*model.Field{
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R001", Name: "po", Title: "采购单", Type: model.TypeRef, Ref: &model.Ref{Object: "po", OnDelete: "cascade"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R002", Name: "product", Title: "产品", Type: model.TypeRef, Ref: &model.Ref{Object: "product"}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R003", Name: "qty", Title: "数量", Type: model.TypeDecimal, Scale: 2,
				Validations: []model.Validation{{Rule: "self > 0.0", Message: "数量必须大于 0"}}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R004", Name: "price", Title: "单价", Type: model.TypeMoney, Scale: 2,
				Lookup: &model.Lookup{Ref: "product", Field: "list_price", Editable: true}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R005", Name: "subtotal", Title: "小计", Type: model.TypeMoney, Scale: 2, ReadOnly: true, Formula: "self.qty * self.price"},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R006", Name: "discount", Title: "折扣", Type: model.TypeDecimal, Scale: 2,
				Lookup: &model.Lookup{Ref: model.LookupParent, Field: "discount", Editable: false}},
			{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7R007", Name: "secret", Title: "内部", Type: model.TypeText},
		},
		Validations: []model.Validation{{Rule: "!has(ref.product.status) || ref.product.status == 'active'", Message: "该产品已停售"}},
		RefDeps:     map[string][]string{"product": {"status"}},
	}
	rel := &model.Composition{Name: "lines", Title: "采购明细", Parent: po, ParentName: "po", Child: line, ChildName: "po_line", FK: "po", Min: 1, Max: 200,
		EditableWhen: "self.state == 'draft'"}
	po.Compositions = []*model.Composition{rel}
	line.Parent = rel
	for _, o := range []*model.Object{product, po, line} {
		o.CreateInput, o.UpdateInput = createSchema(o), updateSchema(o)
	}
	e.app.Objects = append(e.app.Objects, product, po, line)
	e.svc.d.Decider = compDecider{}
	return e
}

func (e *testEnv) countRows(t *testing.T, sqlText string, args ...any) int {
	t.Helper()
	var n int
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, strings.ReplaceAll(strings.ReplaceAll(sqlText, "SYS.", "app_"+e.key+"_sys."), "APP.", "app_"+e.key+"."), args...).Scan(&n)
	})
	return n
}

// appRows 同 sysRows，另把 APP. 替换为业务 schema。
func (e *testEnv) appRows(t *testing.T, sqlText string, args ...any) []map[string]any {
	t.Helper()
	return e.sysRows(t, strings.ReplaceAll(sqlText, "APP.", "app_"+e.key+"."), args...)
}

func linesJSON(qtys ...string) string {
	var parts []string
	for _, q := range qtys {
		parts = append(parts, `{"qty":"`+q+`","price":"10.00"}`)
	}
	return `[` + strings.Join(parts, ",") + `]`
}

// 一次 create 写入父 + 3 行：汇总与依赖汇总的公式正确、父只有 1 条历史与 1 个事件、表头校验看到最终行数（ADR-061）。
func TestCompositeCreate(t *testing.T) {
	e := newCompositeEnv(t)
	out := e.mustInvoke(t, salesA, "po", "create", `{"title":"办公用品","lines":`+linesJSON("1", "2", "3")+`}`)
	id := out["id"].(string)
	if out["row_version"] != 1.0 {
		t.Fatalf("out = %v", out)
	}
	r := e.row(t, "po", id)
	if r["total"] != 60.0 || r["line_count"] != 3.0 || r["with_tax"] != 66.0 || r["row_version"] != 1.0 {
		t.Fatalf("父记录 = %v", r)
	}
	if n := e.countRows(t, `SELECT count(*) FROM SYS.record_history WHERE record_id = $1`, id); n != 1 {
		t.Fatalf("父历史 %d 条", n)
	}
	if n := e.countRows(t, `SELECT count(*) FROM SYS.outbox WHERE event->>'subject' = $1`, e.key+"/po"); n != 1 {
		t.Fatalf("父事件 %d 个", n)
	}
	if n := e.countRows(t, `SELECT count(*) FROM APP.po_line WHERE po = $1 AND owner_id = $2 AND discount IS NULL`, id, salesA); n != 3 {
		t.Fatalf("明细 %d 行", n)
	}
	ev := e.sysRows(t, `SELECT event FROM SYS.outbox WHERE event->>'subject' = $1 LIMIT 1`, e.key+"/po_line")
	if via := ev[0]["data"].(map[string]any)["via"].(map[string]any); via["id"] != id {
		t.Fatalf("明细事件 via = %v", via)
	}
	// get 可展开明细
	got := e.mustInvoke(t, salesA, "po", "get", `{"id":"`+id+`","expand":["lines"]}`)
	if ls, _ := got["lines"].([]any); len(ls) != 3 || ls[0].(map[string]any)["qty"] != "1.00" {
		t.Fatalf("expand lines = %v", got["lines"])
	}
}

// 第 3 行校验失败：整体回滚，错误路径 lines[2].qty；minItems；单行超过 maxItems 由请求拒绝。
func TestCompositeCreateErrors(t *testing.T) {
	e := newCompositeEnv(t)
	_, err := e.invoke(t, salesA, "po", "create", `{"title":"x","lines":`+linesJSON("1", "2", "0")+`}`)
	ce := contract.AsError(err)
	if ce == nil || ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "lines[2].qty" ||
		!strings.Contains(ce.Message, "采购明细第 3 行") {
		t.Fatalf("err = %+v", ce)
	}
	if n := e.countRows(t, `SELECT count(*) FROM APP.po`); n != 0 {
		t.Fatalf("应整体回滚：%d", n)
	}
	_, err = e.invoke(t, salesA, "po", "create", `{"title":"x"}`)
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "lines" {
		t.Fatalf("minItems：%+v", ce)
	}
	// 约束：汇总后超出额度 → rule_violated，整体回滚
	_, err = e.invoke(t, salesA, "po", "create", `{"title":"x","limit_amount":"15.00","lines":`+linesJSON("1", "1")+`}`)
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "超出采购额度") {
		t.Fatalf("约束：%v", err)
	}
	if n := e.countRows(t, `SELECT count(*) FROM APP.po_line`); n != 0 {
		t.Fatalf("应整体回滚：%d", n)
	}
}

// update 同时增、改、删；明细不属于该单据时 not_found；editableWhen 为假时拒绝。
func TestCompositeUpdatePatch(t *testing.T) {
	e := newCompositeEnv(t)
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"t","lines":`+linesJSON("1", "2", "3")+`}`)["id"].(string)
	lines := e.appRows(t, `SELECT jsonb_build_object('id', id, 'row_version', row_version, 'qty', qty) FROM APP.po_line WHERE po = $1 ORDER BY qty`, id)
	other := e.mustInvoke(t, salesA, "po", "create", `{"title":"o","lines":`+linesJSON("7")+`}`)["id"].(string)
	otherLine := e.appRows(t, `SELECT jsonb_build_object('id', id) FROM APP.po_line WHERE po = $1`, other)[0]["id"].(string)

	args := fmt.Sprintf(`{"id":"%s","row_version":1,"lines":[{"id":"%s","row_version":1,"qty":"5"},{"id":"%s","_delete":true},{"qty":"4","price":"1.00"}]}`,
		id, lines[0]["id"], lines[1]["id"])
	out := e.mustInvoke(t, salesA, "po", "update", args)
	r := e.row(t, "po", id)
	// 5*10 + 3*10 + 4*1 = 84
	if r["total"] != 84.0 || r["line_count"] != 3.0 || out["row_version"] != 2.0 || r["row_version"] != 2.0 {
		t.Fatalf("父记录 = %v out = %v", r, out)
	}
	if n := e.countRows(t, `SELECT count(*) FROM APP.po_line WHERE po = $1 AND deleted_at IS NOT NULL`, id); n != 1 {
		t.Fatalf("删除的明细 %d", n)
	}
	// 指向其他单据的明细：not_found
	_, err := e.invoke(t, salesA, "po", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"lines":[{"id":"%s","qty":"9"}]}`, id, otherLine))
	if codeOf(err) != contract.CodeNotFound || contract.AsError(err).FieldErrors[0].Field != "lines[0]" {
		t.Fatalf("越权明细：%v", err)
	}
	// 不可编辑的带值字段不能写
	_, err = e.invoke(t, salesA, "po", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"lines":[{"qty":"1","price":"1","discount":"0.5"}]}`, id))
	if codeOf(err) != contract.CodeForbidden {
		t.Fatalf("快照字段：%v", err)
	}
	// editableWhen：非草稿不能改明细
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.po SET state = 'submitted' WHERE id = $1`, id)
		return err
	})
	_, err = e.invoke(t, salesA, "po", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"lines":[{"qty":"1"}]}`, id))
	if codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("editableWhen：%v", err)
	}
	_, err = e.invoke(t, salesA, "po_line", "create", fmt.Sprintf(`{"po":"%s","qty":"1","price":"1"}`, id))
	if codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("独立写明细 editableWhen：%v", err)
	}
}

// 授权：无父 update 权限不能写明细；审批中（记录锁定）不能写明细；看不到父单就看不到明细（查询与 RLS）。
func TestCompositeAuthz(t *testing.T) {
	e := newCompositeEnv(t)
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"t","lines":`+linesJSON("1")+`}`)["id"].(string)
	lineID := e.appRows(t, `SELECT jsonb_build_object('id', id) FROM APP.po_line WHERE po = $1`, id)[0]["id"].(string)
	// readOnlyUser：父只读
	if _, err := e.invoke(t, readOnlyUser, "po", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"lines":[{"qty":"2"}]}`, id)); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("无父 update：%v", err)
	}
	if _, err := e.invoke(t, readOnlyUser, "po_line", "create", fmt.Sprintf(`{"po":"%s","qty":"1"}`, id)); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("无父 update 独立建明细：%v", err)
	}
	if _, err := e.invoke(t, readOnlyUser, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"qty":"2"}`, lineID)); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("无父 update 改明细：%v", err)
	}
	// salesB 看不到 salesA 的单据，也查不到明细
	page := e.mustInvoke(t, salesB, "po_line", "query", `{}`)
	if items := page["items"].([]any); len(items) != 0 {
		t.Fatalf("salesB 不应看到明细：%v", items)
	}
	if page := e.mustInvoke(t, salesA, "po_line", "query", `{}`); len(page["items"].([]any)) != 1 {
		t.Fatalf("salesA 应看到明细：%v", page)
	}
	var n int
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: e.app.RWRole(),
		Session: store.Session{UserID: salesB.String(), RoleIDs: []string{"rol_sales"}, DeptIDs: []string{}}}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM app_`+e.key+`.po_line`).Scan(&n)
	})
	if err != nil || n != 0 {
		t.Fatalf("RLS 应拦截明细：%d %v", n, err)
	}
	// 审批锁
	e.svc.d.Approvals = lockedApprovals{locked: map[uuid.UUID]bool{uuid.MustParse(id): true}}
	if _, err := e.invoke(t, salesA, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"qty":"2"}`, lineID)); codeOf(err) != contract.CodeRecordLocked {
		t.Fatalf("审批中改明细：%v", err)
	}
	if _, err := e.invoke(t, salesA, "po", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"lines":[{"qty":"2"}]}`, id)); codeOf(err) != contract.CodeRecordLocked {
		t.Fatalf("审批中组成写：%v", err)
	}
}

// 独立写明细：父 row_version+1；汇总使父超限时拒绝（约束在 recalcParent 后重跑）；删除最后一行违反 minItems。
func TestCompositeIndependentChildWrite(t *testing.T) {
	e := newCompositeEnv(t)
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"t","limit_amount":"25.00","lines":`+linesJSON("1")+`}`)["id"].(string)
	l2 := e.mustInvoke(t, salesA, "po_line", "create", fmt.Sprintf(`{"po":"%s","qty":"1","price":"10.00"}`, id))["id"].(string)
	if r := e.row(t, "po", id); r["row_version"] != 2.0 || r["total"] != 20.0 {
		t.Fatalf("父记录 = %v", r)
	}
	_, err := e.invoke(t, salesA, "po_line", "create", fmt.Sprintf(`{"po":"%s","qty":"1","price":"10.00"}`, id))
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "超出采购额度") {
		t.Fatalf("约束：%v", err)
	}
	if r := e.row(t, "po", id); r["total"] != 20.0 || r["row_version"] != 2.0 {
		t.Fatalf("应回滚：%v", r)
	}
	// 明细不能移到其他单据
	if _, err := e.invoke(t, salesA, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"po":"%s"}`, l2, uuid.Must(uuid.NewV7()))); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("改所属单据：%v", err)
	}
	e.mustInvoke(t, salesA, "po_line", "delete", fmt.Sprintf(`{"id":"%s","row_version":1}`, l2))
	first := e.appRows(t, `SELECT jsonb_build_object('id', id) FROM APP.po_line WHERE po = $1 AND deleted_at IS NULL`, id)[0]["id"].(string)
	if _, err := e.invoke(t, salesA, "po_line", "delete", fmt.Sprintf(`{"id":"%s","row_version":1}`, first)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("minItems：%v", err)
	}
}

// 删除父记录级联软删明细（同一删除时间），恢复时一并恢复并重算汇总。
func TestCompositeDeleteRestore(t *testing.T) {
	e := newCompositeEnv(t)
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"t","lines":`+linesJSON("1", "2")+`}`)["id"].(string)
	out := e.mustInvoke(t, salesA, "po", "delete", `{"id":"`+id+`","row_version":1}`)
	if out["cascaded"] != nil {
		t.Fatalf("组成明细不列入 cascaded：%v", out)
	}
	if n := e.countRows(t, `SELECT count(*) FROM APP.po_line l JOIN APP.po p ON p.id = l.po WHERE l.po = $1 AND l.deleted_at = p.deleted_at`, id); n != 2 {
		t.Fatalf("级联软删 %d", n)
	}
	if n := e.countRows(t, `SELECT count(*) FROM SYS.record_history WHERE record_id = $1 AND action = 'recalc'`, id); n != 0 {
		t.Fatalf("删除中不应重算父汇总：%d", n)
	}
	e.mustInvoke(t, salesA, "po", "restore", `{"id":"`+id+`"}`)
	if n := e.countRows(t, `SELECT count(*) FROM APP.po_line WHERE po = $1 AND deleted_at IS NULL`, id); n != 2 {
		t.Fatalf("恢复明细 %d", n)
	}
	if r := e.row(t, "po", id); r["total"] != 30.0 || r["line_count"] != 2.0 {
		t.Fatalf("恢复后汇总 %v", r)
	}
}

// 跨对象：ref 校验（停售产品）；带值在新建与 ref 改变时拷贝、显式值不覆盖、来自父记录的带值；200 行只发 1 条目标查询。
func TestCompositeCrossObject(t *testing.T) {
	e := newCompositeEnv(t)
	active := e.seed(t, "product", adminUser, rec{"name": "笔", "status": "active", "list_price": "3.50"})
	other := e.seed(t, "product", adminUser, rec{"name": "本", "status": "active", "list_price": "8.00"})
	stopped := e.seed(t, "product", adminUser, rec{"name": "旧笔", "status": "stopped", "list_price": "1.00"})
	_, err := e.invoke(t, salesA, "po", "create", fmt.Sprintf(`{"title":"t","lines":[{"product":"%s","qty":"1"}]}`, stopped))
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeValidationFailed || !strings.Contains(ce.Message, "该产品已停售") || ce.FieldErrors[0].Field != "lines[0]" {
		t.Fatalf("停售产品：%+v", ce)
	}
	id := e.mustInvoke(t, salesA, "po", "create", fmt.Sprintf(`{"title":"t","discount":"0.80","lines":[{"product":"%s","qty":"2"},{"product":"%s","qty":"1","price":"9.99"}]}`, active, active))["id"].(string)
	ls := e.appRows(t, `SELECT jsonb_build_object('id', id, 'price', price, 'discount', discount) FROM APP.po_line WHERE po = $1 ORDER BY price`, id)
	if ls[0]["price"] != 3.5 || ls[1]["price"] != 9.99 || ls[0]["discount"] != 0.8 {
		t.Fatalf("带值：%v", ls)
	}
	// ref 改变时重新带值；未改变时不覆盖
	e.mustInvoke(t, salesA, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"product":"%s"}`, ls[1]["id"], other))
	e.mustInvoke(t, salesA, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"qty":"3"}`, ls[0]["id"]))
	if r := e.row(t, "po_line", ls[1]["id"]); r["price"] != 8.0 {
		t.Fatalf("ref 改变后带值：%v", r)
	}
	if r := e.row(t, "po_line", ls[0]["id"]); r["price"] != 3.5 {
		t.Fatalf("ref 未变不覆盖：%v", r)
	}
	// N+1：200 行明细只读一次目标对象
	var fetches atomic.Int32
	e.svc.refFetchHook = func(object string, n int) {
		if object == "product" {
			fetches.Add(1)
		}
	}
	var parts []string
	for i := 0; i < 200; i++ {
		p := active
		if i%2 == 1 {
			p = other
		}
		parts = append(parts, fmt.Sprintf(`{"product":"%s","qty":"1"}`, p))
	}
	e.mustInvoke(t, salesA, "po", "create", `{"title":"大单","lines":[`+strings.Join(parts, ",")+`]}`)
	if n := fetches.Load(); n != 1 {
		t.Fatalf("目标查询 %d 次", n)
	}
}

// 同一事务写过的目标记录，ref 缓存失效。
func TestRefCacheInvalidation(t *testing.T) {
	e := newCompositeEnv(t)
	p := e.seed(t, "product", adminUser, rec{"name": "笔", "status": "active", "list_price": "3.50"})
	line := e.app.Object("po_line")
	product := e.app.Object("product")
	call := &contract.Call{CapabilityID: e.key + ".po_line.update", Principal: principal(adminUser), Args: []byte(`{}`), RequestID: "t"}
	_, err := e.svc.write(context.Background(), e.app, product, call, func(ctx context.Context, w *wctx) (any, error) {
		rec := map[string]any{"product": p.String()}
		if err := e.svc.loadRefs(ctx, w, line, []map[string]any{rec}); err != nil {
			return nil, err
		}
		if r := e.svc.refsFor(w, line, rec)["product"]; r["status"] != "active" {
			return nil, fmt.Errorf("首次：%v", r)
		}
		if _, _, err := e.svc.update(ctx, w, product, p, map[string]any{"status": "stopped"}, []string{"status"}, "", w.actor, false); err != nil {
			return nil, err
		}
		if err := e.svc.loadRefs(ctx, w, line, []map[string]any{rec}); err != nil {
			return nil, err
		}
		if r := e.svc.refsFor(w, line, rec)["product"]; r["status"] != "stopped" {
			return nil, fmt.Errorf("失效后：%v", r)
		}
		return mutationOut{ID: p.String()}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// 越权修复（ADR-523）：调用者新填或改动的 ref 值必须指向对其可读的记录，否则 validation_failed；
// 防止把 ref 指向不可读的记录，借带值字段（lookup）或约束读出目标记录的内容。
func TestRefTargetMustBeReadable(t *testing.T) {
	e := newCompositeEnv(t)
	active := e.seed(t, "product", adminUser, rec{"name": "笔", "status": "active", "list_price": "3.50"})
	hidden := e.seed(t, "product", adminUser, rec{"name": "机密", "status": "active", "list_price": "99.00"})
	wantDenied := func(err error) {
		t.Helper()
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeValidationFailed || !strings.Contains(ce.Error(), "无权访问") {
			t.Fatalf("应拒绝指向不可读记录的 ref：%v", err)
		}
	}
	_, err := e.invoke(t, salesA, "po", "create", fmt.Sprintf(`{"title":"t","lines":[{"product":"%s","qty":"1"}]}`, hidden))
	wantDenied(err)
	id := e.mustInvoke(t, salesA, "po", "create", fmt.Sprintf(`{"title":"t","lines":[{"product":"%s","qty":"1"}]}`, active))["id"].(string)
	lineID := e.appRows(t, `SELECT jsonb_build_object('id', id) FROM APP.po_line WHERE po = $1`, id)[0]["id"].(string)
	_, err = e.invoke(t, salesA, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"product":"%s"}`, lineID, hidden))
	wantDenied(err)
	_, err = e.invoke(t, salesA, "po_line", "create", fmt.Sprintf(`{"po":"%s","product":"%s","qty":"1"}`, id, hidden))
	wantDenied(err)
	// 管理员可以引用；之后普通用户修改其他字段（ref 未变）不受影响
	e.mustInvoke(t, adminUser, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"product":"%s"}`, lineID, hidden))
	e.mustInvoke(t, salesA, "po_line", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"qty":"2"}`, lineID))
}
