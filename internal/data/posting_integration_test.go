package data

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/run"
)

// ---- 过账与转换的测试模型（进销存、采购、报销预算） ----

func pstField(obj, name, title string, typ model.LogicalType, opts ...func(*model.Field)) *model.Field {
	f := &model.Field{ID: "fld_" + obj + "_" + name, Name: name, Title: title, Type: typ}
	if typ == model.TypeDecimal {
		f.Scale = 3
	}
	if typ == model.TypeMoney {
		f.Scale = 2
	}
	for _, o := range opts {
		o(f)
	}
	return f
}

func ref(obj, onDelete string) func(*model.Field) {
	return func(f *model.Field) { f.Ref = &model.Ref{Object: obj, OnDelete: onDelete} }
}

func def(v any) func(*model.Field) { return func(f *model.Field) { f.Default = v } }

func pstObject(name, title string, fields ...*model.Field) *model.Object {
	return &model.Object{ID: "obj_" + name, Name: name, Title: title, TitleField: fields[0].Name, Fields: fields, History: true, Tier: contract.TierCore}
}

// stateMachine 生成 state 枚举字段与流转（name → from、to）。
func stateMachine(o *model.Object, states []string, ts ...*model.Transition) {
	o.Fields = append(o.Fields, pstField(o.Name, "state", "状态", model.TypeEnum, func(f *model.Field) { f.Enum = states }))
	for _, t := range ts {
		t.ID = "trn_" + o.Name + "_" + t.Name
	}
	o.StateMachine = &model.StateMachine{Field: "state", Initial: states[0], Transitions: ts}
}

func compose(parent *model.Object, name string, child *model.Object, fk string) *model.Composition {
	c := &model.Composition{Name: name, Title: child.Title, Parent: parent, ParentName: parent.Name, Child: child, ChildName: child.Name, FK: fk, Max: 200}
	parent.Compositions = append(parent.Compositions, c)
	child.Parent = c
	return c
}

