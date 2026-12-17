package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// 文件预览（第 21.11.6 节，ADR-347）的纯函数单元测试。

// tinyPNG 是 1×1 透明 PNG。
var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")

func pvBuild(t *testing.T, dir, rel string, opt previewOptions) filePreview {
	t.Helper()
	p, err := previewWorkspaceFile(context.Background(), dir, rel, opt)
	if err != nil {
		t.Fatalf("预览 %s: %v", rel, err)
	}
	return p
}

func TestFilePreviewDocxHTML(t *testing.T) {
	dir := ftWorkspace(t)
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>采购制度</w:t></w:r></w:p>
<w:p><w:r><w:t xml:space="preserve">第一条 </w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t>总则</w:t></w:r><w:r><w:rPr><w:i/></w:rPr><w:t>说明</w:t></w:r></w:p>
<w:p><w:r><w:t>&lt;script&gt;alert(1)&lt;/script&gt;</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>第一项</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>第二项</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>金额</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>审批人</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>≤1万</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>部门经理</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
<w:p><w:r><w:drawing><a:graphic><a:graphicData><a:blip r:embed="rId5"/></a:graphicData></a:graphic></w:drawing></w:r></w:p>
</w:body></w:document>`
	rels := `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/></Relationships>`
	ftWrite(t, dir, "制度.docx", ftZip(t, map[string]string{
		"word/document.xml": doc, "word/_rels/document.xml.rels": rels, "word/media/image1.png": string(tinyPNG),
	}))
	p := pvBuild(t, dir, "制度.docx", previewOptions{})
	if p.Kind != "html" {
		t.Fatalf("kind = %q", p.Kind)
	}
	for _, want := range []string{"<h1>采购制度</h1>", "第一条 <strong>总则</strong><em>说明</em>", "<ul><li>第一项</li><li>第二项</li></ul>",
		"<table>", "<td>金额</td>", "<td>部门经理</td>", `<img src="data:image/png;base64,`, "&lt;script&gt;"} {
		if !strings.Contains(p.HTML, want) {
			t.Errorf("HTML 缺少 %q:\n%s", want, p.HTML)
		}
	}
	if strings.Contains(p.HTML, "<script") {
		t.Fatalf("HTML 未转义: %s", p.HTML)
	}
}

func TestFilePreviewSanitizeHTML(t *testing.T) {
	got := sanitizePreviewHTML(`<p onclick="x()">a</p><img src="https://evil/x.png"><img src="data:image/png;base64,AAAA"><a href="javascript:alert(1)">l</a><iframe src="/"></iframe>`)
	if strings.Contains(got, "onclick") || strings.Contains(got, "evil") || strings.Contains(got, "javascript") || strings.Contains(got, "iframe") {
		t.Fatalf("未消毒: %s", got)
	}
	if !strings.Contains(got, `src="data:image/png;base64,AAAA"`) {
		t.Fatalf("data 图片应保留: %s", got)
	}
}

