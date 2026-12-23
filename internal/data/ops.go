package data

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 写入管道第 2–16 步按操作实现为 op*，由能力 handler、批量任务与导入共用。

// afterWrite 执行第 13 步（汇总）与第 15、16 步（历史与事件）。
func (s *Service) afterWrite(ctx context.Context, w *wctx, o *model.Object, ev evt) error {
	if err := s.rollups(ctx, w, o, ev.old, ev.cur, 0); err != nil {
		return err
	}
	return s.record(ctx, w, o, ev)
}

func copyRec(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// opCreate 新建一条记录（第 3、5、7、9–16 步）；对象有组成关系时一并写入请求中的明细（ADR-061）。
func (s *Service) opCreate(ctx context.Context, w *wctx, values map[string]any) (*mutationOut, error) {
	id, _, warns, err := s.createRecord(ctx, w, w.o, values, nil)
	if err != nil {
		return nil, err
	}
	return &mutationOut{ID: id.String(), RowVersion: 1, Warnings: warns}, nil
}

// createRecord 是新建的写入管道：o 为目标对象（调用期间 w.o = o），children 为额外的明细输入（另从 values 中拆出组成数组）。
// 组成写时父对象的校验、约束与 minItems / maxItems 在明细写完、汇总刷新后对最终记录执行（ADR-061）。
func (s *Service) createRecord(ctx context.Context, w *wctx, o *model.Object, values map[string]any, children []compositeIn) (uuid.UUID, map[string]any, []calc.Warning, error) {
	saved := w.o
	w.o = o
	defer func() { w.o = saved }()
	extra, err := splitComposite(o, values, false)
	if err != nil {
		return uuid.Nil, nil, nil, err
	}
	children = append(children, extra...)
	composite := len(o.Compositions) > 0
	inComposed := w.composedChild(o)
	independent := o.Parent != nil && !inComposed
	var entries []model.Entry
	var pid uuid.UUID
	if inComposed {
		pid = w.composed.id
		if err := childFK(o, values, nil, &pid); err != nil {
			return uuid.Nil, nil, nil, err
		}
		entries, err = s.composedEntries(ctx, w, o)
	} else {
		entries, err = s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, o.Name, "create", "t")
	}
	if err != nil {
		return uuid.Nil, nil, nil, err
	}
	normalizeAliases(o, values)
	if err := checkFields(o, values, writable(o, entries), true); err != nil {
		return uuid.Nil, nil, nil, err
	}
	if err := s.requireLinker(o, values); err != nil {
		return uuid.Nil, nil, nil, err
	}
	normalizeLinks(o, values)
	// 第 7 步：合并默认值、负责人与初始状态
	rec := map[string]any{}
	for _, f := range o.Fields {
		if f.Default != nil {
			if v := s.defaultValue(w, f.Default); v != nil {
				rec[f.Name] = v
			}
		}
	}
	for k, v := range values {
		rec[k] = v
	}
	if inComposed {
		rec[o.Parent.FK] = pid.String()
	}
	rec["owner_id"] = w.actor.String()
	if sm := o.StateMachine; sm != nil {
		rec[sm.Field] = sm.Initial
	}
	companyDefault(w, o, rec) // 公司字段默认取主公司（ADR-095）
	// 第 3 步（create）：存在授予 create 且 when 为真的条目（组成模式下父记录已判定）
	if !inComposed {
		var ok bool
		for _, e := range entries {
			if ok, err = s.when(ctx, w, e, rec); err != nil {
				return uuid.Nil, nil, nil, err
			} else if ok {
				break
			}
		}
		if !ok {
			return uuid.Nil, nil, nil, contract.Errorf(contract.CodeForbidden, "无权新建%s", o.Title)
		}
	}
	if independent {
		var ok bool
		if pid, ok = refID(rec[o.Parent.FK]); !ok {
			e := contract.Errorf(contract.CodeValidationFailed, "必须指定所属%s", relParentTitle(o.Parent))
			e.FieldErrors = []contract.FieldError{{Field: o.Parent.FK, Reason: "FieldValueRequired", Message: e.Message}}
			return uuid.Nil, nil, nil, e
		}
		if _, err := s.lockParent(ctx, w, o, pid); err != nil {
			return uuid.Nil, nil, nil, err
		}
	}
	for _, ci := range children {
		if err := s.editableWhen(ctx, w, ci.rel, rec); err != nil {
			return uuid.Nil, nil, nil, err
		}
	}
	if err := s.checkRefsReadable(ctx, w, o, values, nil); err != nil {
		return uuid.Nil, nil, nil, err
	}
	if err := s.applyLookups(ctx, w, o, rec, nil, values); err != nil {
		return uuid.Nil, nil, nil, err
	}
	warns, err := w.calc.Formulas(ctx, o, rec, w.euser, w.now)
	if err != nil {
		return uuid.Nil, nil, nil, err
	}
	if !composite {
		if err := s.validateRec(ctx, w, o, rec, nil, true); err != nil {
			return uuid.Nil, nil, nil, err
		}
	}
	if err := s.autonumbers(ctx, w, rec); err != nil {
		return uuid.Nil, nil, nil, err
	}
	id := s.d.NewID()
	w.ids = append(w.ids, id)
	cur, err := s.insert(ctx, w, id, rec)
	if err != nil {
		return uuid.Nil, nil, nil, err
	}
	w.refCache.invalidate(o, id)
	if err := s.writeLinks(ctx, w, o, id, nil, rec, func(k string) bool { _, ok := rec[k]; return ok }); err != nil {
		return uuid.Nil, nil, nil, err
	}
	carryLinks(o, rec, cur)
	ev := evt{action: "create", event: "created", id: id, cur: cur, actor: w.actor}
	if composite {
		if ev.data, err = s.finishComposite(ctx, w, o, id, cur, nil, children, o.Compositions); err != nil {
			return uuid.Nil, nil, nil, err
		}
	}
	if inComposed {
		ev.data = viaData(w.composed.parent, pid)
	}
	if independent {
		if err := s.bumpParent(ctx, w, o.Parent, pid); err != nil {
			return uuid.Nil, nil, nil, err
		}
		if err := s.checkItems(ctx, w, []*model.Composition{o.Parent}, pid); err != nil {
			return uuid.Nil, nil, nil, err
		}
	}
	if err := s.afterWrite(ctx, w, o, ev); err != nil {
		return uuid.Nil, nil, nil, err
	}
	return id, cur, warns, nil
}

