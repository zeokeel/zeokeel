package files

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	mimeDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimePPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
)

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func extract(t *testing.T, mime string, b []byte) (string, string, error) {
	t.Helper()
	return ExtractText(context.Background(), mime, bytes.NewReader(b), int64(len(b)), ExtractLimits{})
}

func TestExtractDOCX(t *testing.T) {
	doc := zipOf(t, map[string]string{
		"[Content_Types].xml": `<Types/>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>采购合同</w:t></w:r><w:r><w:tab/><w:t xml:space="preserve"> 第一条</w:t></w:r></w:p>
<w:p><w:r><w:t>甲方：华东分公司</w:t></w:r></w:p></w:body></w:document>`,
	})
	text, st, err := extract(t, mimeDOCX, doc)
	if err != nil || st != TextDone {
		t.Fatal(st, err)
	}
	if text != "采购合同\t 第一条\n甲方：华东分公司" {
		t.Fatalf("%q", text)
	}
}

func TestExtractPPTX(t *testing.T) {
	ns := `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
	doc := zipOf(t, map[string]string{
		"ppt/slides/slide10.xml": `<p:sld ` + ns + `><a:p><a:r><a:t>第十页</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide2.xml":  `<p:sld ` + ns + `><a:p><a:r><a:t>第二页</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide1.xml":  `<p:sld ` + ns + `><a:p><a:r><a:t>季度</a:t></a:r><a:r><a:t>汇报</a:t></a:r></a:p><a:p><a:r><a:t>提纲</a:t></a:r></a:p></p:sld>`,
	})
	text, st, err := extract(t, mimePPTX, doc)
	if err != nil || st != TextDone {
		t.Fatal(st, err)
	}
	if text != "季度汇报\n提纲\n第二页\n第十页" {
		t.Fatalf("幻灯片应按编号排序: %q", text)
	}
}

func TestExtractXLSX(t *testing.T) {
	f := excelize.NewFile()
	f.SetCellValue("Sheet1", "A1", "客户")
	f.SetCellValue("Sheet1", "B1", "金额")
	f.SetCellValue("Sheet1", "A2", "上海某某公司")
	f.SetCellValue("Sheet1", "B2", 1250.5)
	f.NewSheet("第二页")
	f.SetCellValue("第二页", "A1", "备注")
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	text, st, err := extract(t, mimeXLSX, buf.Bytes())
	if err != nil || st != TextDone {
		t.Fatal(st, err)
	}
	for _, want := range []string{"客户\t金额", "上海某某公司\t1250.5", "备注"} {
		if !strings.Contains(text, want) {
			t.Errorf("缺少 %q: %q", want, text)
		}
	}
}

func TestExtractPlainText(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("中文编码测试"))
	cases := []struct {
		mime string
		in   []byte
		want string
	}{
		{"text/plain", []byte("普通 UTF-8"), "普通 UTF-8"},
		{"text/plain; charset=utf-8", append([]byte{0xEF, 0xBB, 0xBF}, []byte("带 BOM")...), "带 BOM"},
		{"text/csv", gbk, "中文编码测试"},
		{"text/markdown", []byte("# 标题"), "# 标题"},
	}
	for _, c := range cases {
		text, st, err := extract(t, c.mime, c.in)
		if err != nil || st != TextDone || text != c.want {
			t.Errorf("%s: %q %s %v", c.mime, text, st, err)
		}
	}
}

func TestExtractUnsupported(t *testing.T) {
	for _, m := range []string{"image/png", "application/zip", "text/html"} {
		_, st, err := extract(t, m, []byte("x"))
		if err != nil || st != TextUnsupported {
			t.Errorf("%s: %s %v", m, st, err)
		}
	}
	if Extractable("image/png") || !Extractable("application/pdf") || !Extractable(mimeDOCX) {
		t.Error("Extractable")
	}
}

func TestExtractTruncatesTo1MB(t *testing.T) {
	big := strings.Repeat("汉", 400_000) // 1.2 MB
	text, st, err := extract(t, "text/plain", []byte(big))
	if err != nil || st != TextDone {
		t.Fatal(err)
	}
	if len(text) > MaxTextBytes || len(text) < MaxTextBytes-3 || !strings.HasPrefix(big, text) {
		t.Fatalf("截断到 1 MB（字符边界）: %d", len(text))
	}
}

func TestExtractZipBombLimits(t *testing.T) {
	// 条目数超过上限。
	many := map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>x</w:t></w:r></w:p></w:body></w:document>`}
	for i := 0; i < 12; i++ {
		many[fmt.Sprintf("junk/%d", i)] = ""
	}
	b := zipOf(t, many)
	if _, _, err := ExtractText(context.Background(), mimeDOCX, bytes.NewReader(b), int64(len(b)), ExtractLimits{MaxEntries: 10}); err == nil {
		t.Error("条目数超过上限应失败")
	}
	// 解压后大小超过上限（不信任 zip 头中的声明大小，按实际读出字节计）。
	huge := zipOf(t, map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>` + strings.Repeat("a", 5000) + `</w:t></w:r></w:p></w:body></w:document>`})
	if _, _, err := ExtractText(context.Background(), mimeDOCX, bytes.NewReader(huge), int64(len(huge)), ExtractLimits{MaxUnzipped: 1000}); err == nil {
		t.Error("解压大小超过上限应失败")
	}
	// 损坏的 zip。
	if _, _, err := extract(t, mimeDOCX, []byte("not a zip")); err == nil {
		t.Error("损坏文件应失败")
	}
}

func TestExtractCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := zipOf(t, map[string]string{"word/document.xml": `<w:document xmlns:w="w"/>`})
	if _, _, err := ExtractText(ctx, mimeDOCX, bytes.NewReader(b), int64(len(b)), ExtractLimits{}); err == nil {
		t.Error("已取消时应失败")
	}
}

// minimalPDF 生成一页只含一行文字的 PDF（交叉引用表按实际偏移计算）。
func minimalPDF(text string) []byte {
	stream := "BT /F1 24 Tf 72 720 Td (" + text + ") Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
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

func TestExtractPDF(t *testing.T) {
	text, st, err := extract(t, "application/pdf", minimalPDF("Hello Contract"))
	if err != nil || st != TextDone {
		t.Fatal(st, err)
	}
	if !strings.Contains(text, "Hello Contract") {
		t.Fatalf("%q", text)
	}
	// 损坏的 PDF 返回错误（不 panic）。
	if _, _, err := extract(t, "application/pdf", []byte("%PDF-1.4 garbage")); err == nil {
		t.Error("损坏的 PDF 应失败")
	}
}
