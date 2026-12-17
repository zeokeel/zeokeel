package data

// 组成写（主从单据，ADR-060、061，规格第 7.5.1 节）。
//
// 对 m2-posting（过账、转换）提供的接口，均在同一写事务 w 内调用：
//
//	// 组成创建：以 w 当前身份创建 o 的记录及其明细（children 为各组成关系的新增行），走完整写入管道
//	// （判权、默认值、带值、公式、校验、约束、延迟汇总、历史与事件），返回新记录 id 与最终记录（含汇总后的值）。
//	// o 可以不是 w.o（转换的目标对象）；调用结束后 w.o 恢复原值。
//	func (s *Service) createComposite(ctx context.Context, w *wctx, o *model.Object, values map[string]any, children []compositeIn) (uuid.UUID, map[string]any, error)
//
//	// 系统身份下对已加锁的记录 old 做增量与赋值：inc 为 字段 → 十进制字符串（SQL 中 numeric 相加，按列小数位舍入），
//	// set 为 字段 → JSON 值。之后重算公式、运行 constraints（失败返回 rule_violated）、汇总、
//	// 写历史（action 如 posting / posting_reverse / conversion）与 record.updated 事件，返回新记录。
//	func (s *Service) systemPatch(ctx context.Context, w *wctx, o *model.Object, old map[string]any, inc map[string]string, set map[string]any, action string) (map[string]any, error)
//
//	// 对象级约束（ADR-063）：在 cur 上求值 o.Constraints（old 为变化前，新建时传 nil），
//	// 所需 ref / parent / children 自动预取；失败返回 422 rule_violated（业务文案）。
//	func (s *Service) constraints(ctx context.Context, w *wctx, o *model.Object, old, cur map[string]any) error
//
//	// 跨对象预取（ADR-062）：按 o.RefDeps 与带值字段为 recs 批量读取 ref 目标记录到 w.refCache
//	// （每个目标对象一条查询，系统上下文、不加锁）。之后 s.refsFor(w, o, rec) 取 ref 变量的值。
//	func (s *Service) loadRefs(ctx context.Context, w *wctx, o *model.Object, recs []map[string]any) error
//
// 明细输入：compositeIn{rel: o.Composition("lines"), items: []childItem{{values: map[string]any{...}, index: 0}, ...}}；
// 新增行不带 id。wctx.postings（write.go）由 m2-posting 改为具体类型。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// maxCompositeItems 是一次请求中全部组成关系的明细行数上限（ADR-061；更多行请分批 update）。
const maxCompositeItems = 500

// compositeIn 是一个组成关系的明细输入。
type compositeIn struct {
	rel   *model.Composition
	items []childItem
}

// childItem 是一行明细：新增（id 为空）、修改（id，可带 row_version）或删除（id + _delete）。
type childItem struct {
	id         *uuid.UUID
	rowVersion *int64
	values     map[string]any
	del        bool
	index      int // 请求数组中的下标（错误路径 lines[i].field）
}

// composedCtx 是组成写中正在写明细的父记录（ADR-061）：明细对父的汇总延迟到 flushDeferred 一次刷新。
type composedCtx struct {
	parent    *model.Object
	id        uuid.UUID          // 正在写明细的父记录 ID
	ids       map[uuid.UUID]bool // 父记录 ID（父删除级联时可有多个）
	parentRec map[string]any     // 父记录当前值：明细规则中的 parent、带值来源
	deferred  map[*model.Field]bool
	// drop 为 true 时延迟的汇总直接丢弃（父记录正在被删除）。
	drop bool
}

// covers 报告汇总目标 (p, id) 是否属于本次组成写的父记录。
func (c *composedCtx) covers(p *model.Object, id uuid.UUID) bool {
	return c != nil && c.parent == p && c.ids[id]
}

// composedChild 报告当前是否在组成模式下写明细对象 o。
func (w *wctx) composedChild(o *model.Object) bool {
	return w.composed != nil && o.Parent != nil && o.Parent.Parent == w.composed.parent
}

