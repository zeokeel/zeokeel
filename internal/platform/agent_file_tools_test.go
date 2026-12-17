package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// 助理文件工具（第 21.8.7 节，ADR-311～314）的纯函数单元测试：路径校验、按格式读取、列出、搜索、编辑。

func ftWorkspace(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func ftWrite(t *testing.T, dir, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func ftErrMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestAgentFileRelPath(t *testing.T) {
	cases := []struct {
		in, want, err string
	}{
		{"uploads/a.yaml", "uploads/a.yaml", ""},
		{"./uploads/a.yaml", "uploads/a.yaml", ""},
		{"/mnt/workspace/uploads/a.yaml", "uploads/a.yaml", ""},
		{"/mnt/workspace", ".", ""},
		{"", ".", ""},
		{"/etc/passwd", "", "只能访问工作区"},
		{"../other/x", "", "只能访问工作区"},
		{"uploads/../../x", "", "只能访问工作区"},
		{"a\x00b", "", "非法字符"},
		{`a\b`, "", "非法字符"},
		{"~/x", "", "只能访问工作区"},
	}
	for _, c := range cases {
		got, err := agentWorkspaceRel(c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%q: 期望错误含 %q，得到 %v / %q", c.in, c.err, err, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q: got %q err %v, want %q", c.in, got, err, c.want)
		}
	}
}

func TestAgentReadFileSymlinkEscape(t *testing.T) {
	dir := ftWorkspace(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("机密"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, p := range []string{"link.txt", "linkdir/secret.txt", "/mnt/workspace/linkdir/secret.txt"} {
		out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: p})
		if err == nil || !strings.Contains(err.Error(), "符号链接") {
			t.Errorf("%s: 符号链接应拒绝，得到 %v / %+v", p, err, out)
		}
	}
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "../" + filepath.Base(filepath.Dir(outside)) + "/secret.txt"}); err == nil {
		t.Error("目录穿越应拒绝")
	}
	// 编辑与写入同样拒绝符号链接
	if _, err := agentWriteFile(ctx, dir, agentWriteFileIn{Path: "linkdir/new.txt", Content: "x"}, nil); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Errorf("写入经符号链接目录应拒绝: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(outside), "new.txt")); err == nil {
		t.Error("不应在工作区外创建文件")
	}
	// 列出与搜索跳过符号链接
	ls, err := agentListFiles(ctx, dir, agentListFilesIn{})
	if err != nil || len(ls.Files) != 0 {
		t.Errorf("列出应跳过符号链接: %v %+v", err, ls)
	}
	sr, err := agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "机密"})
	if err != nil || sr.Total != 0 {
		t.Errorf("搜索应跳过符号链接: %v %+v", err, sr)
	}
}

func TestAgentReadFileTextPaging(t *testing.T) {
	dir := ftWorkspace(t)
	var b strings.Builder
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&b, "key%d: value%d\n", i, i)
	}
	ftWrite(t, dir, "uploads/big.yaml", []byte(b.String()))
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "uploads/big.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != "text" || out.TotalLines != 2500 || out.StartLine != 1 || out.EndLine != 2000 || out.NextOffset != 2001 {
		t.Fatalf("默认读取前 2000 行: %+v", out.agentFileMeta)
	}
	if !strings.HasPrefix(out.Content, "     1\tkey1: value1\n") || !strings.Contains(out.Content, "  2000\tkey2000: value2000") || strings.Contains(out.Content, "key2001:") {
		t.Fatalf("内容应带行号: %q", out.Content[:60])
	}
	if !strings.Contains(out.Note, "共 2500 行") || !strings.Contains(out.Note, "offset=2001") {
		t.Fatalf("截断说明: %q", out.Note)
	}
	out2, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "/mnt/workspace/uploads/big.yaml", Offset: 2001})
	if err != nil || out2.StartLine != 2001 || out2.EndLine != 2500 || out2.NextOffset != 0 || out2.Truncated {
		t.Fatalf("第二段: %v %+v", err, out2.agentFileMeta)
	}
	// max_chars 限制：停在整行
	out3, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "uploads/big.yaml", MaxChars: 1000})
	if err != nil || out3.EndLine >= 100 || !out3.Truncated || out3.NextOffset != out3.EndLine+1 || len([]rune(out3.Content)) > 1000 {
		t.Fatalf("max_chars: %v %+v", err, out3.agentFileMeta)
	}
	// 超长行截断
	ftWrite(t, dir, "long.txt", []byte("短行\n"+strings.Repeat("长", 3000)+"\n尾行"))
	out4, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "long.txt"})
	if err != nil || out4.TotalLines != 3 || !strings.Contains(out4.Content, "本行共 3000 字") || !strings.Contains(out4.Content, "尾行") {
		t.Fatalf("超长行: %v %+v", err, out4)
	}
	// offset 越界
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "long.txt", Offset: 10}); err == nil || !strings.Contains(err.Error(), "共 3 行") {
		t.Fatalf("offset 越界应说明总行数: %v", err)
	}
	// 不存在
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "nope.txt"}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在: %v", err)
	}
	// 目录：提示用 list_files
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "uploads"}); err == nil || !strings.Contains(err.Error(), "list_files") {
		t.Fatalf("目录: %v", err)
	}
}

