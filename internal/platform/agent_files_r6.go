package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第六轮文件能力（第 21.11.6～21.11.8 节，ADR-347～350）：预览、差异、历史版本、恢复、导出 Word。均仅界面、只限本人。

const (
	workspaceTokenView = "wsview" // 预览侧栏的内联查看地址（只用于 PDF 与位图）

	// assistantFileExampleVersion 是契约示例使用的历史版本（由测试夹具写入示例报告的一个版本）。
	assistantFileExampleVersion = "0193a5c0-0000-7000-8000-0000000fe001"
)

type assistantFilePreviewOut struct {
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	Bytes      int64     `json:"bytes"`
	Mime       string    `json:"mime"`
	ModifiedAt time.Time `json:"modifiedAt"`
	VersionID  string    `json:"versionId,omitempty"`
	URL        string    `json:"url,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	filePreview
}

func (s *Service) assistantFileR6Specs() []contract.CapabilitySpec {
	pathIn := prop("path", `{"type":"string","minLength":1,"maxLength":1024,"description":"相对工作区的路径（/ 分隔）"}`)
	verIn := prop("versionId", uuidType)
	itemProps := `"path":{"type":"string"},"name":{"type":"string"},"bytes":{"type":"integer"},"mime":{"type":"string"},` +
		`"modifiedAt":` + dateTime + `,"previewable":{"type":"boolean"},"source":{"type":"string","enum":["workspace","artifact"]}`
	itemOut := outSchema(itemProps, "path", "name", "bytes", "mime", "modifiedAt", "previewable", "source")

	preview := querySpec("platform.assistant.file.preview", "预览工作区文件",
		"把本人工作区中的文件转成可在侧栏查看的形态：Word 为排版 HTML，Excel / CSV 为分页表格（sheet 切换工作表、offset 翻页），"+
			"PowerPoint 为逐页大纲，Markdown / 文本为原文，PDF 与图片给 10 分钟有效的查看地址。versionId 预览某个历史版本。",
		pathIn+","+verIn+","+prop("sheet", `{"type":"string","maxLength":200}`)+","+prop("offset", `{"type":"integer","minimum":0}`),
		outSchema(`"path":{"type":"string"},"name":{"type":"string"},"bytes":{"type":"integer"},"mime":{"type":"string"},"modifiedAt":`+dateTime+
			`,"kind":{"type":"string","enum":["html","table","slides","markdown","text","pdf","image","too_large","unsupported"]},`+
			`"html":{"type":"string"},"text":{"type":"string"},"language":{"type":"string"},"lines":{"type":"integer"},"truncated":{"type":"boolean"},`+
			`"table":{"type":"object"},"slides":{"type":"array"},"url":{"type":"string"},"limitBytes":{"type":"integer"},"versionId":{"type":"string"},"reason":{"type":"string"}`,
			"path", "name", "bytes", "mime", "modifiedAt", "kind"),
		s.assistantFilePreview,
		ex("预览报告", `{"path":"`+assistantFileExampleGet+`"}`, ""))
	preview.Input = json.RawMessage(objSchema(pathIn+","+verIn+","+prop("sheet", `{"type":"string","maxLength":200}`)+","+prop("offset", `{"type":"integer","minimum":0}`), "path"))
	uiOnly(&preview)

	diff := querySpec("platform.assistant.file.diff", "查看文件改动",
		"把本人工作区中的文本文件与某个历史版本（versionId；不给时为上一个内容不同的版本）比较，返回统一差异。",
		pathIn+","+verIn,
		outSchema(`"diff":{"type":"string"},"added":{"type":"integer"},"removed":{"type":"integer"},"from":{"type":"object","properties":{"versionId":{"type":"string"},"createdAt":`+dateTime+`}}`,
			"diff", "added", "removed"),
		s.assistantFileDiff,
		ex("查看改动", `{"path":"`+assistantFileExampleGet+`"}`, ""))
	diff.Input = json.RawMessage(objSchema(pathIn+","+verIn, "path"))
	uiOnly(&diff)

	versions := querySpec("platform.assistant.file.versions", "文件历史版本",
		"列出本人工作区中一个报告类文件的历史版本（新的在前，最多 20 个）；current 表示与当前内容相同。",
		pathIn,
		outSchema(`"path":{"type":"string"},"exists":{"type":"boolean"},"items":{"type":"array","items":{"type":"object","properties":{`+
			`"id":{"type":"string"},"bytes":{"type":"integer"},"sha256":{"type":"string"},"source":{"type":"string","enum":["ai_write","before_edit","task","restore","export"]},`+
			`"taskId":{"type":"string"},"createdAt":`+dateTime+`,"current":{"type":"boolean"}},"required":["id","bytes","source","createdAt","current"]}}`,
			"path", "exists", "items"),
		s.assistantFileVersions,
		ex("历史版本", `{"path":"`+assistantFileExampleGet+`"}`, ""))
	versions.Input = json.RawMessage(objSchema(pathIn, "path"))
	uiOnly(&versions)

	restore := mutationSpec("platform.assistant.file.restore", "恢复文件版本",
		"把本人工作区中的文件恢复为某个历史版本；恢复前当前内容会先保存为一个版本。",
		contract.RiskLow, false, pathIn+","+verIn, itemOut, []string{"path", "versionId"}, s.assistantFileRestore,
		ex("恢复早先的版本", `{"path":"`+assistantFileExampleGet+`","versionId":"`+assistantFileExampleVersion+`"}`, ""))
	uiOnly(&restore)
	restore.Scopes = []string{"platform:write"}

	exportOut := outSchema(itemProps+`,"downloadUrl":{"type":"string"},"downloadExpiresAt":`+dateTime,
		"path", "name", "bytes", "mime", "modifiedAt", "previewable", "source")
	export := mutationSpec("platform.assistant.file.export", "导出为 Word",
		"把本人工作区中的 Markdown 文件转成同目录同名的 Word 文档（.docx）；已存在时旧文档先保存为历史版本。"+
			"结果直接带 10 分钟有效的下载地址（downloadUrl），界面无需再调下载接口（一次导出只记一条审计）。",
		contract.RiskLow, false, pathIn+","+prop("format", `{"type":"string","enum":["docx"]}`), exportOut, []string{"path", "format"}, s.assistantFileExport,
		ex("把报告导出为 Word", `{"path":"`+assistantFileExampleGet+`","format":"docx"}`, ""))
	uiOnly(&export)
	export.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{preview, diff, versions, restore, export}
}

// assistantFileVersionRow 读取本人的一个版本并校验路径。
func (s *Service) assistantFileVersionRow(ctx context.Context, c *contract.Call, id uuid.UUID, rel string) (fileVersion, error) {
	var v fileVersion
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		v, e = scanFileVersion(tx.QueryRow(ctx, fileVersionQ("version_get"), id, c.Principal.UserID))
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && v.Path != rel) {
		return v, notFound("文件版本")
	}
	if err != nil {
		return v, mapDBError(err)
	}
	return v, nil
}

func (s *Service) assistantFileVersionList(ctx context.Context, c *contract.Call, rel string) ([]fileVersion, error) {
	var out []fileVersion
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, fileVersionQ("version_list"), c.Principal.UserID, rel, fileVersionKeep)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (fileVersion, error) { return scanFileVersion(r) })
		return err
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	return out, nil
}

func (s *Service) assistantWorkspaceOrUnavailable(ctx context.Context, c *contract.Call, write bool) (string, error) {
	dir, avail, err := s.assistantWorkspaceFor(ctx, c.Principal.UserID, write)
	if err != nil {
		return "", err
	}
	if !avail {
		return "", contract.Errorf(contract.CodeUnavailable, "助理电脑未启用，暂时无法查看工作区文件")
	}
	return dir, nil
}

func (s *Service) assistantFilePreview(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path      string     `json:"path"`
		VersionID *uuid.UUID `json:"versionId"`
		Sheet     string     `json:"sheet"`
		Offset    int        `json:"offset"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rel, err := cleanWorkspaceViewPath(in.Path) // 也可查看归档区的完整输出（ADR-360）
	if err != nil {
		return nil, err
	}
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, false)
	if err != nil {
		return nil, err
	}
	opt := previewOptions{Sheet: in.Sheet, Offset: in.Offset}
	name := path.Base(rel)
	out := assistantFilePreviewOut{Path: rel, Name: name, Mime: workspaceMime(name)}
	var p filePreview
	var perr error
	if in.VersionID != nil {
		v, err := s.assistantFileVersionRow(ctx, c, *in.VersionID, rel)
		if err != nil {
			return nil, err
		}
		f, fi, err := openVersionBlob(dir, v.ID)
		if err != nil {
			return nil, notFound("文件版本")
		}
		defer f.Close()
		out.Bytes, out.ModifiedAt, out.VersionID = fi.Size(), v.CreatedAt.UTC(), v.ID.String()
		p, perr = previewOpenFile(ctx, f, fi, name, opt)
	} else {
		root, err := openWorkspaceRoot(dir)
		if errors.Is(err, errWorkspaceMissing) {
			return nil, errFileNotFound()
		}
		if err != nil {
			return nil, err
		}
		fi, err := statWorkspaceRegular(root, rel)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		out.Bytes, out.ModifiedAt = fi.Size(), fi.ModTime().UTC()
		p, perr = previewWorkspaceFile(ctx, dir, rel, opt)
	}
	if perr != nil {
		var fe *agentFileError
		if !errors.As(perr, &fe) {
			return nil, perr
		}
		p = filePreview{Kind: "unsupported"}
		out.Reason = fe.Msg
	}
	out.filePreview = p
	if p.Kind == "pdf" || p.Kind == "image" {
		opts := s.assistantFilesOptions()
		if opts.Signer == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "文件查看暂不可用")
		}
		claims := workspaceTokenClaims{User: c.Principal.UserID, Kind: workspaceTokenView, Path: rel, Version: out.VersionID}
		tok, _ := issueWorkspaceToken(opts.Signer, claims, s.d.Now())
		out.URL = "/agent/files/" + tok
	}
	return result(out), nil
}