// splitComposite 从 create / update 的参数中拆出组成数组（会从 args 中删除这些键），校验形状、maxItems 与单请求上限。
// update 为 false（新建）时明细不得带 id、row_version、_delete。
func splitComposite(o *model.Object, args map[string]any, update bool) ([]compositeIn, error) {
	var out []compositeIn
	total := 0
	for _, rel := range o.Compositions {
		raw, ok := args[rel.Name]
		if !ok {
			continue
		}
		delete(args, rel.Name)
		arr, ok := raw.([]any)
		if !ok {
			return nil, contract.Errorf(contract.CodeInvalidInput, "%s 必须是数组", rel.Name)
		}
		if total += len(arr); total > maxCompositeItems {
			return nil, contract.Errorf(contract.CodeInvalidInput, "一次最多提交 %d 行明细，请分批保存", maxCompositeItems)
		}
		if !update && rel.Max > 0 && len(arr) > rel.Max {
			e := contract.Errorf(contract.CodeValidationFailed, "%s最多 %d 行", relTitle(rel), rel.Max)
			e.FieldErrors = []contract.FieldError{{Field: rel.Name, Reason: "FieldValueTooMany", Message: e.Message}}
			return nil, e
		}
		in := compositeIn{rel: rel}
		for i, v := range arr {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%s 必须是对象", childErrPath(rel.Name, i, ""))
			}
			it := childItem{index: i, values: map[string]any{}}
			for k, x := range m {
				switch k {
				case "id", "row_version", "_delete":
					if !update {
						return nil, contract.Errorf(contract.CodeInvalidInput, "%s：新建单据时明细不能带 %s", childErrPath(rel.Name, i, ""), k)
					}
				}
				switch k {
				case "id":
					id, err := uuid.Parse(fmt.Sprint(x))
					if err != nil {
						return nil, contract.Errorf(contract.CodeInvalidInput, "%s 不是合法的 UUID", childErrPath(rel.Name, i, "id"))
					}
					it.id = &id
				case "row_version":
					n, err := toInt64(x)
					if err != nil {
						return nil, contract.Errorf(contract.CodeInvalidInput, "%s 不是整数", childErrPath(rel.Name, i, "row_version"))
					}
					it.rowVersion = &n
				case "_delete":
					b, ok := x.(bool)
					if !ok {
						return nil, contract.Errorf(contract.CodeInvalidInput, "%s 必须是布尔值", childErrPath(rel.Name, i, "_delete"))
					}
					it.del = b
				default:
					it.values[k] = x
				}
			}
			if it.del && it.id == nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%s：删除明细需要 id", childErrPath(rel.Name, i, ""))
			}
			in.items = append(in.items, it)
		}
		out = append(out, in)
	}
	return out, nil
}

func toInt64(x any) (int64, error) {
	switch n := x.(type) {
	case json.Number:
		return n.Int64()
	case float64:
		if n == float64(int64(n)) {
			return int64(n), nil
		}
	case int64:
		return n, nil
	case int:
		return int64(n), nil
	}
	return 0, fmt.Errorf("不是整数: %v", x)
}

func relTitle(rel *model.Composition) string {
	if rel.Title != "" {
		return rel.Title
	}
	return rel.Name
}

// childErrPath 返回明细字段的错误路径 <关系>[i].<字段>（字段为空时为 <关系>[i]）。
func childErrPath(rel string, i int, field string) string {
	p := rel + "[" + strconv.Itoa(i) + "]"
	if field != "" {
		p += "." + field
	}
	return p
}

// childErr 把明细第 i 行的错误改写为带路径的错误：字段错误加前缀，消息带业务行号；非 contract 错误原样返回。
func childErr(err error, rel *model.Composition, i int) error {
	var ce *contract.Error
	if err == nil || !errors.As(err, &ce) {
		return err
	}
	out := *ce
	out.Message = fmt.Sprintf("%s第 %d 行：%s", relTitle(rel), i+1, ce.Message)
	out.FieldErrors = nil
	for _, fe := range ce.FieldErrors {
		fe.Field = childErrPath(rel.Name, i, fe.Field)
		out.FieldErrors = append(out.FieldErrors, fe)
	}
	if len(out.FieldErrors) == 0 {
		out.FieldErrors = []contract.FieldError{{Field: childErrPath(rel.Name, i, ""), Reason: "FieldValueInvalid", Message: ce.Message}}
	}
	return &out
}