func TestAgentReadFileEncodings(t *testing.T) {
	dir := ftWorkspace(t)
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("姓名,部门\n张三,财务部\n"))
	if err != nil {
		t.Fatal(err)
	}
	ftWrite(t, dir, "gbk.txt", gbk)
	ftWrite(t, dir, "bom.txt", append([]byte{0xEF, 0xBB, 0xBF}, []byte("带 BOM 的文本")...))
	ftWrite(t, dir, "u16.txt", []byte{0xFF, 0xFE, 'h', 0, 'i', 0, '\n', 0, 0x2D, 0x4E}) // "hi\n中"
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "gbk.txt"})
	if err != nil || out.Encoding != "gb18030" || !strings.Contains(out.Content, "张三,财务部") {
		t.Fatalf("GBK: %v %+v", err, out)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "bom.txt"})
	if err != nil || out.Encoding != "utf-8-bom" || !strings.Contains(out.Content, "\t带 BOM 的文本") {
		t.Fatalf("BOM: %v %+v", err, out)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "u16.txt"})
	if err != nil || out.Encoding != "utf-16le" || !strings.Contains(out.Content, "中") {
		t.Fatalf("UTF-16: %v %+v", err, out)
	}
	// GBK CSV：表头 + 行
	ftWrite(t, dir, "人员.csv", gbk)
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "人员.csv"})
	if err != nil || out.Kind != "table" || out.TotalRows != 1 || strings.Join(out.Columns, ",") != "姓名,部门" || !strings.Contains(out.Content, "张三 | 财务部") {
		t.Fatalf("GBK CSV: %v %+v", err, out)
	}
}

func TestAgentReadFileCSVAndTSV(t *testing.T) {
	dir := ftWorkspace(t)
	var b strings.Builder
	b.WriteString("编号,名称,备注\n")
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "%d,资产%d,\"含,逗号\"\n", i, i)
	}
	ftWrite(t, dir, "a.csv", []byte(b.String()))
	ftWrite(t, dir, "b.tsv", []byte("x\ty\n1\t2\n"))
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "a.csv", Offset: 11, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if out.TotalRows != 30 || out.StartLine != 11 || out.EndLine != 15 || out.NextOffset != 16 || !strings.Contains(out.Content, "11 | 资产11 | 含,逗号") {
		t.Fatalf("CSV 分页: %+v", out)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "b.tsv"})
	if err != nil || out.Kind != "table" || strings.Join(out.Columns, ",") != "x,y" || !strings.Contains(out.Content, "1 | 2") {
		t.Fatalf("TSV: %v %+v", err, out)
	}
}