// serveWorkspaceInline 以 inline 返回 PDF 或位图（预览侧栏）；其他类型按下载处理。
func serveWorkspaceInline(w http.ResponseWriter, r *http.Request, dir string, c *workspaceTokenClaims) {
	w = httpWriteIdle(w)
	rel, err := cleanWorkspacePath(c.Path)
	if err != nil {
		workspaceNotFound(w)
		return
	}
	var f *os.File
	if c.Version != "" {
		id, err := uuid.Parse(c.Version)
		if err != nil {
			workspaceNotFound(w)
			return
		}
		if f, _, err = openVersionBlob(dir, id); err != nil {
			workspaceNotFound(w)
			return
		}
	} else {
		root, err := openWorkspaceRoot(dir)
		if err != nil {
			workspaceNotFound(w)
			return
		}
		if _, err := statWorkspaceRegular(root, rel); err != nil {
			_ = root.Close()
			workspaceNotFound(w)
			return
		}
		f, err = root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		_ = root.Close()
		if err != nil {
			workspaceNotFound(w)
			return
		}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		workspaceNotFound(w)
		return
	}
	sniff := make([]byte, 512)
	n, _ := io.ReadFull(f, sniff)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		workspaceNotFound(w)
		return
	}
	name := path.Base(rel)
	mt := previewImageMime(sniff[:n])
	isPDF := strings.HasPrefix(string(sniff[:n]), "%PDF-")
	if isPDF {
		mt = "application/pdf"
	}
	h := w.Header()
	if mt == "" { // 不是 PDF / 位图：不内联
		setWorkspaceDownloadHeaders(h, name, workspaceMime(name))
	} else {
		h.Set("Content-Disposition", "inline"+strings.TrimPrefix(workspaceContentDisposition(name), "attachment"))
		h.Set("Content-Type", mt)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "private, no-store")
		h.Set("Referrer-Policy", "no-referrer")
		if !isPDF { // PDF 不能带 sandbox（浏览器拒绝在沙箱文档中打开 PDF 查看器）
			h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		}
	}
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// diffableText 把文件内容转为可比较的文本（UTF-8 文本；Word 为逐段文字）。
func diffableText(rel string, data []byte) (string, bool) {
	if strings.EqualFold(path.Ext(rel), ".docx") {
		tmp, err := os.CreateTemp("", "zeokeel-diff-*.docx")
		if err != nil {
			return "", false
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if _, err := tmp.Write(data); err != nil {
			return "", false
		}
		fi, _ := tmp.Stat()
		z, err := openAgentZip(tmp, fi)
		if err != nil {
			return "", false
		}
		lines, err := agentDocxLines(context.Background(), z)
		if err != nil {
			return "", false
		}
		return strings.Join(lines, "\n") + "\n", true
	}
	if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return "", false
	}
	return string(data), true
}