// finishComposite 是组成写的后半段（ADR-061 第 3–5 步）：写明细（删、改、增）、刷新延迟的汇总并入 cur，
// 在最终记录上执行父对象的校验与约束，检查 rels 的明细行数。返回父事件 data 中的明细变更摘要。
func (s *Service) finishComposite(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID, cur, old map[string]any, children []compositeIn, rels []*model.Composition) (map[string]any, error) {
	cc, stats, err := s.writeChildren(ctx, w, o, id, cur, children)
	if err != nil {
		return nil, err
	}
	after, err := s.flushDeferred(ctx, w, cc, id)
	if err != nil {
		return nil, err
	}
	mergeFlushed(o, cur, after)
	if err := s.checkItems(ctx, w, rels, id); err != nil {
		return nil, err
	}
	if err := s.validateRec(ctx, w, o, cur, old, old == nil); err != nil {
		return nil, err
	}
	if len(stats) == 0 {
		return nil, nil
	}
	sum := map[string]any{}
	for name, st := range stats {
		sum[name] = map[string]any{"created": st[0], "updated": st[1], "deleted": st[2]}
	}
	return map[string]any{"compositions": sum}, nil
}

// defaultValue 解析字段默认值：$me、$my_department、$today、$now 或字面量；返回 nil 表示不填。
func (s *Service) defaultValue(w *wctx, v any) any {
	switch v {
	case "$me":
		return w.actor.String()
	case "$my_department": // 写入者的主部门（第 7.2 节）；没有主部门时不填
		if w.euser == nil || w.euser.PrimaryDepartment == "" {
			return nil
		}
		return w.euser.PrimaryDepartment
	case "$today":
		return w.now.In(w.app.Location()).Format(time.DateOnly)
	case "$now":
		return w.now.UTC().Format(time.RFC3339Nano)
	}
	return v
}

