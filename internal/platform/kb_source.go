package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 知识库资料（第 22.2 节，ADR-355）：粘贴文本或上传 txt / md / docx / pdf。保留原文件与抽取文本；
// 导入后自动排队一次整理（kb_compile.go）。大文件分片上传（每片解码后 ≤ 2 MB，总计 ≤ 20 MB）。

const (
	kbSourcePending   = "pending"
	kbSourceCompiled  = "compiled"
	kbSourceFailed    = "failed"
	kbSourceUploading = "uploading"

	kbSourceMaxBytes   = 20 << 20
	kbSourceChunkBytes = 2 << 20
	kbSourceTextMax    = 2_000_000 // 抽取文本上限（字符）
	kbPasteMaxRunes    = 200_000
)

const (
	kbMimeDocx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	kbMimePDF  = "application/pdf"
)

// KBExtractFunc 从文件内容抽取纯文本（cmd 注入 internal/files 的抽取器；不支持的格式返回 errKBUnsupported）。
type KBExtractFunc func(ctx context.Context, mime string, data []byte) (string, error)

var errKBUnsupported = errors.New("不支持的文件格式")

// ErrKBUnsupported 供注入的抽取器表示不支持的格式。
var ErrKBUnsupported = errKBUnsupported

// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
var kbExtractors sync.Map // *Service → KBExtractFunc

// SetKBExtractor 注入文件文本抽取器（cmd/zeokeel 用 internal/files.ExtractText 实现）。
func (s *Service) SetKBExtractor(fn KBExtractFunc) { kbExtractors.Store(s, fn) }

func (s *Service) kbExtract(ctx context.Context, mime string, data []byte) (string, error) {
	if v, ok := kbExtractors.Load(s); ok {
		return v.(KBExtractFunc)(ctx, mime, data)
	}
	// 未注入时只支持纯文本。
	switch mime {
	case "text/plain", "text/markdown":
		return strings.ToValidUTF8(string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})), ""), nil
	}
	return "", errKBUnsupported
}

// kbMimeOf 按扩展名判断支持的类型；不支持返回空串。
func kbMimeOf(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".pdf":
		return kbMimePDF
	case ".docx":
		return kbMimeDocx
	case ".md", ".markdown":
		return "text/markdown"
	case ".txt", ".text":
		return "text/plain"
	}
	return ""
}

// kbExtractOutcome 把抽取结果换成资料状态与业务化说明。
func kbExtractOutcome(mime, text string, err error) (string, string) {
	if errors.Is(err, errKBUnsupported) {
		return kbSourceFailed, "不支持这种文件格式，请导入 txt、md、docx 或 PDF（旧版 .doc 请先另存为 .docx）"
	}
	if err != nil {
		return kbSourceFailed, "文件无法读取（可能已损坏或加密），请检查后重新导入"
	}
	if strings.TrimSpace(text) == "" {
		if mime == kbMimePDF {
			return kbSourceFailed, "没有从 PDF 中读到文字，可能是扫描件或图片；暂不支持文字识别（OCR），请导入可复制文字的 PDF 或直接粘贴文本"
		}
		return kbSourceFailed, "文件里没有可用的文字"
	}
	return kbSourcePending, ""
}

type kbSource struct {
	ID           uuid.UUID  `json:"id"`
	Title        string     `json:"title"`
	Kind         string     `json:"kind"`
	FileName     string     `json:"fileName,omitempty"`
	Mime         string     `json:"mime,omitempty"`
	Bytes        int64      `json:"bytes"`
	Chars        int        `json:"chars"`
	Status       string     `json:"status"`
	Error        string     `json:"error,omitempty"`
	ImportedBy   *uuid.UUID `json:"importedBy,omitempty"`
	ImporterName string     `json:"importerName,omitempty"`
	ImportedAt   time.Time  `json:"importedAt"`
	CompiledAt   *time.Time `json:"compiledAt,omitempty"`
}

const kbSourceSchema = `{"type":"object","properties":{"id":` + uuidType + `,"title":{"type":"string"},"kind":{"type":"string","enum":["text","file"]},` +
	`"fileName":{"type":"string"},"mime":{"type":"string"},"bytes":{"type":"integer"},"chars":{"type":"integer"},` +
	`"status":{"type":"string","enum":["uploading","pending","compiled","failed"]},"error":{"type":"string"},"importedBy":` + uuidType + `,` +
	`"importerName":{"type":"string"},"importedAt":` + dateTime + `,"compiledAt":` + dateTime + `,"compileId":` + uuidType + `,"text":{"type":"string"},` +
	`"contentBase64":{"type":"string"}},"required":["id","title","status"]}`