func TestAgentReadFileXLSX(t *testing.T) {
	dir := ftWorkspace(t)
	f := excelize.NewFile()
	_ = f.SetSheetName("Sheet1", "资产清单")
	_ = f.SetSheetRow("资产清单", "A1", &[]any{"编号", "名称", "金额", "购入日期", "在用"})
	for i := 2; i <= 41; i++ {
		_ = f.SetSheetRow("资产清单", fmt.Sprintf("A%d", i), &[]any{i - 1, fmt.Sprintf("笔记本%d", i-1), 4999.5, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), true})
	}
	style, _ := f.NewStyle(&excelize.Style{NumFmt: 14})
	_ = f.SetCellStyle("资产清单", "D2", "D41", style)
	_, _ = f.NewSheet("汇总")
	_ = f.SetCellValue("汇总", "A1", "合计")
	_ = f.SetCellValue("汇总", "C1", 40)
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	ftWrite(t, dir, "uploads/资产.xlsx", buf.Bytes())
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "uploads/资产.xlsx", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != "workbook" || len(out.Sheets) != 2 || out.Sheets[0].Name != "资产清单" || out.Sheets[0].Rows != 41 || out.Sheet != "资产清单" {
		t.Fatalf("工作表列表: %+v", out)
	}
	if strings.Join(out.Columns, ",") != "编号,名称,金额,购入日期,在用" || out.TotalRows != 40 || out.EndLine != 10 || out.NextOffset != 11 {
		t.Fatalf("表头与分页: %+v", out)
	}
	if !strings.Contains(out.Content, "1 | 笔记本1 | 4999.5 | 2026-01-02 | TRUE") {
		t.Fatalf("单元格（共享字符串/数值/日期/布尔）: %q", out.Content)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "uploads/资产.xlsx", Sheet: "2"})
	if err != nil || out.Sheet != "汇总" || !strings.Contains(out.Content, "合计 |  | 40") {
		t.Fatalf("按序号选表（空单元格占位）: %v %+v", err, out)
	}
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "uploads/资产.xlsx", Sheet: "不存在"}); err == nil || !strings.Contains(err.Error(), "资产清单") {
		t.Fatalf("不存在的表应列出可选表: %v", err)
	}
}

func ftZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAgentReadFileDOCXAndPPTX(t *testing.T) {
	dir := ftWorkspace(t)
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>采购制度</w:t></w:r></w:p>
<w:p><w:r><w:t xml:space="preserve">第一条 </w:t></w:r><w:r><w:t>总则</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="2"/></w:pPr><w:r><w:t>审批流程</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>金额</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>审批人</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>≤1万</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>部门经理</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	styles := `<?xml version="1.0"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:style w:styleId="2"><w:name w:val="heading 2"/></w:style></w:styles>`
	ftWrite(t, dir, "制度.docx", ftZip(t, map[string]string{"word/document.xml": doc, "word/styles.xml": styles}))
	slide := func(txt string) string {
		return `<p:sld xmlns:p="p" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>` + txt + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	}
	ftWrite(t, dir, "汇报.pptx", ftZip(t, map[string]string{"ppt/slides/slide1.xml": slide("年度目标"), "ppt/slides/slide2.xml": slide("下一步计划"), "ppt/slides/slide10.xml": slide("谢谢")}))
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "制度.docx"})
	if err != nil || out.Kind != "document" {
		t.Fatalf("docx: %v %+v", err, out)
	}
	for _, want := range []string{"# 采购制度", "第一条 总则", "## 审批流程", "金额 | 审批人", "≤1万 | 部门经理"} {
		if !strings.Contains(out.Content, want) {
			t.Errorf("docx 缺少 %q: %q", want, out.Content)
		}
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "汇报.pptx"})
	if err != nil || out.Kind != "slides" || out.Slides != 3 {
		t.Fatalf("pptx: %v %+v", err, out)
	}
	if i, j := strings.Index(out.Content, "## 第 2 页"), strings.Index(out.Content, "## 第 3 页"); i < 0 || j < i || !strings.Contains(out.Content, "下一步计划") || !strings.Contains(out.Content[j:], "谢谢") {
		t.Fatalf("pptx 页序: %q", out.Content)
	}
}

func TestAgentReadFileJSON(t *testing.T) {
	dir := ftWorkspace(t)
	items := make([]map[string]any, 0, 300)
	for i := range 300 {
		items = append(items, map[string]any{"id": i, "name": fmt.Sprintf("n%d", i)})
	}
	raw, _ := json.Marshal(map[string]any{"version": 2, "items": items, "meta": map[string]any{"owner": "财务"}})
	ftWrite(t, dir, "data.json", raw)
	out, err := agentReadFile(context.Background(), dir, agentReadFileIn{Path: "data.json", Limit: 50})
	if err != nil || out.Kind != "json" {
		t.Fatalf("json: %v %+v", err, out)
	}
	if out.TotalLines < 1000 || !strings.Contains(out.Content, `  "items": [`) {
		t.Fatalf("应格式化后分页: %+v", out.agentFileMeta)
	}
	if !strings.Contains(out.Outline, "items: 数组（300 项）") || !strings.Contains(out.Outline, "meta: 对象") {
		t.Fatalf("结构概要: %q", out.Outline)
	}
}