func postingModel(key string) *model.App {
	item := pstObject("item", "物料",
		pstField("item", "name", "名称", model.TypeText),
		pstField("item", "on_hand", "现存量", model.TypeDecimal, func(f *model.Field) {
			f.ReadOnly = true
			f.Rollup = &model.Rollup{Child: "stock_balance", ChildRef: "item", Aggregate: "sum", Field: "qty", Function: "rollup_item_on_hand"}
		}))
	wh := pstObject("warehouse", "仓库",
		pstField("warehouse", "name", "名称", model.TypeText),
		pstField("warehouse", "allow_negative", "允许负库存", model.TypeBoolean))
	bal := pstObject("stock_balance", "库存余额",
		pstField("stock_balance", "item", "物料", model.TypeRef, ref("item", "restrict")),
		pstField("stock_balance", "warehouse", "仓库", model.TypeRef, ref("warehouse", "restrict")),
		pstField("stock_balance", "batch_no", "批次", model.TypeText),
		pstField("stock_balance", "qty", "数量", model.TypeDecimal, def("0")),
		pstField("stock_balance", "amount", "金额", model.TypeMoney, def("0")),
		pstField("stock_balance", "last_in_at", "最近入库", model.TypeDatetime))
	bal.Constraints = []model.Validation{{Rule: "self.qty >= 0.0 || (has(ref.warehouse.allow_negative) && ref.warehouse.allow_negative)",
		Message: "库存不足", Reason: "Constraint", FieldPath: "non_negative"}}
	bal.RefDeps = map[string][]string{"warehouse": {"allow_negative"}}

	doc := func(name, title string) (*model.Object, *model.Object) {
		h := pstObject(name, title,
			pstField(name, "code", "单号", model.TypeText),
			pstField(name, "warehouse", "仓库", model.TypeRef, ref("warehouse", "restrict")))
		stateMachine(h, []string{"draft", "confirmed"},
			&model.Transition{Name: "confirm", Title: "确认", From: []string{"draft"}, To: "confirmed"},
			&model.Transition{Name: "unconfirm", Title: "撤销确认", From: []string{"confirmed"}, To: "draft"})
		l := pstObject(name+"_line", title+"明细",
			pstField(name+"_line", name, title, model.TypeRef, ref(name, "cascade")),
			pstField(name+"_line", "item", "物料", model.TypeRef, ref("item", "restrict")),
			pstField(name+"_line", "batch_no", "批次", model.TypeText),
			pstField(name+"_line", "qty", "数量", model.TypeDecimal),
			pstField(name+"_line", "unit_cost", "单位成本", model.TypeMoney))
		l.TitleField = "item"
		compose(h, "lines", l, name)
		return h, l
	}
	in, inLine := doc("stock_in", "入库单")
	out, outLine := doc("stock_out", "出库单")
	key3 := map[string]string{"item": "line.item", "warehouse": "self.warehouse", "batch_no": "line.?batch_no"}
	in.Postings = []*model.Posting{{ID: "pst_stock_in", Name: "stock_in_post", Title: "入库过账", Object: "stock_in", On: []string{"confirm"},
		ReverseOn: []string{"unconfirm"}, For: "lines", Where: "line.qty > 0.0", Target: "stock_balance", Key: key3, Create: true,
		Increment: map[string]string{"qty": "line.qty", "amount": "has(line.unit_cost) ? line.qty * line.unit_cost : 0.0"}, Set: map[string]string{"last_in_at": "now"}}}
	out.Postings = []*model.Posting{{ID: "pst_stock_out", Name: "stock_out_post", Title: "出库过账", Object: "stock_out", On: []string{"confirm"},
		ReverseOn: []string{"unconfirm"}, For: "lines", Target: "stock_balance", Key: key3, Create: true,
		Increment: map[string]string{"qty": "-line.qty"}}}

	// 报销与预算（create: false）
	budget := pstObject("budget", "预算",
		pstField("budget", "department", "部门", model.TypeText),
		pstField("budget", "year", "年度", model.TypeInteger),
		pstField("budget", "category", "类别", model.TypeText),
		pstField("budget", "amount", "预算额", model.TypeMoney),
		pstField("budget", "used", "已用", model.TypeMoney, def("0")))
	budget.Constraints = []model.Validation{{Rule: "self.used <= self.amount", Message: "预算余额不足", Reason: "Constraint", FieldPath: "within_budget"}}
	claim := pstObject("expense_claim", "报销单",
		pstField("expense_claim", "department", "部门", model.TypeText),
		pstField("expense_claim", "year", "年度", model.TypeInteger))
	stateMachine(claim, []string{"draft", "approved"},
		&model.Transition{Name: "approve", Title: "审批通过", From: []string{"draft"}, To: "approved"},
		&model.Transition{Name: "reverse", Title: "冲销", From: []string{"approved"}, To: "draft"})
	claimLine := pstObject("expense_line", "报销明细",
		pstField("expense_line", "category", "类别", model.TypeText),
		pstField("expense_line", "claim", "报销单", model.TypeRef, ref("expense_claim", "cascade")),
		pstField("expense_line", "amount", "金额", model.TypeMoney),
		pstField("expense_line", "note", "内部说明", model.TypeText, func(f *model.Field) { f.Sensitive = true }))
	compose(claim, "lines", claimLine, "claim").Max = 3
	claim.Postings = []*model.Posting{{ID: "pst_claim_budget", Name: "claim_budget_post", Title: "预算占用", Object: "expense_claim",
		On: []string{"approve"}, ReverseOn: []string{"reverse"}, For: "lines", Target: "budget",
		Key:       map[string]string{"department": "self.department", "year": "self.year", "category": "line.category"},
		Increment: map[string]string{"used": "line.amount"}}}

	// 采购：申请 → 订单（转换）
	req := pstObject("purchase_request", "采购申请", pstField("purchase_request", "title", "标题", model.TypeText))
	stateMachine(req, []string{"draft", "approved"}, &model.Transition{Name: "approve", Title: "批准", From: []string{"draft"}, To: "approved"})
	reqLine := pstObject("request_line", "申请明细",
		pstField("request_line", "item_name", "物品", model.TypeText),
		pstField("request_line", "request", "采购申请", model.TypeRef, ref("purchase_request", "cascade")),
		pstField("request_line", "qty", "数量", model.TypeDecimal),
		pstField("request_line", "converted_qty", "已转数量", model.TypeDecimal, def("0"), func(f *model.Field) { f.ReadOnly = true }),
		pstField("request_line", "unit_price", "单价", model.TypeMoney))
	reqLine.Constraints = []model.Validation{{Rule: "self.converted_qty <= self.qty", Message: "转换数量超过剩余数量", Reason: "Constraint", FieldPath: "not_over"}}
	compose(req, "lines", reqLine, "request")
	po := pstObject("purchase_order", "采购订单",
		pstField("purchase_order", "title", "标题", model.TypeText),
		pstField("purchase_order", "request", "来源申请", model.TypeRef, ref("purchase_request", "setNull")))
	stateMachine(po, []string{"draft", "cancelled"}, &model.Transition{Name: "cancel", Title: "作废", From: []string{"draft"}, To: "cancelled"})
	poLine := pstObject("order_line", "订单明细",
		pstField("order_line", "item_name", "物品", model.TypeText),
		pstField("order_line", "order", "采购订单", model.TypeRef, ref("purchase_order", "cascade")),
		pstField("order_line", "quantity", "数量", model.TypeDecimal),
		pstField("order_line", "unit_price", "单价", model.TypeMoney),
		pstField("order_line", "source_line", "来源明细", model.TypeRef, ref("request_line", "setNull")))
	compose(po, "lines", poLine, "order")
	toOrder := &model.Conversion{ID: "cnv_to_order", Name: "to_order", Title: "生成采购订单", From: "purchase_request", To: "purchase_order",
		When: "self.state == 'approved'", Map: map[string]string{"title": "self.title", "request": "self.id"},
		Lines: &model.ConvLines{From: "lines", To: "lines", Where: "line.qty - line.converted_qty > 0.0", Source: "qty", Converted: "converted_qty",
			Target: "quantity", SourceRef: "source_line", Map: map[string]string{"item_name": "line.item_name", "unit_price": "line.unit_price", "source_line": "line.id"}},
		ReverseOn: []string{"cancel"}}
	req.Conversions = []*model.Conversion{toOrder}

	objs := []*model.Object{item, wh, bal, in, inLine, out, outLine, budget, claim, claimLine, req, reqLine, po, poLine}
	for _, o := range objs {
		o.CreateInput = createSchema(o)
		o.UpdateInput = updateSchema(o)
	}
	app := &model.App{Key: key, SnapshotNo: 1, TimeZone: "Asia/Shanghai", APIGroup: "paas.example.com", DeploymentID: "dep_test", Objects: objs,
		PostingsByTarget: map[string][]*model.Posting{"stock_balance": append(in.Postings, out.Postings...), "budget": claim.Postings},
		Converted:        map[string][]*model.Conversion{"purchase_order": {toOrder}}}
	return app
}

