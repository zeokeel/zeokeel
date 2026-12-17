package platform

import (
	"context"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// TemplateCatalog 提供内置模板目录（第 14.8 节）。由 cmd/zeokeel 包装 dsl/templates 实现（第 3.3 节注入边
// platform → cmd/zeokeel）：读取 template.yaml 元数据，解析模板 DSL 计算 Scope / ScopeDetail。
type TemplateCatalog interface {
	// Templates 返回全部模板（含详情字段），顺序不限。
	Templates(ctx context.Context) ([]Template, error)
}

// TemplateScreenshot 是模板的截图位（生成到被忽略的前端静态资源目录 template-shots/<name>/，不入库）。
type TemplateScreenshot struct {
	File    string `json:"file"`
	Caption string `json:"caption"`
}

// TemplateScope 是模板的范围计数（由平台解析 DSL 计算）。
type TemplateScope struct {
	Objects    int `json:"objects"`
	Roles      int `json:"roles"`
	Approvals  int `json:"approvals"`
	Workflows  int `json:"workflows"`
	Views      int `json:"views"`
	Dashboards int `json:"dashboards"`
}

// TemplateItem 是范围清单中的一项（审批、流程、表单）。
type TemplateItem struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// TemplateObject 是范围清单中的对象。
type TemplateObject struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Fields int    `json:"fields"`
}

// TemplateRole 是范围清单中的角色；Summary 取 Role 的 metadata.description。
type TemplateRole struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// TemplateView 是范围清单中的视图。
type TemplateView struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// TemplateScopeDetail 是 platform.template.get 的范围清单。
type TemplateScopeDetail struct {
	Objects   []TemplateObject `json:"objects"`
	Roles     []TemplateRole   `json:"roles"`
	Approvals []TemplateItem   `json:"approvals"`
	Workflows []TemplateItem   `json:"workflows"`
	Views     []TemplateView   `json:"views"`
	Forms     []TemplateItem   `json:"forms"`
}

// Template 是一个内置模板：template.yaml 的人工信息 + 平台计算的范围 + DSL 文本。
type Template struct {
	Name        string               `json:"name"`
	Title       string               `json:"title"`
	Summary     string               `json:"summary"`
	Category    string               `json:"category"`
	Departments []string             `json:"departments"`
	Industries  []string             `json:"industries"`
	Tags        []string             `json:"tags"`
	Icon        string               `json:"icon"`
	Color       string               `json:"color"`
	Complexity  string               `json:"complexity"`
	Screenshots []TemplateScreenshot `json:"screenshots"`
	Scope       TemplateScope        `json:"scope"`
	// 以下只在 platform.template.get 中返回。
	Description string              `json:"description,omitempty"`
	ScopeDetail TemplateScopeDetail `json:"scopeDetail"`
	HasSamples  bool                `json:"hasSamples"`
	Sources     string              `json:"sources,omitempty"` // 多文档 YAML（组名已改写为本部署）
}

// TemplateCategories 是模板分类（第 14.8.1 节分类表，按显示顺序）。
var TemplateCategories = []string{"sales", "admin", "finance", "procurement", "hr", "it", "project", "quality"}

// templateSummary 是 list 的项（不含详情字段）。
type templateSummary struct {
	Name        string               `json:"name"`
	Title       string               `json:"title"`
	Summary     string               `json:"summary"`
	Category    string               `json:"category"`
	Departments []string             `json:"departments"`
	Industries  []string             `json:"industries"`
	Tags        []string             `json:"tags"`
	Icon        string               `json:"icon"`
	Color       string               `json:"color"`
	Complexity  string               `json:"complexity"`
	Screenshots []TemplateScreenshot `json:"screenshots"`
	Scope       TemplateScope        `json:"scope"`
	// ObjectTitles 是模板包含的对象标题（按 DSL 顺序），向导选模板时据此预填需求描述（第 14.6 节）。
	ObjectTitles []string `json:"objectTitles"`
}

const templateItemProps = `"name":{"type":"string"},"title":{"type":"string"},"summary":{"type":"string"},"category":{"type":"string"},` +
	`"departments":{"type":"array","items":{"type":"string"}},"industries":{"type":"array","items":{"type":"string"}},` +
	`"tags":{"type":"array","items":{"type":"string"}},"icon":{"type":"string"},"color":{"type":"string"},` +
	`"complexity":{"type":"string","enum":["basic","standard","advanced"]},` +
	`"screenshots":{"type":"array","items":{"type":"object","properties":{"file":{"type":"string"},"caption":{"type":"string"}},"required":["file","caption"]}},` +
	`"scope":{"type":"object","properties":{"objects":{"type":"integer"},"roles":{"type":"integer"},"approvals":{"type":"integer"},` +
	`"workflows":{"type":"integer"},"views":{"type":"integer"},"dashboards":{"type":"integer"}},` +
	`"required":["objects","roles","approvals","workflows","views","dashboards"]},` +
	`"objectTitles":{"type":"array","items":{"type":"string"}}`

var templateItemRequired = []string{"name", "title", "summary", "category", "departments", "industries", "tags", "icon", "color", "complexity", "screenshots", "scope", "objectTitles"}

