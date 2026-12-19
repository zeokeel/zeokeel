// Package printtpl 渲染打印模板 PrintTemplate（规格第 5.22 节，ADR-087）：Go html/template 渲染 + bluemonday 清洗，
// 输出带 @page 纸张设置的完整 HTML 文档，供浏览器打印或外部 PDF 转换服务使用。条码（Code 128）与二维码自实现为内联 SVG。
package printtpl

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"sort"
	"strings"
	"sync"
	"text/template/parse"
	"time"

	"github.com/microcosm-cc/bluemonday"
)

// Paper 是纸张：Size 为 A4 | A5 | A3 | Letter | <宽>x<高>mm；Orientation 为 portrait | landscape；Margin 为 CSS 边距。
type Paper struct {
	Size        string
	Orientation string
	Margin      string
}

// Template 是一个打印模板（DSL PrintTemplate.spec 中渲染需要的部分）。
type Template struct {
	Name, Title string
	// Mode：record 每条记录渲染一次 body，记录之间分页；list 全部记录渲染一次（.records）。
	Mode      string
	Paper     Paper
	CSS       string
	Body      string
	Watermark string
}

// Options 是渲染选项。
type Options struct {
	Locale   string
	TimeZone *time.Location
	// BaseURL 是站点绝对地址前缀（link 函数用）。
	BaseURL     string
	App, Object string
	// Labels：字段名 → 枚举值 → 标题（label 函数用；明细字段可用 "<关系名>.<字段>" 作键）。
	Labels map[string]map[string]string
	// MaxBytes 是输出上限，0 表示 5 MB。
	MaxBytes int
}

// Record 是一条记录（ref / user / department 字段为 {id, title / name} 对象）。
type Record = map[string]any

// Input 是渲染数据。
type Input struct {
	Records []Record
	// Lines 与 Records 等长（可为 nil）：每条记录的组成明细，关系名 → 明细行。
	Lines   []map[string][]Record
	User    map[string]any
	Company string
	Now     time.Time
}

// Compiled 是编译后的模板。
type Compiled struct {
	t         Template
	page      string
	body      *template.Template
	watermark *template.Template
}

const (
	maxBody     = 64 * 1024
	maxCSS      = 16 * 1024
	defaultMax  = 5 << 20
	defaultSize = "A4"
)

// ErrTooLarge 表示渲染结果超过上限。
var ErrTooLarge = errors.New("打印内容超过 5 MB，请减少一次打印的记录数")

// parseFuncs 只用于解析：函数名与参数个数校验由 html/template 在执行时完成，解析时只需名字存在。
var parseFuncs = newFuncs(Options{})

// Validate 只解析模板正文（带函数表），供 DSL 校验。
func Validate(body string) error {
	if len(body) > maxBody {
		return fmt.Errorf("模板正文超过 %d KB", maxBody/1024)
	}
	if _, err := template.New("body").Funcs(parseFuncs).Parse(body); err != nil {
		return fmt.Errorf("模板正文语法错误：%w", err)
	}
	return nil
}

var (
	cssImport = regexp.MustCompile(`(?i)@import`)
	cssURL    = regexp.MustCompile(`(?i)url\(\s*(['"]?)\s*([^'")\s]*)`)
	cssBad    = regexp.MustCompile(`(?i)</style|expression\s*\(|javascript:|behavior\s*:|-moz-binding`)
)

// CheckCSS 检查模板样式：≤ 16 KB；不得 @import；url( 只允许 data: 地址；不得出现 </style、expression( 等。
func CheckCSS(css string) error {
	if len(css) > maxCSS {
		return fmt.Errorf("样式超过 %d KB", maxCSS/1024)
	}
	if cssImport.MatchString(css) {
		return errors.New("样式中不能使用 @import")
	}
	if cssBad.MatchString(css) {
		return errors.New("样式中含有不允许的内容（</style、expression、javascript: 等）")
	}
	for _, m := range cssURL.FindAllStringSubmatch(css, -1) {
		if !strings.HasPrefix(strings.ToLower(m[2]), "data:") {
			return fmt.Errorf("样式中的 url() 只能使用 data: 内联资源：%q", m[2])
		}
	}
	return nil
}