// postingDDL 是 postingModel 的业务表、汇总函数与台账表。
func postingDDL(key string) (owner, migrator []string) {
	app, sys, rw := "app_"+key, "app_"+key+"_sys", "zeokeel_app_"+key+"_rw"
	t := func(name, cols string) string {
		return `CREATE TABLE ` + app + `.` + name + ` (` + sysColumns() + `, ` + cols + `)`
	}
	owner = []string{
		t("item", `name text, on_hand numeric(18,3) DEFAULT 0`),
		t("warehouse", `name text, allow_negative boolean`),
		t("stock_balance", `item uuid REFERENCES `+app+`.item (id), warehouse uuid REFERENCES `+app+`.warehouse (id), batch_no text,
		  qty numeric(18,3) DEFAULT 0, amount numeric(18,2) DEFAULT 0, last_in_at timestamptz`),
		`CREATE UNIQUE INDEX ux_stock_balance_key ON ` + app + `.stock_balance (item, warehouse, batch_no) NULLS NOT DISTINCT WHERE deleted_at IS NULL`,
		t("stock_in", `code text, warehouse uuid REFERENCES `+app+`.warehouse (id), state text`),
		t("stock_in_line", `stock_in uuid REFERENCES `+app+`.stock_in (id), item uuid REFERENCES `+app+`.item (id), batch_no text, qty numeric(18,3), unit_cost numeric(18,2)`),
		t("stock_out", `code text, warehouse uuid REFERENCES `+app+`.warehouse (id), state text`),
		t("stock_out_line", `stock_out uuid REFERENCES `+app+`.stock_out (id), item uuid REFERENCES `+app+`.item (id), batch_no text, qty numeric(18,3), unit_cost numeric(18,2)`),
		t("budget", `department text, year bigint, category text, amount numeric(18,2), used numeric(18,2) DEFAULT 0`),
		`CREATE UNIQUE INDEX ux_budget_key ON ` + app + `.budget (department, year, category) WHERE deleted_at IS NULL`,
		t("expense_claim", `department text, year bigint, state text`),
		t("expense_line", `category text, claim uuid REFERENCES `+app+`.expense_claim (id), amount numeric(18,2), note text`),
		t("purchase_request", `title text, state text`),
		t("request_line", `item_name text, request uuid REFERENCES `+app+`.purchase_request (id), qty numeric(18,3), converted_qty numeric(18,3) DEFAULT 0, unit_price numeric(18,2)`),
		t("purchase_order", `title text, request uuid REFERENCES `+app+`.purchase_request (id), state text`),
		t("order_line", `item_name text, "order" uuid REFERENCES `+app+`.purchase_order (id), quantity numeric(18,3), unit_price numeric(18,2),
		  source_line uuid REFERENCES `+app+`.request_line (id)`),
		`CREATE TABLE IF NOT EXISTS ` + sys + `.posting_entry (id uuid PRIMARY KEY, posting_id text NOT NULL, kind text NOT NULL, source_object text NOT NULL,
		  source_id uuid NOT NULL, source_line_id uuid, target_object text NOT NULL, target_id uuid NOT NULL, deltas jsonb NOT NULL,
		  generation int NOT NULL DEFAULT 1, at timestamptz NOT NULL, actor uuid NOT NULL, reversed_at timestamptz, reversed_by uuid)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS ux_posting_entry_active ON ` + sys + `.posting_entry (posting_id, source_id, coalesce(source_line_id, source_id), target_id) WHERE reversed_at IS NULL`,
		`GRANT SELECT, INSERT, UPDATE ON ` + sys + `.posting_entry TO ` + rw,
	}
	migrator = []string{
		`CREATE FUNCTION ` + sys + `.rollup_item_on_hand(p uuid) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$ UPDATE ` +
			app + `.item SET on_hand = (SELECT coalesce(sum(qty), 0) FROM ` + app + `.stock_balance WHERE item = p AND deleted_at IS NULL) WHERE id = p; $f$`,
		`REVOKE ALL ON FUNCTION ` + sys + `.rollup_item_on_hand(uuid) FROM PUBLIC`,
		`GRANT EXECUTE ON FUNCTION ` + sys + `.rollup_item_on_hand(uuid) TO ` + rw,
	}
	return owner, migrator
}

