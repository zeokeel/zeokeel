package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/gabriel-vasile/mimetype"
	"github.com/microcosm-cc/bluemonday"
	"github.com/xuri/excelize/v2"
)

// 文件预览（第 21.11.6 节，ADR-347）：把工作区文件转成界面可直接展示的形态。
// Word → 消毒后的 HTML；Excel / CSV → 分页表格；PowerPoint → 逐页大纲；Markdown / 文本 → 原文；PDF / 图片 → 由能力层签发内联地址。
// 只用标准库 zip + XML（复用 read_file 的 zip 上限）与已有的 excelize、bluemonday，不依赖 LibreOffice。

const (
	previewOfficeMaxBytes = 20 << 20 // Office / CSV 在线预览上限
	previewImageMaxBytes  = 20 << 20
	previewTextMaxBytes   = 1 << 20 // 文本 / Markdown 最多返回 1 MB
	previewTablePageRows  = 200
	previewTableMaxCols   = 60
	previewCellMaxRunes   = 1000
	previewImageEachMax   = 1 << 20 // 文档内嵌图片：单张上限
	previewImageTotalMax  = 8 << 20 // 文档内嵌图片：合计上限
)

// previewOptions 是预览参数。
type previewOptions struct {
	Sheet  string // 工作表名（或从 1 开始的序号）
	Offset int    // 表格起始行（从 0 开始，含表头行）
}

type previewTable struct {
	Sheets    []string   `json:"sheets"`
	Sheet     string     `json:"sheet,omitempty"`
	Rows      [][]string `json:"rows"`
	Offset    int        `json:"offset"`
	TotalRows int        `json:"totalRows"`
	Columns   int        `json:"columns"`
	Clipped   bool       `json:"clipped,omitempty"`
}

type previewSlide struct {
	Index  int      `json:"index"`
	Title  string   `json:"title,omitempty"`
	Texts  []string `json:"texts"`
	Images []string `json:"images"`
}

