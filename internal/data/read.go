package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/store"
)

// reqCtx 是一次调用的身份与编译环境。
type reqCtx struct {
	app  *model.App
	call *contract.Call
	subj *model.Subject
	env  *query.Env
}

func (s *Service) newReqCtx(ctx context.Context, app *model.App, call *contract.Call) (*reqCtx, error) {
	if call.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "缺少调用者身份")
	}
	if s.d.Decider == nil {
		return nil, errors.New("未注入 Decider")
	}
	subj, err := s.d.Decider.Subject(ctx, app.Ref(), call.Principal)
	if err != nil {
		return nil, err
	}
	rc := &reqCtx{app: app, call: call, subj: subj}
	rc.env = &query.Env{App: app, User: subj, Now: s.d.Now(), Signer: s.d.Signer,
		Entries: func(ctx context.Context, o *model.Object, action, alias string) ([]model.Entry, error) {
			return s.d.Decider.Entries(ctx, app.Ref(), subj, o.Name, action, alias)
		}}
	return rc, nil
}

// systemSubject 是系统上下文的身份（第 7.3 节：system 用户、rol_admin、无部门）。
func systemSubject() *model.Subject {
	return &model.Subject{UserID: contract.SystemUserID.String(), RoleIDs: []string{store.RoleAdminID}, RoleNames: []string{"admin"},
		DeptIDs: []string{}, Admin: true}
}

// systemReqCtx 返回以系统上下文执行的请求环境。
func (s *Service) systemReqCtx(app *model.App, call *contract.Call) *reqCtx {
	subj := systemSubject()
	rc := &reqCtx{app: app, call: call, subj: subj}
	rc.env = &query.Env{App: app, User: subj, Now: s.d.Now(), Signer: s.d.Signer,
		Entries: func(context.Context, *model.Object, string, string) ([]model.Entry, error) {
			return []model.Entry{{}}, nil
		}}
	return rc
}

// session 返回事务的会话变量（第 4.2.3 节）。
func (rc *reqCtx) session() store.Session {
	depts := rc.subj.DeptIDs
	if depts == nil {
		depts = []string{}
	}
	// 业务管理员的全部只读在 RLS 中以 rol_admin 表达（第 8.10 节，ADR-240）；写权限仍按 Subject 的条目判定。
	return store.Session{UserID: rc.subj.UserID, RoleIDs: store.SessionRoleIDs(rc.subj.RoleIDs), DeptIDs: depts, RequestID: rc.call.RequestID}
}

// readTx 在只读事务中以 zeokeel_app_<key>_rw 执行查询（第 7.3 节第 4 步）。
func (s *Service) readTx(ctx context.Context, rc *reqCtx, fn func(ctx context.Context, tx pgx.Tx) error) error {
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: rc.app.RWRole(), Session: rc.session(), ReadOnly: true,
		StatementTimeout: queryStatementTimeout}, fn)
	return mapDBError(err)
}

func decodeArgs(call *contract.Call, v any) error {
	args := call.Args
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(args, v); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误："+err.Error())
	}
	return nil
}

func (s *Service) handleQuery(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req query.Request
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		rc, err := s.newReqCtx(ctx, app, call)
		if err != nil {
			return nil, err
		}
		var comps []*model.Composition
		req.Expand, comps = splitExpand(o, req.Expand)
		plan, err := query.CompileQuery(ctx, rc.env, o, &req)
		if err != nil {
			return nil, err
		}
		var page *query.Page
		err = s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return fmt.Errorf("执行查询: %w", err)
			}
			if page, err = plan.Collect(rows); err != nil {
				return err
			}
			return s.expandChildren(ctx, rc, tx, comps, page.Items)
		})
		if err != nil {
			return nil, err
		}
		s.auditRead(rc, o, plan.SensitiveFields, page.Items)
		if err := s.expandCrossApp(ctx, call.Principal, plan.CrossAppExpand(), page.Items); err != nil {
			return nil, err
		}
		return &contract.Result{Value: page}, nil
	}
}

