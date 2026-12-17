package platform

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif" // 注册 GIF 解码（只读尺寸）
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gabriel-vasile/mimetype"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// read_file（第 21.8.7 节，ADR-311）：按格式读取工作区文件，文本按行分页带行号。

const (
	agentReadDefaultLimit    = 2000
	agentReadMaxLimit        = 20000
	agentReadLineMaxRunes    = 2000
	agentReadDefaultMaxChars = 64000
	agentReadMinMaxChars     = 1000
	agentReadMaxMaxChars     = 200000
	agentReadCellMaxRunes    = 500
	agentReadSniffBytes      = 64 << 10
	agentReadMemMaxBytes     = 32 << 20  // 表格 / JSON / Office / PDF 整体读入内存的上限
	agentReadUnzipMaxBytes   = 256 << 20 // Office 解压后总量上限（防压缩炸弹）
	agentReadZipMaxEntries   = 20000
	agentReadPDFMaxPages     = 20
	agentReadImageMaxBytes   = 3_750_000 // 交给模型看图的原图上限（Anthropic 单图 5 MB base64）
	agentJSONOutlineMaxLines = 50
)

// agentReadFileIn 是 read_file 的输入。
type agentReadFileIn struct {
	Path     string `json:"path"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Pages    string `json:"pages,omitempty"`
	Sheet    string `json:"sheet,omitempty"`
	MaxChars int    `json:"max_chars,omitempty"`
}

// agentFileMeta 是分页信息（文本按行，表格按数据行）。
type agentFileMeta struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Encoding   string `json:"encoding,omitempty"`
	TotalLines int    `json:"totalLines,omitempty"`
	StartLine  int    `json:"startLine,omitempty"`
	EndLine    int    `json:"endLine,omitempty"`
	NextOffset int    `json:"nextOffset,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// agentSheetInfo 是工作簿中的一个工作表。
type agentSheetInfo struct {
	Name string `json:"name"`
	Rows int    `json:"rows"`
}

// agentReadFileOut 是 read_file 的结果（JSON 回灌模型）。
type agentReadFileOut struct {
	agentFileMeta
	Bytes      int64            `json:"bytes"`
	Mime       string           `json:"mime,omitempty"`
	TotalRows  int              `json:"totalRows,omitempty"`
	Columns    []string         `json:"-"`
	Sheets     []agentSheetInfo `json:"sheets,omitempty"`
	Sheet      string           `json:"sheet,omitempty"`
	Slides     int              `json:"slides,omitempty"`
	TotalPages int              `json:"totalPages,omitempty"`
	Pages      string           `json:"pages,omitempty"`
	Width      int              `json:"width,omitempty"`
	Height     int              `json:"height,omitempty"`
	Outline    string           `json:"outline,omitempty"`
	Content    string           `json:"content"`
	Note       string           `json:"note,omitempty"`
	Hint       string           `json:"hint,omitempty"`

	rel     string
	fstamp  *agentFileStamp
	imageOK bool // 可以交给多模态模型（格式支持且不超过大小上限）
}

func (o agentReadFileOut) stamp() *agentFileStamp { return o.fstamp }

// agentReadFile 读取工作区文件。
func agentReadFile(ctx context.Context, dir string, in agentReadFileIn) (agentReadFileOut, error) {
	rel, err := agentWorkspaceRel(in.Path)
	if err != nil {
		return agentReadFileOut{}, err
	}
	if strings.TrimSpace(in.Path) == "" {
		return agentReadFileOut{}, agentFileErrf("invalid_input", "需要文件路径 path")
	}
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		return agentReadFileOut{}, err
	}
	defer root.Close()
	f, fi, err := agentOpenRegular(root, rel)
	if err != nil {
		return agentReadFileOut{}, err
	}
	defer f.Close()
	out := agentReadFileOut{agentFileMeta: agentFileMeta{Path: agentDisplayPath(rel)}, Bytes: fi.Size(), rel: rel, fstamp: newAgentFileStamp(rel, fi)}
	if in.Offset < 0 || in.Limit < 0 {
		return out, agentFileErrf("invalid_input", "offset / limit 不能为负数")
	}
	limit := in.Limit
	if limit == 0 {
		limit = agentReadDefaultLimit
	}
	limit = min(limit, agentReadMaxLimit)
	maxChars := in.MaxChars
	if maxChars == 0 {
		maxChars = agentReadDefaultMaxChars
	}
	maxChars = max(agentReadMinMaxChars, min(maxChars, agentReadMaxMaxChars))
	pg := agentPager{offset: max(in.Offset, 1), limit: limit, maxChars: maxChars}

	sniff := make([]byte, agentReadSniffBytes)
	n, rerr := io.ReadFull(f, sniff)
	if rerr != nil && rerr != io.ErrUnexpectedEOF && rerr != io.EOF {
		return out, fmt.Errorf("读取文件: %w", rerr)
	}
	sniff = sniff[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return out, fmt.Errorf("读取文件: %w", err)
	}
	ext := strings.ToLower(path.Ext(rel))
	switch ext {
	case ".xlsx", ".xlsm":
		return agentReadWorkbook(ctx, f, fi, in, pg, out)
	case ".docx":
		return agentReadOOXMLDoc(ctx, f, fi, pg, out, "document")
	case ".pptx":
		return agentReadOOXMLDoc(ctx, f, fi, pg, out, "slides")
	case ".pdf":
		return agentReadPDF(ctx, f, fi, in, maxChars, out)
	}
	if bytes.HasPrefix(sniff, []byte("%PDF-")) {
		return agentReadPDF(ctx, f, fi, in, maxChars, out)
	}
	if img, ok := agentReadImage(f, fi, sniff, out); ok {
		return img, nil
	}
	enc, isText := agentDetectEncoding(sniff, fi.Size() <= int64(len(sniff)))
	if !isText {
		return agentReadBinary(sniff, ext, out), nil
	}
	out.Encoding = enc
	switch ext {
	case ".csv", ".tsv":
		return agentReadTable(ctx, f, fi, enc, ext == ".tsv", pg, out)
	case ".json":
		if r, ok, err := agentReadJSON(ctx, f, fi, enc, pg, out); ok || err != nil {
			return r, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return out, fmt.Errorf("读取文件: %w", err)
		}
	}
	out.Kind = "text"
	lines := newAgentLineReader(agentDecodeReader(f, enc))
	if err := pg.run(ctx, lines.next, agentNumberedLine); err != nil {
		return out, err
	}
	if lines.err != nil {
		return out, fmt.Errorf("读取文件: %w", lines.err)
	}
	return pg.fill(out, "行")
}

