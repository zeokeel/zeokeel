package files

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// files.text_status 的取值（第 13.1.2 节）。
const (
	TextNone        = "none"
	TextPending     = "pending"
	TextDone        = "done"
	TextFailed      = "failed"
	TextUnsupported = "unsupported"
)

// 文本提取的限制（第 13.1.6 节）。
const (
	MaxTextBytes      = 1 << 20   // 提取文本上限 1 MB（超出截断）
	MaxUnzippedBytes  = 100 << 20 // 解压后总大小上限 100 MB
	MaxZipEntries     = 10_000    // ZIP 条目数上限
	ExtractTimeoutSec = 60        // 单文件超时（由后台任务设置 context 超时）
)

const (
	mimeDocx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimeXlsx = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimePptx = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	mimePDF  = "application/pdf"
)

// ExtractLimits 覆盖默认限制（零值取默认）。
type ExtractLimits struct {
	MaxText     int
	MaxUnzipped int64
	MaxEntries  int
}

func (l ExtractLimits) withDefaults() ExtractLimits {
	if l.MaxText <= 0 {
		l.MaxText = MaxTextBytes
	}
	if l.MaxUnzipped <= 0 {
		l.MaxUnzipped = MaxUnzippedBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = MaxZipEntries
	}
	return l
}

// Extractable 报告该 MIME 是否支持文本提取。
func Extractable(mime string) bool {
	switch baseMIME(mime) {
	case mimePDF, mimeDocx, mimeXlsx, mimePptx, "text/plain", "text/csv", "text/markdown":
		return true
	}
	return false
}

// ExtractText 提取文本（第 13.1.6 节）。返回 (文本, TextDone, nil)；不支持的类型返回 TextUnsupported；
// 文件损坏、超过解压限制或 ctx 取消时返回错误（调用方记为 TextFailed）。文本超过上限时在字符边界截断。
func ExtractText(ctx context.Context, mime string, r io.ReaderAt, size int64, lim ExtractLimits) (text string, status string, err error) {
	lim = lim.withDefaults()
	if !Extractable(mime) {
		return "", TextUnsupported, nil
	}
	if err := ctx.Err(); err != nil {
		return "", TextFailed, err
	}
	defer func() {
		// 第三方解析器遇到畸形输入可能 panic：视为提取失败。
		if p := recover(); p != nil {
			text, status, err = "", TextFailed, fmt.Errorf("解析文件失败: %v", p)
		}
	}()
	w := &textWriter{max: lim.MaxText}
	switch m := baseMIME(mime); m {
	case mimePDF:
		err = extractPDF(ctx, r, size, w)
	case mimeDocx, mimeXlsx, mimePptx:
		err = extractOOXML(ctx, m, r, size, lim, w)
	default:
		err = extractPlain(r, size, lim, w)
	}
	if err != nil && !errors.Is(err, errTextFull) {
		return "", TextFailed, err
	}
	return w.String(), TextDone, nil
}

var errTextFull = errors.New("文本已达上限")

// textWriter 收集文本，达到上限时在字符边界截断并返回 errTextFull 以提前结束。
type textWriter struct {
	b   strings.Builder
	max int
}

func (w *textWriter) WriteString(s string) error {
	room := w.max - w.b.Len()
	if len(s) <= room {
		w.b.WriteString(s)
		return nil
	}
	cut := room
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	w.b.WriteString(s[:cut])
	return errTextFull
}

func (w *textWriter) String() string { return strings.TrimRight(w.b.String(), "\n") }

func extractPlain(r io.ReaderAt, size int64, lim ExtractLimits, w *textWriter) error {
	n := size
	if n > int64(lim.MaxText)*4 {
		n = int64(lim.MaxText) * 4 // GBK 每字最多 2 字节，UTF-8 最多 4 字节：读更多没有意义
	}
	b, err := io.ReadAll(io.NewSectionReader(r, 0, n))
	if err != nil {
		return fmt.Errorf("读取文本: %w", err)
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(trimPartialRune(b)) {
		// 不是 UTF-8 时按 GB18030（GBK 的超集）解码。
		if d, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil {
			b = d
		}
	}
	return w.WriteString(strings.ToValidUTF8(string(b), ""))
}

// trimPartialRune 去掉末尾可能被截断的不完整 UTF-8 字符。
func trimPartialRune(b []byte) []byte {
	for i := 0; i < 3 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

func extractPDF(ctx context.Context, r io.ReaderAt, size int64, w *textWriter) error {
	pr, err := pdf.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("解析 PDF: %w", err)
	}
	fonts := map[string]*pdf.Font{}
	for i := 1; i <= pr.NumPage(); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := pr.Page(i)
		if p.V.IsNull() {
			continue
		}
		for _, name := range p.Fonts() {
			if _, ok := fonts[name]; !ok {
				f := p.Font(name)
				fonts[name] = &f
			}
		}
		s, err := p.GetPlainText(fonts)
		if err != nil {
			return fmt.Errorf("提取 PDF 第 %d 页: %w", i, err)
		}
		if err := w.WriteString(s + "\n"); err != nil {
			return err
		}
	}
	return nil
}

// budget 统计实际解压出的字节数（不信任 zip 头声明的大小）。
type budget struct {
	left int64
}

type budgetReader struct {
	r io.Reader
	b *budget
}

func (br budgetReader) Read(p []byte) (int, error) {
	n, err := br.r.Read(p)
	br.b.left -= int64(n)
	if br.b.left < 0 {
		return n, errors.New("解压后大小超过上限")
	}
	return n, err
}

