package dsl

import (
	"errors"
	"regexp"
	"strings"
)

// fakeExpr 是测试用的 ExprChecker：表达式含 "ERR" 时报错；按标识符粗略识别引用的变量；
// Translatable 时含 "matches" 视为不可翻译。
type fakeExpr struct {
	calls *[]ExprRequest
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// pathRe 粗略识别字段访问链（a.b.c），模拟 ExprInfo.Paths。
var pathRe = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+`)

func (f fakeExpr) CheckExpr(req ExprRequest) (ExprInfo, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, req)
	}
	if strings.Contains(req.Expr, "ERR") {
		return ExprInfo{}, errors.New("编译错误：ERR")
	}
	if req.Translatable && strings.Contains(req.Expr, "matches") {
		return ExprInfo{}, errors.New("不属于可翻译子集")
	}
	var vars []string
	seen := map[string]bool{}
	for _, id := range identRe.FindAllString(req.Expr, -1) {
		if (id == "self" || id == "oldSelf" || id == "child" || id == "input") && !contains(req.Vars, id) {
			return ExprInfo{}, errors.New("未声明的变量 " + id)
		}
		for _, v := range req.Vars {
			if id == v && !seen[id] {
				seen[id] = true
				vars = append(vars, id)
			}
		}
	}
	var paths [][]string
	for _, m := range pathRe.FindAllString(req.Expr, -1) {
		parts := strings.Split(m, ".")
		for i := 2; i <= len(parts); i++ {
			paths = append(paths, parts[:i])
		}
	}
	return ExprInfo{Vars: vars, Paths: paths}, nil
}
