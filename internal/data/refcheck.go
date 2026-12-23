package data

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// checkRefsReadable 执行第 7.5 节第 8a 步（ADR-523）：请求中新填或改动的同应用 ref 值，目标记录必须对调用者可读
// （目标对象的读条目行谓词与共享）；否则 422 validation_failed（与目标不存在同一文案，不泄露记录是否存在）。
// 带值（第 9a 步）与跨对象预取（第 10a 步）以系统上下文读取目标记录，这一步保证调用者不能借此读到不可读的记录。
// 流程与系统身份的写入不检查（值由 DSL 作者定义的流程给出）；组成明细指向父记录的外键由父记录的判定覆盖。
func (s *Service) checkRefsReadable(ctx context.Context, w *wctx, o *model.Object, values, old map[string]any) error {
	if p := w.call.Principal; p == nil || p.Channel == contract.ChannelWorkflow || w.user == contract.SystemUserID || w.sysDepth > 0 {
		return nil
	}
	var errs []contract.FieldError
	for _, f := range o.Fields {
		if f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() || (o.Parent != nil && f.Name == o.Parent.FK) {
			continue
		}
		v, given := values[f.Name]
		if !given {
			continue
		}
		id, ok := refID(v)
		if !ok || (old != nil && jsonEqual(old[f.Name], v)) {
			continue
		}
		t := w.app.Object(f.Ref.Object)
		if t == nil || t.External != nil {
			continue
		}
		visible, err := s.refReadable(ctx, w, t, id)
		if err != nil {
			return err
		}
		if !visible {
			errs = append(errs, contract.FieldError{Field: f.Name, Reason: "FieldValueNotFound",
				Message: fmt.Sprintf("%s：引用的%s不存在或无权访问", fieldTitle(f), objectTitle(t))})
		}
	}
	if len(errs) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "%s", errs[0].Message)
		e.FieldErrors = errs
		return e
	}
	return nil
}

// refReadable 报告目标对象 t 的记录 id 对调用者是否可读（经查询编译器套用读谓词，本事务内缓存）。
func (s *Service) refReadable(ctx context.Context, w *wctx, t *model.Object, id uuid.UUID) (bool, error) {
	if v, ok := w.refVisible[t.Name][id]; ok {
		return v, nil
	}
	b, _ := json.Marshal([]string{id.String()})
	plan, err := query.CompileQuery(ctx, w.env, t, &query.Request{Filter: &query.Filter{Field: "id", Op: "in", Value: b}, Fields: []string{"id"}, Limit: 1})
	visible := false
	switch {
	case err == nil:
		rows, qerr := w.tx.Query(ctx, plan.SQL, plan.Args...)
		if qerr != nil {
			return false, fmt.Errorf("检查关联记录 %s 的可读性: %w", t.Name, qerr)
		}
		page, cerr := plan.Collect(rows)
		if cerr != nil {
			return false, fmt.Errorf("检查关联记录 %s 的可读性: %w", t.Name, cerr)
		}
		visible = len(page.Items) == 1
	case contract.AsError(err) != nil && contract.AsError(err).Code == contract.CodeForbidden:
		// 对目标对象没有读条目：一律不可读
	default:
		return false, err
	}
	if w.refVisible == nil {
		w.refVisible = map[string]map[uuid.UUID]bool{}
	}
	if w.refVisible[t.Name] == nil {
		w.refVisible[t.Name] = map[uuid.UUID]bool{}
	}
	w.refVisible[t.Name][id] = visible
	return visible, nil
}