// composedEntries 返回组成模式下明细的权限条目：父记录的 create / update 已在父的第 2、3 步判定，这里只取字段限制
// （明细 update 条目，没有时取 read 条目；都没有时不限制字段）。
func (s *Service) composedEntries(ctx context.Context, w *wctx, child *model.Object) ([]model.Entry, error) {
	for _, a := range []string{"update", "read"} {
		es, err := s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, child.Name, a, "t")
		if err != nil {
			return nil, err
		}
		if len(es) > 0 {
			return es, nil
		}
	}
	return []model.Entry{{}}, nil
}

// childFK 处理明细请求中的父外键：组成模式下由系统填写，请求中带了其他值时报错；
// 独立写明细时不允许修改（不能把明细移到其他单据）。
func childFK(o *model.Object, values, old map[string]any, parentID *uuid.UUID) error {
	rel := o.Parent
	v, ok := values[rel.FK]
	if !ok {
		return nil
	}
	want := ""
	switch {
	case parentID != nil:
		want = parentID.String()
	case old != nil:
		want = fmt.Sprint(old[rel.FK])
	default:
		return nil // 独立新建：由请求指定所属单据
	}
	if fmt.Sprint(v) != want {
		e := contract.Errorf(contract.CodeForbidden, "明细所属的%s不能修改", relParentTitle(rel))
		e.FieldErrors = []contract.FieldError{{Field: rel.FK, Reason: "FieldValueForbidden", Message: e.Message}}
		return e
	}
	delete(values, rel.FK)
	return nil
}

func relParentTitle(rel *model.Composition) string {
	if rel.Parent != nil && rel.Parent.Title != "" {
		return rel.Parent.Title
	}
	return "单据"
}

// writeChildren 在组成模式下写父记录 parentID 的明细：每个关系先删除、再修改、最后新增（ADR-061）。
// 明细对父的汇总记入返回的 composedCtx，由 flushDeferred 一次刷新。
func (s *Service) writeChildren(ctx context.Context, w *wctx, parent *model.Object, parentID uuid.UUID, parentRec map[string]any, in []compositeIn) (*composedCtx, map[string][3]int, error) {
	cc := &composedCtx{parent: parent, id: parentID, ids: map[uuid.UUID]bool{parentID: true}, parentRec: parentRec, deferred: map[*model.Field]bool{}}
	savedO, savedC := w.o, w.composed
	defer func() { w.o, w.composed = savedO, savedC }()
	w.composed = cc
	stats := map[string][3]int{} // 关系名 → {新增, 修改, 删除}
	for _, ci := range in {
		child := ci.rel.Child
		if child == nil {
			return nil, nil, fmt.Errorf("组成关系 %s 的明细对象未链接", ci.rel.Name)
		}
		w.o = child
		var st [3]int
		// 跨对象预取：全部新增与修改行一次批量读取 ref 目标（避免 N+1）
		var recs []map[string]any
		for _, it := range ci.items {
			if !it.del {
				recs = append(recs, it.values)
			}
		}
		if err := s.loadRefs(ctx, w, child, recs); err != nil {
			return nil, nil, err
		}
		for _, it := range ci.items {
			if it.del {
				if _, err := s.opDelete(ctx, w, *it.id, it.rowVersion); err != nil {
					return nil, nil, childErr(err, ci.rel, it.index)
				}
				st[2]++
			}
		}
		for _, it := range ci.items {
			if it.id != nil && !it.del {
				if _, err := s.opUpdate(ctx, w, *it.id, it.rowVersion, it.values); err != nil {
					return nil, nil, childErr(err, ci.rel, it.index)
				}
				st[1]++
			}
		}
		for _, it := range ci.items {
			if it.id == nil {
				if _, err := s.opCreate(ctx, w, it.values); err != nil {
					return nil, nil, childErr(err, ci.rel, it.index)
				}
				st[0]++
			}
		}
		stats[ci.rel.Name] = st
	}
	return cc, stats, nil
}