// newPostingEnv 在标准测试环境上换成过账模型（系统表沿用 setupSchema）。
func newPostingEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	app := postingModel(e.key)
	e.app = app
	e.svc.d.Snapshot = func(_ context.Context, k string) (*model.App, error) { return app, nil }
	owner, mig := postingDDL(e.key)
	e.owner(t, owner...)
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range mig {
			if _, err := tx.Exec(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	})
	return e
}

// doc 预置一张单据（表头 + 明细，状态 draft），返回表头与明细 ID。
func (e *testEnv) doc(t *testing.T, header, fk string, vals rec, lines ...rec) (uuid.UUID, []uuid.UUID) {
	t.Helper()
	if _, ok := vals["state"]; !ok {
		vals["state"] = "draft"
	}
	id := e.seed(t, header, adminUser, vals)
	var ids []uuid.UUID
	for _, l := range lines {
		l[fk] = id
		ids = append(ids, e.seed(t, e.app.Object(header).Compositions[0].ChildName, adminUser, l))
	}
	return id, ids
}

func (e *testEnv) transition(t *testing.T, u uuid.UUID, object string, id uuid.UUID, name string) error {
	t.Helper()
	var rv int64
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT row_version FROM app_"+e.key+"."+object+" WHERE id = $1", id).Scan(&rv)
	})
	_, err := e.invoke(t, u, object, name, fmt.Sprintf(`{"id":%q,"row_version":%d}`, id, rv))
	return err
}

// scalar 以 migrator 读取一个值（文本）。
func (e *testEnv) scalar(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var s *string
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, sql, args...).Scan(&s)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if s == nil {
		return "<nil>"
	}
	return *s
}

func (e *testEnv) balance(t *testing.T, item, wh uuid.UUID) string {
	t.Helper()
	return e.scalar(t, "SELECT qty::text FROM app_"+e.key+".stock_balance WHERE item = $1 AND warehouse = $2 AND deleted_at IS NULL", item, wh)
}

type stockFixture struct {
	*testEnv
	wh, whNeg, itemA, itemB uuid.UUID
}

func newStockFixture(t *testing.T) *stockFixture {
	e := newPostingEnv(t)
	f := &stockFixture{testEnv: e}
	f.wh = e.seed(t, "warehouse", adminUser, rec{"name": "主仓", "allow_negative": false})
	f.whNeg = e.seed(t, "warehouse", adminUser, rec{"name": "寄售仓", "allow_negative": true})
	f.itemA = e.seed(t, "item", adminUser, rec{"name": "螺丝"})
	f.itemB = e.seed(t, "item", adminUser, rec{"name": "螺母"})
	return f
}

