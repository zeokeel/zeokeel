package platform

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
)

// read_file 的 Office / PDF 解析（第 21.8.7 节，ADR-311）：只用标准库 archive/zip + encoding/xml 与已有的 ledongthuc/pdf。

// agentZip 打开 Office 文件（zip），带条目数与解压总量上限。
type agentZip struct {
	byName map[string]*zip.File
	left   int64
}

func openAgentZip(f *os.File, fi fs.FileInfo) (*agentZip, error) {
	if fi.Size() > agentReadMemMaxBytes {
		return nil, agentFileErrf("too_large", "文件超过 %s，暂不支持直接读取", agentFormatSize(agentReadMemMaxBytes))
	}
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		return nil, agentFileErrf("parse_failed", "文件已损坏或不是有效的 Office 文件")
	}
	if len(zr.File) > agentReadZipMaxEntries {
		return nil, agentFileErrf("parse_failed", "文件结构异常（条目过多）")
	}
	z := &agentZip{byName: map[string]*zip.File{}, left: agentReadUnzipMaxBytes}
	for _, zf := range zr.File {
		z.byName[strings.TrimPrefix(zf.Name, "/")] = zf
	}
	return z, nil
}

type agentZipReader struct {
	r io.Reader
	z *agentZip
}

func (r agentZipReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.z.left -= int64(n)
	if r.z.left < 0 {
		return n, agentFileErrf("parse_failed", "文件解压后过大，暂不支持直接读取")
	}
	return n, err
}

// open 打开条目；不存在返回 (nil, nil)。
func (z *agentZip) open(name string) (io.ReadCloser, error) {
	zf, ok := z.byName[name]
	if !ok {
		return nil, nil
	}
	rc, err := zf.Open()
	if err != nil {
		return nil, agentFileErrf("parse_failed", "文件已损坏（%s）", name)
	}
	return struct {
		io.Reader
		io.Closer
	}{agentZipReader{rc, z}, rc}, nil
}

// numbered 返回 prefix<N>.xml 形式的条目，按 N 排序。
func (z *agentZip) numbered(prefix string) []string {
	type item struct {
		name string
		n    int
	}
	var items []item
	for name := range z.byName {
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".xml") {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".xml")); err == nil {
			items = append(items, item{name, n})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].n < items[j].n })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.name
	}
	return out
}

// walkXML 逐个 token 处理 XML 条目。
func (z *agentZip) walkXML(ctx context.Context, name string, fn func(xml.Token) error) error {
	rc, err := z.open(name)
	if err != nil || rc == nil {
		return err
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	dec.Strict = false
	for i := 0; ; i++ {
		if i%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			var fe *agentFileError
			if errors.As(err, &fe) {
				return err
			}
			return agentFileErrf("parse_failed", "文件内容格式异常（%s）", name)
		}
		if err := fn(tok); err != nil {
			return err
		}
	}
}