// agentDetectEncoding 按 BOM 与内容识别编码；不是文本时 isText=false。complete 表示样本即全文。
func agentDetectEncoding(sample []byte, complete bool) (string, bool) {
	switch {
	case bytes.HasPrefix(sample, []byte{0xEF, 0xBB, 0xBF}):
		return "utf-8-bom", true
	case bytes.HasPrefix(sample, []byte{0xFF, 0xFE}):
		return "utf-16le", true
	case bytes.HasPrefix(sample, []byte{0xFE, 0xFF}):
		return "utf-16be", true
	}
	probe := sample
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return "", false
	}
	s := sample
	if !complete {
		s = trimPartialUTF8(s)
	}
	if utf8.Valid(s) {
		return "utf-8", true
	}
	dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes(sample)
	if err != nil {
		return "", false
	}
	bad := strings.Count(string(dec), "�")
	if bad*100 > max(utf8.RuneCount(dec), 1) {
		return "", false
	}
	// 控制字符过多视为二进制
	ctrl := 0
	for _, r := range string(dec) {
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' && r != '\f' {
			ctrl++
		}
	}
	if ctrl*100 > max(utf8.RuneCount(dec), 1) {
		return "", false
	}
	return "gb18030", true
}

func trimPartialUTF8(b []byte) []byte {
	for i := 0; i < 4 && len(b) > 0; i++ {
		r, size := utf8.DecodeLastRune(b)
		if r != utf8.RuneError || size != 1 {
			return b
		}
		// 末尾可能是被截断的多字节字符的前缀
		c := b[len(b)-1]
		if c < 0x80 {
			return b
		}
		b = b[:len(b)-1]
		if c >= 0xC0 {
			return b
		}
	}
	return b
}

