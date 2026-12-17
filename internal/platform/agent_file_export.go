package platform

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// Markdown 导出 Word（第 21.11.8 节，ADR-350）：自带的小型 Markdown 解析 + 标准库 archive/zip 与手写 WordprocessingML，
// 不新增依赖。支持标题 1–6、段落（粗体、斜体、删除线、行内代码、链接文字）、两级有序 / 无序列表、引用、代码块、表格、分隔线。

type xmdBlock struct {
	kind  string // heading | para | bullet | number | quote | code | table | hr
	level int    // 标题层级（1–6）或列表层级（0–1）
	text  string
	rows  [][]string // 表格（第一行为表头）
	group int        // 有序列表分组（每组重新编号）
}

var (
	xmdHeading   = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	xmdBullet    = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	xmdNumber    = regexp.MustCompile(`^(\s*)\d{1,9}[.)]\s+(.*)$`)
	xmdHR        = regexp.MustCompile(`^\s*(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$`)
	xmdFence     = regexp.MustCompile("^\\s*(```|~~~)")
	xmdTableSep  = regexp.MustCompile(`^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$`)
	xmdQuoteLine = regexp.MustCompile(`^\s*>\s?(.*)$`)
)

func xmdListLevel(indent string) int {
	n := len(strings.ReplaceAll(indent, "\t", "    "))
	if n >= 2 {
		return 1
	}
	return 0
}

func xmdSplitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cur.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// parseMarkdownBlocks 把 Markdown 解析为块序列（不追求完整 CommonMark，覆盖助理报告的常见写法）。
func parseMarkdownBlocks(src string) []xmdBlock {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []xmdBlock
	var para []string
	var quote []string
	group, lastNumber := 0, false
	flush := func() {
		if len(para) > 0 {
			out = append(out, xmdBlock{kind: "para", text: strings.Join(para, " ")})
			para = nil
		}
		if len(quote) > 0 {
			out = append(out, xmdBlock{kind: "quote", text: strings.Join(quote, " ")})
			quote = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		isNumber := false
		switch {
		case xmdFence.MatchString(line):
			flush()
			fence := xmdFence.FindStringSubmatch(line)[1]
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), fence); i++ {
				code = append(code, lines[i])
			}
			out = append(out, xmdBlock{kind: "code", text: strings.Join(code, "\n")})
		case strings.TrimSpace(line) == "":
			flush()
		case xmdHeading.MatchString(line):
			flush()
			m := xmdHeading.FindStringSubmatch(line)
			out = append(out, xmdBlock{kind: "heading", level: len(m[1]), text: m[2]})
		case xmdHR.MatchString(line) && len(para) == 0:
			flush()
			out = append(out, xmdBlock{kind: "hr"})
		case strings.Contains(line, "|") && i+1 < len(lines) && xmdTableSep.MatchString(lines[i+1]) && len(para) == 0:
			flush()
			rows := [][]string{xmdSplitRow(line)}
			for i += 2; i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != ""; i++ {
				rows = append(rows, xmdSplitRow(lines[i]))
			}
			i--
			out = append(out, xmdBlock{kind: "table", rows: rows})
		case xmdBullet.MatchString(line) && !xmdHR.MatchString(line):
			flush()
			m := xmdBullet.FindStringSubmatch(line)
			out = append(out, xmdBlock{kind: "bullet", level: xmdListLevel(m[1]), text: m[2]})
		case xmdNumber.MatchString(line):
			flush()
			m := xmdNumber.FindStringSubmatch(line)
			if !lastNumber {
				group++
			}
			isNumber = true
			out = append(out, xmdBlock{kind: "number", level: xmdListLevel(m[1]), text: m[2], group: group})
		case xmdQuoteLine.MatchString(line):
			if len(para) > 0 {
				flush()
			}
			quote = append(quote, xmdQuoteLine.FindStringSubmatch(line)[1])
		case strings.HasPrefix(line, "    ") && len(para) == 0 && len(quote) == 0:
			var code []string
			for ; i < len(lines) && (strings.HasPrefix(lines[i], "    ") || strings.TrimSpace(lines[i]) == ""); i++ {
				code = append(code, strings.TrimPrefix(lines[i], "    "))
			}
			i--
			out = append(out, xmdBlock{kind: "code", text: strings.TrimRight(strings.Join(code, "\n"), "\n")})
		default:
			if len(quote) > 0 {
				flush()
			}
			para = append(para, strings.TrimSpace(line))
		}
		// 空行不打断有序列表的编号（"1. a\n\n2. b" 仍是同一组）
		if strings.TrimSpace(line) != "" {
			lastNumber = isNumber || (lastNumber && strings.HasPrefix(line, "  "))
		}
	}
	flush()
	return out
}

// xmdRun 是一段同样式的行内文字。
type xmdRun struct {
	text                       string
	bold, italic, code, strike bool
}