func (s *Service) assistantFileDiff(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path      string     `json:"path"`
		VersionID *uuid.UUID `json:"versionId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rel, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, false)
	if err != nil {
		return nil, err
	}
	_, cur, err := readWorkspaceFile(ctx, dir, rel, fileVersionMaxBytes)
	if err != nil {
		return nil, err
	}
	empty := map[string]any{"diff": "", "added": 0, "removed": 0}
	var base *fileVersion
	if in.VersionID != nil {
		v, err := s.assistantFileVersionRow(ctx, c, *in.VersionID, rel)
		if err != nil {
			return nil, err
		}
		base = &v
	} else {
		vs, err := s.assistantFileVersionList(ctx, c, rel)
		if err != nil {
			return nil, err
		}
		sum := sha256Hex(cur)
		for i := range vs {
			if vs[i].SHA256 != sum {
				base = &vs[i]
				break
			}
		}
	}
	if base == nil {
		return result(empty), nil
	}
	old, err := readVersionBlob(dir, base.ID)
	if err != nil {
		return result(empty), nil
	}
	a, ok1 := diffableText(rel, old)
	b, ok2 := diffableText(rel, cur)
	if !ok1 || !ok2 {
		return result(empty), nil
	}
	d, added, removed := agentUnifiedDiff(rel, a, b)
	return result(map[string]any{"diff": d, "added": added, "removed": removed,
		"from": map[string]any{"versionId": base.ID.String(), "createdAt": base.CreatedAt.UTC()}}), nil
}

func (s *Service) assistantFileVersions(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rel, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, false)
	if err != nil {
		return nil, err
	}
	vs, err := s.assistantFileVersionList(ctx, c, rel)
	if err != nil {
		return nil, err
	}
	exists := false
	sum := ""
	if _, data, err := readWorkspaceFile(ctx, dir, rel, fileVersionMaxBytes); err == nil {
		exists, sum = true, sha256Hex(data)
	} else if root, rerr := openWorkspaceRoot(dir); rerr == nil {
		if _, serr := statWorkspaceRegular(root, rel); serr == nil {
			exists = true // 超过 20 MB：存在但不比较
		}
		_ = root.Close()
	}
	items := make([]fileVersion, 0, len(vs))
	for _, v := range vs {
		if _, err := os.Lstat(dir + "/" + fileVersionBlob(v.ID)); err != nil {
			continue // 内容已被删除（员工在沙箱里清理了隐藏目录）
		}
		v.Current = exists && v.SHA256 == sum
		items = append(items, v)
	}
	return result(map[string]any{"path": rel, "exists": exists, "items": items}), nil
}

// writeWorkspaceBytes 原子写入工作区文件（创建上级目录，属主对齐工作区）。
func writeWorkspaceBytes(ctx context.Context, dir, rel string, data []byte) (workspaceFile, error) {
	if err := ensureWorkspaceDir(dir); err != nil {
		return workspaceFile{}, err
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return workspaceFile{}, err
	}
	defer root.Close()
	uid, gid := workspaceOwner(root)
	if parent := path.Dir(rel); parent != "." {
		if err := agentEnsureDirs(root, parent, uid, gid); err != nil {
			return workspaceFile{}, err
		}
	}
	perm := os.FileMode(0o600)
	if fi, err := root.Lstat(rel); err == nil {
		if !fi.Mode().IsRegular() {
			return workspaceFile{}, validation("path", reasonInvalid, "目标不是普通文件")
		}
		perm = fi.Mode().Perm()
	}
	fi, err := agentAtomicWrite(ctx, root, rel, data, perm)
	if err != nil {
		return workspaceFile{}, err
	}
	return newWorkspaceFile(rel, fi), nil
}

func agentFileToContract(err error) error {
	var fe *agentFileError
	if errors.As(err, &fe) {
		if fe.Code == "no_space" {
			return contract.Errorf(contract.CodeUnavailable, "%s", fe.Msg)
		}
		return validation("path", reasonInvalid, fe.Msg)
	}
	return err
}

func (s *Service) assistantFileRestore(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path      string    `json:"path"`
		VersionID uuid.UUID `json:"versionId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rel, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, true)
	if err != nil {
		return nil, err
	}
	v, err := s.assistantFileVersionRow(ctx, c, in.VersionID, rel)
	if err != nil {
		return nil, err
	}
	data, err := readVersionBlob(dir, v.ID)
	if err != nil {
		return nil, notFound("文件版本")
	}
	me := c.Principal.UserID
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		item := assistantFileItem{Path: rel, Name: path.Base(rel), Bytes: int64(len(data)), Mime: workspaceMime(rel), ModifiedAt: s.d.Now().UTC(),
			Previewable: true, Source: "workspace"}
		args, _ := json.Marshal(map[string]any{"path": rel, "versionId": v.ID})
		return &outcome{Value: item, AuditArgs: args, Summary: map[string]any{"path": rel, "bytes": len(data)}}, nil
	})
	if err != nil || res.Replayed {
		return res, err
	}
	if _, err := s.captureFileVersion(ctx, me, dir, rel, FileVersionBeforeEdit, nil); err != nil {
		return nil, err
	}
	f, err := writeWorkspaceBytes(ctx, dir, rel, data)
	if err != nil {
		return nil, agentFileToContract(err)
	}
	if _, err := s.captureFileVersionData(ctx, me, dir, rel, data, FileVersionRestore, nil); err != nil {
		return nil, err
	}
	return result(workspaceItem(f, nil)), nil
}