// ftPDF 生成一个最小的多页 PDF（Helvetica 文本）。
func ftPDF(pages []string) []byte {
	var objs []string
	n := len(pages)
	kids := make([]string, n)
	for i := range n {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, txt := range pages {
		stream := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", txt)
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestAgentReadFilePDF(t *testing.T) {
	dir := ftWorkspace(t)
	pages := make([]string, 25)
	for i := range pages {
		pages[i] = fmt.Sprintf("Page text %d", i+1)
	}
	ftWrite(t, dir, "report.pdf", ftPDF(pages))
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "report.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != "pdf" || out.TotalPages != 25 || out.Pages != "1-20" || !strings.Contains(out.Content, "--- 第 20 页 ---") || strings.Contains(out.Content, "第 21 页") || !strings.Contains(out.Content, "Page text 3") {
		t.Fatalf("PDF 默认前 20 页: %+v", out)
	}
	if !strings.Contains(out.Note, "pages=\"21-25\"") {
		t.Fatalf("PDF 续读提示: %q", out.Note)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "report.pdf", Pages: "24-30"})
	if err != nil || out.Pages != "24-25" || !strings.Contains(out.Content, "Page text 25") {
		t.Fatalf("PDF 指定页: %v %+v", err, out)
	}
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "report.pdf", Pages: "1-30"}); err == nil || !strings.Contains(err.Error(), "20 页") {
		t.Fatalf("单次超过 20 页应拒绝: %v", err)
	}
	ftWrite(t, dir, "bad.pdf", []byte("%PDF-1.4 broken"))
	if _, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "bad.pdf"}); err == nil || !strings.Contains(err.Error(), "PDF") {
		t.Fatalf("损坏 PDF 应给出业务化错误: %v", err)
	}
}

func TestAgentReadFileImageAndBinary(t *testing.T) {
	dir := ftWorkspace(t)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	png := pngBuf.Bytes()
	ftWrite(t, dir, "pic.png", png)
	ftWrite(t, dir, "a.bin", []byte{0, 1, 2, 3, 0, 0, 0xff, 0x10})
	ftWrite(t, dir, "x.zip", ftZip(t, map[string]string{"a.txt": "hi"}))
	ctx := context.Background()
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "pic.png"})
	if err != nil || out.Kind != "image" || out.Mime != "image/png" || out.Width != 3 || out.Height != 2 {
		t.Fatalf("图片: %v %+v", err, out)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "a.bin"})
	if err != nil || out.Kind != "binary" || out.Bytes != 8 || out.Hint == "" {
		t.Fatalf("二进制: %v %+v", err, out)
	}
	out, err = agentReadFile(ctx, dir, agentReadFileIn{Path: "x.zip"})
	if err != nil || out.Kind != "binary" || out.Mime != "application/zip" {
		t.Fatalf("压缩包: %v %+v", err, out)
	}
}