func (s *Service) kbSourceSpecs() []contract.CapabilitySpec {
	kbIn := prop("kbId", uuidType)
	list := querySpec("platform.kb.source.list", "知识库资料",
		"列出知识库导入过的资料（新的在前）：标题、文件名、大小、字数、处理状态（待整理 / 已整理 / 失败及原因）、导入人与时间。只有知识库管理员可以查看。",
		kbIn+","+prop("limit", `{"type":"integer","minimum":1,"maximum":500}`),
		outSchema(`"items":{"type":"array","items":`+kbSourceSchema+`}`, "items"), s.kbSourceList, ex("资料列表", `{"kbId":"`+exKBID+`"}`, ""))
	list.Input = json.RawMessage(objSchema(kbIn+","+prop("limit", `{"type":"integer","minimum":1,"maximum":500}`), "kbId"))
	get := querySpec("platform.kb.source.get", "查看资料原文",
		"读取一份资料的抽取文本（被授权的员工可以查看页面引用的资料）；知识库管理员指定 withFile=true 时另外返回原文件（Base64）。",
		prop("id", uuidType)+","+prop("withFile", `{"type":"boolean"}`), kbSourceSchema, s.kbSourceGet,
		ex("查看资料", `{"id":"`+exKBSourceID+`"}`, ""))
	get.Input = json.RawMessage(objSchema(prop("id", uuidType)+","+prop("withFile", `{"type":"boolean"}`), "id"))
	imp := mutationSpec("platform.kb.source.import", "粘贴文本导入",
		"知识库管理员粘贴一段文本作为资料导入（≤ 20 万字），导入后自动整理进知识库。",
		contract.RiskLow, false, kbIn+","+prop("title", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("text", `{"type":"string","minLength":1,"maxLength":200000}`),
		kbSourceSchema, []string{"kbId", "title", "text"}, s.kbSourceImport,
		ex("导入报价说明", `{"kbId":"`+exKBID+`","title":"示例：2026 报价说明","text":"标准版每年 2 万元，专业版每年 5 万元。"}`, ""))
	up := mutationSpec("platform.kb.source.upload", "上传文件导入",
		"知识库管理员上传 txt、md、docx 或 PDF 文件（最大 20 MB）。大文件分片：第一片不带 uploadId，之后每片带上返回的 id 作为 uploadId，最后一片 final=true；"+
			"每片解码后不超过 2 MB。完成后抽取文字并自动整理进知识库；扫描件 PDF（没有文字）会提示暂不支持文字识别。",
		contract.RiskLow, false, kbIn+","+prop("name", `{"type":"string","minLength":1,"maxLength":200}`)+","+
			prop("contentBase64", `{"type":"string","maxLength":2800000,"contentEncoding":"base64"}`)+","+prop("uploadId", uuidType)+","+prop("final", `{"type":"boolean"}`),
		kbSourceSchema, []string{"kbId", "name", "contentBase64"}, s.kbSourceUpload,
		ex("上传 Markdown", `{"kbId":"`+exKBID+`","name":"示例-FAQ.md","contentBase64":"IyDluLjop4Hpl67popgKCumAgOasvuWkmuS5heWIsOi0pu+8nyAz5LiqIOW3peS9nOaXpQ==","final":true}`, ""))
	del := mutationSpec("platform.kb.source.delete", "删除资料",
		"知识库管理员删除一份资料（原文件与抽取文本）；已整理进页面的内容保留，需要时可重新整理。",
		contract.RiskMedium, true, prop("id", uuidType), outSchema(`"id":`+uuidType+`,"deleted":{"type":"boolean"}`, "id", "deleted"),
		[]string{"id"}, s.kbSourceDelete, ex("删除资料", `{"id":"`+exKBSourceDelID+`"}`, `{"id":"`+exKBSourceDelID+`","deleted":true}`))
	return []contract.CapabilitySpec{list, get, imp, up, del}
}

func scanKBSource(r pgx.Row) (kbSource, error) {
	var x kbSource
	err := r.Scan(&x.ID, &x.Title, &x.Kind, &x.FileName, &x.Mime, &x.Bytes, &x.Chars, &x.Status, &x.Error, &x.ImportedBy, &x.ImporterName, &x.ImportedAt, &x.CompiledAt)
	return x, err
}

func (s *Service) kbSourceList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID  uuid.UUID `json:"kbId"`
		Limit int       `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 200
	}
	items := []kbSource{}
	err := s.kbRead(ctx, c, in.KBID, true, func(ctx context.Context, tx pgx.Tx, _ kbAccess) error {
		rows, err := tx.Query(ctx, kbQ("kb_sources"), in.KBID, in.Limit)
		if err != nil {
			return fmt.Errorf("读取资料: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanKBSource(rows)
			if err != nil {
				return err
			}
			items = append(items, x)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) kbSourceGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID       uuid.UUID `json:"id"`
		WithFile bool      `json:"withFile"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var kbID uuid.UUID
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT kb_id FROM platform.kb_source WHERE id = $1 AND status <> 'uploading'`, in.ID).Scan(&kbID)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("资料")
		}
		return err
	}); err != nil {
		return nil, err
	}
	out := map[string]any{}
	err := s.kbRead(ctx, c, kbID, false, func(ctx context.Context, tx pgx.Tx, a kbAccess) error {
		var x kbSource
		var k uuid.UUID
		var text string
		if err := tx.QueryRow(ctx, kbQ("kb_source_get"), in.ID).Scan(&x.ID, &k, &x.Title, &x.Kind, &x.FileName, &x.Mime, &x.Bytes, &text, &x.Status, &x.Error,
			&x.ImportedBy, &x.ImporterName, &x.ImportedAt, &x.CompiledAt); err != nil {
			return fmt.Errorf("读取资料: %w", err)
		}
		x.Chars = utf8.RuneCountInString(text)
		b, _ := json.Marshal(x)
		_ = json.Unmarshal(b, &out)
		out["text"] = text
		if in.WithFile {
			if !a.canManage() {
				return kbForbiddenManage()
			}
			var data []byte
			err := tx.QueryRow(ctx, kbQ("kb_source_blob_get"), in.ID).Scan(&data)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("读取原文件: %w", err)
			}
			if err == nil {
				out["contentBase64"] = base64.StdEncoding.EncodeToString(data)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) kbSourceImport(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID  uuid.UUID `json:"kbId"`
		Title string    `json:"title"`
		Text  string    `json:"text"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, validation("title", reasonRequired, "请填写资料标题")
	}
	if utf8.RuneCountInString(title) > 200 {
		return nil, validation("title", reasonInvalid, "资料标题不能超过 200 字")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, validation("text", reasonRequired, "请粘贴资料内容")
	}
	if utf8.RuneCountInString(text) > kbPasteMaxRunes {
		return nil, validation("text", reasonInvalid, "粘贴的内容不能超过 20 万字，请拆分后导入或上传文件")
	}
	uid := c.Principal.UserID
	return s.kbMutate(ctx, c, in.KBID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		id, now := s.d.NewID(), s.d.Now()
		if _, err := tx.Exec(ctx, kbQ("kb_source_insert"), id, in.KBID, title, "text", "", "text/plain", int64(len(text)), text, kbSourcePending, "", uid, now); err != nil {
			return nil, fmt.Errorf("导入资料: %w", err)
		}
		cid, err := s.kbEnqueueCompileTx(ctx, tx, in.KBID, "incremental", uid)
		if err != nil {
			return nil, err
		}
		v := map[string]any{"id": id, "title": title, "kind": "text", "bytes": len(text), "chars": utf8.RuneCountInString(text),
			"status": kbSourcePending, "importedBy": uid, "importedAt": now, "compileId": cid}
		args, _ := json.Marshal(map[string]any{"kbId": in.KBID, "id": id, "title": title, "chars": utf8.RuneCountInString(text)})
		return &outcome{Value: v, Ident: map[string]any{"id": id}, AuditArgs: args}, nil
	})
}