// TestPostingStockInCreatesAndAccumulates：入库确认后余额新建（owner 为空、台账一条一行），再次入库累加；
// 汇总 item.on_hand 随之更新；源单据状态与过账在同一事务。
func TestPostingStockInCreatesAndAccumulates(t *testing.T) {
	f := newStockFixture(t)
	in1, lines1 := f.doc(t, "stock_in", "stock_in", rec{"code": "IN-1", "warehouse": f.wh},
		rec{"item": f.itemA, "qty": "10", "unit_cost": "2.50"}, rec{"item": f.itemB, "qty": "4", "unit_cost": "1"}, rec{"item": f.itemA, "qty": "0"})
	if err := f.transition(t, adminUser, "stock_in", in1, "confirm"); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "10.000" {
		t.Fatalf("A 余额 = %s", got)
	}
	if got := f.scalar(t, "SELECT amount::text FROM app_"+f.key+".stock_balance WHERE item = $1", f.itemA); got != "25.00" {
		t.Fatalf("A 金额 = %s", got)
	}
	if got := f.scalar(t, "SELECT (owner_id IS NULL AND last_in_at IS NOT NULL)::text FROM app_"+f.key+".stock_balance WHERE item = $1", f.itemA); got != "true" {
		t.Fatalf("过账新建的余额 owner 为空、set 生效: %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.posting_entry WHERE source_id = $1 AND reversed_at IS NULL", in1); got != "2" {
		t.Fatalf("台账条数 = %s（qty=0 的行被 where 排除）", got)
	}
	if got := f.scalar(t, "SELECT deltas->>'qty' FROM app_"+f.key+"_sys.posting_entry WHERE source_line_id = $1", lines1[0]); got != "10.000" {
		t.Fatalf("台账增量 = %s", got)
	}
	in2, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "IN-2", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "2.5", "unit_cost": "2"})
	if err := f.transition(t, adminUser, "stock_in", in2, "confirm"); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "12.500" {
		t.Fatalf("累加后 A 余额 = %s", got)
	}
	if got := f.scalar(t, "SELECT on_hand::text FROM app_"+f.key+".item WHERE id = $1", f.itemA); got != "12.500" {
		t.Fatalf("on_hand 汇总 = %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+".stock_balance"); got != "2" {
		t.Fatalf("余额行数 = %s", got)
	}
	if got := f.scalar(t, "SELECT string_agg(DISTINCT action, ',' ORDER BY action) FROM app_"+f.key+"_sys.record_history WHERE object_id = 'obj_stock_balance'"); got != "posting" {
		t.Fatalf("余额历史 action = %s", got)
	}
}

// TestPostingStockOutInsufficient：出库超量报 "库存不足" 并整体回滚（单据状态不变、余额不变、无台账）；允许负库存的仓库可以出成负数。
func TestPostingStockOutInsufficient(t *testing.T) {
	f := newStockFixture(t)
	in, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "IN", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "5"})
	if err := f.transition(t, adminUser, "stock_in", in, "confirm"); err != nil {
		t.Fatal(err)
	}
	out, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "3"}, rec{"item": f.itemA, "qty": "3"})
	err := f.transition(t, adminUser, "stock_out", out, "confirm")
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "库存不足") {
		t.Fatalf("应报库存不足: %v", err)
	}
	if got := f.scalar(t, "SELECT state FROM app_"+f.key+".stock_out WHERE id = $1", out); got != "draft" {
		t.Fatalf("单据状态应不变: %s", got)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "5.000" {
		t.Fatalf("余额应不变: %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.posting_entry WHERE source_id = $1", out); got != "0" {
		t.Fatalf("台账应回滚: %s", got)
	}
	neg, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT-NEG", "warehouse": f.whNeg}, rec{"item": f.itemB, "qty": "2"})
	if err := f.transition(t, adminUser, "stock_out", neg, "confirm"); err != nil {
		t.Fatalf("允许负库存的仓库应可出库: %v", err)
	}
	if got := f.balance(t, f.itemB, f.whNeg); got != "-2.000" {
		t.Fatalf("负库存余额 = %s", got)
	}
}

// TestPostingReverseAndDuplicate：撤销确认按台账冲销（余额恢复、条目 reversed）；之后可再次确认（generation 递增）；
// 伪造重复确认（直接改回 draft 再确认）时台账唯一索引报 409，余额不变。
func TestPostingReverseAndDuplicate(t *testing.T) {
	f := newStockFixture(t)
	in, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "IN", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "7", "unit_cost": "1"}, rec{"item": f.itemB, "qty": "1"})
	if err := f.transition(t, adminUser, "stock_in", in, "confirm"); err != nil {
		t.Fatal(err)
	}
	if err := f.transition(t, adminUser, "stock_in", in, "unconfirm"); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "0.000" {
		t.Fatalf("冲销后余额 = %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.posting_entry WHERE source_id = $1 AND reversed_at IS NOT NULL AND reversed_by IS NOT NULL", in); got != "2" {
		t.Fatalf("台账应标记冲销: %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.record_history WHERE object_id = 'obj_stock_balance' AND action = 'posting_reverse'"); got != "2" {
		t.Fatalf("冲销历史 = %s", got)
	}
	if err := f.transition(t, adminUser, "stock_in", in, "confirm"); err != nil {
		t.Fatalf("冲销后可再次过账: %v", err)
	}
	if got := f.scalar(t, "SELECT max(generation)::text FROM app_"+f.key+"_sys.posting_entry WHERE source_id = $1", in); got != "2" {
		t.Fatalf("generation = %s", got)
	}
	// 伪造：绕过流转把单据改回 draft，再确认
	f.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE app_"+f.key+".stock_in SET state = 'draft' WHERE id = $1", in)
		return err
	})
	err := f.transition(t, adminUser, "stock_in", in, "confirm")
	if codeOf(err) != contract.CodeConflict {
		t.Fatalf("重复过账应 409: %v", err)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "7.000" {
		t.Fatalf("重复过账不应改变余额: %s", got)
	}
}