// flushDeferred 以 "静默" 方式刷新组成写延迟的父汇总（ADR-061）：调用汇总函数、重算依赖汇总的公式并写回，
// 不写 recalc 历史、不递增 row_version；返回刷新后的父记录（没有延迟的汇总时返回 nil）。
func (s *Service) flushDeferred(ctx context.Context, w *wctx, cc *composedCtx, id uuid.UUID) (map[string]any, error) {
	if cc == nil || cc.drop || len(cc.deferred) == 0 {
		return nil, nil
	}
	p := cc.parent
	var names []string
	for _, f := range p.Fields {
		if cc.deferred[f] {
			names = append(names, f.Name)
		}
	}
	var after map[string]any
	err := s.systemContext(ctx, w, func() error {
		for _, f := range p.Fields {
			if !cc.deferred[f] {
				continue
			}
			if _, err := w.tx.Exec(ctx, "SELECT "+query.Ident(w.app.SysSchema(), f.Rollup.Function)+"($1)", id); err != nil {
				return fmt.Errorf("汇总 %s.%s: %w", p.Name, f.Name, err)
			}
		}
		var raw []byte
		if err := w.tx.QueryRow(ctx, "SELECT to_jsonb(t) FROM "+query.Ident(w.app.Schema(), p.Name)+" t WHERE t.id = $1", id).Scan(&raw); err != nil {
			return fmt.Errorf("重新读取父记录 %s: %w", p.Name, err)
		}
		var err error
		if after, err = query.RecordJSON(p, raw); err != nil {
			return err
		}
		recomputed, _, err := w.calc.FormulasDependingOn(ctx, p, after, names, w.euser, w.now)
		if err != nil {
			return err
		}
		if len(recomputed) > 0 {
			return s.setColumns(ctx, w, p, id, after, recomputed)
		}
		return nil
	})
	cc.deferred = map[*model.Field]bool{}
	w.refCache.invalidate(p, id)
	return after, err
}

// mergeFlushed 把刷新后的汇总与公式值并入 cur（保留 cur 中的关联值）。
func mergeFlushed(p *model.Object, cur, after map[string]any) {
	if after == nil {
		return
	}
	for _, f := range p.Fields {
		if f.Rollup == nil && f.Formula == "" {
			continue
		}
		if v, ok := after[f.Name]; ok {
			cur[f.Name] = v
		} else {
			delete(cur, f.Name)
		}
	}
}