// agentDecodeReader 按编码把内容转为 UTF-8（去掉 BOM）。
func agentDecodeReader(r io.Reader, enc string) io.Reader {
	switch enc {
	case "utf-8-bom":
		return transform.NewReader(r, unicode.UTF8BOM.NewDecoder())
	case "utf-16le":
		return transform.NewReader(r, unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder())
	case "utf-16be":
		return transform.NewReader(r, unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder())
	case "gb18030":
		return transform.NewReader(r, simplifiedchinese.GB18030.NewDecoder())
	}
	return r
}

// agentLineReader 逐行读取，单行只保留前 agentReadLineMaxRunes 个字符（统计原长）。
type agentLineReader struct {
	br  *bufio.Reader
	err error
	eof bool
}

func newAgentLineReader(r io.Reader) *agentLineReader {
	return &agentLineReader{br: bufio.NewReaderSize(r, 64<<10)}
}

func (l *agentLineReader) next() (string, bool) {
	if l.eof {
		return "", false
	}
	var keep []byte
	runes := 0
	got := false
	for {
		chunk, err := l.br.ReadSlice('\n')
		if len(chunk) > 0 {
			got = true
		}
		if len(keep) < agentReadLineMaxRunes*4+4 {
			keep = append(keep, chunk...)
		}
		runes += utf8.RuneCount(chunk)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			l.eof = true
			if err != io.EOF {
				l.err = err
			}
			if !got {
				return "", false
			}
		}
		break
	}
	line := strings.TrimRight(string(keep), "\n")
	line = strings.TrimSuffix(line, "\r")
	if strings.HasSuffix(string(keep), "\n") {
		runes--
		if strings.HasSuffix(strings.TrimSuffix(string(keep), "\n"), "\r") {
			runes--
		}
	}
	return agentClipLine(line, runes), true
}

// agentClipLine 截断超长行并注明原长。
func agentClipLine(line string, total int) string {
	if total <= agentReadLineMaxRunes && utf8.RuneCountInString(line) <= agentReadLineMaxRunes {
		return line
	}
	r := []rune(line)
	if len(r) > agentReadLineMaxRunes {
		r = r[:agentReadLineMaxRunes]
	}
	return string(r) + fmt.Sprintf("…（本行共 %d 字，已截断）", max(total, len([]rune(line))))
}

func agentNumberedLine(n int, s string) string { return fmt.Sprintf("%6d\t%s", n, s) }

// agentPager 按 offset / limit / maxChars 选取行，并数完总行数。
type agentPager struct {
	offset, limit, maxChars int

	b         strings.Builder
	chars     int
	total     int
	start     int
	end       int
	truncated bool
	header    string
}

func (p *agentPager) run(ctx context.Context, next func() (string, bool), format func(int, string) string) error {
	if p.header != "" {
		p.b.WriteString(p.header)
		p.b.WriteByte('\n')
		p.chars += utf8.RuneCountInString(p.header) + 1
	}
	full := false
	for {
		line, ok := next()
		if !ok {
			break
		}
		p.total++
		if p.total%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if p.total < p.offset || full {
			continue
		}
		if p.total >= p.offset+p.limit {
			full = true
			continue
		}
		s := format(p.total, line)
		n := utf8.RuneCountInString(s) + 1
		if p.chars+n > p.maxChars {
			if p.start == 0 { // 至少给一行
				r := []rune(s)
				s = string(r[:max(0, min(len(r), p.maxChars-p.chars-1))])
				n = utf8.RuneCountInString(s) + 1
			} else {
				full, p.truncated = true, true
				continue
			}
		}
		if p.start == 0 {
			p.start = p.total
		}
		p.end = p.total
		p.b.WriteString(s)
		p.b.WriteByte('\n')
		p.chars += n
	}
	return nil
}

