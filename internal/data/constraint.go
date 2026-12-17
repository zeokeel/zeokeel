package data

import (
	"context"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 校验与对象级约束（规格第 7.5 节第 10、10b 步，ADR-062、063）。

// usesCross 报告对象的服务端表达式是否用到跨对象变量（由 cmd/zeokeel 预计算的 RefDeps / ChildDeps）。
func usesCross(o *model.Object) bool { return len(o.RefDeps) > 0 || len(o.ChildDeps) > 0 }

// cross 为记录 rec 准备跨对象变量：声明 o 的全部同应用 ref、组成父记录与组成关系，
// 取值只预取表达式用到的部分（ref 目标、父记录、children）。对象没有跨对象依赖时返回 nil。
func (s *Service) cross(ctx context.Context, w *wctx, o *model.Object, rec map[string]any) (*calc.Cross, error) {
	if !usesCross(o) {
		return nil, nil
	}
	x := &calc.Cross{Refs: map[string]*model.Object{}, Children: map[string]*model.Object{}, ChildMax: map[string]int{}}
	for _, f := range o.Fields {
		if f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() {
			continue
		}
		if t := w.app.Object(f.Ref.Object); t != nil && t.External == nil {
			x.Refs[f.Name] = t
		}
	}
	for _, c := range o.Compositions {
		if c.Child != nil {
			x.Children[c.Name] = c.Child
			x.ChildMax[c.Name] = c.Max
		}
	}
	if err := s.loadRefs(ctx, w, o, []map[string]any{rec}); err != nil {
		return nil, err
	}
	x.RefVals = s.refsFor(w, o, rec)
	if rel := o.Parent; rel != nil && rel.Parent != nil {
		x.Parent = rel.Parent
		if w.composedChild(o) {
			x.ParentVal = w.composed.parentRec
		} else {
			p, err := s.refTarget(ctx, w, o, rel.FK, rec)
			if err != nil {
				return nil, err
			}
			x.ParentVal = p
		}
	}
	if len(o.ChildDeps) > 0 {
		x.ChildVals = map[string][]map[string]any{}
		id, ok := refID(rec["id"])
		for name := range o.ChildDeps {
			rel := o.Composition(name)
			if rel == nil {
				continue
			}
			if !ok {
				x.ChildVals[name] = nil
				continue
			}
			rows, err := s.loadChildren(ctx, w, rel, id)
			if err != nil {
				return nil, err
			}
			x.ChildVals[name] = rows
		}
	}
	return x, nil
}

// validateRec 执行第 10 步校验（必填、枚举、x-zeokeel-validations，可用跨对象变量）与第 10b 步约束。
func (s *Service) validateRec(ctx context.Context, w *wctx, o *model.Object, rec, old map[string]any, create bool) error {
	if err := checkCompany(ctx, w, o, rec, old); err != nil { // 公司字段取值（ADR-095）
		return err
	}
	x, err := s.cross(ctx, w, o, rec)
	if err != nil {
		return err
	}
	errs := append(w.calc.ValidateX(ctx, o, rec, old, create, w.euser, w.now, x), linkErrors(o, rec)...)
	if len(errs) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "校验失败：%s", errs[0].Message)
		e.FieldErrors = errs
		return e
	}
	return s.checkConstraints(ctx, w, o, old, rec, x)
}

// constraints 见 composite.go 文件头。
func (s *Service) constraints(ctx context.Context, w *wctx, o *model.Object, old, cur map[string]any) error {
	if len(o.Constraints) == 0 {
		return nil
	}
	x, err := s.cross(ctx, w, o, cur)
	if err != nil {
		return err
	}
	return s.checkConstraints(ctx, w, o, old, cur, x)
}

func (s *Service) checkConstraints(ctx context.Context, w *wctx, o *model.Object, old, cur map[string]any, x *calc.Cross) error {
	if len(o.Constraints) == 0 {
		return nil
	}
	errs := w.calc.Constraints(ctx, o, cur, old, w.now, x)
	if len(errs) == 0 {
		return nil
	}
	msg := errs[0].Message
	if msg == "" {
		msg = "不满足" + o.Title + "的约束"
	}
	e := contract.Errorf(contract.CodeRuleViolated, "%s", msg)
	e.FieldErrors = errs
	return e
}