// TestPostingApprovedTransition：审批通过后的执行（RunApprovedTransition）同样过账；预算未配置报业务消息；
// 超预算时执行失败（rule_violated，业务文案），单据状态与预算都不变。
func TestPostingApprovedTransition(t *testing.T) {
	f := newPostingEnv(t)
	f.seed(t, "budget", adminUser, rec{"department": "研发部", "year": 2026, "category": "差旅", "amount": "1000"})
	claimObj := f.app.Object("expense_claim")
	run := func(id uuid.UUID, tr string) error {
		return f.svc.RunApprovedTransition(context.Background(), ApprovedTransition{App: f.app, ObjectID: claimObj.ID, RecordID: id,
			Transition: tr, Initiator: salesA, ApprovalInstanceID: uuid.Must(uuid.NewV7())})
	}
	c1, _ := f.doc(t, "expense_claim", "claim", rec{"department": "研发部", "year": 2026}, rec{"category": "差旅", "amount": "300"}, rec{"category": "差旅", "amount": "200.5"})
	if err := run(c1, "approve"); err != nil {
		t.Fatal(err)
	}
	if got := f.scalar(t, "SELECT used::text FROM app_"+f.key+".budget"); got != "500.50" {
		t.Fatalf("已用预算 = %s", got)
	}
	if got := f.scalar(t, "SELECT DISTINCT actor::text FROM app_"+f.key+"_sys.posting_entry"); got != salesA.String() {
		t.Fatalf("台账操作人应为发起人: %s", got)
	}
	c2, _ := f.doc(t, "expense_claim", "claim", rec{"department": "研发部", "year": 2026}, rec{"category": "差旅", "amount": "600"})
	err := run(c2, "approve")
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "预算余额不足") {
		t.Fatalf("超预算应失败: %v", err)
	}
	if got := f.scalar(t, "SELECT state FROM app_"+f.key+".expense_claim WHERE id = $1", c2); got != "draft" {
		t.Fatalf("单据状态应不变: %s", got)
	}
	c3, _ := f.doc(t, "expense_claim", "claim", rec{"department": "研发部", "year": 2026}, rec{"category": "培训", "amount": "1"})
	err = run(c3, "approve")
	if ce := contract.AsError(err); ce.Code != contract.CodeRuleViolated || ce.Message != "未找到对应的预算：研发部 2026 培训，无法预算占用" ||
		ce.Details["reason"] != "posting_target_missing" {
		t.Fatalf("预算未配置: %+v", err)
	}
	if err := f.transition(t, adminUser, "expense_claim", c1, "reverse"); err != nil {
		t.Fatal(err)
	}
	if got := f.scalar(t, "SELECT used::text FROM app_"+f.key+".budget"); got != "0.00" {
		t.Fatalf("冲销后已用 = %s", got)
	}
}

// TestPostingConcurrentStockOut：总量 100，两个事务同时各出库 60，只有一个成功，另一个报库存不足，余额 40。
func TestPostingConcurrentStockOut(t *testing.T) {
	f := newStockFixture(t)
	in, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "IN", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "100"})
	if err := f.transition(t, adminUser, "stock_in", in, "confirm"); err != nil {
		t.Fatal(err)
	}
	var outs []uuid.UUID
	for i := 0; i < 2; i++ {
		id, _ := f.doc(t, "stock_out", "stock_out", rec{"code": fmt.Sprint("OUT-", i), "warehouse": f.wh}, rec{"item": f.itemA, "qty": "60"})
		outs = append(outs, id)
	}
	errs := f.concurrently(t, outs, "stock_out", "confirm")
	var ok, short int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case codeOf(err) == contract.CodeRuleViolated && strings.Contains(err.Error(), "库存不足"):
			short++
		default:
			t.Errorf("意外错误: %v", err)
		}
	}
	if ok != 1 || short != 1 {
		t.Fatalf("成功 %d、库存不足 %d", ok, short)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "40.000" {
		t.Fatalf("余额 = %s", got)
	}
}