var (
	// bounded: 只读常量表，初始化后不再写入。
	paperSizes  = map[string]bool{"A3": true, "A4": true, "A5": true, "Letter": true}
	customPaper = regexp.MustCompile(`^(\d+(?:\.\d+)?)x(\d+(?:\.\d+)?)mm$`)
	marginRe    = regexp.MustCompile(`^(?:0|\d+(?:\.\d+)?(?:mm|cm|in|pt|px))(?:\s+(?:0|\d+(?:\.\d+)?(?:mm|cm|in|pt|px))){0,3}$`)
)

// pageCSS 生成 @page 规则。
func pageCSS(p Paper) (string, error) {
	size := p.Size
	if size == "" {
		size = defaultSize
	}
	orient := p.Orientation
	if orient == "" {
		orient = "portrait"
	}
	if orient != "portrait" && orient != "landscape" {
		return "", fmt.Errorf("纸张方向只能是 portrait 或 landscape：%q", orient)
	}
	margin := strings.TrimSpace(p.Margin)
	if margin == "" {
		margin = "10mm"
	}
	if !marginRe.MatchString(margin) {
		return "", fmt.Errorf("页边距格式不正确：%q（例如 12mm 10mm）", margin)
	}
	var sizeCSS string
	switch {
	case paperSizes[size]:
		sizeCSS = size + " " + orient
	case customPaper.MatchString(size):
		m := customPaper.FindStringSubmatch(size)
		w, h := m[1], m[2]
		if strings.Trim(w, "0.") == "" || strings.Trim(h, "0.") == "" {
			return "", fmt.Errorf("纸张尺寸不能为 0：%q", size)
		}
		if orient == "landscape" {
			w, h = h, w
		}
		sizeCSS = w + "mm " + h + "mm"
	default:
		return "", fmt.Errorf("纸张只能是 A4、A5、A3、Letter 或 <宽>x<高>mm：%q", size)
	}
	return fmt.Sprintf("@page { size: %s; margin: %s; }", sizeCSS, margin), nil
}

// Compile 解析模板正文与水印，检查样式与纸张。
func Compile(t Template) (*Compiled, error) {
	if t.Mode != "record" && t.Mode != "list" {
		return nil, fmt.Errorf("打印模式只能是 record 或 list：%q", t.Mode)
	}
	if err := Validate(t.Body); err != nil {
		return nil, err
	}
	if err := CheckCSS(t.CSS); err != nil {
		return nil, err
	}
	page, err := pageCSS(t.Paper)
	if err != nil {
		return nil, err
	}
	c := &Compiled{t: t, page: page}
	c.body = template.Must(template.New("body").Funcs(parseFuncs).Parse(t.Body))
	if t.Watermark != "" {
		w, err := template.New("watermark").Funcs(parseFuncs).Parse(t.Watermark)
		if err != nil {
			return nil, fmt.Errorf("水印语法错误：%w", err)
		}
		c.watermark = w
	}
	return c, nil
}

// Render 渲染完整 HTML 文档。
func (c *Compiled) Render(in Input, o Options) (string, error) {
	limit := o.MaxBytes
	if limit <= 0 {
		limit = defaultMax
	}
	funcs := newFuncs(o)
	body, err := c.body.Clone()
	if err != nil {
		return "", fmt.Errorf("复制模板：%w", err)
	}
	body.Funcs(funcs)
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	common := func() map[string]any {
		return map[string]any{"now": now, "user": in.User, "app": o.App, "object": o.Object, "company": in.Company, "title": c.t.Title}
	}
	var buf bytes.Buffer
	exec := func(data map[string]any) error {
		w := &limitWriter{b: &buf, n: limit}
		if err := body.Execute(w, data); err != nil {
			if w.over {
				return ErrTooLarge
			}
			return fmt.Errorf("渲染打印模板：%w", err)
		}
		return nil
	}
	if c.t.Mode == "list" {
		d := common()
		recs := make([]Record, len(in.Records))
		for i, r := range in.Records {
			recs[i] = normalize(r)
		}
		d["records"] = recs
		if err := exec(d); err != nil {
			return "", err
		}
	} else {
		for i, r := range in.Records {
			if i > 0 {
				buf.WriteString(string(pageBreak))
			}
			d := common()
			d["record"] = normalize(r)
			lines := map[string][]Record{}
			if i < len(in.Lines) {
				for k, rows := range in.Lines[i] {
					ls := make([]Record, len(rows))
					for j, l := range rows {
						ls[j] = normalize(l)
					}
					lines[k] = ls
				}
			}
			d["lines"] = lines
			if err := exec(d); err != nil {
				return "", err
			}
		}
	}
	clean := policy().Sanitize(buf.String())
	var wm string
	if c.watermark != nil {
		w, _ := c.watermark.Clone()
		w.Funcs(funcs)
		var b strings.Builder
		if err := w.Execute(&b, common()); err != nil {
			return "", fmt.Errorf("渲染水印：%w", err)
		}
		wm = watermarkHTML(html.UnescapeString(b.String()))
	}
	title := c.t.Title
	if title == "" {
		title = c.t.Name
	}
	var doc strings.Builder
	doc.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><title>")
	doc.WriteString(html.EscapeString(title))
	doc.WriteString("</title><style>\n")
	doc.WriteString(c.page)
	doc.WriteString("\n")
	doc.WriteString(baseCSS)
	doc.WriteString("\n")
	doc.WriteString(c.t.CSS)
	doc.WriteString("\n</style></head><body><div class=\"zk-doc\">")
	doc.WriteString(clean)
	doc.WriteString("</div>")
	doc.WriteString(wm)
	doc.WriteString("</body></html>\n")
	if doc.Len() > limit {
		return "", ErrTooLarge
	}
	return doc.String(), nil
}