func (s *Service) handleGet(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req query.GetRequest
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		rc, err := s.newReqCtx(ctx, app, call)
		if err != nil {
			return nil, err
		}
		var comps []*model.Composition
		req.Expand, comps = splitExpand(o, req.Expand)
		plan, err := query.CompileGet(ctx, rc.env, o, &req)
		if err != nil {
			return nil, err
		}
		var page *query.Page
		err = s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return fmt.Errorf("执行查询: %w", err)
			}
			if page, err = plan.Collect(rows); err != nil || len(page.Items) == 0 {
				return err
			}
			if err := s.backfillGet(ctx, rc, tx, o, req.Fields, page.Items[0]); err != nil {
				return err
			}
			return s.expandChildren(ctx, rc, tx, comps, page.Items)
		})
		if err != nil {
			return nil, err
		}
		if len(page.Items) == 0 {
			return nil, contract.Errorf(contract.CodeNotFound, "记录不存在或无权读取")
		}
		s.auditRead(rc, o, plan.SensitiveFields, page.Items)
		if err := s.expandCrossApp(ctx, call.Principal, plan.CrossAppExpand(), page.Items); err != nil {
			return nil, err
		}
		return &contract.Result{Value: page.Items[0]}, nil
	}
}

func (s *Service) handleAggregate(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req query.AggRequest
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		rc, err := s.newReqCtx(ctx, app, call)
		if err != nil {
			return nil, err
		}
		plan, err := query.CompileAggregate(ctx, rc.env, o, &req)
		if err != nil {
			return nil, err
		}
		var res *query.AggResult
		err = s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return fmt.Errorf("执行聚合: %w", err)
			}
			res, err = plan.Collect(rows)
			return err
		})
		if err != nil {
			return nil, err
		}
		return &contract.Result{Value: res}, nil
	}
}

// splitExpand 把 expand 中的组成关系名拆出（ADR-060：明细作为第二条查询读取），其余仍为关联字段。
func splitExpand(o *model.Object, expand []string) ([]string, []*model.Composition) {
	if len(o.Compositions) == 0 {
		return expand, nil
	}
	var refs []string
	var comps []*model.Composition
	for _, n := range expand {
		if c := o.Composition(n); c != nil && o.Field(n) == nil {
			if !slices.Contains(comps, c) {
				comps = append(comps, c)
			}
			continue
		}
		refs = append(refs, n)
	}
	return refs, comps
}

// expandChildren 为 items 读取组成明细（每个关系一条查询，套用明细读谓词），以关系名为键写入明细数组；
// 对明细没有读权限时省略该键。
func (s *Service) expandChildren(ctx context.Context, rc *reqCtx, tx pgx.Tx, comps []*model.Composition, items []map[string]any) error {
	if len(comps) == 0 || len(items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if id, ok := it["id"].(string); ok {
			ids = append(ids, id)
		}
	}
	for _, rel := range comps {
		plan, err := query.CompileChildren(ctx, rc.env, rel, ids)
		if err != nil {
			if ce := contract.AsError(err); ce.Code == contract.CodeForbidden {
				continue
			}
			return err
		}
		rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
		if err != nil {
			return fmt.Errorf("读取明细 %s: %w", rel.Name, err)
		}
		page, err := plan.Collect(rows)
		if err != nil {
			return err
		}
		byParent := map[string][]any{}
		for _, c := range page.Items {
			p, _ := c[rel.FK].(string)
			byParent[p] = append(byParent[p], c)
		}
		for _, it := range items {
			id, _ := it["id"].(string)
			ls := byParent[id]
			if ls == nil {
				ls = []any{}
			}
			it[rel.Name] = ls
		}
	}
	return nil
}

// auditRead 读取了敏感字段时记录字段级访问（第 7.3 节第 6 步，异步批量写入）。
func (s *Service) auditRead(rc *reqCtx, o *model.Object, sensitive []string, items []map[string]any) {
	if s.d.ReadAudit == nil || len(sensitive) == 0 || len(items) == 0 {
		return
	}
	var ids []uuid.UUID
	var reads []string
	for _, it := range items {
		if id, err := uuid.Parse(fmt.Sprint(it["id"])); err == nil {
			ids = append(ids, id)
		}
	}
	for _, fid := range sensitive {
		f := fieldByID(o, fid)
		if f == nil {
			continue
		}
		for _, it := range items {
			if _, ok := it[f.Name]; ok {
				reads = append(reads, fid)
				break
			}
		}
	}
	if len(reads) == 0 {
		return
	}
	p := rc.call.Principal
	s.d.ReadAudit.Record(ReadAudit{App: rc.app.Ref(), At: s.d.Now(), UserID: p.UserID, ClientID: p.ClientID, Channel: p.Channel,
		CapabilityID: rc.call.CapabilityID, ObjectID: o.ID, RecordIDs: ids, FieldReads: reads, TraceID: rc.call.RequestID})
}