func xmlAttr(e xml.StartElement, local string) string {
	for _, a := range e.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// ---- XLSX ----

type agentXLSXSheet struct {
	name string
	file string
}

func agentReadWorkbook(ctx context.Context, f *os.File, fi fs.FileInfo, in agentReadFileIn, pg agentPager, out agentReadFileOut) (agentReadFileOut, error) {
	out.Kind = "workbook"
	z, err := openAgentZip(f, fi)
	if err != nil {
		return out, err
	}
	sheets, err := agentXLSXSheets(ctx, z)
	if err != nil {
		return out, err
	}
	if len(sheets) == 0 {
		return out, agentFileErrf("parse_failed", "工作簿里没有工作表")
	}
	shared, err := agentXLSXShared(ctx, z)
	if err != nil {
		return out, err
	}
	dateStyles, err := agentXLSXDateStyles(ctx, z)
	if err != nil {
		return out, err
	}
	pick := 0
	if s := strings.TrimSpace(in.Sheet); s != "" {
		pick = -1
		for i, sh := range sheets {
			if sh.name == s {
				pick = i
			}
		}
		if n, ok := agentParseInt(s); pick < 0 && ok && n >= 1 && n <= len(sheets) {
			pick = n - 1
		}
		if pick < 0 {
			names := make([]string, len(sheets))
			for i, sh := range sheets {
				names[i] = sh.name
			}
			return out, agentFileErrf("invalid_input", "没有名为「%s」的工作表；可选：%s（也可用序号 1–%d）", s, strings.Join(names, "、"), len(sheets))
		}
	}
	var rowsOf [][]string
	for i, sh := range sheets {
		rows, err := agentXLSXRows(ctx, z, sh.file, shared, dateStyles, i == pick)
		if err != nil {
			return out, err
		}
		out.Sheets = append(out.Sheets, agentSheetInfo{Name: sh.name, Rows: len(rows)})
		if i == pick {
			rowsOf = rows
		}
	}
	out.Sheet = sheets[pick].name
	if len(rowsOf) == 0 {
		out.Note = "这个工作表是空的"
		return out, nil
	}
	header := rowsOf[0]
	width := 0
	for _, r := range rowsOf {
		width = max(width, len(r))
	}
	pad := func(r []string) []string {
		for len(r) < width {
			r = append(r, "")
		}
		return agentClipCells(r)
	}
	out.Columns = pad(header)
	i := 1
	next := func() (string, bool) {
		if i >= len(rowsOf) {
			return "", false
		}
		i++
		return strings.Join(pad(rowsOf[i-1]), " | "), true
	}
	pg.header = "  表头 | " + strings.Join(out.Columns, " | ")
	if err := pg.run(ctx, next, agentTableLine); err != nil {
		return out, err
	}
	r, err := pg.fill(out, "行数据")
	r.TotalRows = pg.total
	if err == nil && r.Note == "" {
		r.Note = "行号为数据行序号（不含表头；Excel 中的行号 = 序号 + 1）"
	}
	return r, err
}

func agentXLSXSheets(ctx context.Context, z *agentZip) ([]agentXLSXSheet, error) {
	rels := map[string]string{}
	err := z.walkXML(ctx, "xl/_rels/workbook.xml.rels", func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "Relationship" {
			target := xmlAttr(e, "Target")
			if strings.HasPrefix(target, "/") {
				target = strings.TrimPrefix(target, "/")
			} else {
				target = path.Join("xl", target)
			}
			rels[xmlAttr(e, "Id")] = target
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []agentXLSXSheet
	err = z.walkXML(ctx, "xl/workbook.xml", func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "sheet" {
			var rid string
			for _, a := range e.Attr {
				if a.Name.Local == "id" {
					rid = a.Value
				}
			}
			if file := rels[rid]; file != "" {
				out = append(out, agentXLSXSheet{name: xmlAttr(e, "name"), file: file})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 { // 没有关系文件时退回 sheetN.xml
		for i, name := range z.numbered("xl/worksheets/sheet") {
			out = append(out, agentXLSXSheet{name: fmt.Sprintf("Sheet%d", i+1), file: name})
		}
	}
	return out, nil
}

func agentXLSXShared(ctx context.Context, z *agentZip) ([]string, error) {
	var out []string
	var cur strings.Builder
	inSI, inT, inPh := false, false, false
	err := z.walkXML(ctx, "xl/sharedStrings.xml", func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				inT = inSI
			case "rPh":
				inPh = true
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "si":
				out = append(out, cur.String())
				inSI = false
			case "t":
				inT = false
			case "rPh":
				inPh = false
			}
		case xml.CharData:
			if inT && !inPh {
				cur.Write(e)
			}
		}
		return nil
	})
	return out, err
}

var agentXLSXDateFmt = regexp.MustCompile(`[ydhYDH]`)

// agentXLSXDateStyles 返回 cellXfs 中属于日期格式的样式下标。
func agentXLSXDateStyles(ctx context.Context, z *agentZip) (map[int]bool, error) {
	custom := map[int]bool{}
	var xfIDs []int
	inXfs := false
	err := z.walkXML(ctx, "xl/styles.xml", func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "numFmt":
				id, _ := strconv.Atoi(xmlAttr(e, "numFmtId"))
				code := xmlAttr(e, "formatCode")
				code = regexp.MustCompile(`"[^"]*"|\[[^\]]*\]`).ReplaceAllString(code, "")
				custom[id] = agentXLSXDateFmt.MatchString(code)
			case "cellXfs":
				inXfs = true
			case "xf":
				if inXfs {
					id, _ := strconv.Atoi(xmlAttr(e, "numFmtId"))
					xfIDs = append(xfIDs, id)
				}
			}
		case xml.EndElement:
			if e.Name.Local == "cellXfs" {
				inXfs = false
			}
		}
		return nil
	})
	out := map[int]bool{}
	for i, id := range xfIDs {
		if (id >= 14 && id <= 22) || (id >= 45 && id <= 47) || custom[id] {
			out[i] = true
		}
	}
	return out, err
}