// opUpdate 修改一条记录；rv 为 nil 时不检查 row_version（批量修改、导入 upsert，第 7.11 节）。
// 对象有组成关系时，请求中的明细数组按补丁语义写入（新增不带 id、修改带 id、删除带 _delete，ADR-061）。
func (s *Service) opUpdate(ctx context.Context, w *wctx, id uuid.UUID, rv *int64, values map[string]any) (*mutationOut, error) {
	o := w.o
	children, err := splitComposite(o, values, true)
	if err != nil {
		return nil, err
	}
	inComposed := w.composedChild(o)
	independent := o.Parent != nil && !inComposed
	var pid uuid.UUID
	if independent {
		if pid, err = s.childParentID(ctx, w, o, id, false); err != nil {
			return nil, err
		}
		if _, err := s.lockParent(ctx, w, o, pid); err != nil {
			return nil, err
		}
	}
	var l *loaded
	if inComposed {
		l, err = s.loadChild(ctx, w, id, false)
	} else {
		l, err = s.load(ctx, w, id, "update", false)
	}
	if err != nil {
		return nil, err
	}
	if rv != nil {
		if err := checkVersion(l, *rv); err != nil {
			return nil, err
		}
	}
	normalizeAliases(o, values)
	if o.Parent != nil {
		if err := childFK(o, values, l.rec, nil); err != nil {
			return nil, err
		}
	}
	allowed := l.allowed
	if inComposed {
		if allowed, err = s.composedEntries(ctx, w, o); err != nil {
			return nil, err
		}
	}
	if err := checkFields(o, values, writable(o, allowed), false); err != nil {
		return nil, err
	}
	if err := s.requireLinker(o, values); err != nil {
		return nil, err
	}
	if !inComposed {
		if err := s.checkLock(ctx, w, id); err != nil {
			return nil, err
		}
	}
	normalizeLinks(o, values)
	rec := copyRec(l.rec)
	for k, v := range values {
		rec[k] = v
	}
	var rels []*model.Composition
	for _, ci := range children {
		if err := s.editableWhen(ctx, w, ci.rel, rec); err != nil {
			return nil, err
		}
		rels = append(rels, ci.rel)
	}
	if err := s.checkRefsReadable(ctx, w, o, values, l.rec); err != nil {
		return nil, err
	}
	if err := s.applyLookups(ctx, w, o, rec, l.rec, values); err != nil {
		return nil, err
	}
	warns, err := w.calc.Formulas(ctx, o, rec, w.euser, w.now)
	if err != nil {
		return nil, err
	}
	if len(children) == 0 {
		if err := s.validateRec(ctx, w, o, rec, l.rec, false); err != nil {
			return nil, err
		}
	}
	old, cur, err := s.update(ctx, w, o, id, rec, changedColumns(o, l.rec, rec), "", w.actor, true)
	if err != nil {
		return nil, err
	}
	if err := s.writeLinks(ctx, w, o, id, l.rec, rec, func(k string) bool { _, ok := values[k]; return ok }); err != nil {
		return nil, err
	}
	carryLinks(o, l.rec, old)
	carryLinks(o, rec, cur)
	ev := evt{action: "update", event: "updated", id: id, old: old, cur: cur, actor: w.actor}
	if len(children) > 0 {
		if ev.data, err = s.finishComposite(ctx, w, o, id, cur, l.rec, children, rels); err != nil {
			return nil, err
		}
	}
	if inComposed {
		ev.data = viaData(w.composed.parent, w.composed.id)
	}
	if independent {
		if err := s.bumpParent(ctx, w, o.Parent, pid); err != nil {
			return nil, err
		}
	}
	if err := s.afterWrite(ctx, w, o, ev); err != nil {
		return nil, err
	}
	rowVersion, _ := cur["row_version"].(int64)
	return &mutationOut{ID: id.String(), RowVersion: rowVersion, Warnings: warns}, nil
}