// limitWriter 超过上限后停止写入并报错，避免大批量打印占满内存。
type limitWriter struct {
	b    *bytes.Buffer
	n    int
	over bool
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.b.Len()+len(p) > w.n {
		w.over = true
		return 0, ErrTooLarge
	}
	return w.b.Write(p)
}

// watermarkHTML 生成平铺的斜向半透明水印（文本已转义）。
func watermarkHTML(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	t := html.EscapeString(text)
	var b strings.Builder
	b.WriteString(`<div class="zk-watermark" aria-hidden="true">`)
	for i := 0; i < 12; i++ {
		b.WriteString("<span>" + t + "</span>")
	}
	b.WriteString("</div>")
	return b.String()
}

// baseCSS 是正式单据风格的基线样式；模板 css 在其后，可覆盖。
const baseCSS = `* { box-sizing: border-box; }
html, body { margin: 0; padding: 0; background: #fff; color: #000; }
body { font-family: "Songti SC", "SimSun", "Noto Serif CJK SC", "Source Han Serif SC", serif; font-size: 12px; line-height: 1.5;
  -webkit-print-color-adjust: exact; print-color-adjust: exact; }
h1, h2, h3, .zk-title { font-family: "Heiti SC", "SimHei", "Noto Sans CJK SC", "Source Han Sans SC", sans-serif; }
h1, .zk-title { text-align: center; font-size: 20px; letter-spacing: 4px; margin: 0 0 8px; }
table { width: 100%; border-collapse: collapse; }
th, td { border: 0.5pt solid #333; padding: 3px 6px; vertical-align: top; }
th { background: #f2f2f2; font-weight: bold; }
thead { display: table-header-group; }
tr { break-inside: avoid; }
.zk-num { text-align: right; font-variant-numeric: tabular-nums; white-space: nowrap; }
.zk-center { text-align: center; }
.zk-header { display: flex; justify-content: space-between; align-items: flex-end; border-bottom: 1.5pt solid #000; padding-bottom: 4px; margin-bottom: 8px; }
.zk-header .zk-company { font-size: 14px; font-weight: bold; }
.zk-meta { display: flex; flex-wrap: wrap; justify-content: space-between; margin: 6px 0; }
.zk-meta > * { margin-right: 16px; }
.zk-footer { margin-top: 12px; padding-top: 4px; border-top: 0.5pt solid #999; font-size: 10px; color: #555; display: flex; justify-content: space-between; }
.zk-total td { font-weight: bold; }
.zk-sign { display: flex; justify-content: space-between; margin-top: 24px; }
.zk-sign > div { flex: 1; padding-top: 28px; margin: 0 8px; border-bottom: 0.5pt solid #000; font-size: 12px; }
.zk-pagebreak { break-after: page; page-break-after: always; height: 0; }
.zk-barcode { height: 40px; }
.zk-qrcode { width: 80px; height: 80px; }
.zk-watermark { position: fixed; inset: 0; pointer-events: none; overflow: hidden; display: flex; flex-wrap: wrap;
  align-content: space-around; justify-content: space-around; opacity: 0.08; z-index: 9999; }
.zk-watermark span { transform: rotate(-30deg); font-size: 16px; white-space: nowrap; padding: 40px 30px; }
@media screen { body { padding: 16px; } }`