func (s *Service) kbSourceUpload(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID          uuid.UUID  `json:"kbId"`
		Name          string     `json:"name"`
		ContentBase64 string     `json:"contentBase64"`
		UploadID      *uuid.UUID `json:"uploadId"`
		Final         bool       `json:"final"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(path.Base(strings.ReplaceAll(in.Name, "\\", "/")))
	if name == "" || name == "." || name == "/" {
		return nil, validation("name", reasonRequired, "文件名不能为空")
	}
	mime := kbMimeOf(name)
	if mime == "" {
		return nil, validation("name", reasonInvalid, "不支持这种文件格式，请导入 txt、md、docx 或 PDF（旧版 .doc 请先另存为 .docx）")
	}
	chunk, err := base64.StdEncoding.DecodeString(in.ContentBase64)
	if err != nil {
		return nil, validation("contentBase64", reasonInvalid, "文件内容不是有效的 Base64")
	}
	if len(chunk) > kbSourceChunkBytes {
		return nil, validation("contentBase64", reasonInvalid, "每一片不能超过 2 MB")
	}
	uid := c.Principal.UserID
	// 第一步：写入（新建或追加分片）；最后一片在事务外抽取文字（docx / PDF 解析可能较慢），再在第二个事务里落状态并排队整理。
	var id uuid.UUID
	var total int64
	res, err := s.kbMutate(ctx, c, in.KBID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		now := s.d.Now()
		if _, err := tx.Exec(ctx, kbQ("kb_source_stale_uploads"), now.Add(-time.Hour)); err != nil {
			return nil, fmt.Errorf("清理过期上传: %w", err)
		}
		if in.UploadID == nil {
			id = s.d.NewID()
			title := strings.TrimSuffix(name, path.Ext(name))
			if strings.TrimSpace(title) == "" {
				title = name
			}
			title = kbClampRunes(title, 200)
			if _, err := tx.Exec(ctx, kbQ("kb_source_insert"), id, in.KBID, title, "file", name, mime, int64(len(chunk)), "", kbSourceUploading, "", uid, now); err != nil {
				return nil, fmt.Errorf("导入资料: %w", err)
			}
			if _, err := tx.Exec(ctx, kbQ("kb_source_blob_insert"), id, chunk); err != nil {
				return nil, fmt.Errorf("保存原文件: %w", err)
			}
			total = int64(len(chunk))
		} else {
			id = *in.UploadID
			var kbID uuid.UUID
			var fname, fmime string
			var by *uuid.UUID
			err := tx.QueryRow(ctx, kbQ("kb_source_uploading"), id).Scan(&kbID, &fname, &fmime, &by)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && kbID != in.KBID) {
				return nil, contract.Errorf(contract.CodeNotFound, "上传已过期或不存在，请重新上传")
			}
			if err != nil {
				return nil, fmt.Errorf("读取上传: %w", err)
			}
			if err := tx.QueryRow(ctx, kbQ("kb_source_blob_append"), id, chunk).Scan(&total); err != nil {
				return nil, fmt.Errorf("保存原文件: %w", err)
			}
			if total > kbSourceMaxBytes {
				return nil, validation("contentBase64", reasonInvalid, "文件不能超过 20 MB")
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.kb_source SET bytes = $2 WHERE id = $1`, id, total); err != nil {
				return nil, err
			}
		}
		args, _ := json.Marshal(map[string]any{"kbId": in.KBID, "id": id, "name": name, "bytes": total, "final": in.Final})
		v := map[string]any{"id": id, "title": name, "kind": "file", "fileName": name, "mime": mime, "bytes": total, "status": kbSourceUploading}
		return &outcome{Value: v, Ident: map[string]any{"id": id}, AuditArgs: args}, nil
	})
	if err != nil || !in.Final || res.Replayed {
		return res, err
	}
	return s.kbFinishUpload(ctx, c, in.KBID, id, mime)
}