// opAssign 修改 owner_id（第 10.4.1 节）。
func (s *Service) opAssign(ctx context.Context, w *wctx, id uuid.UUID, rv *int64, owner uuid.UUID) (*mutationOut, error) {
	l, err := s.load(ctx, w, id, "assign", false)
	if err != nil {
		return nil, err
	}
	if rv != nil {
		if err := checkVersion(l, *rv); err != nil {
			return nil, err
		}
	}
	if err := s.checkLock(ctx, w, id); err != nil {
		return nil, err
	}
	old, cur, err := s.update(ctx, w, w.o, id, map[string]any{"owner_id": owner}, []string{"owner_id"}, "", w.actor, false)
	if err != nil {
		return nil, err
	}
	carryLinks(w.o, l.rec, old)
	carryLinks(w.o, l.rec, cur)
	if err := s.afterWrite(ctx, w, w.o, evt{action: "assign", event: "updated", id: id, old: old, cur: cur, actor: w.actor}); err != nil {
		return nil, err
	}
	rowVersion, _ := cur["row_version"].(int64)
	return &mutationOut{ID: id.String(), RowVersion: rowVersion}, nil
}

// opDelete 软删除一条记录并处理引用（第 14 步，第 7.8 节）；组成父记录的明细随之级联软删除。
func (s *Service) opDelete(ctx context.Context, w *wctx, id uuid.UUID, rv *int64) (*mutationOut, error) {
	o := w.o
	inComposed := w.composedChild(o)
	independent := o.Parent != nil && !inComposed
	var pid uuid.UUID
	var err error
	if independent {
		if pid, err = s.childParentID(ctx, w, o, id, false); err != nil {
			return nil, err
		}
		if _, err := s.lockParent(ctx, w, o, pid); err != nil {
			return nil, err
		}
	}
	var l *loaded
	if inComposed {
		l, err = s.loadChild(ctx, w, id, false)
	} else {
		l, err = s.load(ctx, w, id, "delete", false)
	}
	if err != nil {
		return nil, err
	}
	if rv != nil {
		if err := checkVersion(l, *rv); err != nil {
			return nil, err
		}
	}
	if !inComposed {
		if err := s.checkLock(ctx, w, id); err != nil {
			return nil, err
		}
	}
	if err := s.checkRestrict(ctx, w, o, []uuid.UUID{id}); err != nil {
		return nil, err
	}
	old, cur, err := s.update(ctx, w, o, id, nil, nil, "deleted_at = now(), deleted_by = $2", w.actor, false)
	if err != nil {
		return nil, err
	}
	// 转换目标单据删除时冲回已转数量（ADR-066，conversion.go）
	if err := s.reverseConverted(ctx, w, o, id); err != nil {
		return nil, err
	}
	carryLinks(o, l.rec, old)
	carryLinks(o, l.rec, cur)
	out := &mutationOut{ID: id.String()}
	out.RowVersion, _ = cur["row_version"].(int64)
	if out.Cascaded, err = s.onDelete(ctx, w, o, []uuid.UUID{id}); err != nil {
		return nil, err
	}
	ev := evt{action: "delete", event: "deleted", id: id, old: old, cur: cur, actor: w.actor}
	if inComposed {
		ev.data = viaData(w.composed.parent, w.composed.id)
	}
	if independent {
		if err := s.bumpParent(ctx, w, o.Parent, pid); err != nil {
			return nil, err
		}
		if err := s.checkItems(ctx, w, []*model.Composition{o.Parent}, pid); err != nil {
			return nil, err
		}
	}
	if err := s.afterWrite(ctx, w, o, ev); err != nil {
		return nil, err
	}
	return out, nil
}