func fieldByID(o *model.Object, id string) *model.Field {
	for _, f := range o.AllFields() {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// mapDBError 把数据库错误映射为对外错误；其他错误原样返回（registry 映射为 internal）。
func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case pgerrcode.QueryCanceled:
			e := contract.Wrap(contract.CodeUnavailable, err, "查询超时，请缩小范围后重试")
			e.Retryable = true
			return e
		case pgerrcode.UniqueViolation:
			return contract.Wrap(contract.CodeConflict, err, "数据已存在（唯一约束冲突）")
		case pgerrcode.ForeignKeyViolation:
			return contract.Wrap(contract.CodeValidationFailed, err, "引用的记录不存在")
		case pgerrcode.SerializationFailure, pgerrcode.DeadlockDetected, pgerrcode.LockNotAvailable:
			e := contract.Wrap(contract.CodeConflict, err, "并发冲突，请重试")
			e.Retryable = true
			return e
		}
	}
	return err
}

// backfillGet 对 _calc_rev 落后于对象 CalcRev 的行，现场计算处于 backfilling 状态的公式与汇总字段，以及依赖这些汇总的公式，
// 写入 item（第 6.11.1 节第 4 条）。只覆盖请求的、对当前用户可读的字段。汇总在系统上下文中用 SELECT 计算
// （只读事务不能调用会 UPDATE 的汇总函数；不受当前用户行级范围影响，软删除的子记录不计入，第 5.5.6 节），之后恢复用户会话。
func (s *Service) backfillGet(ctx context.Context, rc *reqCtx, tx pgx.Tx, o *model.Object, fields []string, item map[string]any) error {
	var rollups []*model.Field
	targets := map[string]bool{}
	for _, f := range o.Fields {
		if f.Backfilling && (f.Formula != "" || f.Rollup != nil) {
			targets[f.Name] = true
			if f.Rollup != nil {
				rollups = append(rollups, f)
			}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	id, err := uuid.Parse(fmt.Sprint(item["id"]))
	if err != nil {
		return nil
	}
	var rev int
	if err := tx.QueryRow(ctx, "SELECT t._calc_rev FROM "+query.Ident(rc.app.Schema(), o.Name)+" t WHERE t.id = $1", id).Scan(&rev); err != nil {
		return fmt.Errorf("读取计算版本: %w", err)
	}
	if rev >= o.CalcRev {
		return nil
	}
	raw, err := s.recordWithRollups(ctx, rc, tx, o, rollups, id)
	if err != nil {
		return err
	}
	rec, err := query.RecordJSON(o, raw)
	if err != nil {
		return err
	}
	if err := s.loadLinks(ctx, tx, rc.app, o, id, rec); err != nil {
		return err
	}
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT transaction_timestamp()").Scan(&now); err != nil {
		return err
	}
	euser := &expr.User{ID: rc.subj.UserID, Roles: rc.subj.RoleNames, Departments: rc.subj.DeptIDs, PrimaryDepartment: rc.subj.PrimaryDept, Level: rc.subj.Level,
		Company: rc.subj.PrimaryCompany, Companies: rc.subj.CompanyIDs}
	c := calc.New(s.d.Expr, rc.app.Location())
	if len(rollups) > 0 {
		names := make([]string, len(rollups))
		for i, f := range rollups {
			names[i] = f.Name
		}
		deps, _, err := c.FormulasDependingOn(ctx, o, rec, names, euser, now)
		if err != nil {
			return err
		}
		for _, n := range deps {
			targets[n] = true
		}
	}
	if _, err := c.Formulas(ctx, o, rec, euser, now); err != nil {
		return err
	}
	vis, err := s.readableFields(ctx, &wctx{reqCtx: rc, tx: tx, o: o}, id)
	if err != nil {
		return err
	}
	for _, f := range o.Fields {
		if !targets[f.Name] || !vis[f.Name] || (len(fields) > 0 && !slices.Contains(fields, f.Name)) {
			continue
		}
		if v := rec[f.Name]; v != nil {
			item[f.Name] = v
		} else {
			delete(item, f.Name)
		}
	}
	return nil
}

// recordWithRollups 读取记录的 JSON（to_jsonb），并以现场计算的汇总值覆盖 rollups 中的字段。
// 有汇总时在系统上下文中读取，之后恢复用户会话变量。
func (s *Service) recordWithRollups(ctx context.Context, rc *reqCtx, tx pgx.Tx, o *model.Object, rollups []*model.Field, id uuid.UUID) ([]byte, error) {
	sel := "to_jsonb(t)"
	args := []any{id}
	for _, f := range rollups {
		e, a, err := s.rollupExpr(rc.app, f, len(args)+1)
		if err != nil {
			return nil, err
		}
		args = append(args, a...)
		args = append(args, f.Name)
		sel += fmt.Sprintf(" || jsonb_build_object($%d::text, %s)", len(args), e)
	}
	sqlText := "SELECT " + sel + " FROM " + query.Ident(rc.app.Schema(), o.Name) + " t WHERE t.id = $1"
	if len(rollups) == 0 {
		var raw []byte
		return raw, tx.QueryRow(ctx, sqlText, args...).Scan(&raw)
	}
	if err := setSession(ctx, tx, contract.SystemUserID.String(), []string{store.RoleAdminID}, nil); err != nil {
		return nil, fmt.Errorf("切换系统上下文: %w", err)
	}
	var raw []byte
	qerr := tx.QueryRow(ctx, sqlText, args...).Scan(&raw)
	sess := rc.session()
	if err := setSession(ctx, tx, sess.UserID, sess.RoleIDs, sess.DeptIDs); err != nil {
		return nil, errors.Join(qerr, fmt.Errorf("恢复会话变量: %w", err))
	}
	if qerr != nil {
		return nil, fmt.Errorf("现场计算汇总: %w", qerr)
	}
	return raw, nil
}

// rollupExpr 返回汇总字段 f 的值的 SQL 标量子查询（与迁移引擎生成的汇总函数同义，第 7.7 节）：
// 父记录 ID 为 $1，过滤条件的参数从 $argStart 起编号。count、sum 无子记录时为 0；结果按父字段的类型与小数位转换。
func (s *Service) rollupExpr(app *model.App, f *model.Field, argStart int) (string, []any, error) {
	r := f.Rollup
	child := app.Object(r.Child)
	if child == nil {
		return "", nil, fmt.Errorf("汇总 %s 的子对象 %s 不存在", f.Name, r.Child)
	}
	agg := "count(*)"
	if r.Aggregate != "count" {
		switch r.Aggregate {
		case "sum", "min", "max", "avg":
		default:
			return "", nil, fmt.Errorf("汇总 %s 的函数 %q 不受支持", f.Name, r.Aggregate)
		}
		agg = r.Aggregate + "(c." + query.Ident(r.Field) + ")"
	}
	where := "c." + query.Ident(r.ChildRef) + " = $1 AND c.deleted_at IS NULL"
	var args []any
	if r.Filter != "" {
		env, err := s.d.Expr.Env(expr.RollupFilterDecls(calc.Record(child)), app.Location())
		if err != nil {
			return "", nil, err
		}
		prog, err := env.Compile(r.Filter, expr.BoolResult)
		if err != nil {
			return "", nil, fmt.Errorf("汇总 %s 的 filter：%w", f.Name, err)
		}
		frag, err := sqlgen.Translate(prog, sqlgen.Options{Mode: sqlgen.RollupFilter, Alias: "c", AppKey: app.SK(), TimeZone: app.TimeZone,
			ArgOffset: argStart - 1, Columns: func(name string) (sqlgen.Column, bool) {
				cf := child.Field(name)
				if cf == nil || !cf.Type.HasColumn() {
					return sqlgen.Column{}, false
				}
				return sqlgen.Column{Name: cf.Name, Type: string(cf.Type)}, true
			}})
		if err != nil {
			return "", nil, fmt.Errorf("汇总 %s 的 filter：%w", f.Name, err)
		}
		where += " AND (" + frag.SQL + ")"
		args = frag.Args
	}
	sub := "(SELECT " + agg + " FROM " + query.Ident(app.Schema(), child.Name) + " c WHERE " + where + ")"
	if r.Aggregate == "count" || r.Aggregate == "sum" {
		sub = "coalesce(" + sub + ", 0)"
	}
	switch {
	case f.Type.DecimalString() || f.Type == model.TypePercent:
		sub = fmt.Sprintf("round((%s)::numeric, %d)", sub, f.Scale)
	case f.Type == model.TypeInteger:
		sub = "(" + sub + ")::bigint"
	}
	return sub, args, nil
}