var (
	// styleValue 允许的内联样式值：不含 url(、expression( 等函数，只允许 rgb()/rgba()。
	styleValue = regexp.MustCompile(`^(?:[a-z0-9#%.,\-\s'"_]|rgba?\([0-9.,%\s]*\))*$`)
	// policy 返回打印正文的清洗策略（并发安全，只构造一次）。
	policy = sync.OnceValue(newPolicy)
)

// newPolicy 构造清洗策略：允许排版、表格、图片（只限 data:image）与 class / style；
// 去掉脚本、事件属性、外链资源。
func newPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("div", "span", "p", "h1", "h2", "h3", "h4", "h5", "h6", "b", "i", "u", "s", "strong", "em",
		"br", "hr", "small", "sub", "sup", "ul", "ol", "li", "dl", "dt", "dd", "section", "header", "footer",
		"blockquote", "pre", "code", "figure", "figcaption")
	p.AllowElements("table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption", "colgroup", "col")
	p.AllowAttrs("class").Matching(bluemonday.SpaceSeparatedTokens).Globally()
	p.AllowAttrs("title", "lang", "dir").Globally()
	p.AllowAttrs("aria-hidden").Globally()
	p.AllowAttrs("colspan", "rowspan", "span").Matching(bluemonday.Integer).OnElements("td", "th", "col", "colgroup")
	p.AllowAttrs("width", "height").Matching(bluemonday.NumberOrPercent).OnElements("td", "th", "table", "col", "img")
	p.AllowAttrs("align").Matching(regexp.MustCompile(`(?i)^(left|right|center|justify)$`)).OnElements("td", "th", "tr", "p", "div", "table", "h1", "h2", "h3")
	p.AllowAttrs("valign").Matching(regexp.MustCompile(`(?i)^(top|middle|bottom)$`)).OnElements("td", "th", "tr")
	p.AllowStyles(
		"text-align", "vertical-align", "font-size", "font-weight", "font-style", "font-family", "color",
		"background-color", "background", "width", "height", "min-width", "max-width", "min-height", "max-height",
		"margin", "margin-top", "margin-right", "margin-bottom", "margin-left",
		"padding", "padding-top", "padding-right", "padding-bottom", "padding-left",
		"border", "border-top", "border-right", "border-bottom", "border-left", "border-collapse", "border-color",
		"border-width", "border-style", "line-height", "letter-spacing", "white-space", "display", "float",
		"text-decoration", "text-indent", "page-break-before", "page-break-after", "page-break-inside",
		"break-before", "break-after", "break-inside", "flex", "justify-content", "align-items", "gap",
	).Matching(styleValue).Globally()
	p.AllowElements("img")
	p.AllowAttrs("alt").OnElements("img")
	p.AllowAttrs("src").OnElements("img")
	p.AllowDataURIImages()
	return p
}

// FieldRefs 遍历模板正文中 .record.<字段> 的引用，返回去重排序后的第一层字段名（供 DSL 校验给出警告）。
func FieldRefs(body string) ([]string, error) {
	trees, err := parse.Parse("body", body, "{{", "}}", parseFuncs)
	if err != nil {
		return nil, fmt.Errorf("模板正文语法错误：%w", err)
	}
	seen := map[string]bool{}
	var walk func(n parse.Node)
	walkPipe := func(p *parse.PipeNode) {
		if p == nil {
			return
		}
		for _, cmd := range p.Cmds {
			for _, a := range cmd.Args {
				walk(a)
			}
		}
	}
	walk = func(n parse.Node) {
		switch x := n.(type) {
		case nil:
		case *parse.ListNode:
			if x == nil {
				return
			}
			for _, c := range x.Nodes {
				walk(c)
			}
		case *parse.ActionNode:
			walkPipe(x.Pipe)
		case *parse.IfNode:
			walkPipe(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.RangeNode:
			walkPipe(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.WithNode:
			walkPipe(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.TemplateNode:
			walkPipe(x.Pipe)
		case *parse.PipeNode:
			walkPipe(x)
		case *parse.FieldNode:
			if len(x.Ident) >= 2 && x.Ident[0] == "record" {
				seen[x.Ident[1]] = true
			}
		case *parse.ChainNode:
			walk(x.Node)
		}
	}
	for _, t := range trees {
		walk(t.Root)
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}
