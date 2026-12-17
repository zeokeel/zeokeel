package uimanifest

import (
	"slices"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// PrintTemplateDef 是 manifest 中的打印模板入口（ADR-087）：只含对象可读、且 roles 为空或调用者有其一的模板。
type PrintTemplateDef struct {
	ID          string     `json:"id,omitempty"`
	Title       string     `json:"title"`
	Titles      dsl.Titles `json:"titles,omitempty"`
	Object      string     `json:"object"`
	Mode        string     `json:"mode"`
	Paper       string     `json:"paper,omitempty"`
	Orientation string     `json:"orientation,omitempty"`
}

func printTemplates(a *dsl.App, readable func(string) bool, roles []string) map[string]PrintTemplateDef {
	out := map[string]PrintTemplateDef{}
	for _, p := range a.PrintTemplates {
		sp := p.Spec
		if !readable(sp.Object) {
			continue
		}
		if len(sp.Roles) > 0 && !slices.ContainsFunc(sp.Roles, func(r string) bool { return slices.Contains(roles, r) }) {
			continue
		}
		d := PrintTemplateDef{ID: p.Metadata.ID, Title: p.Metadata.Title, Titles: p.Metadata.Titles, Object: sp.Object, Mode: sp.PrintMode()}
		if sp.Paper != nil {
			d.Paper, d.Orientation = sp.Paper.Size, sp.Paper.Orientation
		}
		out[p.Metadata.Name] = d
	}
	return out
}

// trimWidgets 删去对象不可读的仪表盘部件（ADR-088）：部件的 object 不可读，或多来源中任一来源不可读
// （计算列可能引用该来源的指标，只删来源会让计算出错）。返回新的 ViewSpec，不修改共享的 DSL。
func trimWidgets(sp dsl.ViewSpec, readable func(string) bool) dsl.ViewSpec {
	if sp.Dashboard == nil {
		return sp
	}
	ok := func(w dsl.Widget) bool {
		if w.Object != "" && !readable(w.Object) {
			return false
		}
		for _, s := range w.Sources {
			if !readable(s.Object) {
				return false
			}
		}
		return true
	}
	if !slices.ContainsFunc(sp.Dashboard.Widgets, func(w dsl.Widget) bool { return !ok(w) }) {
		return sp
	}
	db := *sp.Dashboard
	db.Widgets = nil
	for _, w := range sp.Dashboard.Widgets {
		if ok(w) {
			db.Widgets = append(db.Widgets, w)
		}
	}
	if db.Widgets == nil {
		db.Widgets = []dsl.Widget{}
	}
	sp.Dashboard = &db
	return sp
}