var xmdLink = regexp.MustCompile(`^!?\[([^\]]*)\]\(([^)\s]*)(?:\s+"[^"]*")?\)`)

// parseMarkdownInline 解析行内样式；链接与图片只保留文字。
func parseMarkdownInline(s string) []xmdRun {
	var runs []xmdRun
	var cur strings.Builder
	bold, italic, strike := false, false, false
	emit := func() {
		if cur.Len() > 0 {
			runs = append(runs, xmdRun{text: cur.String(), bold: bold, italic: italic, strike: strike})
			cur.Reset()
		}
	}
	closes := func(i int, marker string) bool { return strings.Contains(s[i+len(marker):], marker) }
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\\`*_{}[]()#+-.!|~>", s[i+1]) >= 0:
			cur.WriteByte(s[i+1])
			i += 2
		case s[i] == '`':
			j := strings.IndexByte(s[i+1:], '`')
			if j < 0 {
				cur.WriteByte('`')
				i++
				continue
			}
			emit()
			runs = append(runs, xmdRun{text: s[i+1 : i+1+j], code: true})
			i += j + 2
		case s[i] == '[' || (s[i] == '!' && i+1 < len(s) && s[i+1] == '['):
			if m := xmdLink.FindStringSubmatch(s[i:]); m != nil {
				emit()
				if m[1] != "" {
					runs = append(runs, xmdRun{text: m[1], bold: bold, italic: italic, strike: strike})
				}
				i += len(m[0])
				continue
			}
			cur.WriteByte(s[i])
			i++
		case strings.HasPrefix(s[i:], "**") && (bold || closes(i, "**")):
			emit()
			bold = !bold
			i += 2
		case strings.HasPrefix(s[i:], "~~") && (strike || closes(i, "~~")):
			emit()
			strike = !strike
			i += 2
		case s[i] == '*' && (italic || closes(i, "*")):
			emit()
			italic = !italic
			i++
		default:
			cur.WriteByte(s[i])
			i++
		}
	}
	emit()
	return runs
}

// ---- WordprocessingML ----

func docxEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func docxRuns(text string, extra string) string {
	var b strings.Builder
	for _, r := range parseMarkdownInline(text) {
		b.WriteString("<w:r>")
		props := extra
		if r.bold {
			props += "<w:b/>"
		}
		if r.italic {
			props += "<w:i/>"
		}
		if r.strike {
			props += "<w:strike/>"
		}
		if r.code {
			props += `<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/><w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/>`
		}
		if props != "" {
			b.WriteString("<w:rPr>" + props + "</w:rPr>")
		}
		b.WriteString(`<w:t xml:space="preserve">` + docxEscape(r.text) + "</w:t></w:r>")
	}
	return b.String()
}

func docxPara(style, numPr, runs string) string {
	var ppr string
	if style != "" {
		ppr += `<w:pStyle w:val="` + style + `"/>`
	}
	ppr += numPr
	if ppr != "" {
		ppr = "<w:pPr>" + ppr + "</w:pPr>"
	}
	return "<w:p>" + ppr + runs + "</w:p>"
}

