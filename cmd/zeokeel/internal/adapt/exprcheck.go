package adapt

import (
	"errors"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/checker"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// ExprChecker 把 expr/checker 适配为 dsl.ExprChecker（DSL 校验第 6 步，第 5.16 节）：
// expr 位于更低的层，不能 import dsl，这里逐字段拷贝请求与结果。
type ExprChecker struct {
	Engine *expr.Engine
	c      *checker.Checker
}

// NewExprChecker 创建检查器；编译缓存与 engine 共用。
func NewExprChecker(engine *expr.Engine) ExprChecker {
	return ExprChecker{Engine: engine, c: checker.New(engine)}
}

// CheckExpr 实现 dsl.ExprChecker。
func (c ExprChecker) CheckExpr(req dsl.ExprRequest) (dsl.ExprInfo, error) {
	if c.Engine == nil {
		return dsl.ExprInfo{}, errors.New("未配置 CEL 引擎")
	}
	ck := c.c
	if ck == nil {
		ck = checker.New(c.Engine)
	}
	info, err := ck.Check(toCheckerRequest(req))
	if err != nil {
		return dsl.ExprInfo{}, err
	}
	return dsl.ExprInfo{Vars: info.Vars, RefPaths: info.RefPaths, ChildPaths: info.ChildPaths, Paths: info.Paths}, nil
}

func toCheckerRequest(r dsl.ExprRequest) checker.Request {
	return checker.Request{
		Expr: r.Expr, Kind: string(r.Kind), Result: r.Result, Translatable: r.Translatable, Vars: r.Vars,
		Self: toCheckerFields(r.Self), SelfType: r.SelfType, SelfLogical: r.SelfLogical,
		SelfMaxLength: r.SelfMaxLength, SelfMaxItems: r.SelfMaxItems, OptionalOldSelf: r.OptionalOldSelf,
		Input: toCheckerFields(r.Input), Child: toCheckerFields(r.Child),
		Ref: toCheckerFieldMaps(r.Ref), Parent: toCheckerFields(r.Parent), Children: toCheckerFieldMaps(r.Children),
		ChildrenMax: r.ChildrenMax, Line: toCheckerFields(r.Line),
	}
}

func toCheckerFieldMaps(m map[string]map[string]dsl.Field) map[string]map[string]checker.Field {
	if m == nil {
		return nil
	}
	out := make(map[string]map[string]checker.Field, len(m))
	for k, fs := range m {
		out[k] = toCheckerFields(fs)
	}
	return out
}

// toCheckerFields 拷贝字段表；nil 保持为 nil（与空 map 语义不同）。
func toCheckerFields(m map[string]dsl.Field) map[string]checker.Field {
	if m == nil {
		return nil
	}
	out := make(map[string]checker.Field, len(m))
	for k, f := range m {
		out[k] = checker.Field{Type: f.Type, Logical: f.Logical, MaxLength: f.MaxLength, MaxItems: f.MaxItems}
	}
	return out
}