// opRestore 恢复一条已删除的记录（第 7.8 节）；组成父记录一并恢复与它同时删除的明细。
func (s *Service) opRestore(ctx context.Context, w *wctx, id uuid.UUID, rv *int64) (*mutationOut, error) {
	o := w.o
	var pid uuid.UUID
	var err error
	if o.Parent != nil {
		if pid, err = s.childParentID(ctx, w, o, id, true); err != nil {
			return nil, err
		}
		if _, err := s.lockParent(ctx, w, o, pid); err != nil {
			return nil, err
		}
	}
	l, err := s.load(ctx, w, id, "restore", true)
	if err != nil {
		return nil, err
	}
	if rv != nil {
		if err := checkVersion(l, *rv); err != nil {
			return nil, err
		}
	}
	if err := s.checkLock(ctx, w, id); err != nil {
		return nil, err
	}
	if err := s.checkParents(ctx, w, l.rec); err != nil {
		return nil, err
	}
	old, cur, err := s.update(ctx, w, o, id, nil, nil, "deleted_at = NULL, deleted_by = NULL", w.actor, false)
	if err != nil {
		return nil, err
	}
	// 转换目标单据恢复时按删除时冲销的台账重新回写已转数量（ADR-066，conversion.go）
	if err := s.restoreConverted(ctx, w, w.o, id, l.rec["deleted_at"]); err != nil {
		return nil, err
	}
	carryLinks(o, l.rec, old)
	carryLinks(o, l.rec, cur)
	after, err := s.restoreChildren(ctx, w, o, id, l.rec["deleted_at"])
	if err != nil {
		return nil, err
	}
	mergeFlushed(o, cur, after)
	if o.Parent != nil {
		if err := s.bumpParent(ctx, w, o.Parent, pid); err != nil {
			return nil, err
		}
		if err := s.checkItems(ctx, w, []*model.Composition{o.Parent}, pid); err != nil {
			return nil, err
		}
	}
	if err := s.afterWrite(ctx, w, o, evt{action: "restore", event: "restored", id: id, old: old, cur: cur, actor: w.actor}); err != nil {
		return nil, err
	}
	rowVersion, _ := cur["row_version"].(int64)
	return &mutationOut{ID: id.String(), RowVersion: rowVersion}, nil
}

// ---- 能力 handler ----

func (s *Service) handleCreate(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseWriteReq(call, false)
		if err != nil {
			return nil, err
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			return s.opCreate(ctx, w, req.values)
		})
	}
}

func (s *Service) handleUpdate(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseWriteReq(call, true)
		if err != nil {
			return nil, err
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			return s.opUpdate(ctx, w, req.id, &req.rowVersion, req.values)
		})
	}
}

func (s *Service) handleAssign(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseWriteReq(call, true)
		if err != nil {
			return nil, err
		}
		owner, err := uuid.Parse(fmt.Sprint(req.values["owner_id"]))
		if err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "owner_id 不是合法的 UUID")
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			return s.opAssign(ctx, w, req.id, &req.rowVersion, owner)
		})
	}
}

func (s *Service) handleDelete(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseWriteReq(call, true)
		if err != nil {
			return nil, err
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			return s.opDelete(ctx, w, req.id, &req.rowVersion)
		})
	}
}

func (s *Service) handleRestore(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseWriteReq(call, true)
		if err != nil {
			return nil, err
		}
		var rv *int64
		if req.rowVersion != 0 {
			rv = &req.rowVersion
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			return s.opRestore(ctx, w, req.id, rv)
		})
	}
}