// filePreview 是预览内容（不含文件元数据与内联地址，由能力层补全）。
type filePreview struct {
	Kind       string         `json:"kind"`
	HTML       string         `json:"html,omitempty"`
	Text       string         `json:"text,omitempty"`
	Language   string         `json:"language,omitempty"`
	Lines      int            `json:"lines,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
	Table      *previewTable  `json:"table,omitempty"`
	Slides     []previewSlide `json:"slides,omitempty"`
	LimitBytes int64          `json:"limitBytes,omitempty"`
}

// previewWorkspaceFile 预览工作区文件（路径规则同 file.get：相对路径、隐藏项按不存在处理、拒绝符号链接）。
func previewWorkspaceFile(ctx context.Context, dir, rel string, opt previewOptions) (filePreview, error) {
	rel, err := cleanWorkspaceViewPath(rel)
	if err != nil {
		return filePreview{}, err
	}
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return filePreview{}, errFileNotFound()
	}
	if err != nil {
		return filePreview{}, err
	}
	defer root.Close()
	if _, err := statWorkspaceRegular(root, rel); err != nil {
		return filePreview{}, err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return filePreview{}, workspaceStatErr(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return filePreview{}, errFileNotFound()
	}
	return previewOpenFile(ctx, f, fi, path.Base(rel), opt)
}

// previewOpenFile 按文件名扩展名与内容生成预览（f 为已打开的普通文件，版本预览也走这里）。
func previewOpenFile(ctx context.Context, f *os.File, fi fs.FileInfo, name string, opt previewOptions) (filePreview, error) {
	ext := strings.ToLower(path.Ext(name))
	tooLarge := func(limit int64) (filePreview, bool) {
		if fi.Size() > limit {
			return filePreview{Kind: "too_large", LimitBytes: limit}, true
		}
		return filePreview{}, false
	}
	switch ext {
	case ".docx", ".xlsx", ".xlsm", ".pptx":
		if p, big := tooLarge(previewOfficeMaxBytes); big {
			return p, nil
		}
		z, err := openAgentZip(f, fi)
		if err != nil {
			return filePreview{}, err
		}
		switch ext {
		case ".docx":
			h, err := previewDocxHTML(ctx, z)
			if err != nil {
				return filePreview{}, err
			}
			return filePreview{Kind: "html", HTML: sanitizePreviewHTML(h)}, nil
		case ".pptx":
			slides, err := previewPptxSlides(ctx, z)
			if err != nil {
				return filePreview{}, err
			}
			return filePreview{Kind: "slides", Slides: slides}, nil
		}
		t, err := previewXLSXTable(ctx, f, opt)
		if err != nil {
			return filePreview{}, err
		}
		return filePreview{Kind: "table", Table: t}, nil
	}
	sniff := make([]byte, agentReadSniffBytes)
	n, rerr := io.ReadFull(f, sniff)
	if rerr != nil && rerr != io.ErrUnexpectedEOF && rerr != io.EOF {
		return filePreview{}, fmt.Errorf("读取文件: %w", rerr)
	}
	sniff = sniff[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return filePreview{}, fmt.Errorf("读取文件: %w", err)
	}
	if ext == ".pdf" || bytes.HasPrefix(sniff, []byte("%PDF-")) {
		return filePreview{Kind: "pdf"}, nil
	}
	if mt := previewImageMime(sniff); mt != "" {
		if p, big := tooLarge(previewImageMaxBytes); big {
			return p, nil
		}
		return filePreview{Kind: "image"}, nil
	}
	enc, isText := agentDetectEncoding(sniff, fi.Size() <= int64(len(sniff)))
	if !isText {
		return filePreview{Kind: "unsupported"}, nil
	}
	if ext == ".csv" || ext == ".tsv" {
		if p, big := tooLarge(previewOfficeMaxBytes); big {
			return p, nil
		}
		t, err := previewCSVTable(ctx, f, enc, ext == ".tsv", opt)
		if err != nil {
			return filePreview{}, err
		}
		return filePreview{Kind: "table", Table: t}, nil
	}
	text, truncated, err := previewReadText(f, enc)
	if err != nil {
		return filePreview{}, err
	}
	p := filePreview{Kind: "text", Text: text, Truncated: truncated, Lines: previewCountLines(text), Language: previewLanguage(ext)}
	if ext == ".md" || ext == ".markdown" {
		p.Kind, p.Language = "markdown", ""
	}
	return p, nil
}

// previewImageMime 返回可在 <img> 中显示的位图类型；SVG 等不算。
func previewImageMime(sniff []byte) string {
	mt := mimetype.Detect(sniff).String()
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mt
	}
	return ""
}

// previewReadText 读取至多 previewTextMaxBytes 的 UTF-8 文本；超出时在最后一个换行处截断。
func previewReadText(f *os.File, enc string) (string, bool, error) {
	data, err := io.ReadAll(io.LimitReader(agentDecodeReader(f, enc), previewTextMaxBytes+1))
	if err != nil {
		return "", false, fmt.Errorf("读取文件: %w", err)
	}
	if len(data) <= previewTextMaxBytes {
		return string(data), false, nil
	}
	data = data[:previewTextMaxBytes]
	if i := bytes.LastIndexByte(data, '\n'); i > 0 {
		data = data[:i+1]
	}
	return string(trimPartialUTF8(data)), true, nil
}

func previewCountLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// bounded: 只读常量表，初始化后不再写入。
var previewLanguages = map[string]string{
	".go": "go", ".py": "python", ".js": "javascript", ".mjs": "javascript", ".ts": "typescript", ".tsx": "tsx", ".jsx": "jsx",
	".java": "java", ".c": "c", ".h": "c", ".cpp": "cpp", ".cs": "csharp", ".rs": "rust", ".rb": "ruby", ".php": "php",
	".sh": "bash", ".bash": "bash", ".sql": "sql", ".json": "json", ".yaml": "yaml", ".yml": "yaml", ".toml": "toml",
	".xml": "xml", ".svg": "xml", ".html": "html", ".htm": "html", ".css": "css", ".ini": "ini", ".log": "", ".txt": "",
}

func previewLanguage(ext string) string { return previewLanguages[ext] }

// clipPreviewCell 截断过长的单元格。
func clipPreviewCell(s string) string {
	if utf8.RuneCountInString(s) <= previewCellMaxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:previewCellMaxRunes]) + "…"
}

// pageTable 是表格分页的公共收集器。
type pageTable struct {
	t      *previewTable
	offset int
}

func newPageTable(offset int) *pageTable {
	return &pageTable{t: &previewTable{Sheets: []string{}, Rows: [][]string{}, Offset: max(offset, 0)}, offset: max(offset, 0)}
}

func (p *pageTable) add(row []string) {
	idx := p.t.TotalRows
	p.t.TotalRows++
	p.t.Columns = max(p.t.Columns, len(row))
	if idx < p.offset || len(p.t.Rows) >= previewTablePageRows {
		return
	}
	if len(row) > previewTableMaxCols {
		row, p.t.Clipped = row[:previewTableMaxCols], true
	}
	cells := make([]string, len(row))
	for i, c := range row {
		cells[i] = clipPreviewCell(c)
	}
	p.t.Rows = append(p.t.Rows, cells)
}

func previewCSVTable(ctx context.Context, f *os.File, enc string, tsv bool, opt previewOptions) (*previewTable, error) {
	cr := csv.NewReader(agentDecodeReader(f, enc))
	cr.LazyQuotes, cr.FieldsPerRecord = true, -1
	if tsv {
		cr.Comma = '\t'
	}
	pt := newPageTable(opt.Offset)
	for i := 0; ; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, agentFileErrf("parse_failed", "无法解析表格第 %d 行：%v", pt.t.TotalRows+1, err)
		}
		pt.add(rec)
	}
	return pt.t, nil
}

func previewXLSXTable(ctx context.Context, f *os.File, opt previewOptions) (*previewTable, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("读取文件: %w", err)
	}
	wb, err := excelize.OpenReader(f, excelize.Options{UnzipSizeLimit: agentReadUnzipMaxBytes, UnzipXMLSizeLimit: agentReadUnzipMaxBytes})
	if err != nil {
		return nil, agentFileErrf("parse_failed", "文件已损坏或不是有效的 Excel 文件")
	}
	defer wb.Close()
	sheets := wb.GetSheetList()
	if len(sheets) == 0 {
		return nil, agentFileErrf("parse_failed", "工作簿中没有工作表")
	}
	sheet := sheets[0]
	if opt.Sheet != "" {
		found := false
		for _, s := range sheets {
			if s == opt.Sheet {
				sheet, found = s, true
				break
			}
		}
		if !found {
			if n, ok := agentParseInt(opt.Sheet); ok && n >= 1 && n <= len(sheets) {
				sheet, found = sheets[n-1], true
			}
		}
		if !found {
			return nil, validation("sheet", reasonInvalid, fmt.Sprintf("工作表「%s」不存在", opt.Sheet))
		}
	}
	rows, err := wb.Rows(sheet)
	if err != nil {
		return nil, agentFileErrf("parse_failed", "无法读取工作表「%s」", sheet)
	}
	defer rows.Close()
	pt := newPageTable(opt.Offset)
	for i := 0; rows.Next(); i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		cols, err := rows.Columns()
		if err != nil {
			return nil, agentFileErrf("parse_failed", "无法读取工作表「%s」第 %d 行", sheet, i+1)
		}
		pt.add(cols)
	}
	pt.t.Sheets, pt.t.Sheet = sheets, sheet
	return pt.t, nil
}

// ---- Word → HTML ----

// previewRels 读取 OOXML 部件的关系表（Id → 包内路径）。
func previewRels(ctx context.Context, z *agentZip, relsName, baseDir string) (map[string]string, error) {
	out := map[string]string{}
	err := z.walkXML(ctx, relsName, func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "Relationship" {
			target := xmlAttr(e, "Target")
			if xmlAttr(e, "TargetMode") == "External" || target == "" {
				return nil
			}
			if strings.HasPrefix(target, "/") {
				target = strings.TrimPrefix(target, "/")
			} else {
				target = path.Join(baseDir, target)
			}
			out[xmlAttr(e, "Id")] = target
		}
		return nil
	})
	return out, err
}

// previewImages 把包内图片转为 data: 地址，受单张与合计上限约束。
type previewImages struct {
	z    *agentZip
	left int64
}

func (p *previewImages) dataURI(name string) string {
	var mt string
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		mt = "image/png"
	case ".jpg", ".jpeg":
		mt = "image/jpeg"
	case ".gif":
		mt = "image/gif"
	default:
		return "" // EMF / WMF 等浏览器无法显示
	}
	zf, ok := p.z.byName[name]
	if !ok || zf.UncompressedSize64 > previewImageEachMax || int64(zf.UncompressedSize64) > p.left {
		return ""
	}
	rc, err := p.z.open(name)
	if err != nil || rc == nil {
		return ""
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, previewImageEachMax+1))
	if err != nil || len(data) > previewImageEachMax {
		return ""
	}
	p.left -= int64(len(data))
	return "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// previewDocxTitleLevel 把 Title / Subtitle 样式（名称或样式 ID）映射为标题级别：Title → 1，Subtitle → 2（N10，ADR-372）。
func previewDocxTitleLevel(name string) int {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "title", "标题":
		return 1
	case "subtitle", "副标题":
		return 2
	}
	return 0
}

const (
	// previewDocxH1Size / previewDocxH2Size 是按直接字号判定标题的下限（半磅：36 = 18 磅，30 = 15 磅）；正文通常 10.5～12 磅。
	previewDocxH1Size = 36
	previewDocxH2Size = 30
	// previewDocxHeadingRunes 是按字号判定为标题的段落最长字数（标题通常很短，大字号的长段落仍按正文显示）。
	previewDocxHeadingRunes = 60
)

// previewDocxDirectHeading 判断没有标题样式、但整段文字都直接设成大字号的段落是否按标题显示（python-docx 等脚本生成的文档常见）。
func previewDocxDirectHeading(minSz, runes int) int {
	if runes == 0 || runes > previewDocxHeadingRunes {
		return 0
	}
	switch {
	case minSz >= previewDocxH1Size:
		return 1
	case minSz >= previewDocxH2Size:
		return 2
	}
	return 0
}

// previewDocxStyles 读取样式 ID → 标题层级。
func previewDocxStyles(ctx context.Context, z *agentZip) (map[string]int, error) {
	levels := map[string]int{}
	var curID string
	err := z.walkXML(ctx, "word/styles.xml", func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok {
			switch e.Name.Local {
			case "style":
				curID = xmlAttr(e, "styleId")
			case "name":
				if m := agentHeadingStyle.FindStringSubmatch(xmlAttr(e, "val")); m != nil && curID != "" {
					levels[curID], _ = strconv.Atoi(m[1])
				} else if l := previewDocxTitleLevel(xmlAttr(e, "val")); l > 0 && curID != "" {
					levels[curID] = l
				}
			}
		}
		return nil
	})
	return levels, err
}

// previewDocxNumbering 读取 numId → 各层级是否为有序列表。
func previewDocxNumbering(ctx context.Context, z *agentZip) (map[string]map[string]bool, error) {
	abstract := map[string]map[string]bool{}
	numToAbs := map[string]string{}
	var curAbs, curLvl, curNum string
	err := z.walkXML(ctx, "word/numbering.xml", func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok {
			return nil
		}
		switch e.Name.Local {
		case "abstractNum":
			curAbs, curNum = xmlAttr(e, "abstractNumId"), ""
			abstract[curAbs] = map[string]bool{}
		case "lvl":
			curLvl = xmlAttr(e, "ilvl")
		case "numFmt":
			if curAbs != "" && curNum == "" {
				abstract[curAbs][curLvl] = xmlAttr(e, "val") != "bullet" && xmlAttr(e, "val") != "none"
			}
		case "num":
			curNum = xmlAttr(e, "numId")
		case "abstractNumId":
			if curNum != "" {
				numToAbs[curNum] = xmlAttr(e, "val")
			}
		}
		return nil
	})
	out := map[string]map[string]bool{}
	for num, abs := range numToAbs {
		out[num] = abstract[abs]
	}
	return out, err
}

func xmlOn(e xml.StartElement) bool {
	v := strings.ToLower(xmlAttr(e, "val"))
	return v != "0" && v != "false" && v != "none" && v != "off"
}

// previewDocxCodeStyle 判断段落样式是否是代码样式（Code Block、Source Code、HTML Preformatted、Plain Text 等）。
var previewDocxCodeStyle = regexp.MustCompile(`(?i)code|source|preformatted|plain ?text|macro`)

// previewDocxCodeStyles 读取代码类段落样式的 ID（按样式 ID 或样式名判断）。
func previewDocxCodeStyles(ctx context.Context, z *agentZip) (map[string]bool, error) {
	out := map[string]bool{}
	var curID string
	err := z.walkXML(ctx, "word/styles.xml", func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok {
			switch e.Name.Local {
			case "style":
				curID = xmlAttr(e, "styleId")
				if curID != "" && previewDocxCodeStyle.MatchString(curID) {
					out[curID] = true
				}
			case "name":
				if curID != "" && previewDocxCodeStyle.MatchString(xmlAttr(e, "val")) {
					out[curID] = true
				}
			}
		}
		return nil
	})
	return out, err
}

// previewDocxHTML 把 word/document.xml 转为 HTML（标题、段落、粗斜体、列表、表格、内嵌图片）。
// 代码样式的连续段落合并为 <pre><code>，保留行首空格、制表符与空行（B12，ADR-370）。
func previewDocxHTML(ctx context.Context, z *agentZip) (string, error) {
	if _, ok := z.byName["word/document.xml"]; !ok {
		return "", agentFileErrf("parse_failed", "文件已损坏或不是有效的 Word 文档")
	}
	levels, err := previewDocxStyles(ctx, z)
	if err != nil {
		return "", err
	}
	numbering, err := previewDocxNumbering(ctx, z)
	if err != nil {
		return "", err
	}
	rels, err := previewRels(ctx, z, "word/_rels/document.xml.rels", "word")
	if err != nil {
		return "", err
	}
	codeStyles, err := previewDocxCodeStyles(ctx, z)
	if err != nil {
		return "", err
	}
	imgs := &previewImages{z: z, left: previewImageTotalMax}

	var out strings.Builder
	var para strings.Builder
	var lists []bool // 打开的列表栈：true = 有序
	closeLists := func(depth int) {
		for len(lists) > depth {
			if lists[len(lists)-1] {
				out.WriteString("</ol>")
			} else {
				out.WriteString("</ul>")
			}
			lists = lists[:len(lists)-1]
		}
	}
	type cell struct{ html strings.Builder }
	var row []*cell
	var tableRows [][]*cell
	tblDepth := 0
	level, inT := 0, false
	numID, ilvl, isList := "", 0, false
	bold, italic, under, strike := false, false, false, false
	inRPr, inR, isCode := false, false, false
	// 直接放大字号的标题段落（N10，ADR-372）：runSz 为当前文字片段的字号（半磅，0 = 未指定），
	// paraSz 为本段所有文字片段里最小的字号（-1 = 还没有文字），paraRunes 为本段文字长度。
	runSz, paraSz, paraRunes := 0, -1, 0
	var code []string // 连续代码段落的各行（原样保留空白）
	flushCode := func() {
		for len(code) > 0 && strings.TrimSpace(code[len(code)-1]) == "" {
			code = code[:len(code)-1]
		}
		if len(code) > 0 {
			out.WriteString("<pre><code>" + strings.Join(code, "\n") + "</code></pre>")
		}
		code = code[:0]
	}

	flushPara := func() {
		if isCode && tblDepth == 0 {
			if line := para.String(); len(code) > 0 || strings.TrimSpace(line) != "" {
				code = append(code, line)
			}
			para.Reset()
			return
		}
		flushCode()
		content := strings.TrimRight(para.String(), " ")
		para.Reset()
		if tblDepth > 0 {
			if len(row) == 0 {
				row = append(row, &cell{})
			}
			c := row[len(row)-1]
			if content != "" {
				if c.html.Len() > 0 {
					c.html.WriteString("<br>")
				}
				c.html.WriteString(content)
			}
			return
		}
		if content == "" {
			return
		}
		if isList {
			ordered := numbering[numID][strconv.Itoa(ilvl)]
			depth := ilvl + 1
			closeLists(depth)
			if len(lists) == depth && lists[depth-1] != ordered {
				closeLists(depth - 1)
			}
			for len(lists) < depth {
				lists = append(lists, ordered)
				if ordered {
					out.WriteString("<ol>")
				} else {
					out.WriteString("<ul>")
				}
			}
			out.WriteString("<li>" + content + "</li>")
			return
		}
		closeLists(0)
		if level == 0 {
			level = previewDocxDirectHeading(paraSz, paraRunes)
		}
		if level > 0 {
			l := min(level, 6)
			fmt.Fprintf(&out, "<h%d>%s</h%d>", l, content, l)
			return
		}
		out.WriteString("<p>" + content + "</p>")
	}
	writeText := func(s string) {
		s = html.EscapeString(s)
		if bold {
			s = "<strong>" + s + "</strong>"
		}
		if italic {
			s = "<em>" + s + "</em>"
		}
		if under {
			s = "<u>" + s + "</u>"
		}
		if strike {
			s = "<s>" + s + "</s>"
		}
		para.WriteString(s)
	}
	err = z.walkXML(ctx, "word/document.xml", func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "tbl":
				if tblDepth == 0 {
					flushCode()
					closeLists(0)
					tableRows = nil
				}
				tblDepth++
			case "tr":
				if tblDepth == 1 {
					row = nil
				}
			case "tc":
				if tblDepth == 1 {
					row = append(row, &cell{})
				}
			case "p":
				para.Reset()
				level, numID, ilvl, isList, isCode = 0, "", 0, false, false
				paraSz, paraRunes = -1, 0
			case "pStyle":
				id := xmlAttr(e, "val")
				isCode = codeStyles[id] || previewDocxCodeStyle.MatchString(id)
				if l, ok := levels[id]; ok {
					level = l
				} else if m := agentHeadingStyle.FindStringSubmatch(id); m != nil {
					level, _ = strconv.Atoi(m[1])
				} else if l := previewDocxTitleLevel(id); l > 0 {
					level = l
				}
			case "numId":
				numID, isList = xmlAttr(e, "val"), xmlAttr(e, "val") != "0"
			case "ilvl":
				ilvl, _ = strconv.Atoi(xmlAttr(e, "val"))
				ilvl = max(0, min(ilvl, 8))
			case "r":
				inR = true
				bold, italic, under, strike = false, false, false, false
				runSz = 0
			case "sz":
				if inR && inRPr {
					runSz, _ = strconv.Atoi(xmlAttr(e, "val"))
				}
			case "rPr":
				inRPr = true
			case "b":
				if inRPr {
					bold = xmlOn(e)
				}
			case "i":
				if inRPr {
					italic = xmlOn(e)
				}
			case "u":
				if inRPr {
					under = xmlOn(e)
				}
			case "strike":
				if inRPr {
					strike = xmlOn(e)
				}
			case "t":
				inT = true
			case "tab":
				// 只有正文里的制表符（w:r/w:tab）算空白；w:pPr/w:tabs 下的是制表位定义
				if inR && !inRPr {
					if isCode {
						para.WriteString("\t")
					} else {
						para.WriteString(" ")
					}
				}
			case "br", "cr":
				if isCode {
					para.WriteString("\n")
				} else {
					para.WriteString("<br>")
				}
			case "blip":
				if target, ok := rels[xmlAttr(e, "embed")]; ok {
					if uri := imgs.dataURI(target); uri != "" {
						para.WriteString(`<img src="` + uri + `">`)
					}
				}
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "t":
				inT = false
			case "r":
				inR = false
			case "rPr":
				inRPr = false
			case "p":
				flushPara()
			case "tr":
				if tblDepth == 1 {
					tableRows = append(tableRows, row)
				}
			case "tbl":
				tblDepth--
				if tblDepth == 0 {
					out.WriteString("<table>")
					for _, r := range tableRows {
						out.WriteString("<tr>")
						for _, c := range r {
							out.WriteString("<td>" + c.html.String() + "</td>")
						}
						out.WriteString("</tr>")
					}
					out.WriteString("</table>")
				}
			}
		case xml.CharData:
			if inT {
				if t := strings.TrimSpace(string(e)); t != "" {
					if paraSz < 0 || runSz < paraSz {
						paraSz = runSz
					}
					paraRunes += utf8.RuneCountInString(t)
				}
				writeText(string(e))
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	flushCode()
	closeLists(0)
	return out.String(), nil
}

// ---- PowerPoint → 逐页大纲 ----

func previewPptxSlides(ctx context.Context, z *agentZip) ([]previewSlide, error) {
	names := z.numbered("ppt/slides/slide")
	if len(names) == 0 {
		return nil, agentFileErrf("parse_failed", "文件已损坏或不是有效的 PowerPoint 文件")
	}
	imgs := &previewImages{z: z, left: previewImageTotalMax}
	out := make([]previewSlide, 0, len(names))
	for i, name := range names {
		rels, err := previewRels(ctx, z, path.Join(path.Dir(name), "_rels", path.Base(name)+".rels"), path.Dir(name))
		if err != nil {
			return nil, err
		}
		s := previewSlide{Index: i + 1, Texts: []string{}, Images: []string{}}
		var para strings.Builder
		var spParas []string
		inT, spDepth, isTitle := false, 0, false
		err = z.walkXML(ctx, name, func(t xml.Token) error {
			switch e := t.(type) {
			case xml.StartElement:
				switch e.Name.Local {
				case "sp":
					spDepth++
					if spDepth == 1 {
						spParas, isTitle = nil, false
					}
				case "ph":
					if ty := xmlAttr(e, "type"); spDepth > 0 && (ty == "title" || ty == "ctrTitle") {
						isTitle = true
					}
				case "p":
					para.Reset()
				case "t":
					inT = true
				case "br":
					para.WriteByte(' ')
				case "blip":
					if target, ok := rels[xmlAttr(e, "embed")]; ok {
						if uri := imgs.dataURI(target); uri != "" {
							s.Images = append(s.Images, uri)
						}
					}
				}
			case xml.EndElement:
				switch e.Name.Local {
				case "t":
					inT = false
				case "p":
					if txt := strings.TrimSpace(para.String()); txt != "" {
						if spDepth > 0 {
							spParas = append(spParas, txt)
						} else {
							s.Texts = append(s.Texts, txt)
						}
					}
				case "sp":
					spDepth--
					if spDepth == 0 {
						if isTitle && s.Title == "" {
							s.Title = strings.Join(spParas, " ")
						} else {
							s.Texts = append(s.Texts, spParas...)
						}
					}
				}
			case xml.CharData:
				if inT {
					para.Write(e)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// ---- 消毒 ----

var (
	previewDataImage = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+$`)
	previewPolicy    = newPreviewPolicy()
)

func newPreviewPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("h1", "h2", "h3", "h4", "h5", "h6", "p", "br", "strong", "em", "u", "s", "ul", "ol", "li",
		"table", "thead", "tbody", "tr", "td", "th", "blockquote", "pre", "code", "hr")
	p.RequireParseableURLs(true)
	p.AllowURLSchemeWithCustomPolicy("data", func(u *url.URL) bool { return previewDataImage.MatchString(u.String()) })
	p.AllowAttrs("src").Matching(previewDataImage).OnElements("img")
	p.AllowAttrs("colspan", "rowspan").Matching(bluemonday.Integer).OnElements("td", "th")
	return p
}

// sanitizePreviewHTML 只保留排版标签与 data: 图片。
func sanitizePreviewHTML(s string) string { return previewPolicy.Sanitize(s) }
