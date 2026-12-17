package adapt

import (
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// printTemplates 把 DSL 打印模板转换为数据管道的模型（<obj>.print 能力，ADR-087）。
func printTemplates(app *dsl.App) []*model.PrintTemplate {
	out := make([]*model.PrintTemplate, 0, len(app.PrintTemplates))
	for _, p := range app.PrintTemplates {
		sp := p.Spec
		mt := &model.PrintTemplate{ID: p.Metadata.ID, Name: p.Metadata.Name, Title: p.Metadata.Title, Object: sp.Object,
			Mode: sp.PrintMode(), Expand: sp.Expand, Lines: sp.Lines, CSS: sp.CSS, Body: sp.Body, Watermark: sp.Watermark, Roles: sp.Roles}
		if pp := sp.Paper; pp != nil {
			mt.PaperSize, mt.Orientation, mt.Margin = pp.Size, pp.Orientation, pp.Margin
		}
		mt.Labels = printLabels(app, sp)
		out = append(out, mt)
	}
	return out
}

// printLabels 收集模板对象与明细对象中枚举字段的选项标题（没有标题时用值本身）。
func printLabels(app *dsl.App, sp dsl.PrintTemplateSpec) map[string]map[string]string {
	out := map[string]map[string]string{}
	add := func(o *dsl.Object, prefix string) {
		if o == nil {
			return
		}
		for _, p := range o.Spec.Schema.Properties {
			src := p.Schema
			if src.Type == "array" && src.Items != nil {
				src = src.Items
			}
			m := map[string]string{}
			for _, e := range src.Enum {
				if s, ok := e.(string); ok {
					m[s] = s
				}
			}
			for _, e := range src.OneOf {
				if s, ok := e.Const.(string); ok {
					m[s] = s
					if e.Title != "" {
						m[s] = e.Title
					}
				}
			}
			if len(m) > 0 {
				out[prefix+p.Name] = m
			}
		}
	}
	o := app.Object(sp.Object)
	add(o, "")
	if o != nil {
		for _, rn := range sp.Lines {
			if rel, ok := o.Spec.Relations[rn]; ok {
				add(app.Object(rel.Object), rn+".")
			}
		}
	}
	return out
}
