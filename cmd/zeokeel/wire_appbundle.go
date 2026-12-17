package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 应用导出与导入（platform.app.export / import，第 10.13 节；导出包格式见 internal/schema/bundle）。
// 导出任务把 v2 导出包（.zeokeel.tar.zst）保存为来源应用中归属发起人的文件（fileId = "<应用 key>/<文件 ID>"），
// 只含 DSL 的 v1 兼容包不超过 maxInlineExportBytes 时放入任务结果的 content，可直接作为 platform.app.import 的 content。

// maxInlineExportBytes 是随任务结果返回导出包正文的上限（platform.job.result ≤ 1 MB）。
const maxInlineExportBytes = 900 << 10

// bundleFiles 打开导出任务保存的文件（files.Service 适配）。
type bundleFiles interface {
	Open(ctx context.Context, app string, id, user uuid.UUID) (io.ReadCloser, error)
}

type filesBundleStore struct{ s *files.Service }

func (f filesBundleStore) Open(ctx context.Context, app string, id, user uuid.UUID) (io.ReadCloser, error) {
	rc, _, err := f.s.Open(ctx, app, id, user)
	return rc, err
}

// bundleFilesOf 返回 w.files 的适配（未启用文件存储时为 nil）。
func (w *wiring) bundleFilesOf() bundleFiles {
	if w.files == nil {
		return nil
	}
	return filesBundleStore{w.files}
}

// importSource 读取导出包（content 或 fileId）、校验，返回改写为本部署组名与新应用 key 的 DSL。
// fileId 指向 v2 导出包（.zeokeel.tar.zst）时只读取清单与 DSL，另返回 app.import_data 任务的参数（建库后从同一文件导入数据与附件）。
func (l appLifecycle) importSource(ctx context.Context, app platform.AppRecord, src platform.ImportSource, user uuid.UUID) (string, *importDataPayload, error) {
	raw := []byte(src.Content)
	var more *importDataPayload
	if src.FileID != "" {
		srcApp, id, err := parseBundleFileID(src.FileID)
		if err != nil {
			return "", nil, err
		}
		rc, err := l.openBundleFile(ctx, srcApp, id, user)
		if err != nil {
			return "", nil, err
		}
		defer rc.Close()
		br := bufio.NewReader(rc)
		if head, _ := br.Peek(4); bundle.IsV2(head) {
			r, err := bundle.NewReader(br)
			if err != nil {
				return "", nil, err
			}
			defer r.Close()
			m, dslSrc, err := r.ReadHead()
			if err != nil {
				return "", nil, err
			}
			out, err := m.Bundle(dslSrc).Source(app.Key, l.apiGroup)
			if err != nil {
				return "", nil, err
			}
			return string(out), &importDataPayload{App: app.Key, CreatedBy: user, SourceApp: srcApp, FileID: id.String()}, nil
		}
		if raw, err = io.ReadAll(io.LimitReader(br, bundle.MaxBytes+1)); err != nil {
			return "", nil, fmt.Errorf("读取导出文件: %w", err)
		}
	}
	b, err := bundle.Decode(raw)
	if err != nil {
		return "", nil, err
	}
	out, err := b.Source(app.Key, l.apiGroup)
	if err != nil {
		return "", nil, err
	}
	return string(out), more, nil
}

func parseBundleFileID(fileID string) (string, uuid.UUID, error) {
	appKey, idStr, ok := strings.Cut(fileID, "/")
	id, err := uuid.Parse(idStr)
	if !ok || appKey == "" || err != nil {
		e := contract.Errorf(contract.CodeValidationFailed, "fileId 应为导出任务结果中的 <应用 key>/<文件 ID>")
		e.FieldErrors = []contract.FieldError{{Field: "fileId", Reason: "FieldValueInvalid", Message: e.Message}}
		return "", uuid.Nil, e
	}
	return appKey, id, nil
}

func (l appLifecycle) openBundleFile(ctx context.Context, appKey string, id, user uuid.UUID) (io.ReadCloser, error) {
	var fs bundleFiles
	if l.files != nil {
		fs = l.files()
	}
	if fs == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "文件存储未启用，请改用 content 导入")
	}
	return fs.Open(ctx, appKey, id, user)
}

// exportJobResult 是 app.export 任务的结果：{format, versionNo, bytes, fileId?, content?}。
func exportJobResult(b *bundle.Bundle, raw []byte, fileID string) json.RawMessage {
	out := map[string]any{"format": b.Format, "versionNo": b.VersionNo, "bytes": len(raw)}
	if fileID != "" {
		out["fileId"] = fileID
	}
	if len(raw) <= maxInlineExportBytes {
		out["content"] = string(raw)
	}
	res, _ := json.Marshal(out)
	return res
}

// exportJobHandler 处理 app.export 任务。
func (w *wiring) exportJobHandler() queue.Handler {
	return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		var p schema.ExportPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return queue.Outcome{}, fmt.Errorf("解码 %s 任务参数: %w", schema.ExportJobKind, err)
		}
		if w.files != nil { // v2：DSL + 数据 + 附件（wire_appbundle_v2.go）
			res, err := w.exportV2(ctx, p)
			return queue.Outcome{Result: res}, err
		}
		// 没有文件存储时只能随结果返回 v1 导出包（只含 DSL）。
		b, err := w.schema.ExportBundle(ctx, p.App, p.Name)
		if err != nil {
			return queue.Outcome{}, err
		}
		raw, err := bundle.Encode(b)
		if err != nil {
			return queue.Outcome{}, err
		}
		if len(raw) > bundle.MaxBytes {
			return queue.Outcome{}, contract.Errorf(contract.CodeValidationFailed, "导出包超过 10 MiB")
		}
		return queue.Outcome{Result: exportJobResult(b, raw, "")}, nil
	}}
}