func (s *Service) assistantFileExport(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path   string `json:"path"`
		Format string `json:"format"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rel, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(path.Ext(rel))
	if ext != ".md" && ext != ".markdown" {
		return nil, validation("path", reasonInvalid, "只能把 Markdown 文件导出为 Word")
	}
	if in.Format != "docx" {
		return nil, validation("format", reasonInvalid, "目前只支持导出为 Word（docx）")
	}
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, true)
	if err != nil {
		return nil, err
	}
	_, src, err := readWorkspaceFile(ctx, dir, rel, agentWriteMaxBytes*5)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(src) {
		return nil, validation("path", reasonInvalid, "文件不是 UTF-8 文本，无法导出")
	}
	stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	doc, err := markdownToDocx(string(src), stem)
	if err != nil {
		return nil, err
	}
	target := path.Join(path.Dir(rel), stem+".docx")
	me := c.Principal.UserID
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		item := assistantFileItem{Path: target, Name: path.Base(target), Bytes: int64(len(doc)), Mime: workspaceMime(target),
			ModifiedAt: s.d.Now().UTC(), Previewable: true, Source: "workspace"}
		args, _ := json.Marshal(map[string]any{"path": rel, "format": in.Format})
		return &outcome{Value: item, AuditArgs: args, Summary: map[string]any{"path": target, "bytes": len(doc)}}, nil
	})
	if err != nil || res.Replayed {
		return res, err
	}
	if _, err := s.captureFileVersion(ctx, me, dir, target, FileVersionBeforeEdit, nil); err != nil {
		return nil, err
	}
	f, err := writeWorkspaceBytes(ctx, dir, target, doc)
	if err != nil {
		return nil, agentFileToContract(err)
	}
	if _, err := s.captureFileVersionData(ctx, me, dir, target, doc, FileVersionExport, nil); err != nil {
		return nil, err
	}
	out := assistantFileExportOut{assistantFileItem: workspaceItem(f, nil)}
	// 直接签发下载地址（B11，ADR-365）：导出本身已记审计，界面不必再调 assistant.file.download 多记一条。
	if signer := s.assistantFilesOptions().Signer; signer != nil {
		tok, exp := issueWorkspaceToken(signer, workspaceTokenClaims{User: me, Kind: workspaceTokenFile, Path: target}, s.d.Now())
		out.DownloadURL, out.DownloadExpiresAt = "/agent/files/"+tok, &exp
	}
	return result(out), nil
}

// assistantFileExportOut 是导出结果：文件条目 + 下载地址（未配置签名器时没有）。
type assistantFileExportOut struct {
	assistantFileItem
	DownloadURL       string     `json:"downloadUrl,omitempty"`
	DownloadExpiresAt *time.Time `json:"downloadExpiresAt,omitempty"`
}

// fileChangeLabel 为任务期间的文件计算改动标记（statx 创建时间，ADR-348）。
func fileChangeLabel(dir string, item *assistantFileItem, start time.Time) {
	if item.Source != "workspace" {
		return
	}
	item.Change = workspaceChange(dir, item.Path, start)
}