func TestAgentListFiles(t *testing.T) {
	dir := ftWorkspace(t)
	base := time.Now().Add(-time.Hour)
	files := []string{"uploads/a.xlsx", "uploads/sub/b.xlsx", "reports/c.md", ".home/.bashrc", ".zeokeel/outputs/t/1.txt", "d.txt"}
	for i, f := range files {
		ftWrite(t, dir, f, []byte(strings.Repeat("x", i+1)))
		at := base.Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(filepath.Join(dir, f), at, at)
	}
	ctx := context.Background()
	out, err := agentListFiles(ctx, dir, agentListFilesIn{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range out.Files {
		got = append(got, f.Path)
	}
	if strings.Join(got, ",") != "d.txt,reports/c.md,uploads/sub/b.xlsx,uploads/a.xlsx" {
		t.Fatalf("按修改时间倒序且跳过隐藏: %v", got)
	}
	if out.Files[0].Type != "文本" || out.Files[2].Type != "Excel 表格" {
		t.Fatalf("类型: %+v", out.Files)
	}
	out, err = agentListFiles(ctx, dir, agentListFilesIn{Pattern: "**/*.xlsx"})
	if err != nil || len(out.Files) != 2 {
		t.Fatalf("** glob: %v %+v", err, out)
	}
	out, err = agentListFiles(ctx, dir, agentListFilesIn{Path: "uploads", Pattern: "*.xlsx"})
	if err != nil || len(out.Files) != 1 || out.Files[0].Path != "uploads/a.xlsx" {
		t.Fatalf("目录内 glob: %v %+v", err, out)
	}
	out, err = agentListFiles(ctx, dir, agentListFilesIn{Path: ".zeokeel"})
	if err != nil || len(out.Files) != 1 {
		t.Fatalf("显式隐藏目录: %v %+v", err, out)
	}
	out, err = agentListFiles(ctx, dir, agentListFilesIn{IncludeHidden: true, Limit: 2})
	if err != nil || len(out.Files) != 2 || !out.Truncated || out.Total != 6 {
		t.Fatalf("include_hidden + limit: %v %+v", err, out)
	}
	if _, err := agentListFiles(ctx, dir, agentListFilesIn{Path: "../"}); err == nil {
		t.Fatal("越界目录应拒绝")
	}
}

func TestAgentSearchFiles(t *testing.T) {
	dir := ftWorkspace(t)
	ftWrite(t, dir, "a.yaml", []byte("name: 固定资产\nfields:\n  - 合同编号\n  - 金额\n  - 合同编号备注\n"))
	ftWrite(t, dir, "sub/b.md", []byte("# 说明\n合同编号 规则\n"))
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("旧系统 合同编号\n"))
	ftWrite(t, dir, "old.txt", gbk)
	ftWrite(t, dir, "bin.dat", []byte("合同编号\x00\x01"))
	ftWrite(t, dir, ".home/x.txt", []byte("合同编号"))
	ctx := context.Background()
	out, err := agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "合同编号", Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if out.Total != 4 || out.FileCount != 3 {
		t.Fatalf("命中（跳过二进制与隐藏，识别 GBK）: %+v", out)
	}
	var first agentSearchMatch
	for _, m := range out.Matches {
		if m.Path == "a.yaml" && m.Line == 3 {
			first = m
		}
	}
	if first.Text != "  - 合同编号" || strings.Join(first.Before, "|") != "fields:" || strings.Join(first.After, "|") != "  - 金额" {
		t.Fatalf("上下文行: %+v", first)
	}
	out, err = agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "合同编号", Mode: "count"})
	if err != nil || out.Total != 4 || len(out.Matches) != 0 {
		t.Fatalf("count: %v %+v", err, out)
	}
	out, err = agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "合同编号", Mode: "files", Glob: "**/*.md"})
	if err != nil || len(out.Files) != 1 || out.Files[0].Path != "sub/b.md" {
		t.Fatalf("files + glob: %v %+v", err, out)
	}
	out, err = agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "NAME", IgnoreCase: true, Path: "a.yaml"})
	if err != nil || out.Total != 1 {
		t.Fatalf("单文件 + 忽略大小写: %v %+v", err, out)
	}
	out, err = agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "合同", Limit: 2})
	if err != nil || len(out.Matches) != 2 || !out.Truncated {
		t.Fatalf("limit: %v %+v", err, out)
	}
	if _, err := agentSearchFiles(ctx, dir, agentSearchFilesIn{Pattern: "(["}); err == nil || !strings.Contains(err.Error(), "正则") {
		t.Fatalf("非法正则: %v", err)
	}
}