func extractOOXML(ctx context.Context, mime string, r io.ReaderAt, size int64, lim ExtractLimits, w *textWriter) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("解析 Office 文件: %w", err)
	}
	if len(zr.File) > lim.MaxEntries {
		return fmt.Errorf("ZIP 条目数 %d 超过上限 %d", len(zr.File), lim.MaxEntries)
	}
	bud := &budget{left: lim.MaxUnzipped}
	byName := map[string]*zip.File{}
	for _, f := range zr.File {
		byName[f.Name] = f
	}
	open := func(name string) (io.ReadCloser, error) {
		f, ok := byName[name]
		if !ok {
			return nil, nil
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", name, err)
		}
		return struct {
			io.Reader
			io.Closer
		}{budgetReader{rc, bud}, rc}, nil
	}
	switch mime {
	case mimeDocx:
		return walkParts(ctx, open, []string{"word/document.xml"}, w, docxHandler)
	case mimePptx:
		return walkParts(ctx, open, numbered(byName, "ppt/slides/slide"), w, pptxHandler)
	default:
		shared, err := sharedStrings(open)
		if err != nil {
			return err
		}
		return walkParts(ctx, open, numbered(byName, "xl/worksheets/sheet"), w, xlsxHandler(shared))
	}
}

// numbered 返回 prefix<N>.xml 形式的条目，按 N 排序。
func numbered(files map[string]*zip.File, prefix string) []string {
	type item struct {
		n    int
		name string
	}
	var items []item
	for name := range files {
		if !strings.HasPrefix(name, prefix) || path.Ext(name) != ".xml" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".xml"))
		if err != nil {
			continue
		}
		items = append(items, item{n, name})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].n < items[j].n })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.name
	}
	return out
}

// xmlHandler 处理一个 XML 事件；返回要输出的文本。
type xmlHandler interface {
	start(e xml.StartElement) string
	end(e xml.EndElement) string
	chars(s string) string
}

func walkParts(ctx context.Context, open func(string) (io.ReadCloser, error), parts []string, w *textWriter, mk func() xmlHandler) error {
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		rc, err := open(part)
		if err != nil {
			return err
		}
		if rc == nil {
			continue
		}
		err = walkXML(ctx, rc, w, mk())
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func walkXML(ctx context.Context, r io.Reader, w *textWriter, h xmlHandler) error {
	dec := xml.NewDecoder(r)
	for i := 0; ; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("解析 XML: %w", err)
		}
		var s string
		switch t := tok.(type) {
		case xml.StartElement:
			s = h.start(t)
		case xml.EndElement:
			s = h.end(t)
		case xml.CharData:
			s = h.chars(string(t))
		}
		if s != "" {
			if err := w.WriteString(s); err != nil {
				return err
			}
		}
	}
}

// docx：w:t 文本，w:tab 制表符，w:br / w:p 结束换行。
type docx struct{ inT bool }

func docxHandler() xmlHandler { return &docx{} }

func (d *docx) start(e xml.StartElement) string {
	switch e.Name.Local {
	case "t":
		d.inT = true
	case "tab":
		return "\t"
	case "br", "cr":
		return "\n"
	}
	return ""
}

func (d *docx) end(e xml.EndElement) string {
	switch e.Name.Local {
	case "t":
		d.inT = false
	case "p":
		return "\n"
	}
	return ""
}

func (d *docx) chars(s string) string {
	if d.inT {
		return s
	}
	return ""
}

// pptx：a:t 文本，a:p 结束换行（结构与 docx 相同）。
func pptxHandler() xmlHandler { return &docx{} }

func sharedStrings(open func(string) (io.ReadCloser, error)) ([]string, error) {
	rc, err := open("xl/sharedStrings.xml")
	if err != nil || rc == nil {
		return nil, err
	}
	defer rc.Close()
	var out []string
	var cur strings.Builder
	inT := false
	dec := xml.NewDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("解析共享字符串: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "si" {
				cur.Reset()
			}
			inT = t.Name.Local == "t"
		case xml.EndElement:
			if t.Name.Local == "si" {
				out = append(out, cur.String())
			}
			if t.Name.Local == "t" {
				inT = false
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
}

// xlsx：每行一行，单元格之间用制表符；t="s" 的单元格查共享字符串。
type xlsx struct {
	shared   []string
	cellType string
	inV, inT bool
	val      strings.Builder
	cells    int
}

func xlsxHandler(shared []string) func() xmlHandler {
	return func() xmlHandler { return &xlsx{shared: shared} }
}

func (x *xlsx) start(e xml.StartElement) string {
	switch e.Name.Local {
	case "row":
		x.cells = 0
	case "c":
		x.cellType = ""
		for _, a := range e.Attr {
			if a.Name.Local == "t" {
				x.cellType = a.Value
			}
		}
		x.val.Reset()
	case "v":
		x.inV = true
	case "t":
		x.inT = true
	}
	return ""
}

func (x *xlsx) end(e xml.EndElement) string {
	switch e.Name.Local {
	case "v":
		x.inV = false
	case "t":
		x.inT = false
	case "c":
		v := x.val.String()
		if x.cellType == "s" {
			if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && i >= 0 && i < len(x.shared) {
				v = x.shared[i]
			}
		}
		if v == "" {
			return ""
		}
		sep := ""
		if x.cells > 0 {
			sep = "\t"
		}
		x.cells++
		return sep + v
	case "row":
		if x.cells > 0 {
			return "\n"
		}
	}
	return ""
}

func (x *xlsx) chars(s string) string {
	if x.inV || x.inT {
		x.val.WriteString(s)
	}
	return ""
}