// markdownToDocx 生成 .docx 文件内容。
func markdownToDocx(src, title string) ([]byte, error) {
	blocks := parseMarkdownBlocks(src)
	var body strings.Builder
	maxGroup := 0
	for _, b := range blocks {
		switch b.kind {
		case "heading":
			body.WriteString(docxPara(fmt.Sprintf("Heading%d", b.level), "", docxRuns(b.text, "")))
		case "para":
			body.WriteString(docxPara("", "", docxRuns(b.text, "")))
		case "bullet":
			body.WriteString(docxPara("ListParagraph", fmt.Sprintf(`<w:numPr><w:ilvl w:val="%d"/><w:numId w:val="1"/></w:numPr>`, b.level), docxRuns(b.text, "")))
		case "number":
			maxGroup = max(maxGroup, b.group)
			body.WriteString(docxPara("ListParagraph", fmt.Sprintf(`<w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>`, b.level, b.group+1), docxRuns(b.text, "")))
		case "quote":
			body.WriteString(docxPara("Quote", "", docxRuns(b.text, "")))
		case "code":
			for line := range strings.SplitSeq(b.text, "\n") {
				body.WriteString(docxPara("CodeBlock", "", `<w:r><w:t xml:space="preserve">`+docxEscape(line)+"</w:t></w:r>"))
			}
		case "hr":
			body.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="BFBFBF"/></w:pBdr></w:pPr></w:p>`)
		case "table":
			cols := 0
			for _, r := range b.rows {
				cols = max(cols, len(r))
			}
			body.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/></w:tblPr><w:tblGrid>`)
			for range cols {
				fmt.Fprintf(&body, `<w:gridCol w:w="%d"/>`, 9000/max(cols, 1))
			}
			body.WriteString("</w:tblGrid>")
			for ri, r := range b.rows {
				body.WriteString("<w:tr>")
				if ri == 0 {
					body.WriteString("<w:trPr><w:tblHeader/></w:trPr>")
				}
				for ci := range cols {
					cell := ""
					if ci < len(r) {
						cell = r[ci]
					}
					extra := ""
					if ri == 0 {
						extra = "<w:b/>"
					}
					body.WriteString(`<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr>` + docxPara("", "", docxRuns(cell, extra)) + "</w:tc>")
				}
				body.WriteString("</w:tr>")
			}
			body.WriteString("</w:tbl><w:p/>")
		}
	}
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body>` +
		body.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="851" w:footer="992" w:gutter="0"/></w:sectPr>` +
		`</w:body></w:document>`

	var nums strings.Builder
	nums.WriteString(`<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>`)
	for g := 1; g <= maxGroup; g++ {
		fmt.Fprintf(&nums, `<w:num w:numId="%d"><w:abstractNumId w:val="1"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride></w:num>`, g+1)
	}
	numbering := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
		`<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:abstractNum w:abstractNumId="0"><w:multiLevelType w:val="hybridMultilevel"/>` +
		`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="•"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="420" w:hanging="420"/></w:pPr></w:lvl>` +
		`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="◦"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="840" w:hanging="420"/></w:pPr></w:lvl></w:abstractNum>` +
		`<w:abstractNum w:abstractNumId="1"><w:multiLevelType w:val="hybridMultilevel"/>` +
		`<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="420" w:hanging="420"/></w:pPr></w:lvl>` +
		`<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="840" w:hanging="420"/></w:pPr></w:lvl></w:abstractNum>` +
		nums.String() + `</w:numbering>`

	files := []struct{ name, body string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
			`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` +
			`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` +
			`</Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
			`</Relationships>`},
		{"word/_rels/document.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>` +
			`</Relationships>`},
		{"docProps/core.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
			`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
			`<dc:title>` + docxEscape(title) + `</dc:title><dc:creator>` + docxEscape(brand.DocCreator) + `</dc:creator>` +
			`<dcterms:created xsi:type="dcterms:W3CDTF">` + time.Now().UTC().Format(time.RFC3339) + `</dcterms:created></cp:coreProperties>`},
		{"word/styles.xml", docxStyles},
		{"word/numbering.xml", numbering},
		{"word/document.xml", doc},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			return nil, fmt.Errorf("生成 Word 文件: %w", err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			return nil, fmt.Errorf("生成 Word 文件: %w", err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("生成 Word 文件: %w", err)
	}
	return buf.Bytes(), nil
}

func docxHeadingStyle(level int, size int) string {
	return fmt.Sprintf(`<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>`+
		`<w:pPr><w:keepNext/><w:spacing w:before="240" w:after="120"/><w:outlineLvl w:val="%d"/></w:pPr><w:rPr><w:b/><w:sz w:val="%d"/><w:szCs w:val="%d"/></w:rPr></w:style>`,
		level, level, level-1, size, size)
}

var docxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
	`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="Microsoft YaHei" w:cs="SimSun"/>` +
	`<w:sz w:val="21"/><w:szCs w:val="21"/><w:lang w:val="en-US" w:eastAsia="zh-CN"/></w:rPr></w:rPrDefault>` +
	`<w:pPrDefault><w:pPr><w:spacing w:after="120" w:line="300" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>` +
	docxHeadingStyle(1, 36) + docxHeadingStyle(2, 32) + docxHeadingStyle(3, 28) + docxHeadingStyle(4, 24) + docxHeadingStyle(5, 22) + docxHeadingStyle(6, 21) +
	`<w:style w:type="paragraph" w:styleId="ListParagraph"><w:name w:val="List Paragraph"/><w:basedOn w:val="Normal"/><w:pPr><w:spacing w:after="60"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/><w:basedOn w:val="Normal"/><w:pPr><w:pBdr><w:left w:val="single" w:sz="18" w:space="8" w:color="D9D9D9"/></w:pBdr><w:ind w:left="360"/></w:pPr><w:rPr><w:color w:val="595959"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="CodeBlock"><w:name w:val="Code Block"/><w:basedOn w:val="Normal"/><w:pPr><w:spacing w:after="0" w:line="240" w:lineRule="auto"/><w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/></w:pPr><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/><w:sz w:val="18"/></w:rPr></w:style>` +
	`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders>` +
	`<w:top w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/><w:left w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>` +
	`<w:bottom w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/><w:right w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>` +
	`<w:insideH w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/><w:insideV w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>` +
	`</w:tblBorders><w:tblCellMar><w:left w:w="108" w:type="dxa"/><w:right w:w="108" w:type="dxa"/></w:tblCellMar></w:tblPr></w:style>` +
	`</w:styles>`
