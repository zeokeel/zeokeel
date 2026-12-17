package model

// PrintTemplate 是打印模板（DSL PrintTemplate，第 5.22 节，ADR-087）。
type PrintTemplate struct {
	ID, Name, Title string
	Object          string
	Mode            string // record | list
	PaperSize       string
	Orientation     string
	Margin          string
	Expand          []string
	Lines           []string
	CSS             string
	Body            string
	Watermark       string
	Roles           []string
	// Labels 是枚举字段的选项标题（label 函数）：字段名 → 值 → 标题；明细字段的键为 "<关系名>.<字段>"。
	Labels map[string]map[string]string
}

// PrintTemplatesOf 返回对象 object 的打印模板（按 DSL 中的顺序）。
func (a *App) PrintTemplatesOf(object string) []*PrintTemplate {
	var out []*PrintTemplate
	for _, t := range a.PrintTemplates {
		if t.Object == object {
			out = append(out, t)
		}
	}
	return out
}

// PrintTemplate 返回对象 object 名为 name 的打印模板。
func (a *App) PrintTemplate(object, name string) *PrintTemplate {
	for _, t := range a.PrintTemplates {
		if t.Object == object && t.Name == name {
			return t
		}
	}
	return nil
}