// fill 把分页结果写入输出；unit 为 "行"（文本）或 "行数据"（表格）。
func (p *agentPager) fill(out agentReadFileOut, unit string) (agentReadFileOut, error) {
	out.TotalLines = p.total
	if p.total == 0 {
		out.Note = "文件是空的"
		if unit != "行" {
			out.Note = "表格没有数据行"
		}
		out.Content = p.b.String()
		return out, nil
	}
	if p.offset > p.total {
		return out, agentFileErrf("invalid_input", "offset 超出范围：%s共 %d %s", agentKindWord(out.Kind), p.total, agentUnitWord(unit))
	}
	out.StartLine, out.EndLine = p.start, p.end
	out.Content = strings.TrimRight(p.b.String(), "\n")
	if p.end < p.total {
		out.NextOffset = p.end + 1
		out.Truncated = true
		out.Note = fmt.Sprintf("%s共 %d %s，本次显示第 %d–%d %s；继续读请用 offset=%d", agentKindWord(out.Kind), p.total, agentUnitWord(unit), p.start, p.end, agentUnitWord(unit), p.end+1)
	}
	return out, nil
}

func agentKindWord(kind string) string {
	switch kind {
	case "table", "workbook":
		return "表格"
	case "json":
		return "JSON 格式化后"
	case "document":
		return "文档"
	case "slides":
		return "演示文稿"
	}
	return "文件"
}

func agentUnitWord(unit string) string {
	if unit == "行" {
		return "行"
	}
	return "行数据"
}

// ---- 表格（CSV / TSV） ----

func agentReadTable(ctx context.Context, f *os.File, fi fs.FileInfo, enc string, tsv bool, pg agentPager, out agentReadFileOut) (agentReadFileOut, error) {
	out.Kind = "table"
	if fi.Size() > agentReadMemMaxBytes {
		return out, agentFileErrf("too_large", "表格文件超过 %s，请用 search_files 搜索或用 bash 处理", agentFormatSize(agentReadMemMaxBytes))
	}
	cr := csv.NewReader(agentDecodeReader(f, enc))
	cr.LazyQuotes, cr.FieldsPerRecord, cr.ReuseRecord = true, -1, false
	if tsv {
		cr.Comma = '\t'
	}
	header, err := cr.Read()
	if err == io.EOF {
		out.Note = "表格是空的"
		return out, nil
	}
	if err != nil {
		return out, agentFileErrf("parse_failed", "无法解析表格：%v", err)
	}
	header = agentClipCells(header)
	out.Columns = header
	var perr error
	next := func() (string, bool) {
		rec, err := cr.Read()
		if err == io.EOF {
			return "", false
		}
		if err != nil {
			perr = err
			return "", false
		}
		return strings.Join(agentClipCells(rec), " | "), true
	}
	pg.header = "  表头 | " + strings.Join(header, " | ")
	if err := pg.run(ctx, next, agentTableLine); err != nil {
		return out, err
	}
	if perr != nil {
		return out, agentFileErrf("parse_failed", "无法解析表格第 %d 行：%v", pg.total+2, perr)
	}
	r, err := pg.fill(out, "行数据")
	r.TotalRows = pg.total
	if r.Note == "" && pg.total > 0 {
		r.Note = "行号为数据行序号（不含表头）"
	}
	return r, err
}

func agentTableLine(n int, s string) string { return fmt.Sprintf("%6d | %s", n, s) }

func agentClipCells(rec []string) []string {
	out := make([]string, len(rec))
	for i, c := range rec {
		c = strings.ReplaceAll(strings.ReplaceAll(c, "\r\n", " "), "\n", " ")
		if utf8.RuneCountInString(c) > agentReadCellMaxRunes {
			c = string([]rune(c)[:agentReadCellMaxRunes]) + "…"
		}
		out[i] = c
	}
	return out
}

// ---- JSON ----