// checkItems 检查父记录 id 在关系 rels 上的明细行数（minItems / maxItems，ADR-060）。在系统上下文中计数。
func (s *Service) checkItems(ctx context.Context, w *wctx, rels []*model.Composition, id uuid.UUID) error {
	var errs []contract.FieldError
	err := s.systemContext(ctx, w, func() error {
		for _, rel := range rels {
			if rel.Min <= 0 && rel.Max <= 0 {
				continue
			}
			var n int
			if err := w.tx.QueryRow(ctx, "SELECT count(*) FROM "+query.Ident(w.app.Schema(), rel.ChildName)+" c WHERE c."+query.Ident(rel.FK)+
				" = $1 AND c.deleted_at IS NULL", id).Scan(&n); err != nil {
				return fmt.Errorf("统计明细 %s: %w", rel.Name, err)
			}
			switch {
			case rel.Min > 0 && n < rel.Min:
				errs = append(errs, contract.FieldError{Field: rel.Name, Reason: "FieldValueRequired", Message: fmt.Sprintf("%s至少需要 %d 行", relTitle(rel), rel.Min)})
			case rel.Max > 0 && n > rel.Max:
				errs = append(errs, contract.FieldError{Field: rel.Name, Reason: "FieldValueTooMany", Message: fmt.Sprintf("%s最多 %d 行", relTitle(rel), rel.Max)})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(errs) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "校验失败：%s", errs[0].Message)
		e.FieldErrors = errs
		return e
	}
	return nil
}

// editableWhen 在父记录 parentRec 上求值组成关系的 editableWhen（变量 self、user、now）；为假时不允许修改明细。
func (s *Service) editableWhen(ctx context.Context, w *wctx, rel *model.Composition, parentRec map[string]any) error {
	if rel.EditableWhen == "" || rel.Parent == nil {
		return nil
	}
	env, err := s.d.Expr.Env(expr.ConditionDecls(calc.Record(rel.Parent)), w.app.Location())
	if err != nil {
		return err
	}
	p, err := env.Compile(rel.EditableWhen, expr.BoolResult)
	if err != nil {
		return fmt.Errorf("组成关系 %s 的 editableWhen：%w", rel.Name, err)
	}
	self, err := w.calc.Self(rel.Parent, parentRec)
	if err != nil {
		return err
	}
	ok, err := p.EvalBool(ctx, expr.Activation{Self: self, User: w.euser, Now: w.now, Org: s.d.Org})
	if err != nil || !ok {
		return contract.Errorf(contract.CodeRuleViolated, "%s当前状态下不能修改%s", relParentTitle(rel), relTitle(rel))
	}
	return nil
}

// childParentID 读取明细记录 id 的父记录 ID（不加锁、系统上下文；随后先锁父再锁明细，与组成写的加锁顺序一致）。
func (s *Service) childParentID(ctx context.Context, w *wctx, child *model.Object, id uuid.UUID, deleted bool) (uuid.UUID, error) {
	var pid *uuid.UUID
	del := "IS NULL"
	if deleted {
		del = "IS NOT NULL"
	}
	err := s.systemContext(ctx, w, func() error {
		return w.tx.QueryRow(ctx, "SELECT c."+query.Ident(child.Parent.FK)+" FROM "+query.Ident(w.app.Schema(), child.Name)+
			" c WHERE c.id = $1 AND c.deleted_at "+del, id).Scan(&pid)
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && pid == nil) {
		return uuid.Nil, contract.Errorf(contract.CodeNotFound, "记录不存在或无权读取")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("读取明细所属单据: %w", err)
	}
	return *pid, nil
}

// loadChild 在组成模式下加载父记录 w.composed.id 的明细 id 并加锁（不属于该父记录时为 not_found，防止越权指向其他单据的明细）。
// 权限已由父记录判定；字段限制由 composedEntries 给出。
func (s *Service) loadChild(ctx context.Context, w *wctx, id uuid.UUID, deleted bool) (*loaded, error) {
	o := w.o
	del := "IS NULL"
	if deleted {
		del = "IS NOT NULL"
	}
	var raw []byte
	err := s.systemContext(ctx, w, func() error {
		return w.tx.QueryRow(ctx, "SELECT to_jsonb(t) FROM "+query.Ident(w.app.Schema(), o.Name)+" t WHERE t.id = $1 AND t."+query.Ident(o.Parent.FK)+
			" = $2 AND t.deleted_at "+del+" FOR UPDATE", id, w.composed.id).Scan(&raw)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "明细不存在或不属于该%s", relParentTitle(o.Parent))
	}
	if err != nil {
		return nil, fmt.Errorf("加载明细: %w", err)
	}
	rec, err := query.RecordJSON(o, raw)
	if err != nil {
		return nil, err
	}
	if err := s.loadLinks(ctx, w.tx, w.app, o, id, rec); err != nil {
		return nil, err
	}
	w.ids = append(w.ids, id)
	return &loaded{rec: rec}, nil
}

// lockParent 是独立写明细（非组成模式，<app>.<child>.create/update/delete）的父记录检查（ADR-060）：
// 按父读谓词加锁并要求父 update 权限（含 when）、检查审批锁与 editableWhen。返回父记录。
func (s *Service) lockParent(ctx context.Context, w *wctx, child *model.Object, parentID uuid.UUID) (map[string]any, error) {
	rel := child.Parent
	if rel.Parent == nil {
		return nil, fmt.Errorf("明细 %s 的父对象未链接", child.Name)
	}
	saved := w.o
	w.o = rel.Parent
	defer func() { w.o = saved }()
	l, err := s.load(ctx, w, parentID, "update", false)
	if err != nil {
		if ce := contract.AsError(err); ce.Code == contract.CodeForbidden {
			return nil, contract.Errorf(contract.CodeForbidden, "无权修改所属%s的明细", relParentTitle(rel))
		}
		return nil, err
	}
	if err := s.checkLock(ctx, w, parentID); err != nil {
		return nil, err
	}
	if err := s.editableWhen(ctx, w, rel, l.rec); err != nil {
		return nil, err
	}
	return l.rec, nil
}

// bumpParent 独立写明细后递增父记录的 row_version 并更新 updated_at / updated_by（ADR-060：并发编辑同一单据会收到版本冲突）。
func (s *Service) bumpParent(ctx context.Context, w *wctx, rel *model.Composition, parentID uuid.UUID) error {
	if _, err := w.tx.Exec(ctx, "UPDATE "+query.Ident(w.app.Schema(), rel.ParentName)+
		" AS t SET row_version = t.row_version + 1, updated_at = now(), updated_by = $2 WHERE t.id = $1", parentID, w.actor); err != nil {
		return fmt.Errorf("更新所属单据版本: %w", err)
	}
	if rel.Parent != nil {
		w.refCache.invalidate(rel.Parent, parentID)
	}
	return nil
}

// restoreChildren 恢复父记录 id 被级联删除的组成明细：deleted_at 与父原删除时间相同的行（第 7.8 节）。
// 明细对父的汇总延迟后一次刷新，返回刷新后的父记录。
func (s *Service) restoreChildren(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID, deletedAt any) (map[string]any, error) {
	if len(o.Compositions) == 0 || deletedAt == nil {
		return nil, nil
	}
	cc := &composedCtx{parent: o, id: id, ids: map[uuid.UUID]bool{id: true}, deferred: map[*model.Field]bool{}}
	saved := w.composed
	w.composed = cc
	err := s.systemContext(ctx, w, func() error {
		for _, rel := range o.Compositions {
			rows, err := w.tx.Query(ctx, "SELECT c.id FROM "+query.Ident(w.app.Schema(), rel.ChildName)+" c WHERE c."+query.Ident(rel.FK)+
				" = $1 AND c.deleted_at = $2::timestamptz ORDER BY c.id FOR UPDATE", id, fmt.Sprint(deletedAt))
			if err != nil {
				return fmt.Errorf("查询明细 %s: %w", rel.Name, err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			for _, cid := range ids {
				old, cur, err := s.update(ctx, w, rel.Child, cid, nil, nil, "deleted_at = NULL, deleted_by = NULL", w.actor, false)
				if err != nil {
					return err
				}
				if err := s.afterWrite(ctx, w, rel.Child, evt{action: "restore", event: "restored", id: cid, old: old, cur: cur, actor: w.actor,
					data: viaData(o, id)}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	w.composed = saved
	if err != nil {
		return nil, err
	}
	return s.flushDeferred(ctx, w, cc, id)
}

// viaData 是明细事件 data 中的 via：经由哪条父记录写入。
func viaData(parent *model.Object, id uuid.UUID) map[string]any {
	return map[string]any{"via": map[string]any{"object": parent.Name, "id": id.String()}}
}

// createComposite 以 w 当前身份创建 o 的记录及其明细（供转换使用，见文件头）。
func (s *Service) createComposite(ctx context.Context, w *wctx, o *model.Object, values map[string]any, children []compositeIn) (uuid.UUID, map[string]any, error) {
	id, cur, _, err := s.createRecord(ctx, w, o, values, children)
	return id, cur, err
}

// systemPatch 见文件头。
func (s *Service) systemPatch(ctx context.Context, w *wctx, o *model.Object, old map[string]any, inc map[string]string, set map[string]any, action string) (map[string]any, error) {
	return s.systemPatchWith(ctx, w, o, old, inc, set, action, true)
}

// systemPatchWith 同 systemPatch；bump 为 false 时不递增 row_version、不更新 updated_at / updated_by
// （平台计算的只读字段，例如服务时限写回，ADR-101，与汇总字段相同，第 7.7 节）。
func (s *Service) systemPatchWith(ctx context.Context, w *wctx, o *model.Object, old map[string]any, inc map[string]string, set map[string]any, action string, bump bool) (map[string]any, error) {
	id, err := uuid.Parse(fmt.Sprint(old["id"]))
	if err != nil {
		return nil, fmt.Errorf("systemPatch: 记录缺少 id")
	}
	var cur map[string]any
	err = s.systemContext(ctx, w, func() error {
		tbl := query.Ident(w.app.Schema(), o.Name)
		var parts []string
		args := []any{id}
		if bump {
			parts = append(parts, "row_version = t.row_version + 1", "updated_at = now()", "updated_by = $2")
			args = append(args, w.actor)
		}
		names := make([]string, 0, len(inc))
		for n := range inc {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			f := o.Field(n)
			if f == nil || f.System || !f.Type.IsNumeric() || f.Computed() {
				return fmt.Errorf("systemPatch: %s.%s 不是可加减的数值字段", o.Name, n)
			}
			args = append(args, inc[n])
			delta := fmt.Sprintf("$%d::numeric", len(args))
			if f.Type.DecimalString() || f.Type == model.TypePercent {
				delta = fmt.Sprintf("round(%s, %d)", delta, f.Scale)
			}
			parts = append(parts, query.Ident(n)+" = coalesce(t."+query.Ident(n)+", 0) + "+delta)
		}
		if len(set) > 0 {
			var cols []string
			for n := range set {
				if f := o.Field(n); f == nil || f.System || f.Computed() || !f.Type.HasColumn() {
					return fmt.Errorf("systemPatch: %s.%s 不是可赋值的字段", o.Name, n)
				}
				cols = append(cols, n)
			}
			slices.Sort(cols)
			cols, payload, err := sealedPayload(o, cols, set)
			if err != nil {
				return err
			}
			args = append(args, payload)
			q := make([]string, len(cols))
			sel := make([]string, len(cols))
			for i, c := range cols {
				q[i] = query.Ident(c)
				sel[i] = "r." + q[i]
			}
			parts = append(parts, "("+strings.Join(q, ", ")+") = (SELECT "+strings.Join(sel, ", ")+" FROM jsonb_populate_record(NULL::"+tbl+fmt.Sprintf(", $%d) r)", len(args)))
		}
		if len(parts) == 0 {
			return fmt.Errorf("systemPatch: %s 没有要写入的字段", o.Name)
		}
		var ob, nb []byte
		if err := w.tx.QueryRow(ctx, "UPDATE "+tbl+" AS t SET "+strings.Join(parts, ", ")+" WHERE t.id = $1 RETURNING to_jsonb(old), to_jsonb(new)", args...).Scan(&ob, &nb); err != nil {
			return fmt.Errorf("更新记录 %s: %w", o.Name, err)
		}
		w.refCache.invalidate(o, id)
		before, err := query.RecordJSON(o, ob)
		if err != nil {
			return err
		}
		if cur, err = query.RecordJSON(o, nb); err != nil {
			return err
		}
		if err := s.loadLinks(ctx, w.tx, w.app, o, id, before); err != nil {
			return err
		}
		carryLinks(o, before, cur)
		rec := copyRec(cur)
		if _, err := w.calc.Formulas(ctx, o, rec, w.euser, w.now); err != nil {
			return err
		}
		if ch := changedColumns(o, cur, rec); len(ch) > 0 {
			if err := s.setColumns(ctx, w, o, id, rec, ch); err != nil {
				return err
			}
		}
		cur = rec
		if err := s.constraints(ctx, w, o, before, cur); err != nil {
			return err
		}
		return s.afterWrite(ctx, w, o, evt{action: action, event: "updated", id: id, old: before, cur: cur, actor: w.actor})
	})
	return cur, err
}