// TestPostingNoDeadlockCrossOrder：两张单据各含 A、B 两行但顺序相反，反复并发确认/新建余额，不出现死锁（40P01）。
func TestPostingNoDeadlockCrossOrder(t *testing.T) {
	f := newStockFixture(t)
	for round := 0; round < 5; round++ {
		batch := fmt.Sprint("B", round) // 每轮新批次：同时覆盖并发新建余额
		x, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "X", "warehouse": f.wh},
			rec{"item": f.itemA, "qty": "1", "batch_no": batch}, rec{"item": f.itemB, "qty": "1", "batch_no": batch})
		y, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "Y", "warehouse": f.wh},
			rec{"item": f.itemB, "qty": "2", "batch_no": batch}, rec{"item": f.itemA, "qty": "2", "batch_no": batch})
		for _, err := range f.concurrently(t, []uuid.UUID{x, y}, "stock_in", "confirm") {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "40P01" || err != nil && strings.Contains(err.Error(), "deadlock") {
				t.Fatalf("第 %d 轮出现死锁: %v", round, err)
			}
			if err != nil {
				t.Fatalf("第 %d 轮: %v", round, err)
			}
		}
		if got := f.scalar(t, "SELECT string_agg(qty::text, ',' ORDER BY qty) FROM app_"+f.key+".stock_balance WHERE batch_no = $1", batch); got != "3.000,3.000" {
			t.Fatalf("第 %d 轮余额 = %s", round, got)
		}
	}
}

// concurrently 用两个事务同时执行流转：都加载并持有单据行锁后再一起继续，提高交错概率。
func (e *testEnv) concurrently(t *testing.T, ids []uuid.UUID, object, tr string) []error {
	t.Helper()
	args := make([]string, len(ids))
	for i, id := range ids {
		var rv int64
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT row_version FROM app_"+e.key+"."+object+" WHERE id = $1", id).Scan(&rv)
		})
		args[i] = fmt.Sprintf(`{"id":%q,"row_version":%d}`, id, rv)
	}
	sp := e.specOf(t, object, tr)
	errs := make([]error, len(ids))
	g, ctx := run.WithContext(context.Background())
	start := make(chan struct{})
	for i := range ids {
		g.Go(fmt.Sprint("concurrent-", i), func(ctx context.Context) error {
			<-start
			_, errs[i] = sp.Handler(ctx, normalizedCall(principal(adminUser), sp.ID, []byte(args[i])))
			return nil
		})
	}
	_ = ctx
	close(start)
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	return errs
}

// TestPostingNoDeadlockAcrossWarehouses：两张单据在不同仓库、物料顺序相反，余额互不相同但汇总到同一组物料（item.on_hand），
// 并发确认不出现死锁（汇总父记录按 ID 顺序加锁）。
func TestPostingNoDeadlockAcrossWarehouses(t *testing.T) {
	f := newStockFixture(t)
	wh2 := f.seed(t, "warehouse", adminUser, rec{"name": "二号仓"})
	// 预先建余额：一号仓 A 先于 B，二号仓 B 先于 A（余额 ID 顺序与物料顺序相反）
	for _, p := range []struct{ wh, item uuid.UUID }{{f.wh, f.itemA}, {f.wh, f.itemB}, {wh2, f.itemB}, {wh2, f.itemA}} {
		d, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "INIT", "warehouse": p.wh}, rec{"item": p.item, "qty": "1"})
		if err := f.transition(t, adminUser, "stock_in", d, "confirm"); err != nil {
			t.Fatal(err)
		}
	}
	for round := 0; round < 6; round++ {
		x, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "X", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "1"}, rec{"item": f.itemB, "qty": "1"})
		y, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "Y", "warehouse": wh2}, rec{"item": f.itemB, "qty": "1"}, rec{"item": f.itemA, "qty": "1"})
		for _, err := range f.concurrently(t, []uuid.UUID{x, y}, "stock_in", "confirm") {
			if err != nil {
				t.Fatalf("第 %d 轮: %v", round, err)
			}
		}
	}
	if got := f.scalar(t, "SELECT on_hand::text FROM app_"+f.key+".item WHERE id = $1", f.itemA); got != "14.000" {
		t.Fatalf("on_hand = %s", got)
	}
}