func agentReadJSON(ctx context.Context, f *os.File, fi fs.FileInfo, enc string, pg agentPager, out agentReadFileOut) (agentReadFileOut, bool, error) {
	if fi.Size() > agentReadMemMaxBytes {
		return out, false, nil
	}
	raw, err := io.ReadAll(agentDecodeReader(f, enc))
	if err != nil {
		return out, false, fmt.Errorf("读取文件: %w", err)
	}
	if !json.Valid(raw) {
		return out, false, nil
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		return out, false, nil
	}
	out.Kind = "json"
	lines := strings.Split(pretty.String(), "\n")
	i := 0
	next := func() (string, bool) {
		if i >= len(lines) {
			return "", false
		}
		i++
		return agentClipLine(lines[i-1], utf8.RuneCountInString(lines[i-1])), true
	}
	if err := pg.run(ctx, next, agentNumberedLine); err != nil {
		return out, true, err
	}
	r, err := pg.fill(out, "行")
	if err == nil && (r.Truncated || r.StartLine > 1) {
		var v any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&v) == nil {
			r.Outline = agentJSONOutline(v)
		}
	}
	return r, true, err
}

// agentJSONOutline 给出 JSON 结构概要（最多 3 层 / 50 行）。
func agentJSONOutline(v any) string {
	var lines []string
	var walk func(name string, v any, depth int)
	walk = func(name string, v any, depth int) {
		if len(lines) >= agentJSONOutlineMaxLines {
			return
		}
		pad := strings.Repeat("  ", depth)
		switch x := v.(type) {
		case map[string]any:
			if name != "" {
				lines = append(lines, fmt.Sprintf("%s%s: 对象（%d 个键）", pad, name, len(x)))
			}
			if depth >= 3 {
				return
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			d := depth
			if name != "" {
				d++
			}
			for _, k := range keys {
				walk(k, x[k], d)
			}
		case []any:
			lines = append(lines, fmt.Sprintf("%s%s: 数组（%d 项）", pad, agentOr(name, "（根）"), len(x)))
			if len(x) > 0 && depth < 3 {
				walk("[0]", x[0], depth+1)
			}
		case string:
			lines = append(lines, fmt.Sprintf("%s%s: 字符串", pad, name))
		case json.Number:
			lines = append(lines, fmt.Sprintf("%s%s: 数字", pad, name))
		case bool:
			lines = append(lines, fmt.Sprintf("%s%s: 布尔", pad, name))
		case nil:
			lines = append(lines, fmt.Sprintf("%s%s: 空", pad, name))
		}
	}
	walk("", v, 0)
	if len(lines) >= agentJSONOutlineMaxLines {
		lines = append(lines, "…（结构较大，只列前 50 项）")
	}
	return strings.Join(lines, "\n")
}

func agentOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// ---- 图片与二进制 ----

func agentReadImage(f *os.File, fi fs.FileInfo, sniff []byte, out agentReadFileOut) (agentReadFileOut, bool) {
	mt := mimetype.Detect(sniff).String()
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	if !strings.HasPrefix(mt, "image/") || mt == "image/svg+xml" {
		return out, false
	}
	out.Kind, out.Mime = "image", mt
	if cfg, _, err := image.DecodeConfig(f); err == nil {
		out.Width, out.Height = cfg.Width, cfg.Height
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		out.imageOK = fi.Size() <= agentReadImageMaxBytes
	}
	out.Content = ""
	return out, true
}

func agentReadBinary(sniff []byte, ext string, out agentReadFileOut) agentReadFileOut {
	mt := mimetype.Detect(sniff).String()
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	out.Kind, out.Mime = "binary", mt
	switch ext {
	case ".doc", ".xls", ".ppt":
		out.Hint = "这是旧版 Office 格式，不能直接读取；请员工另存为 .docx / .xlsx / .pptx 后再上传"
	case ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar":
		out.Hint = "这是压缩包，可用 bash 解压（如 unzip / tar）后再读取其中的文件"
	default:
		out.Hint = "这是二进制文件，不能按文本读取；需要时可用 bash 中的工具处理"
	}
	return out
}

// agentParseInt 宽松解析整数（用于 sheet 序号）。
func agentParseInt(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return n, err == nil
}
