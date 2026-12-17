package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Markdown 导出 Word（第 21.11.8 节，ADR-350）的单元测试：生成的 .docx 结构完整、XML 合法，内容可被预览解析回来。

const exportSampleMD = "# 月度报告\n\n本月**收入**增长 *20%*，详见 `附表`。\n\n## 要点\n\n- 第一项\n- 第二项\n  - 子项\n\n1. 步骤一\n2. 步骤二\n\n> 引用的话\n\n" +
	"```\ncode <a> & b\n```\n\n| 部门 | 金额 |\n| --- | ---: |\n| 财务 | 100 |\n| 销售 | 200 |\n\n---\n\n见 [官网](https://example.com) 与 <b>危险</b>。\n"

func TestMarkdownToDocxStructure(t *testing.T) {
	data, err := markdownToDocx(exportSampleMD, "月度报告")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("不是合法 zip: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
		rc, _ := f.Open()
		body, _ := io.ReadAll(rc)
		_ = rc.Close()
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			dec := xml.NewDecoder(bytes.NewReader(body))
			for {
				if _, err := dec.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s 不是合法 XML: %v", f.Name, err)
				}
			}
		}
	}
	for _, want := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml", "word/numbering.xml",
		"word/_rels/document.xml.rels", "docProps/core.xml"} {
		if !names[want] {
			t.Errorf("缺少部件 %s", want)
		}
	}
}

func TestMarkdownToDocxRoundTrip(t *testing.T) {
	data, err := markdownToDocx(exportSampleMD, "月度报告")
	if err != nil {
		t.Fatal(err)
	}
	dir := ftWorkspace(t)
	ftWrite(t, dir, "月度报告.docx", data)
	f, err := os.Open(filepath.Join(dir, "月度报告.docx"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	z, err := openAgentZip(f, fi)
	if err != nil {
		t.Fatal(err)
	}
	h, err := previewDocxHTML(context.Background(), z)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<h1>月度报告</h1>", "<h2>要点</h2>", "<strong>收入</strong>", "<em>20%</em>", "<li>第一项</li>", "<li>子项</li>",
		"<ol><li>步骤一</li><li>步骤二</li></ol>", "引用的话", "code &lt;a&gt; &amp; b", "<td>财务</td>", "<td>200</td>", "官网", "&lt;b&gt;危险&lt;/b&gt;"} {
		if !strings.Contains(h, want) {
			t.Errorf("往返后缺少 %q:\n%s", want, h)
		}
	}
	if strings.Contains(h, "| --- |") || strings.Contains(h, "**") {
		t.Fatalf("Markdown 标记未转换: %s", h)
	}
}

func TestParseMarkdownBlocks(t *testing.T) {
	bs := parseMarkdownBlocks("# 标题\n正文一\n正文二\n\n* a\n* b\n\n3. c\n\n    缩进代码\n")
	kinds := []string{}
	for _, b := range bs {
		kinds = append(kinds, b.kind)
	}
	if strings.Join(kinds, ",") != "heading,para,bullet,bullet,number,code" {
		t.Fatalf("块类型: %v", kinds)
	}
	if bs[1].text != "正文一 正文二" {
		t.Fatalf("段落合并: %q", bs[1].text)
	}
	runs := parseMarkdownInline("a **b** *c* `d` [e](http://x) ~~f~~ \\*g")
	var got []string
	for _, r := range runs {
		tag := ""
		if r.bold {
			tag += "B"
		}
		if r.italic {
			tag += "I"
		}
		if r.code {
			tag += "C"
		}
		if r.strike {
			tag += "S"
		}
		got = append(got, tag+":"+r.text)
	}
	if strings.Join(got, "|") != ":a |B:b|: |I:c|: |C:d|: |:e|: |S:f|: *g" {
		t.Fatalf("行内: %v", got)
	}
}

// 分隔线：三个及以上相同的 - * _（可夹空格）；混用或不足三个不是分隔线。
// 旧实现用了 Go 不支持的反向引用 \1，包初始化即 panic（协调者反馈）。
func TestParseMarkdownHorizontalRule(t *testing.T) {
	for _, src := range []string{"---", "***", "___", "- - -", " * * * * ", "_____"} {
		bs := parseMarkdownBlocks(src + "\n")
		if len(bs) != 1 || bs[0].kind != "hr" {
			t.Errorf("%q 应为分隔线，得到 %+v", src, bs)
		}
	}
	for _, src := range []string{"--", "-*-", "*_*"} {
		bs := parseMarkdownBlocks(src + "\n")
		if len(bs) == 1 && bs[0].kind == "hr" {
			t.Errorf("%q 不应为分隔线", src)
		}
	}
}

// B12（ADR-370）：代码块在预览里保留缩进、空行与制表符，用 <pre><code> 等宽显示；普通段落不受影响。
func TestDocxPreviewKeepsCodeIndent(t *testing.T) {
	md := "说明\n\n```\ndef f(x):\n    if x:\n\treturn 1\n\n    return 0\n```\n\n结尾\n"
	data, err := markdownToDocx(md, "代码")
	if err != nil {
		t.Fatal(err)
	}
	dir := ftWorkspace(t)
	ftWrite(t, dir, "代码.docx", data)
	f, err := os.Open(filepath.Join(dir, "代码.docx"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	z, err := openAgentZip(f, fi)
	if err != nil {
		t.Fatal(err)
	}
	h, err := previewDocxHTML(context.Background(), z)
	if err != nil {
		t.Fatal(err)
	}
	want := "<pre><code>def f(x):\n    if x:\n\treturn 1\n\n    return 0</code></pre>"
	if !strings.Contains(h, want) {
		t.Fatalf("代码块缩进丢失，想要 %q:\n%s", want, h)
	}
	if !strings.Contains(h, "<p>说明</p>") || !strings.Contains(h, "<p>结尾</p>") {
		t.Fatalf("普通段落受影响:\n%s", h)
	}
	// 经过净化策略后 pre/code 仍保留
	if s := sanitizePreviewHTML(h); !strings.Contains(s, want) {
		t.Fatalf("净化后代码块丢失:\n%s", s)
	}
}

// 段落属性里的制表位定义（w:pPr/w:tabs/w:tab）不是正文里的制表符，不应插入空白。
func TestDocxPreviewIgnoresTabStops(t *testing.T) {
	doc := `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:pPr><w:pStyle w:val="Code"/><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr><w:r><w:t xml:space="preserve">  x = 1</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="Code"/></w:pPr><w:r><w:tab/><w:t>y</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr><w:r><w:t>正文</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	styles := `<?xml version="1.0" encoding="UTF-8"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:style w:type="paragraph" w:styleId="Code"><w:name w:val="Source Code"/></w:style></w:styles>`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"word/document.xml": doc, "word/styles.xml": styles} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	dir := ftWorkspace(t)
	ftWrite(t, dir, "t.docx", buf.Bytes())
	f, err := os.Open(filepath.Join(dir, "t.docx"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	z, err := openAgentZip(f, fi)
	if err != nil {
		t.Fatal(err)
	}
	h, err := previewDocxHTML(context.Background(), z)
	if err != nil {
		t.Fatal(err)
	}
	if want := "<pre><code>  x = 1\n\ty</code></pre><p>正文</p>"; h != want {
		t.Fatalf("想要 %q，得到 %q", want, h)
	}
}