// agentXLSXCol 把 "AB12" 中的列字母转为 0 起序号。
func agentXLSXCol(ref string) int {
	n := 0
	for _, c := range ref {
		if c >= 'A' && c <= 'Z' {
			n = n*26 + int(c-'A'+1)
		} else if c >= 'a' && c <= 'z' {
			n = n*26 + int(c-'a'+1)
		} else {
			break
		}
	}
	return n - 1
}

// agentXLSXRows 读取工作表；keep=false 时只计行数（返回元素为 nil 的切片）。
func agentXLSXRows(ctx context.Context, z *agentZip, file string, shared []string, dates map[int]bool, keep bool) ([][]string, error) {
	var rows [][]string
	var row []string
	var cellT, cellRef string
	cellS := -1
	var val strings.Builder
	inV, inIs, inT := false, false, false
	col := 0
	err := z.walkXML(ctx, file, func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "row":
				if r, err := strconv.Atoi(xmlAttr(e, "r")); err == nil && keep {
					for len(rows) < r-1 { // 跳过的空行
						rows = append(rows, []string{})
					}
				} else if err == nil {
					for len(rows) < r-1 {
						rows = append(rows, nil)
					}
				}
				row = []string{}
				col = 0
			case "c":
				cellT, cellRef = xmlAttr(e, "t"), xmlAttr(e, "r")
				cellS = -1
				if s, err := strconv.Atoi(xmlAttr(e, "s")); err == nil {
					cellS = s
				}
				val.Reset()
			case "v":
				inV = true
			case "is":
				inIs = true
			case "t":
				inT = inIs
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "v":
				inV = false
			case "is":
				inIs = false
			case "t":
				inT = false
			case "c":
				if keep {
					idx := col
					if cellRef != "" {
						idx = agentXLSXCol(cellRef)
					}
					for len(row) < idx {
						row = append(row, "")
					}
					row = append(row, agentXLSXValue(cellT, val.String(), shared, cellS >= 0 && dates[cellS]))
					col = idx + 1
				}
			case "row":
				for len(row) > 0 && row[len(row)-1] == "" {
					row = row[:len(row)-1]
				}
				if keep {
					rows = append(rows, row)
				} else {
					rows = append(rows, nil)
				}
			}
		case xml.CharData:
			if inV || inT {
				val.Write(e)
			}
		}
		return nil
	})
	// 去掉末尾的空行
	for keep && len(rows) > 0 && len(rows[len(rows)-1]) == 0 {
		rows = rows[:len(rows)-1]
	}
	return rows, err
}