func TestAgentEditAndWriteFile(t *testing.T) {
	dir := ftWorkspace(t)
	ftWrite(t, dir, "r.md", []byte("标题 2025\n内容 2025\n结尾\n"))
	ctx := context.Background()
	// 未读先改：拒绝
	if _, err := agentEditFile(ctx, dir, agentEditFileIn{Path: "r.md", OldText: "结尾", NewText: "完"}, nil); err == nil || !strings.Contains(err.Error(), "先用 read_file") {
		t.Fatalf("未读先改应拒绝: %v", err)
	}
	rd, err := agentReadFile(ctx, dir, agentReadFileIn{Path: "r.md"})
	if err != nil {
		t.Fatal(err)
	}
	stamp := rd.stamp()
	// 多处匹配：报出数量
	if _, err := agentEditFile(ctx, dir, agentEditFileIn{Path: "r.md", OldText: "2025", NewText: "2026"}, stamp); err == nil || !strings.Contains(err.Error(), "找到 2 处") {
		t.Fatalf("多处匹配: %v", err)
	}
	// 无匹配
	if _, err := agentEditFile(ctx, dir, agentEditFileIn{Path: "r.md", OldText: "不存在", NewText: "x"}, stamp); err == nil || !strings.Contains(err.Error(), "没有找到") {
		t.Fatalf("无匹配: %v", err)
	}
	out, err := agentEditFile(ctx, dir, agentEditFileIn{Path: "r.md", OldText: "2025", NewText: "2026", ReplaceAll: true}, stamp)
	if err != nil || out.Replaced != 2 || out.Added != 2 || out.Removed != 2 || !strings.Contains(out.Diff, "-标题 2025") || !strings.Contains(out.Diff, "+标题 2026") {
		t.Fatalf("replace_all: %v %+v", err, out)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "r.md"))
	if string(got) != "标题 2026\n内容 2026\n结尾\n" {
		t.Fatalf("内容: %q", got)
	}
	// 读后文件被其他途径修改：拒绝（旧 stamp）
	time.Sleep(10 * time.Millisecond)
	ftWrite(t, dir, "r.md", []byte("别人改过了\n"))
	if _, err := agentEditFile(ctx, dir, agentEditFileIn{Path: "r.md", OldText: "别人", NewText: "我"}, out.stamp()); err == nil || !strings.Contains(err.Error(), "被修改过") {
		t.Fatalf("读后被修改应拒绝: %v", err)
	}
	// 写新文件：不需要先读，自动建目录
	w, err := agentWriteFile(ctx, dir, agentWriteFileIn{Path: "/mnt/workspace/reports/周报.md", Content: "# 周报\n一\n"}, nil)
	if err != nil || !w.Created || w.Added != 2 || w.Path != "/mnt/workspace/reports/周报.md" {
		t.Fatalf("新建: %v %+v", err, w)
	}
	// 覆盖已有文件：需要先读
	if _, err := agentWriteFile(ctx, dir, agentWriteFileIn{Path: "r.md", Content: "x"}, nil); err == nil || !strings.Contains(err.Error(), "先用 read_file") {
		t.Fatalf("未读覆盖应拒绝: %v", err)
	}
	w2, err := agentWriteFile(ctx, dir, agentWriteFileIn{Path: "reports/周报.md", Content: "# 周报\n二\n"}, w.stamp())
	if err != nil || w2.Created || w2.Added != 1 || w2.Removed != 1 {
		t.Fatalf("覆盖: %v %+v", err, w2)
	}
	if _, err := agentWriteFile(ctx, dir, agentWriteFileIn{Path: "../x.md", Content: "x"}, nil); err == nil {
		t.Fatal("越界写入应拒绝")
	}
	// BOM 保留
	ftWrite(t, dir, "bom.txt", append([]byte{0xEF, 0xBB, 0xBF}, []byte("甲乙")...))
	rd2, _ := agentReadFile(ctx, dir, agentReadFileIn{Path: "bom.txt"})
	if _, err := agentEditFile(ctx, dir, agentEditFileIn{Path: "bom.txt", OldText: "乙", NewText: "丙"}, rd2.stamp()); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "bom.txt"))
	if !bytes.Equal(got, append([]byte{0xEF, 0xBB, 0xBF}, []byte("甲丙")...)) {
		t.Fatalf("BOM 应保留: %q", got)
	}
}

func TestAgentGlobMatch(t *testing.T) {
	cases := []struct {
		pat, p string
		want   bool
	}{
		{"**/*.xlsx", "a.xlsx", true},
		{"**/*.xlsx", "x/y/a.xlsx", true},
		{"*.xlsx", "x/a.xlsx", false},
		{"uploads/**", "uploads/a/b.txt", true},
		{"uploads/*.md", "uploads/a.md", true},
		{"**/报告*.md", "r/报告-12月.md", true},
		{"a?.txt", "ab.txt", true},
		{"*.{md,txt}", "a.txt", true},
	}
	for _, c := range cases {
		if got := agentGlobMatch(c.pat, c.p); got != c.want {
			t.Errorf("%s ~ %s = %v want %v", c.pat, c.p, got, c.want)
		}
	}
}
