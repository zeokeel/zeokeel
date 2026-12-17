package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// templateStore 是模板文件的来源（生产为内嵌的 dsl/templates，测试为夹具）。
type templateStore struct {
	names      func() []string
	meta       func(name string) (templates.Meta, error)
	source     func(name string) ([]byte, error)
	hasSamples func(name string) bool
}

// builtinTemplateStore 读取内嵌的内置模板库。
func builtinTemplateStore() templateStore {
	return templateStore{
		names:  templates.Names,
		meta:   templates.MetaOf,
		source: templates.Source,
		hasSamples: func(name string) bool {
			s, err := templates.Samples(name)
			return err == nil && len(s) > 0
		},
	}
}

// templateCatalog 实现 platform.TemplateCatalog（第 14.8 节）：元数据取 template.yaml，范围由解析模板 DSL 计算。
// 模板内嵌在二进制中，结果计算一次后缓存。
type templateCatalog struct {
	st       templateStore
	apiGroup string
	once     sync.Once
	items    []platform.Template
	err      error
}

var _ platform.TemplateCatalog = (*templateCatalog)(nil)

func newTemplateCatalog(st templateStore, apiGroup string) *templateCatalog {
	return &templateCatalog{st: st, apiGroup: apiGroup}
}

// Templates 返回全部带 template.yaml 的模板；没有元数据文件的目录不列出。
func (c *templateCatalog) Templates(context.Context) ([]platform.Template, error) {
	c.once.Do(func() { c.items, c.err = c.load() })
	return c.items, c.err
}

func (c *templateCatalog) load() ([]platform.Template, error) {
	titles := map[string]string{}
	for _, cat := range templates.Categories() {
		titles[cat.Code] = cat.Title
	}
	var out []platform.Template
	for _, name := range c.st.names() {
		m, err := c.st.meta(name)
		if errors.Is(err, templates.ErrNoMeta) || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		t, err := c.build(name, m, titles)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (c *templateCatalog) build(name string, m templates.Meta, catTitles map[string]string) (platform.Template, error) {
	src, err := c.st.source(name)
	if err != nil {
		return platform.Template{}, err
	}
	if c.apiGroup != "" {
		var ds dsl.Diagnostics
		src, ds = dsl.RewriteAPIGroup(src, c.apiGroup)
		if ds.HasErrors() {
			return platform.Template{}, fmt.Errorf("改写模板 %s 的组名: %w", name, ds.Errors())
		}
	}
	scope, detail, err := templateScope(src)
	if err != nil {
		return platform.Template{}, fmt.Errorf("解析模板 %s: %w", name, err)
	}
	shots := make([]platform.TemplateScreenshot, 0, len(m.Screenshots))
	for _, s := range m.Screenshots {
		shots = append(shots, platform.TemplateScreenshot{File: s.File, Caption: s.Caption})
	}
	depts := m.Departments
	if t := catTitles[m.Category]; len(depts) == 0 && t != "" {
		depts = []string{t} // template.yaml 未写 departments 时取部门分类的显示名（第 14.8.1 节）
	}
	return platform.Template{
		Name: name, Title: m.Title, Summary: m.Summary, Category: m.Category, Departments: depts,
		Industries: m.Industries, Tags: m.Tags, Icon: m.Icon, Color: m.Color, Complexity: m.Complexity,
		Screenshots: shots, Scope: scope, Description: m.Description, ScopeDetail: detail,
		HasSamples: c.st.hasSamples(name), Sources: string(src),
	}, nil
}

// templateScope 解析模板 DSL，按资源计算范围计数与清单（按 DSL 中的顺序）。
func templateScope(src []byte) (platform.TemplateScope, platform.TemplateScopeDetail, error) {
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		return platform.TemplateScope{}, platform.TemplateScopeDetail{}, ds.Errors()
	}
	var d platform.TemplateScopeDetail
	dashboards := 0
	for _, doc := range docs {
		switch r := doc.Resource.(type) {
		case *dsl.Object:
			n := 0
			if r.Spec.Schema != nil {
				n = len(r.Spec.Schema.Properties)
			}
			d.Objects = append(d.Objects, platform.TemplateObject{Name: r.Metadata.Name, Title: r.Metadata.Title, Fields: n})
		case *dsl.Role:
			d.Roles = append(d.Roles, platform.TemplateRole{Name: r.Metadata.Name, Title: r.Metadata.Title, Summary: r.Metadata.Description})
		case *dsl.Approval:
			d.Approvals = append(d.Approvals, platform.TemplateItem{Name: r.Metadata.Name, Title: r.Metadata.Title})
		case *dsl.Workflow:
			d.Workflows = append(d.Workflows, platform.TemplateItem{Name: r.Metadata.Name, Title: r.Metadata.Title})
		case *dsl.View:
			d.Views = append(d.Views, platform.TemplateView{Name: r.Metadata.Name, Title: r.Metadata.Title, Type: r.Spec.Type})
			if r.Spec.Type == "dashboard" {
				dashboards++
			}
		case *dsl.Form:
			d.Forms = append(d.Forms, platform.TemplateItem{Name: r.Metadata.Name, Title: r.Metadata.Title})
		}
	}
	return platform.TemplateScope{Objects: len(d.Objects), Roles: len(d.Roles), Approvals: len(d.Approvals),
		Workflows: len(d.Workflows), Views: len(d.Views), Dashboards: dashboards}, d, nil
}
