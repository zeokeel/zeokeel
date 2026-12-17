package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func previewDocxFromXML(t *testing.T, doc, styles string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{"word/document.xml": doc}
	if styles != "" {
		files["word/styles.xml"] = styles
	}
	for name, body := range files {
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
	return h
}

// fix5 N10（ADR-372）：Title 样式映射为 h1、Subtitle 映射为 h2；没有用样式、而是直接把字号放大的标题段落
// （python-docx 生成文档常见：加粗、22 磅、居中）也按标题显示。正文、小字号的说明行不受影响。
func TestDocxPreviewTitleAndSubtitle(t *testing.T) {
	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	styles := `<?xml version="1.0" encoding="UTF-8"?><w:styles ` + ns + `>` +
		`<w:style w:type="paragraph" w:styleId="a3"><w:name w:val="Title"/></w:style>` +
		`<w:style w:type="paragraph" w:styleId="a4"><w:name w:val="Subtitle"/></w:style></w:styles>`
	doc := `<?xml version="1.0" encoding="UTF-8"?><w:document ` + ns + `><w:body>` +
		`<w:p><w:pPr><w:pStyle w:val="a3"/></w:pPr><w:r><w:t>年度总结</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="a4"/></w:pPr><w:r><w:t>2026 年</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="Subtitle"/></w:pPr><w:r><w:t>按样式 ID</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>正文一段</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	h := previewDocxFromXML(t, doc, styles)
	if want := "<h1>年度总结</h1><h2>2026 年</h2><h2>按样式 ID</h2><p>正文一段</p>"; h != want {
		t.Fatalf("想要 %q，得到 %q", want, h)
	}

	direct := `<?xml version="1.0" encoding="UTF-8"?><w:document ` + ns + `><w:body>` +
		`<w:p><w:pPr><w:jc w:val="center"/><w:rPr><w:sz w:val="20"/></w:rPr></w:pPr><w:r><w:rPr><w:b/><w:sz w:val="44"/></w:rPr><w:t>周例会纪要</w:t></w:r></w:p>` +
		`<w:p><w:r><w:rPr><w:sz w:val="32"/></w:rPr><w:t>一、本周进展</w:t></w:r></w:p>` +
		`<w:p><w:r><w:rPr><w:color w:val="595959"/><w:sz w:val="20"/></w:rPr><w:t>会议时间：12 月 15 日</w:t></w:r></w:p>` +
		`<w:p><w:r><w:rPr><w:sz w:val="44"/></w:rPr><w:t>大</w:t></w:r><w:r><w:t>小混排的正文</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	h = previewDocxFromXML(t, direct, "")
	if want := "<h1><strong>周例会纪要</strong></h1><h2>一、本周进展</h2><p>会议时间：12 月 15 日</p><p>大小混排的正文</p>"; h != want {
		t.Fatalf("想要 %q，得到 %q", want, h)
	}
}
