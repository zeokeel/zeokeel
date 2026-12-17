package platform

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 保存为记录附件 platform.assistant.file.attach（第 21.11.4 节，ADR-301）：以员工本人身份把工作区文件
// 流式写入应用文件存储（AttachmentImporter，第 13.1.3 节检查照常），再 <obj>.get + <obj>.update 关联到记录。
// 助理工具名 save_file_to_record 是本能力的别名（agent_tool_names.go）。

const (
	assistantFileAttachID = "platform.assistant.file.attach"
	// AgentToolSaveFileToRecord 是保存为记录附件的助理工具名（不按点转下划线规则）。
	AgentToolSaveFileToRecord = "save_file_to_record"
)

// assistantAttachAgentOrUI 只接受界面与 Agent 通道（外部 MCP / API / 流程不能读员工工作区）。
func assistantAttachAgentOrUI(_ context.Context, p *contract.Principal, _ json.RawMessage) error {
	if p != nil && (p.Channel == contract.ChannelUI || p.Channel == contract.ChannelAgent) {
		return nil
	}
	return contract.Errorf(contract.CodeForbidden, "只能在 AI 工作台或由你的助理保存工作区文件")
}

// mergeAttachValue 计算附件字段的新值：multifile 在现值后追加（兼容 ID 数组与 {id} 对象数组，去重），file 替换。
func mergeAttachValue(current any, fileID string, multiple bool) any {
	if !multiple {
		return fileID
	}
	out := []string{}
	seen := map[string]bool{}
	if arr, ok := current.([]any); ok {
		for _, v := range arr {
			id := ""
			switch x := v.(type) {
			case string:
				id = x
			case map[string]any:
				id, _ = x["id"].(string)
			}
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	if !seen[fileID] {
		out = append(out, fileID)
	}
	return out
}

type assistantFileAttachIn struct {
	Path     string `json:"path"`
	App      string `json:"app"`
	Object   string `json:"object"`
	RecordID string `json:"recordId"`
	Field    string `json:"field"`
}

type assistantFileAttachOut struct {
	App         string `json:"app"`
	Object      string `json:"object"`
	RecordID    string `json:"recordId"`
	Field       string `json:"field"`
	FileID      string `json:"fileId"`
	Name        string `json:"name"`
	Bytes       int64  `json:"bytes"`
	RecordTitle string `json:"recordTitle,omitempty"`
}

// attachPending 报告 update 的结果是否为待确认 / 待审批（而不是已执行）。
func attachPending(v any) bool {
	b, _ := json.Marshal(v)
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	st, _ := m["status"].(string)
	return strings.HasPrefix(st, "pending")
}

func errAttachNeedsConfirm() *contract.Error {
	return contract.Errorf(contract.CodeConflict, "这条记录的修改需要确认，请在记录页面上传附件")
}

// attachWorkspaceFile 执行第 21.11.4 节第 1–3 步。
func (s *Service) attachWorkspaceFile(ctx context.Context, p *contract.Principal, dir string, in assistantFileAttachIn, opts AssistantFilesOptions) (*assistantFileAttachOut, error) {
	rel, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return nil, errFileNotFound()
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err := statWorkspaceRegular(root, rel); err != nil {
		return nil, err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, workspaceStatErr(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errFileNotFound()
	}
	name := path.Base(rel)
	imp, err := opts.Importer.ImportAttachment(ctx, p, AttachmentImport{App: in.App, Object: in.Object, Field: in.Field, Name: name, Size: fi.Size(), Body: f})
	if err != nil {
		return nil, err
	}
	base := in.App + "." + in.Object
	getArgs, _ := json.Marshal(map[string]any{"id": in.RecordID})
	got, err := opts.Invoker.Invoke(ctx, p, base+".get", getArgs)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(got.Value)
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil || rec == nil {
		return nil, notFound("记录")
	}
	rv, ok := rec["row_version"]
	if !ok {
		rv = rec["rowVersion"]
	}
	upd := map[string]any{"id": in.RecordID, "row_version": rv, in.Field: mergeAttachValue(rec[in.Field], imp.FileID, imp.Multiple)}
	updArgs, _ := json.Marshal(upd)
	res, err := opts.Invoker.Invoke(ctx, p, base+".update", updArgs)
	if err != nil {
		if ce := contract.AsError(err); ce != nil && ce.Code == contract.CodeConfirmationRequired {
			return nil, errAttachNeedsConfirm()
		}
		return nil, err
	}
	if res != nil && attachPending(res.Value) {
		return nil, errAttachNeedsConfirm()
	}
	out := &assistantFileAttachOut{App: in.App, Object: in.Object, RecordID: in.RecordID, Field: in.Field, FileID: imp.FileID, Name: name, Bytes: fi.Size()}
	for _, k := range []string{"title", "name", "_title"} {
		if t, ok := rec[k].(string); ok && t != "" {
			out.RecordTitle = t
			break
		}
	}
	return out, nil
}

func (s *Service) assistantFileAttach(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in assistantFileAttachIn
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	opts := s.assistantFilesOptions()
	if opts.Importer == nil || opts.Invoker == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "保存到记录暂不可用")
	}
	dir, avail, err := s.assistantWorkspaceFor(ctx, c.Principal.UserID, false)
	if err != nil {
		return nil, err
	}
	if !avail {
		return nil, contract.Errorf(contract.CodeUnavailable, "助理电脑未启用，暂时无法读取工作区文件")
	}
	// 导入与关联本身是能力调用（各自一个事务）：在平台写事务之外完成，再用短事务写审计与幂等结果（审计 6.2-5，ADR-319）。
	// 同一幂等键已完成时直接回放，不重复导入。
	if c.IdempotencyKey != "" {
		replay, err := s.idempotencyDone(ctx, c)
		if err != nil {
			return nil, err
		}
		if replay {
			return s.mutate(ctx, c, func(context.Context, pgx.Tx) (*outcome, error) {
				return nil, contract.Errorf(contract.CodeConflict, "该请求正在处理，请稍后重试")
			})
		}
	}
	done, err := s.attachWorkspaceFile(ctx, c.Principal, dir, in, opts)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		args, _ := json.Marshal(map[string]any{"path": in.Path, "app": in.App, "object": in.Object, "recordId": in.RecordID, "field": in.Field})
		return &outcome{Value: *done, AuditArgs: args, Summary: map[string]any{"fileId": done.FileID, "bytes": done.Bytes}}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(*done), nil
}
