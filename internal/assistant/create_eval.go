package assistant

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// CreateCase 是 "新建应用" 评测用例（test/fixtures/assistant/create/，第 14.4 节）：从只有 Application 的空白应用出发，
// 一次对话（允许 ≤ 1 轮追问，以 Answers 作答）内应产出无 error 的提议，且满足断言（通常含 complete_app）。
// Template 为对应的内置模板名（模板之外的需求为空），评测报告据此分组。
type CreateCase struct {
	Name     string   `yaml:"name"`
	Template string   `yaml:"template,omitempty"`
	Request  string   `yaml:"request"`
	Answers  []Answer `yaml:"answers,omitempty"`
	Initial  string   `yaml:"initial"`
	Expect   struct {
		Assertions []Assertion `yaml:"assertions"`
	} `yaml:"expect"`

	InitialSource string `yaml:"-"`
	File          string `yaml:"-"`
}

// LoadCreateCases 读取目录下（不含子目录）的全部 *.yaml 新建应用用例，按文件名排序。
func LoadCreateCases(dir string) ([]*CreateCase, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []*CreateCase
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		c := &CreateCase{File: f}
		if err := yaml.UnmarshalWithOptions(b, c, yaml.Strict()); err != nil {
			return nil, fmt.Errorf("评测用例 %s: %w", f, err)
		}
		switch {
		case c.Name == "" || c.Request == "" || c.Initial == "":
			return nil, fmt.Errorf("评测用例 %s 缺少 name、request 或 initial", f)
		case len(c.Expect.Assertions) == 0:
			return nil, fmt.Errorf("评测用例 %s 没有断言", f)
		}
		src, err := os.ReadFile(filepath.Join(dir, c.Initial))
		if err != nil {
			return nil, fmt.Errorf("评测用例 %s 的初始 DSL: %w", f, err)
		}
		c.InitialSource = string(src)
		out = append(out, c)
	}
	return out, nil
}

// checkCompleteApp 检查完整应用（第 14.4 节、第 14.8.1 节同一要求）：至少一个对象；每个对象有 Form 与 table 视图；
// 至少一个非 admin 角色；Navigation 覆盖全部对象（直接列出对象，或列出该对象的视图）。与平台的完整性检查是同一实现。
func checkCompleteApp(r Resources) error {
	if probs := CompleteAppProblems(r); len(probs) > 0 {
		return fmt.Errorf("不是完整应用：%s", strings.Join(probs, "；"))
	}
	return nil
}

// AppGap 是 "完整应用"（第 14.4 节）的一个缺项：Problem 为缺项（提议的 incomplete、评测断言的失败消息），
// Hint 为交给模型的修正指引（第 14.3.2 节）。
type AppGap struct {
	Problem string `json:"problem"`
	Hint    string `json:"hint"`
}

// CompleteAppProblems 返回不满足完整应用要求的各项（为空表示完整）；新建应用时助手据此提示模型继续（第 14.3.2 节），
// 评测断言 complete_app 用同一结果（ADR-039）。
func CompleteAppProblems(r Resources) []string {
	gaps := CompleteAppGaps(r)
	if len(gaps) == 0 {
		return nil
	}
	out := make([]string, len(gaps))
	for i, g := range gaps {
		out[i] = g.Problem
	}
	return out
}

// navCommonHint 是导航缺项的共同说明（指引中只出现一次）。
const navCommonHint = "Navigation 每个应用只有一个，重新提交时给出包含已有菜单项的完整 YAML（不要只写新增的入口）"

// completeAppGuidance 把缺项与修正指引写成交给模型的说明（每项一行）。
func completeAppGuidance(gaps []AppGap) string {
	var b strings.Builder
	nav := false
	for _, g := range gaps {
		fmt.Fprintf(&b, "\n- %s：%s", g.Problem, g.Hint)
		nav = nav || strings.HasPrefix(g.Problem, "导航未覆盖对象 ")
	}
	if nav {
		b.WriteString("\n- " + navCommonHint)
	}
	return b.String()
}

// CompleteAppGaps 返回不满足完整应用要求的各项及修正指引（为空表示完整），按对象名排序。
func CompleteAppGaps(r Resources) []AppGap {
	var objects, navs []string
	forms, navObjs := map[string]bool{}, map[string]bool{}
	tables := map[string]string{} // 对象 → 第一个 table 视图名
	viewObj := map[string]string{}
	nonAdmin := false
	keys := make([]string, 0, len(r))
	for k := range r {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		kind, name, _ := strings.Cut(k, "/")
		res := r[k]
		obj, _ := dig(res, "spec", "object").(string)
		switch kind {
		case "Object":
			objects = append(objects, name)
		case "Form":
			forms[obj] = true
		case "View":
			viewObj[name] = obj
			if typ, _ := dig(res, "spec", "type").(string); typ == "table" && tables[obj] == "" {
				tables[obj] = name
			}
		case "Role":
			nonAdmin = nonAdmin || name != "admin"
		case "Navigation":
			navs = append(navs, name)
		}
	}
	var walk func(items []any)
	walk = func(items []any) {
		for _, it := range items {
			m, _ := it.(map[string]any)
			if o, ok := m["object"].(string); ok {
				navObjs[o] = true
			}
			if v, ok := m["view"].(string); ok && viewObj[v] != "" {
				navObjs[viewObj[v]] = true
			}
			walk(asList(m["children"]))
		}
	}
	for _, n := range navs {
		walk(asList(dig(r["Navigation/"+n], "spec", "items")))
	}
	var gaps []AppGap
	add := func(problem, hint string) { gaps = append(gaps, AppGap{Problem: problem, Hint: hint}) }
	if len(objects) == 0 {
		add("没有对象", "先用 propose_changes 提交至少一个 Object（字段在 spec.schema.properties 中声明）")
	}
	for _, o := range objects {
		if !forms[o] {
			add("对象 "+o+" 没有 Form", "提交一个 Form：spec.object: "+o+"，uischema 的控件 scope 写 '#/properties/<字段名>'（字段须在对象中声明，系统列不能作控件）")
		}
		if tables[o] == "" {
			add("对象 "+o+" 没有 table 视图", "提交一个 View：spec: {object: "+o+", type: table, columns: [<字段名>…]}")
		}
		if len(navs) > 0 && !navObjs[o] {
			entry := "{object: " + o + "}"
			if v := tables[o]; v != "" {
				entry = "{view: " + v + "}"
			} else {
				entry += "（或提交 table 视图后用 {view: <视图名>}）"
			}
			add("导航未覆盖对象 "+o, "请在 Navigation/"+navs[0]+" 的 spec.items 中为其添加入口 "+entry)
		}
	}
	if !nonAdmin {
		add("没有非 admin 角色", "提交至少一个非 admin 的 Role（按最小权限列出 objects 与 actions；不要定义名为 admin 的角色）")
	}
	if len(navs) == 0 {
		add("没有 Navigation", "提交唯一的 Navigation：spec.items 为每个对象列出入口 {view: <对象的 table 视图>} 或 {object: <对象名>}，可用 {title, children} 分组")
	}
	return gaps
}
