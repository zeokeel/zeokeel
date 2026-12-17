package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/gabriel-vasile/mimetype"
	"github.com/google/uuid"
)

// 输入框附件（第 21.14.7 节，ADR-431、ADR-432）：personal.chat 的可选 attachments 是员工本次上传到工作区的文件。
// 服务端在工作区中查到文件并补全名称、大小、类型与图片尺寸，存 agent_task.used.attachments 与用户消息的 attachments 块；
// 运行时在本轮用户消息后追加【随消息上传的附件】段；模型支持读图时，本轮的图片作为图片块交给模型（最多 5 张），
// 字节不进检查点（块只存 ImageRef），同一任务内每次调用前重新读取。

const (
	agentAttachmentsMax        = 10
	agentUserImagesMax         = 5
	agentImageMaxSide          = 8000
	agentImageTokensMax        = 1600
	agentAttachmentNameMax     = 200
	agentAttachmentHeadBytes   = 1 << 20 // 读取图片尺寸与类型时最多读取的文件头
	agentAttachmentsNotePrefix = "【随消息上传的附件】"

	agentImageSkipTooMany  = "张数超过 5 张"
	agentImageSkipTooLarge = "图片太大"
)

// agentAttachment 是一项附件（存 used.attachments、消息附件块，conversation.get 原样返回）。
type agentAttachment struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	MediaType string `json:"mediaType"`
	Kind      string `json:"kind"` // image | file
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// agentCleanWorkspacePath 规范化工作区相对路径（接受 /mnt/workspace/ 前缀）；越出工作区或为空时返回 false。
func agentCleanWorkspacePath(raw string) (string, bool) {
	p := strings.TrimPrefix(strings.TrimSpace(raw), "/mnt/workspace/")
	clean := path.Clean(p)
	if p == "" || len(p) > 1024 || strings.HasPrefix(p, "/") || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

// parseAgentAttachmentsInput 校验 attachments 输入（缺省 / null → nil）：路径合法、去重、≤ 10 项。
func parseAgentAttachmentsInput(raw json.RawMessage) ([]agentAttachment, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return nil, nil
	}
	var in []struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(t, &in); err != nil {
		return nil, validationf("attachments", reasonInvalid, "attachments 必须是附件数组")
	}
	if len(in) > agentAttachmentsMax {
		return nil, validationf("attachments", reasonInvalid, "一条消息最多 %d 个附件", agentAttachmentsMax)
	}
	out := make([]agentAttachment, 0, len(in))
	seen := map[string]bool{}
	for _, a := range in {
		p, ok := agentCleanWorkspacePath(a.Path)
		if !ok {
			return nil, validationf("attachments", reasonInvalid, "附件路径不合法")
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = path.Base(p)
		}
		if utf8.RuneCountInString(name) > agentAttachmentNameMax {
			name = truncateAgentRunes(name, agentAttachmentNameMax)
		}
		out = append(out, agentAttachment{Path: p, Name: name})
	}
	return out, nil
}