func (s *Service) templateSpecs() []contract.CapabilitySpec {
	catEnum := `{"type":"string","enum":["` + strings.Join(TemplateCategories, `","`) + `"]}`
	list := querySpec("platform.template.list", "模板库",
		"列出内置应用模板（分类、说明、范围计数）。category 按部门分类过滤，q 按名称、标题、简介、标签搜索。按分类、标题排序。",
		prop("category", catEnum)+","+prop("q", `{"type":"string","maxLength":100}`),
		outSchema(`"items":{"type":"array","items":`+outSchema(templateItemProps, templateItemRequired...)+`}`, "items"),
		s.templateList, ex("全部模板", `{}`, ""), ex("行政办公类模板", `{"category":"admin"}`, ""))
	named := `{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"}},"required":["name","title"]}}`
	detail := `"description":{"type":"string"},"hasSamples":{"type":"boolean"},"sources":{"type":"string"},` +
		`"scopeDetail":{"type":"object","properties":{` +
		`"objects":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"fields":{"type":"integer"}},"required":["name","title","fields"]}},` +
		`"roles":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"summary":{"type":"string"}},"required":["name","title","summary"]}},` +
		`"approvals":` + named + `,"workflows":` + named + `,"forms":` + named + `,` +
		`"views":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"type":{"type":"string"}},"required":["name","title","type"]}}},` +
		`"required":["objects","roles","approvals","workflows","views","forms"]}`
	get := querySpec("platform.template.get", "模板详情",
		"读取一个内置模板的说明、包含的对象 / 角色 / 审批 / 流程 / 视图 / 表单清单、是否带示例数据与 DSL 文本（供预览）。",
		prop("name", `{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"}`),
		outSchema(templateItemProps+","+detail, append(slices.Clone(templateItemRequired), "description", "scopeDetail", "hasSamples", "sources")...),
		s.templateGet, ex("客户关系管理模板", `{"name":"crm"}`, ""))
	get.Input = []byte(objSchema(prop("name", `{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"}`), "name"))
	return []contract.CapabilitySpec{list, get}
}

func (s *Service) templates(ctx context.Context) ([]Template, error) {
	if s.d.Templates == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "模板库未启用")
	}
	return s.d.Templates.Templates(ctx)
}

func categoryRank(c string) int {
	if i := slices.Index(TemplateCategories, c); i >= 0 {
		return i
	}
	return len(TemplateCategories)
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func (s *Service) templateList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Category string `json:"category"`
		Q        string `json:"q"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	all, err := s.templates(ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(in.Q))
	var hits []Template
	for _, t := range all {
		if in.Category != "" && t.Category != in.Category {
			continue
		}
		if q != "" && !templateMatches(t, q) {
			continue
		}
		hits = append(hits, t)
	}
	slices.SortStableFunc(hits, func(a, b Template) int {
		if d := categoryRank(a.Category) - categoryRank(b.Category); d != 0 {
			return d
		}
		if d := strings.Compare(a.Category, b.Category); d != 0 {
			return d
		}
		return strings.Compare(a.Title, b.Title)
	})
	items := make([]templateSummary, 0, len(hits))
	for _, t := range hits {
		items = append(items, summaryOf(t))
	}
	return result(map[string]any{"items": items}), nil
}

func templateMatches(t Template, q string) bool {
	for _, f := range append([]string{t.Name, t.Title, t.Summary}, t.Tags...) {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func summaryOf(t Template) templateSummary {
	titles := make([]string, 0, len(t.ScopeDetail.Objects))
	for _, o := range t.ScopeDetail.Objects {
		titles = append(titles, o.Title)
	}
	return templateSummary{ObjectTitles: titles, Name: t.Name, Title: t.Title, Summary: t.Summary, Category: t.Category,
		Departments: nonNil(t.Departments), Industries: nonNil(t.Industries), Tags: nonNil(t.Tags),
		Icon: t.Icon, Color: t.Color, Complexity: t.Complexity, Screenshots: nonNil(t.Screenshots), Scope: t.Scope}
}

func (s *Service) templateGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	all, err := s.templates(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		if t.Name != in.Name {
			continue
		}
		sum := summaryOf(t)
		d := t.ScopeDetail
		return result(map[string]any{
			"name": sum.Name, "title": sum.Title, "summary": sum.Summary, "category": sum.Category,
			"departments": sum.Departments, "industries": sum.Industries, "tags": sum.Tags, "icon": sum.Icon,
			"color": sum.Color, "complexity": sum.Complexity, "screenshots": sum.Screenshots, "scope": sum.Scope,
			"objectTitles": sum.ObjectTitles,
			"description":  t.Description, "hasSamples": t.HasSamples, "sources": t.Sources,
			"scopeDetail": TemplateScopeDetail{Objects: nonNil(d.Objects), Roles: nonNil(d.Roles), Approvals: nonNil(d.Approvals),
				Workflows: nonNil(d.Workflows), Views: nonNil(d.Views), Forms: nonNil(d.Forms)},
		}), nil
	}
	return nil, notFound("模板")
}