// kbFinishUpload 抽取最后一片上传完成的文件文字，落资料状态并排队整理。
func (s *Service) kbFinishUpload(ctx context.Context, c *contract.Call, kbID, id uuid.UUID, mime string) (*contract.Result, error) {
	var data []byte
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, kbQ("kb_source_blob_get"), id).Scan(&data)
	}); err != nil {
		return nil, fmt.Errorf("读取原文件: %w", err)
	}
	ectx, cancel := context.WithTimeout(ctx, 60*time.Second)
	text, xerr := s.kbExtract(ectx, mime, data)
	cancel()
	text = kbClampRunes(strings.TrimSpace(text), kbSourceTextMax)
	status, msg := kbExtractOutcome(mime, text, xerr)
	if xerr != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "知识库资料抽取文字失败", "sourceId", id.String(), "err", xerr)
	}
	var out kbSource
	var cid *uuid.UUID
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, kbQ("kb_source_finish"), id, status, msg, text, int64(len(data))); err != nil {
			return fmt.Errorf("保存资料: %w", err)
		}
		if status == kbSourcePending {
			x, err := s.kbEnqueueCompileTx(ctx, tx, kbID, "incremental", c.Principal.UserID)
			if err != nil {
				return err
			}
			cid = &x
		}
		var k uuid.UUID
		var t string
		err := tx.QueryRow(ctx, kbQ("kb_source_get"), id).Scan(&out.ID, &k, &out.Title, &out.Kind, &out.FileName, &out.Mime, &out.Bytes, &t, &out.Status, &out.Error,
			&out.ImportedBy, &out.ImporterName, &out.ImportedAt, &out.CompiledAt)
		out.Chars = utf8.RuneCountInString(t)
		return err
	})
	if err != nil {
		return nil, err
	}
	v := map[string]any{}
	b, _ := json.Marshal(out)
	_ = json.Unmarshal(b, &v)
	if cid != nil {
		v["compileId"] = *cid
	}
	return result(v), nil
}

func (s *Service) kbSourceDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var kbID uuid.UUID
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT kb_id FROM platform.kb_source WHERE id = $1`, in.ID).Scan(&kbID)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("资料")
		}
		return err
	}); err != nil {
		return nil, err
	}
	return s.kbMutate(ctx, c, kbID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		var k uuid.UUID
		var title string
		err := tx.QueryRow(ctx, kbQ("kb_source_delete"), in.ID).Scan(&k, &title)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("资料")
		}
		if err != nil {
			return nil, fmt.Errorf("删除资料: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"kbId": k, "id": in.ID, "title": title})
		return &outcome{Value: map[string]any{"id": in.ID, "deleted": true}, AuditArgs: args}, nil
	})
}