func agentXLSXValue(t, v string, shared []string, date bool) string {
	switch t {
	case "s":
		if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && i >= 0 && i < len(shared) {
			return shared[i]
		}
		return ""
	case "b":
		if strings.TrimSpace(v) == "1" {
			return "TRUE"
		}
		return "FALSE"
	case "inlineStr", "str", "e":
		return v
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return v
	}
	if date && f >= 0 && f < 2958466 {
		base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		days := math.Floor(f)
		secs := math.Round((f - days) * 86400)
		at := base.AddDate(0, 0, int(days)).Add(time.Duration(secs) * time.Second)
		if secs == 0 {
			return at.Format("2006-01-02")
		}
		return at.Format("2006-01-02 15:04")
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// ---- DOCX / PPTX ----

var agentHeadingStyle = regexp.MustCompile(`(?i)^(?:heading|标题)\s*([1-9])$`)

func agentReadOOXMLDoc(ctx context.Context, f *os.File, fi fs.FileInfo, pg agentPager, out agentReadFileOut, kind string) (agentReadFileOut, error) {
	out.Kind = kind
	z, err := openAgentZip(f, fi)
	if err != nil {
		return out, err
	}
	var lines []string
	if kind == "document" {
		lines, err = agentDocxLines(ctx, z)
	} else {
		var slides int
		lines, slides, err = agentPptxLines(ctx, z)
		out.Slides = slides
	}
	if err != nil {
		return out, err
	}
	i := 0
	next := func() (string, bool) {
		if i >= len(lines) {
			return "", false
		}
		i++
		return agentClipLine(lines[i-1], len([]rune(lines[i-1]))), true
	}
	if err := pg.run(ctx, next, agentNumberedLine); err != nil {
		return out, err
	}
	return pg.fill(out, "行")
}

func agentDocxLines(ctx context.Context, z *agentZip) ([]string, error) {
	// 样式 ID → 标题层级（styles.xml 中 name = "heading N"）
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
				} else if strings.EqualFold(xmlAttr(e, "val"), "title") && curID != "" {
					levels[curID] = 1
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, ok := z.byName["word/document.xml"]; !ok {
		return nil, agentFileErrf("parse_failed", "文件已损坏或不是有效的 Word 文档")
	}
	var lines []string
	var para strings.Builder
	var cells []string
	tblDepth, level := 0, 0
	inT := false
	err = z.walkXML(ctx, "word/document.xml", func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "tbl":
				tblDepth++
			case "tr":
				if tblDepth == 1 {
					cells = cells[:0]
				}
			case "p":
				para.Reset()
				level = 0
			case "pStyle":
				id := xmlAttr(e, "val")
				if l, ok := levels[id]; ok {
					level = l
				} else if m := agentHeadingStyle.FindStringSubmatch(id); m != nil {
					level, _ = strconv.Atoi(m[1])
				}
			case "t":
				inT = true
			case "tab":
				para.WriteByte('\t')
			case "br", "cr":
				para.WriteByte(' ')
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "t":
				inT = false
			case "p":
				text := strings.TrimRight(para.String(), " \t")
				if tblDepth > 0 {
					if len(cells) == 0 {
						cells = append(cells, "")
					}
					if text != "" {
						if cells[len(cells)-1] != "" {
							cells[len(cells)-1] += " "
						}
						cells[len(cells)-1] += text
					}
					return nil
				}
				if text == "" {
					return nil
				}
				if level > 0 {
					text = strings.Repeat("#", level) + " " + text
				}
				lines = append(lines, text)
			case "tc":
				if tblDepth == 1 {
					cells = append(cells, "")
				}
			case "tr":
				if tblDepth == 1 {
					// tc 结束时追加了空占位：去掉末尾占位
					if len(cells) > 0 && cells[len(cells)-1] == "" {
						cells = cells[:len(cells)-1]
					}
					lines = append(lines, strings.Join(cells, " | "))
				}
			case "tbl":
				tblDepth--
			}
		case xml.CharData:
			if inT {
				para.Write(e)
			}
		}
		return nil
	})
	return lines, err
}

