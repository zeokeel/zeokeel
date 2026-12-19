package platform

import (
	"bytes"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// htmlToMarkdown 把网页转换为简化 Markdown（第 21.8.6 节）：去掉脚本、样式、导航、页眉页脚、表单等，
// 保留标题、段落、列表、链接、表格与代码块；相对链接按 base 解析。返回 <title> 与正文。
func htmlToMarkdown(src []byte, base *url.URL) (string, string) {
	doc, err := html.Parse(bytes.NewReader(src))
	if err != nil {
		return "", string(src)
	}
	w := &mdWriter{base: base}
	w.walk(doc)
	return strings.Join(strings.Fields(w.title), " "), w.result()
}

// bounded: 只读常量表，初始化后不再写入。
var mdSkip = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Nav: true, atom.Header: true, atom.Footer: true,
	atom.Aside: true, atom.Form: true, atom.Svg: true, atom.Iframe: true, atom.Template: true, atom.Button: true,
	atom.Select: true, atom.Textarea: true, atom.Input: true, atom.Canvas: true, atom.Object: true, atom.Embed: true,
}

// bounded: 只读常量表，初始化后不再写入。
var mdBlock = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Main: true, atom.Blockquote: true,
	atom.Ul: true, atom.Ol: true, atom.Dl: true, atom.Dt: true, atom.Dd: true, atom.Figure: true, atom.Figcaption: true,
	atom.Address: true, atom.Details: true, atom.Summary: true, atom.Hr: true, atom.Body: true,
}

type mdWriter struct {
	base  *url.URL
	title string
	out   strings.Builder
	pre   int
	lists []listState
}

type listState struct {
	ordered bool
	n       int
}

func (w *mdWriter) blank() { w.out.WriteString("\n\n") }

func (w *mdWriter) text(s string) {
	if w.pre > 0 {
		w.out.WriteString(s)
		return
	}
	s = mdCollapse(s)
	if s == "" {
		return
	}
	cur := w.out.String()
	if s[0] == ' ' && (cur == "" || strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\n")) {
		s = s[1:]
	}
	w.out.WriteString(s)
}

func mdCollapse(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

func (w *mdWriter) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.ElementNode:
	default:
		w.children(n)
		return
	}
	if n.DataAtom == atom.Title {
		if w.title == "" && n.FirstChild != nil {
			w.title = mdTextOf(n)
		}
		return
	}
	if n.DataAtom == atom.Head {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.DataAtom == atom.Title && w.title == "" {
				w.title = mdTextOf(c)
			}
		}
		return
	}
	if mdSkip[n.DataAtom] || mdAttr(n, "hidden") != "" || strings.EqualFold(mdAttr(n, "aria-hidden"), "true") {
		return
	}
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		level := int(n.Data[1] - '0')
		t := strings.TrimSpace(mdCollapse(mdTextOf(n)))
		if t != "" {
			w.blank()
			w.out.WriteString(strings.Repeat("#", level) + " " + t)
			w.blank()
		}
	case atom.Br:
		w.out.WriteString("\n")
	case atom.Pre:
		w.blank()
		w.out.WriteString("```\n")
		w.pre++
		w.children(n)
		w.pre--
		w.out.WriteString("\n```")
		w.blank()
	case atom.Code:
		if w.pre > 0 {
			w.children(n)
		} else {
			w.out.WriteString("`" + strings.TrimSpace(mdCollapse(mdTextOf(n))) + "`")
		}
	case atom.A:
		t := strings.TrimSpace(mdCollapse(mdTextOf(n)))
		href := w.resolve(mdAttr(n, "href"))
		switch {
		case t == "":
		case href == "":
			w.text(t)
		default:
			w.text(" ")
			w.out.WriteString("[" + t + "](" + href + ")")
		}
	case atom.Img:
		if alt := strings.TrimSpace(mdAttr(n, "alt")); alt != "" {
			w.text(" [图片：" + alt + "] ")
		}
	case atom.Ul, atom.Ol:
		w.lists = append(w.lists, listState{ordered: n.DataAtom == atom.Ol})
		w.out.WriteString("\n")
		w.children(n)
		w.lists = w.lists[:len(w.lists)-1]
		w.out.WriteString("\n")
	case atom.Li:
		indent := strings.Repeat("  ", max(len(w.lists)-1, 0))
		mark := "- "
		if len(w.lists) > 0 && w.lists[len(w.lists)-1].ordered {
			w.lists[len(w.lists)-1].n++
			mark = strconv.Itoa(w.lists[len(w.lists)-1].n) + ". "
		}
		w.out.WriteString("\n" + indent + mark)
		w.children(n)
	case atom.Table:
		w.blank()
		w.table(n)
		w.blank()
	default:
		block := mdBlock[n.DataAtom]
		if block {
			w.blank()
		}
		w.children(n)
		if block {
			w.blank()
		}
	}
}

func (w *mdWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c)
	}
}

func (w *mdWriter) table(t *html.Node) {
	var rows [][]string
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			switch c.DataAtom {
			case atom.Tr:
				var cells []string
				for td := c.FirstChild; td != nil; td = td.NextSibling {
					if td.Type == html.ElementNode && (td.DataAtom == atom.Td || td.DataAtom == atom.Th) {
						cells = append(cells, strings.ReplaceAll(strings.TrimSpace(mdCollapse(mdTextOf(td))), "|", "\\|"))
					}
				}
				if len(cells) > 0 {
					rows = append(rows, cells)
				}
			case atom.Table:
				// 嵌套表格按普通内容展开
			default:
				visit(c)
			}
		}
	}
	visit(t)
	for i, r := range rows {
		w.out.WriteString("| " + strings.Join(r, " | ") + " |\n")
		if i == 0 {
			seps := make([]string, len(r))
			for j := range seps {
				seps[j] = "---"
			}
			w.out.WriteString("| " + strings.Join(seps, " | ") + " |\n")
		}
	}
}

func (w *mdWriter) resolve(href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if w.base != nil {
		u = w.base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto" {
		return ""
	}
	return u.String()
}

var mdBlankLines = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)

func (w *mdWriter) result() string {
	lines := strings.Split(w.out.String(), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	s := strings.Join(lines, "\n")
	s = mdBlankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func mdTextOf(n *html.Node) string {
	var b strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode && mdSkip[n.DataAtom] {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return b.String()
}

func mdAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
