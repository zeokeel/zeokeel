package platform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// list_files / search_files（第 21.8.7 节，ADR-311）：工作区内按修改时间列文件、纯 Go 正则全文搜索。

const (
	agentListDefaultLimit   = 200
	agentListMaxLimit       = 1000
	agentListScanCap        = 50000
	agentListMaxDepth       = 16
	agentSearchFilesDefault = 100
	agentSearchFilesMax     = 500
	agentSearchMaxFileBytes = 10 << 20
	agentSearchLineMaxRunes = 500
	agentSearchMaxContext   = 5
	agentSearchScanCap      = 20000
)

// ---- glob ----

// agentGlobRegexp 把 glob 转为正则：`**` 匹配任意层目录，`*` / `?` 不跨目录，`{a,b}` 为多选。
func agentGlobRegexp(pat string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	depth := 0
	for i := 0; i < len(pat); i++ {
		c := pat[i]
		switch c {
		case '*':
			if i+1 < len(pat) && pat[i+1] == '*' {
				i++
				if i+1 < len(pat) && pat[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			depth++
			b.WriteString("(?:")
		case '}':
			if depth > 0 {
				depth--
				b.WriteString(")")
			} else {
				b.WriteString(`\}`)
			}
		case ',':
			if depth > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		case '[':
			j := strings.IndexByte(pat[i:], ']')
			if j > 0 {
				b.WriteString(pat[i : i+j+1])
				i += j
			} else {
				b.WriteString(`\[`)
			}
		default:
			r, size := utf8.DecodeRuneInString(pat[i:])
			b.WriteString(regexp.QuoteMeta(string(r)))
			i += size - 1
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func agentGlobMatch(pat, p string) bool {
	re, err := agentGlobRegexp(pat)
	return err == nil && re.MatchString(p)
}

// agentWalkFiles 遍历 base 下的普通文件（跳过符号链接；includeHidden=false 时跳过隐藏项，但 base 本身可以是隐藏目录）。
// fn 返回 fs.SkipAll 时提前结束。rel 为相对工作区的路径，sub 为相对 base 的路径。
func agentWalkFiles(ctx context.Context, dir, base string, includeHidden bool, fn func(rel, sub string, fi fs.FileInfo) error) error {
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	fi, err := agentLstatChain(root, base)
	if errors.Is(err, fs.ErrNotExist) {
		return agentFileErrf("not_found", "目录不存在：%s", agentDisplayPath(base))
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		if !fi.Mode().IsRegular() {
			return agentFileErrf("not_regular", "%s 不是普通文件", agentDisplayPath(base))
		}
		return ignoreSkipAll(fn(base, path.Base(base), fi))
	}
	scanned := 0
	err = fs.WalkDir(root.FS(), base, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if p == base {
				return werr
			}
			return nil
		}
		if p == base {
			return nil
		}
		if scanned++; scanned%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if scanned > agentListScanCap {
			return fs.SkipAll
		}
		if !includeHidden && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.Count(p, "/") >= agentListMaxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		sub := p
		if base != "." {
			sub = strings.TrimPrefix(p, base+"/")
		}
		return fn(p, sub, info)
	})
	return ignoreSkipAll(err)
}

func ignoreSkipAll(err error) error {
	if errors.Is(err, fs.SkipAll) {
		return nil
	}
	return err
}

// ---- list_files ----

type agentListFilesIn struct {
	Path          string `json:"path,omitempty"`
	Pattern       string `json:"pattern,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
}

type agentListedFile struct {
	Path       string    `json:"path"`
	Size       string    `json:"size"`
	Type       string    `json:"type"`
	ModifiedAt time.Time `json:"modifiedAt"`
	bytes      int64
}

type agentListFilesOut struct {
	Dir       string            `json:"dir"`
	Pattern   string            `json:"pattern,omitempty"`
	Total     int               `json:"total"`
	Truncated bool              `json:"truncated,omitempty"`
	Files     []agentListedFile `json:"files"`
	Note      string            `json:"note,omitempty"`
	rel       string
}

func agentListFiles(ctx context.Context, dir string, in agentListFilesIn) (agentListFilesOut, error) {
	base, err := agentWorkspaceRel(in.Path)
	if err != nil {
		return agentListFilesOut{}, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = agentListDefaultLimit
	}
	limit = min(limit, agentListMaxLimit)
	var re *regexp.Regexp
	if p := strings.TrimSpace(in.Pattern); p != "" {
		if re, err = agentGlobRegexp(strings.TrimPrefix(p, "./")); err != nil {
			return agentListFilesOut{}, agentFileErrf("invalid_input", "pattern 不是有效的通配符")
		}
	}
	out := agentListFilesOut{Dir: agentDisplayPath(base), Pattern: in.Pattern, Files: []agentListedFile{}, rel: base}
	hidden := in.IncludeHidden || agentPathHidden(base)
	var all []agentListedFile
	err = agentWalkFiles(ctx, dir, base, hidden, func(rel, sub string, fi fs.FileInfo) error {
		if re != nil && !re.MatchString(sub) && !re.MatchString(rel) {
			return nil
		}
		all = append(all, agentListedFile{Path: rel, Size: agentFormatSize(fi.Size()), Type: agentFileTypeName(rel), ModifiedAt: fi.ModTime().UTC().Truncate(time.Second), bytes: fi.Size()})
		return nil
	})
	if err != nil {
		var fe *agentFileError
		if errors.As(err, &fe) && fe.Code == "not_found" && base == "." {
			return out, nil // 空工作区
		}
		return out, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].ModifiedAt.Equal(all[j].ModifiedAt) {
			return all[i].ModifiedAt.After(all[j].ModifiedAt)
		}
		return all[i].Path < all[j].Path
	})
	out.Total = len(all)
	if len(all) > limit {
		all, out.Truncated = all[:limit], true
		out.Note = "只列出最近修改的前 " + strconv.Itoa(limit) + " 个文件；可用 pattern 或 path 缩小范围"
	}
	out.Files = all
	if out.Total == 0 {
		out.Note = "没有找到文件"
	}
	return out, nil
}

func agentPathHidden(rel string) bool {
	for seg := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(seg, ".") && seg != "." {
			return true
		}
	}
	return false
}

// ---- search_files ----

type agentSearchFilesIn struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path,omitempty"`
	Glob       string `json:"glob,omitempty"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`
	Context    int    `json:"context,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}

type agentSearchMatch struct {
	Path   string   `json:"path"`
	Line   int      `json:"line"`
	Text   string   `json:"text"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}

type agentSearchFileCount struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

type agentSearchFilesOut struct {
	Pattern   string                 `json:"pattern"`
	Mode      string                 `json:"mode"`
	Total     int                    `json:"total"`
	FileCount int                    `json:"fileCount"`
	Matches   []agentSearchMatch     `json:"matches,omitempty"`
	Files     []agentSearchFileCount `json:"files,omitempty"`
	Truncated bool                   `json:"truncated,omitempty"`
	Skipped   int                    `json:"skipped,omitempty"`
	Note      string                 `json:"note,omitempty"`
}

func agentSearchFiles(ctx context.Context, dir string, in agentSearchFilesIn) (agentSearchFilesOut, error) {
	pat := in.Pattern
	if strings.TrimSpace(pat) == "" {
		return agentSearchFilesOut{}, agentFileErrf("invalid_input", "需要搜索内容 pattern")
	}
	if in.IgnoreCase {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return agentSearchFilesOut{}, agentFileErrf("invalid_input", "pattern 不是有效的正则表达式（RE2 语法）：%v", err)
	}
	base, err := agentWorkspaceRel(in.Path)
	if err != nil {
		return agentSearchFilesOut{}, err
	}
	mode := in.Mode
	switch mode {
	case "", "content":
		mode = "content"
	case "files", "count":
	default:
		return agentSearchFilesOut{}, agentFileErrf("invalid_input", "mode 只能是 content、files 或 count")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = agentSearchFilesDefault
	}
	limit = min(limit, agentSearchFilesMax)
	ctxLines := max(0, min(in.Context, agentSearchMaxContext))
	var glob *regexp.Regexp
	if g := strings.TrimSpace(in.Glob); g != "" {
		if glob, err = agentGlobRegexp(g); err != nil {
			return agentSearchFilesOut{}, agentFileErrf("invalid_input", "glob 不是有效的通配符")
		}
	}
	out := agentSearchFilesOut{Pattern: in.Pattern, Mode: mode}
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		var fe *agentFileError
		if errors.As(err, &fe) && fe.Code == "not_found" {
			return out, nil
		}
		return out, err
	}
	defer root.Close()
	files := 0
	err = agentWalkFiles(ctx, dir, base, agentPathHidden(base), func(rel, sub string, fi fs.FileInfo) error {
		if glob != nil && !glob.MatchString(sub) && !glob.MatchString(rel) && !glob.MatchString(path.Base(rel)) {
			return nil
		}
		if files++; files > agentSearchScanCap {
			out.Truncated = true
			return fs.SkipAll
		}
		if fi.Size() > agentSearchMaxFileBytes {
			out.Skipped++
			return nil
		}
		f, _, err := agentOpenRegular(root, rel)
		if err != nil {
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(f, agentSearchMaxFileBytes+1))
		_ = f.Close()
		if err != nil {
			return nil
		}
		enc, ok := agentDetectEncoding(data[:min(len(data), agentReadSniffBytes)], len(data) <= agentReadSniffBytes)
		if !ok {
			return nil // 二进制
		}
		if enc != "utf-8" {
			if dec, err := io.ReadAll(agentDecodeReader(bytes.NewReader(data), enc)); err == nil {
				data = dec
			}
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		lines := strings.Split(text, "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		count := 0
		for i, line := range lines {
			if !re.MatchString(line) {
				continue
			}
			count++
			out.Total++
			if mode != "content" {
				continue
			}
			if len(out.Matches) >= limit {
				out.Truncated = true
				continue
			}
			m := agentSearchMatch{Path: rel, Line: i + 1, Text: agentSearchClip(line)}
			for j := max(0, i-ctxLines); j < i; j++ {
				m.Before = append(m.Before, agentSearchClip(lines[j]))
			}
			for j := i + 1; j < len(lines) && j <= i+ctxLines; j++ {
				m.After = append(m.After, agentSearchClip(lines[j]))
			}
			out.Matches = append(out.Matches, m)
		}
		if count > 0 {
			out.FileCount++
			if mode == "files" {
				if len(out.Files) >= limit {
					out.Truncated = true
				} else {
					out.Files = append(out.Files, agentSearchFileCount{Path: rel, Count: count})
				}
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if mode == "files" {
		sort.SliceStable(out.Files, func(i, j int) bool { return out.Files[i].Count > out.Files[j].Count })
	}
	switch {
	case out.Total == 0:
		out.Note = "没有找到匹配的内容"
	case out.Truncated:
		out.Note = "结果较多，只返回前 " + strconv.Itoa(limit) + " 条；可用 path / glob 缩小范围，或用 mode=count 看总数"
	}
	if out.Skipped > 0 {
		out.Note = strings.TrimSpace(out.Note + "；跳过了 " + strconv.Itoa(out.Skipped) + " 个超过 10 MB 的文件")
	}
	return out, nil
}

func agentSearchClip(s string) string {
	s = strings.TrimSuffix(s, "\r")
	if utf8.RuneCountInString(s) > agentSearchLineMaxRunes {
		return string([]rune(s)[:agentSearchLineMaxRunes]) + "…"
	}
	return s
}