func agentPptxLines(ctx context.Context, z *agentZip) ([]string, int, error) {
	slides := z.numbered("ppt/slides/slide")
	var lines []string
	for i, name := range slides {
		lines = append(lines, fmt.Sprintf("## 第 %d 页", i+1))
		var para strings.Builder
		inT := false
		err := z.walkXML(ctx, name, func(t xml.Token) error {
			switch e := t.(type) {
			case xml.StartElement:
				switch e.Name.Local {
				case "p":
					para.Reset()
				case "t":
					inT = true
				case "br":
					para.WriteByte(' ')
				}
			case xml.EndElement:
				switch e.Name.Local {
				case "t":
					inT = false
				case "p":
					if s := strings.TrimSpace(para.String()); s != "" {
						lines = append(lines, s)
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
			return nil, 0, err
		}
	}
	return lines, len(slides), nil
}

// ---- PDF ----

// agentParsePages 解析 "3"、"1-5"、"7-" 形式的页码范围。
func agentParsePages(s string, total int) (int, int, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if s == "" {
		return 1, min(total, agentReadPDFMaxPages), nil
	}
	bad := agentFileErrf("invalid_input", "pages 格式应为 \"3\" 或 \"1-5\"")
	a, b, isRange := strings.Cut(s, "-")
	from, err := strconv.Atoi(a)
	if err != nil || from < 1 {
		return 0, 0, bad
	}
	to := from
	if isRange {
		if b == "" {
			to = min(total, from+agentReadPDFMaxPages-1)
		} else if to, err = strconv.Atoi(b); err != nil || to < from {
			return 0, 0, bad
		}
	}
	if to-from+1 > agentReadPDFMaxPages {
		return 0, 0, agentFileErrf("invalid_input", "一次最多读取 %d 页，请缩小 pages 范围（如 \"%d-%d\"）", agentReadPDFMaxPages, from, from+agentReadPDFMaxPages-1)
	}
	if from > total {
		return 0, 0, agentFileErrf("invalid_input", "页码超出范围：这个 PDF 共 %d 页", total)
	}
	return from, min(to, total), nil
}

func agentReadPDF(ctx context.Context, f *os.File, fi fs.FileInfo, in agentReadFileIn, maxChars int, out agentReadFileOut) (res agentReadFileOut, err error) {
	out.Kind = "pdf"
	if fi.Size() > agentReadMemMaxBytes*2 {
		return out, agentFileErrf("too_large", "PDF 超过 %s，暂不支持直接读取", agentFormatSize(agentReadMemMaxBytes*2))
	}
	defer func() {
		if r := recover(); r != nil { // 第三方 PDF 解析器遇到异常文件可能 panic
			res, err = out, agentFileErrf("parse_failed", "PDF 文件结构异常，无法提取文字")
		}
	}()
	pr, perr := pdf.NewReader(f, fi.Size())
	if perr != nil {
		if strings.Contains(strings.ToLower(perr.Error()), "encrypt") {
			return out, agentFileErrf("parse_failed", "PDF 已加密，无法提取文字；请员工提供未加密的版本")
		}
		return out, agentFileErrf("parse_failed", "PDF 文件已损坏或格式不受支持，无法提取文字")
	}
	total := pr.NumPage()
	out.TotalPages = total
	if total == 0 {
		out.Note = "这个 PDF 没有页面"
		return out, nil
	}
	from, to, err := agentParsePages(in.Pages, total)
	if err != nil {
		return out, err
	}
	var b strings.Builder
	chars, empty, shown := 0, 0, 0
	fonts := map[string]*pdf.Font{}
	for i := from; i <= to; i++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		p := pr.Page(i)
		text := ""
		if !p.V.IsNull() {
			for _, name := range p.Fonts() {
				if _, ok := fonts[name]; !ok {
					ft := p.Font(name)
					fonts[name] = &ft
				}
			}
			if s, err := p.GetPlainText(fonts); err == nil {
				text = strings.TrimSpace(s)
			}
		}
		block := fmt.Sprintf("--- 第 %d 页 ---\n", i)
		if text == "" {
			empty++
			block += "（这一页没有可提取的文字，可能是扫描件或图片）\n"
		} else {
			block += text + "\n"
		}
		n := len([]rune(block))
		if chars+n > maxChars && shown > 0 {
			to = i - 1
			out.Truncated = true
			break
		}
		if chars+n > maxChars {
			block = string([]rune(block)[:maxChars-chars]) + "…（本页过长，已截断）\n"
			out.Truncated = true
		}
		b.WriteString(block)
		chars += n
		shown++
	}
	out.Pages = fmt.Sprintf("%d-%d", from, to)
	out.Content = strings.TrimRight(b.String(), "\n")
	if empty == shown {
		out.Note = "这些页面没有可提取的文字，可能是扫描件；平台暂不提供文字识别（OCR），可请员工提供文字版"
	}
	if to < total {
		next := fmt.Sprintf("%d-%d", to+1, min(total, to+agentReadPDFMaxPages))
		out.Note = strings.TrimSpace(out.Note + fmt.Sprintf(" PDF 共 %d 页，本次显示第 %d–%d 页；继续读请用 pages=\"%s\"", total, from, to, next))
	}
	return out, nil
}
