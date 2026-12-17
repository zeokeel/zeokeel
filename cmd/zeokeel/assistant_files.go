package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/gabriel-vasile/mimetype"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// 工作区文件下载与保存为记录附件的接线（第 21.11.3、21.11.4 节，ADR-299～301）：
//   - platform.SetAssistantFiles：签名器、附件导入（files.Service）、能力调用（registry）与打包上限；
//   - /agent/files/{token} 由 platform.AgentFilesHandler 提供（wire.go 的 mux）。

// setupAssistantFiles 注入工作区文件依赖；zipMaxMB <= 0 时用默认值。
func (w *wiring) setupAssistantFiles(zipMaxMB int) {
	if w.platform == nil {
		return
	}
	w.platform.SetAssistantFiles(platform.AssistantFilesOptions{
		Signer:      w.signer,
		Importer:    assistantFileImporter{files: func() *files.Service { return w.files }, reg: w.registry},
		Invoker:     lateInvoker{w.registry},
		ZipMaxBytes: int64(zipMaxMB) << 20,
	})
}

// assistantFileImporter 以 files.Service 的上传两步（Upload 检查 + Receive 流式写入）实现 platform.AttachmentImporter。
type assistantFileImporter struct {
	files func() *files.Service
	reg   func() *registry.Registry
}

func (a assistantFileImporter) ImportAttachment(ctx context.Context, p *contract.Principal, in platform.AttachmentImport) (*platform.AttachmentImported, error) {
	fs := a.files()
	if fs == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "附件服务未就绪")
	}
	mime, body, err := sniffAttachMIME(in.Body)
	if err != nil {
		return nil, fmt.Errorf("读取工作区文件: %w", err)
	}
	up, err := fs.Upload(ctx, in.App, p, files.UploadInput{Object: in.Object, Field: in.Field, Name: in.Name, Size: in.Size, MIME: mime})
	if err != nil {
		return nil, err
	}
	if err := fs.Receive(ctx, in.App, up.FileID, up.UploadToken, body); err != nil {
		if errors.Is(err, files.ErrBadToken) {
			return nil, contract.Wrap(contract.CodeInternal, err, "保存附件失败，请重试")
		}
		return nil, err
	}
	multiple := false
	if r := a.reg(); r != nil {
		if cp, ok := r.Snapshot().Capability(in.App + "." + in.Object + ".update"); ok {
			multiple = attachFieldMultiple(cp.InputDoc, in.Field)
		}
	}
	return &platform.AttachmentImported{FileID: up.FileID.String(), Multiple: multiple}, nil
}

// sniffAttachMIME 按内容检测 MIME（与 files.receive 的检测同一库与同一读取上限），返回能读出完整内容的 Reader。
func sniffAttachMIME(r io.Reader) (string, io.Reader, error) {
	br := bufio.NewReaderSize(r, 3072)
	head, err := br.Peek(3072)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return "", nil, err
	}
	return mimetype.Detect(head).String(), br, nil
}

// attachFieldMultiple 报告 update 输入 schema 中该字段是否为数组（multifile）。
func attachFieldMultiple(input json.RawMessage, field string) bool {
	var s struct {
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
	}
	if json.Unmarshal(input, &s) != nil {
		return false
	}
	p, ok := s.Properties[field]
	if !ok {
		return false
	}
	switch t := p.Type.(type) {
	case string:
		return t == "array"
	case []any:
		for _, x := range t {
			if x == "array" {
				return true
			}
		}
	}
	return false
}