func TestFilePreviewXLSXTable(t *testing.T) {
	dir := ftWorkspace(t)
	f := excelize.NewFile()
	_ = f.SetSheetName("Sheet1", "明细")
	_ = f.SetSheetRow("明细", "A1", &[]any{"编号", "名称", "金额"})
	for i := 2; i <= 451; i++ {
		_ = f.SetSheetRow("明细", fmt.Sprintf("A%d", i), &[]any{i - 1, fmt.Sprintf("物品%d", i-1), 10.5})
	}
	_, _ = f.NewSheet("宽表")
	for c := 1; c <= 70; c++ {
		name, _ := excelize.CoordinatesToCellName(c, 1)
		_ = f.SetCellValue("宽表", name, c)
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	ftWrite(t, dir, "报表.xlsx", buf.Bytes())
	p := pvBuild(t, dir, "报表.xlsx", previewOptions{})
	if p.Kind != "table" || p.Table == nil {
		t.Fatalf("kind = %q", p.Kind)
	}
	tb := p.Table
	if strings.Join(tb.Sheets, ",") != "明细,宽表" || tb.Sheet != "明细" || tb.TotalRows != 451 || tb.Offset != 0 || len(tb.Rows) != previewTablePageRows {
		t.Fatalf("首页: sheets=%v sheet=%s total=%d rows=%d", tb.Sheets, tb.Sheet, tb.TotalRows, len(tb.Rows))
	}
	if strings.Join(tb.Rows[0], ",") != "编号,名称,金额" || tb.Rows[1][1] != "物品1" {
		t.Fatalf("首行: %v %v", tb.Rows[0], tb.Rows[1])
	}
	p = pvBuild(t, dir, "报表.xlsx", previewOptions{Offset: 400})
	if p.Table.Offset != 400 || len(p.Table.Rows) != 51 || p.Table.Rows[0][1] != "物品400" {
		t.Fatalf("翻页: offset=%d rows=%d first=%v", p.Table.Offset, len(p.Table.Rows), p.Table.Rows[0])
	}
	p = pvBuild(t, dir, "报表.xlsx", previewOptions{Sheet: "宽表"})
	if p.Table.Sheet != "宽表" || p.Table.Columns != 70 || len(p.Table.Rows[0]) != previewTableMaxCols || !p.Table.Clipped {
		t.Fatalf("宽表列裁剪: %+v", p.Table)
	}
	if _, err := previewWorkspaceFile(context.Background(), dir, "报表.xlsx", previewOptions{Sheet: "不存在"}); err == nil {
		t.Fatal("不存在的工作表应报错")
	}
}

func TestFilePreviewCSVGBK(t *testing.T) {
	dir := ftWorkspace(t)
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String("姓名,部门\n张三,财务部\n李四,\"销售,华东\"\n")
	ftWrite(t, dir, "名单.csv", []byte(gbk))
	p := pvBuild(t, dir, "名单.csv", previewOptions{})
	if p.Kind != "table" || p.Table.TotalRows != 3 || p.Table.Rows[1][0] != "张三" || p.Table.Rows[2][1] != "销售,华东" || len(p.Table.Sheets) != 0 {
		t.Fatalf("csv: %+v", p.Table)
	}
	ftWrite(t, dir, "a.tsv", []byte("a\tb\n1\t2\n"))
	if p := pvBuild(t, dir, "a.tsv", previewOptions{}); p.Table == nil || p.Table.Rows[1][1] != "2" {
		t.Fatalf("tsv: %+v", p)
	}
}

func TestFilePreviewPPTXSlides(t *testing.T) {
	dir := ftWorkspace(t)
	slide := func(title, body string, pic bool) string {
		s := `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:cSld><p:spTree>` +
			`<p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>` + title + `</a:t></a:r></a:p></p:txBody></p:sp>` +
			`<p:sp><p:txBody><a:p><a:r><a:t>` + body + `</a:t></a:r></a:p><a:p><a:r><a:t>第二段</a:t></a:r></a:p></p:txBody></p:sp>`
		if pic {
			s += `<p:pic><p:blipFill><a:blip r:embed="rId2"/></p:blipFill></p:pic>`
		}
		return s + `</p:spTree></p:cSld></p:sld>`
	}
	rels := `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image1.png"/></Relationships>`
	ftWrite(t, dir, "汇报.pptx", ftZip(t, map[string]string{
		"ppt/slides/slide1.xml": slide("年度目标", "收入增长 20%", true), "ppt/slides/_rels/slide1.xml.rels": rels,
		"ppt/media/image1.png":  string(tinyPNG),
		"ppt/slides/slide2.xml": slide("下一步", "招聘", false),
	}))
	p := pvBuild(t, dir, "汇报.pptx", previewOptions{})
	if p.Kind != "slides" || len(p.Slides) != 2 {
		t.Fatalf("slides: %+v", p)
	}
	s1 := p.Slides[0]
	if s1.Index != 1 || s1.Title != "年度目标" || strings.Join(s1.Texts, "|") != "收入增长 20%|第二段" || len(s1.Images) != 1 ||
		!strings.HasPrefix(s1.Images[0], "data:image/png;base64,") {
		t.Fatalf("第 1 页: %+v", s1)
	}
	if p.Slides[1].Title != "下一步" || len(p.Slides[1].Images) != 0 {
		t.Fatalf("第 2 页: %+v", p.Slides[1])
	}
}

func TestFilePreviewTextKinds(t *testing.T) {
	dir := ftWorkspace(t)
	ftWrite(t, dir, "reports/周报.md", []byte("# 周报\n\n- 完成 A\n"))
	ftWrite(t, dir, "src/main.go", []byte("package main\n\nfunc main() {}\n"))
	ftWrite(t, dir, "big.log", bytes.Repeat([]byte("0123456789\n"), previewTextMaxBytes/11+100))
	ftWrite(t, dir, "x.pdf", []byte("%PDF-1.7"))
	ftWrite(t, dir, "a.png", tinyPNG)
	ftWrite(t, dir, "a.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	ftWrite(t, dir, "blob.bin", []byte{0, 1, 2, 3, 0xff, 0xfe, 0})
	if p := pvBuild(t, dir, "reports/周报.md", previewOptions{}); p.Kind != "markdown" || !strings.Contains(p.Text, "# 周报") {
		t.Fatalf("md: %+v", p)
	}
	if p := pvBuild(t, dir, "src/main.go", previewOptions{}); p.Kind != "text" || p.Language != "go" || p.Lines != 3 {
		t.Fatalf("go: %+v", p)
	}
	if p := pvBuild(t, dir, "big.log", previewOptions{}); p.Kind != "text" || !p.Truncated || len(p.Text) > previewTextMaxBytes {
		t.Fatalf("大文本应截断: kind=%s truncated=%v len=%d", p.Kind, p.Truncated, len(p.Text))
	}
	if p := pvBuild(t, dir, "x.pdf", previewOptions{}); p.Kind != "pdf" {
		t.Fatalf("pdf: %+v", p)
	}
	if p := pvBuild(t, dir, "a.png", previewOptions{}); p.Kind != "image" {
		t.Fatalf("png: %+v", p)
	}
	if p := pvBuild(t, dir, "a.svg", previewOptions{}); p.Kind != "text" || p.Language != "xml" {
		t.Fatalf("svg 应按文本显示: %+v", p)
	}
	if p := pvBuild(t, dir, "blob.bin", previewOptions{}); p.Kind != "unsupported" {
		t.Fatalf("二进制: %+v", p)
	}
}

func TestFilePreviewTooLargeAndBroken(t *testing.T) {
	dir := ftWorkspace(t)
	p := filepath.Join(dir, "巨大.docx")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(previewOfficeMaxBytes + 1)
	_ = f.Close()
	if pv := pvBuild(t, dir, "巨大.docx", previewOptions{}); pv.Kind != "too_large" || pv.LimitBytes != previewOfficeMaxBytes {
		t.Fatalf("too_large: %+v", pv)
	}
	ftWrite(t, dir, "坏.xlsx", []byte("not a zip"))
	if _, err := previewWorkspaceFile(context.Background(), dir, "坏.xlsx", previewOptions{}); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("损坏文件应给出原因: %v", err)
	}
	if _, err := previewWorkspaceFile(context.Background(), dir, "../x", previewOptions{}); err == nil {
		t.Fatal("越界路径应拒绝")
	}
}

// 版本规则（ADR-349，工作区整理方案 A）：outputs/ 是交付区，保留版本；.zeokeel/ 下（草稿、过程产物）与其他隐藏目录不留版本。
func TestFileVersionEligible(t *testing.T) {
	cases := map[string]bool{
		"reports/周报.md":            true,
		"outputs/周报.md":            true,
		"outputs/sub/明细.xlsx":      true,
		".zeokeel/work/c1/草稿.md":   false,
		".zeokeel/runs/t1/cmd.log": false,
		".zeokeel-versions/x.md":   false,
		"a/.git/x.md":              false,
		"scripts/a.py":             false,
	}
	for p, want := range cases {
		if got := fileVersionEligible(p, 10); got != want {
			t.Errorf("%s: got %v want %v", p, got, want)
		}
	}
	if fileVersionEligible("reports/大.md", fileVersionMaxBytes+1) {
		t.Error("超过上限不留版本")
	}
}