// resolveAgentAttachments 在员工工作区中查到每个附件，补全大小、类型与图片尺寸；文件不存在时返回 validation_failed。
func (s *Service) resolveAgentAttachments(ctx context.Context, userID uuid.UUID, in []agentAttachment) ([]agentAttachment, error) {
	if len(in) == 0 {
		return nil, nil
	}
	dir, ok, err := s.assistantWorkspaceFor(ctx, userID, false)
	if err != nil || !ok {
		return nil, validationf("attachments", reasonInvalid, "助理电脑未开启，不能发送附件")
	}
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		return nil, validationf("attachments", reasonNotFound, "附件不存在或已删除")
	}
	defer root.Close()
	out := make([]agentAttachment, 0, len(in))
	for _, a := range in {
		f, fi, err := agentOpenRegular(root, a.Path)
		if err != nil {
			return nil, validationf("attachments", reasonNotFound, "附件不存在或已删除：%s", a.Name)
		}
		head, rerr := io.ReadAll(io.LimitReader(f, agentAttachmentHeadBytes))
		_ = f.Close()
		if rerr != nil {
			return nil, fmt.Errorf("读取附件 %s: %w", a.Path, rerr)
		}
		a.Size = fi.Size()
		a.MediaType, a.Kind = agentAttachmentType(head)
		if a.Kind == "image" {
			if cfg, _, cerr := image.DecodeConfig(bytes.NewReader(head)); cerr == nil {
				a.Width, a.Height = cfg.Width, cfg.Height
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// agentAttachmentType 按内容嗅探 MIME 类型；PNG / JPEG / GIF / WebP 为图片。
func agentAttachmentType(head []byte) (string, string) {
	mt := mimetype.Detect(head).String()
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mt, "image"
	}
	return mt, "file"
}

// agentAttachmentsGoal 返回任务目标：有文字时为原文；只有附件时为 "请查看附件：a.png、b.pdf"。
func agentAttachmentsGoal(msg string, items []agentAttachment) string {
	if strings.TrimSpace(msg) != "" || len(items) == 0 {
		return msg
	}
	names := make([]string, 0, len(items))
	for _, a := range items {
		names = append(names, a.Name)
	}
	return truncateAgentRunes("请查看附件："+strings.Join(names, "、"), personalChatMaxMessageLen)
}

// agentAttachmentImagePlan 返回每个附件不能直接给模型看的原因（"" = 图片可以直接给模型看，或不是图片）：
// 按附件顺序最多 5 张，单张 ≤ 3.75 MB、长边 ≤ 8000 像素。
func agentAttachmentImagePlan(items []agentAttachment) []string {
	out := make([]string, len(items))
	n := 0
	for i, a := range items {
		if a.Kind != "image" {
			continue
		}
		switch {
		case a.Size > agentReadImageMaxBytes || max(a.Width, a.Height) > agentImageMaxSide:
			out[i] = agentImageSkipTooLarge
		case n >= agentUserImagesMax:
			out[i] = agentImageSkipTooMany
		default:
			n++
		}
	}
	return out
}

// agentAttachmentsNote 返回本轮用户消息后追加的附件段（逐行：路径（类型，尺寸，大小））。
func agentAttachmentsNote(items []agentAttachment) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(agentAttachmentsNotePrefix)
	b.WriteString("（已保存在员工工作区，可用 read_file 读取）\n")
	for _, a := range items {
		kind := agentFileTypeName(a.Name)
		if a.Kind == "image" {
			kind = "图片"
		}
		parts := []string{kind}
		if a.Width > 0 && a.Height > 0 {
			parts = append(parts, fmt.Sprintf("%d×%d", a.Width, a.Height))
		}
		parts = append(parts, agentFormatSize(a.Size))
		b.WriteString("- " + a.Path + "（" + strings.Join(parts, "，") + "）\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// agentAttachmentsVisionNote 说明图片的处理方式：能看图时列出已直接附上的与未附上的（及原因）；不能看图时说明只能按文件处理。
// 没有图片附件时为空串。
func agentAttachmentsVisionNote(items []agentAttachment, vision bool) string {
	plan := agentAttachmentImagePlan(items)
	var sent, skipped []string
	for i, a := range items {
		if a.Kind != "image" {
			continue
		}
		if plan[i] == "" {
			sent = append(sent, a.Name)
		} else {
			skipped = append(skipped, a.Name+"（"+plan[i]+"）")
		}
	}
	if len(sent) == 0 && len(skipped) == 0 {
		return ""
	}
	if !vision {
		return "当前模型不能直接看图：图片只能按文件了解类型、尺寸与大小；需要图片里的内容时请如实告诉员工。"
	}
	var b strings.Builder
	if len(sent) > 0 {
		b.WriteString("以下图片已直接附在本条消息中，可以直接看：" + strings.Join(sent, "、") + "。")
	}
	if len(skipped) > 0 {
		b.WriteString("以下图片未直接给你看，只能按文件处理：" + strings.Join(skipped, "、") + "。")
	}
	return b.String()
}

// agentAttachmentImageBlocks 返回本轮直接给模型看的图片块（只含 ImageRef，调用模型前加载）。
func agentAttachmentImageBlocks(items []agentAttachment) []AgentContentBlock {
	plan := agentAttachmentImagePlan(items)
	var out []AgentContentBlock
	for i, a := range items {
		if a.Kind == "image" && plan[i] == "" {
			out = append(out, AgentContentBlock{Type: AgentBlockImage, ImageRef: a.Path})
		}
	}
	return out
}

// agentTaskAttachments 读取任务的附件（used.attachments）。
func agentTaskAttachments(used map[string]json.RawMessage) []agentAttachment {
	raw, ok := used["attachments"]
	if !ok {
		return nil
	}
	var items []agentAttachment
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	return items
}

// messageAttachments 读取会话消息内容中的附件块；没有时返回 nil（旧消息）。
func messageAttachments(content []byte) []agentAttachment {
	var parts []struct {
		Type  string            `json:"type"`
		Items []agentAttachment `json:"items"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return nil
	}
	var out []agentAttachment
	for _, p := range parts {
		if p.Type == "attachments" {
			out = append(out, p.Items...)
		}
	}
	return out
}

// agentImageTokens 估算一张图片的输入 token：min(宽 × 高 / 750, 1600)，尺寸未知按 1600（ADR-432）。
func agentImageTokens(img AgentImage) int64 {
	if img.Width <= 0 || img.Height <= 0 {
		return agentImageTokensMax
	}
	return min(int64(img.Width)*int64(img.Height)/750, agentImageTokensMax)
}

// agentGoalAttachmentBlocks 返回本轮用户消息在目标文字之后追加的块：附件段、图片说明与图片块（能看图时）。
func agentGoalAttachmentBlocks(items []agentAttachment, vision bool) []AgentContentBlock {
	if len(items) == 0 {
		return nil
	}
	out := []AgentContentBlock{{Type: AgentBlockText, Text: agentAttachmentsNote(items)}}
	if v := agentAttachmentsVisionNote(items, vision); v != "" {
		out = append(out, AgentContentBlock{Type: AgentBlockText, Text: v})
	}
	if vision {
		out = append(out, agentAttachmentImageBlocks(items)...)
	}
	return out
}

// agentUsedMap 解析任务的 used（失败时为空）。
func agentUsedMap(task *Task) map[string]json.RawMessage {
	used := map[string]json.RawMessage{}
	if task != nil && len(task.Used) > 0 {
		_ = json.Unmarshal(task.Used, &used)
	}
	return used
}

// agentGoalMessage 构造本轮用户消息：目标文字 + 附件段 + 图片说明 + 图片块（模型支持读图时，ADR-431、432）。
func (s *Service) agentGoalMessage(ctx context.Context, task *Task, opts AgentRuntimeOptions) AgentMessage {
	m := AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: task.Goal}}}
	items := agentTaskAttachments(agentUsedMap(task))
	if len(items) == 0 {
		return m
	}
	m.Content = append(m.Content, agentGoalAttachmentBlocks(items, agentModelSupportsImages(ctx, opts.Model, task))...)
	return m
}

// agentFirstText 返回消息的第一个文本块（员工原文；其后的附件段等不参与比较）。
func agentFirstText(m AgentMessage) string {
	for _, b := range m.Content {
		if b.Type == AgentBlockText {
			return b.Text
		}
	}
	return ""
}