// TestApprovalRecordCompositionLines：审批摘要包含组成明细（关系名为键，按 created_at、id 排序，最多 maxItems 行），
// 明细字段按同一可见范围裁剪：assignee 去掉敏感字段，self 按查看者读权限，title 不含明细（第 11.5.2 节第 10 条）。
func TestApprovalRecordCompositionLines(t *testing.T) {
	f := newPostingEnv(t)
	ctx := context.Background()
	claim := f.app.Object("expense_claim")
	id := f.seed(t, "expense_claim", salesA, rec{"department": "研发部", "year": 2026, "state": "draft"})
	for i, amt := range []string{"10", "20", "30", "40"} {
		f.seed(t, "expense_line", salesA, rec{"claim": id, "category": fmt.Sprint("C", i), "amount": amt, "note": "内部"})
	}
	other := f.seed(t, "expense_claim", salesA, rec{"department": "研发部", "year": 2026, "state": "draft"})
	f.seed(t, "expense_line", salesA, rec{"claim": other, "category": "X", "amount": "1"})

	lines := func(m map[string]any) []map[string]any {
		t.Helper()
		raw, ok := m["lines"].([]map[string]any)
		if !ok {
			t.Fatalf("摘要缺少 lines：%v", m)
		}
		return raw
	}
	m, err := f.svc.ApprovalRecord(ctx, principal(salesB), f.key, claim.ID, id, RecordViewAssignee)
	if err != nil {
		t.Fatal(err)
	}
	ls := lines(m)
	if len(ls) != 3 || ls[0]["category"] != "C0" || ls[2]["category"] != "C2" || ls[1]["amount"] != "20.00" {
		t.Fatalf("assignee 明细 = %v", ls)
	}
	if _, ok := ls[0]["note"]; ok {
		t.Fatalf("assignee 不应看到明细的敏感字段：%v", ls[0])
	}
	m, err = f.svc.ApprovalRecord(ctx, principal(salesB), f.key, claim.ID, id, RecordViewTitle)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m["lines"]; ok {
		t.Fatalf("title 摘要不含明细：%v", m)
	}
	f.svc.d.Decider = fakeDecider{readDeny: []string{"amount"}}
	m, err = f.svc.ApprovalRecord(ctx, principal(salesA), f.key, claim.ID, id, RecordViewSelf)
	if err != nil {
		t.Fatal(err)
	}
	ls = lines(m)
	if len(ls) != 3 || ls[0]["note"] != "内部" {
		t.Fatalf("self 明细 = %v", ls)
	}
	if _, ok := ls[0]["amount"]; ok {
		t.Fatalf("self 明细应按读权限隐藏字段：%v", ls[0])
	}
	m, err = f.svc.ApprovalRecord(ctx, principal(adminUser), f.key, claim.ID, id, RecordViewAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if ls = lines(m); len(ls) != 3 || ls[0]["note"] != "内部" || ls[0]["amount"] != "10.00" {
		t.Fatalf("admin 明细 = %v", ls)
	}
}

// TestPostingReverseRespectsConstraints：冲销同样在目标行上运行约束——入库后已部分出库，撤销入库会使库存为负，冲销失败并整体回滚。
func TestPostingReverseRespectsConstraints(t *testing.T) {
	f := newStockFixture(t)
	in, _ := f.doc(t, "stock_in", "stock_in", rec{"code": "IN", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "5"})
	if err := f.transition(t, adminUser, "stock_in", in, "confirm"); err != nil {
		t.Fatal(err)
	}
	out, _ := f.doc(t, "stock_out", "stock_out", rec{"code": "OUT", "warehouse": f.wh}, rec{"item": f.itemA, "qty": "3"})
	if err := f.transition(t, adminUser, "stock_out", out, "confirm"); err != nil {
		t.Fatal(err)
	}
	err := f.transition(t, adminUser, "stock_in", in, "unconfirm")
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "库存不足") {
		t.Fatalf("冲销导致负库存应失败: %v", err)
	}
	if got := f.scalar(t, "SELECT state FROM app_"+f.key+".stock_in WHERE id = $1", in); got != "confirmed" {
		t.Fatalf("单据状态应不变: %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.posting_entry WHERE source_id = $1 AND reversed_at IS NULL", in); got != "1" {
		t.Fatalf("台账应保持未冲销: %s", got)
	}
	if got := f.balance(t, f.itemA, f.wh); got != "2.000" {
		t.Fatalf("余额 = %s", got)
	}
}
