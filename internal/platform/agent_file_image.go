package platform

import (
	"bytes"
	"context"
	"image"
	"io"
	"strings"

	"github.com/gabriel-vasile/mimetype"
)

// read_file 读图片时交给多模态模型（第 21.8.7 节，ADR-311）。
//
// 图片字节不进回合记录与检查点：工具结果块只带 ImageRef（工作区相对路径）；每次调用模型前，运行时只为最后一条消息
// （即上一回合的工具结果）按 ImageRef 重新读取图片放进 Images，之后的回合不再重复发送。模型适配器把 Images 转为提供方的图片块。

// AgentImage 是交给模型的一张图片。
type AgentImage struct {
	MediaType string
	Data      []byte
	// Width / Height 是图片尺寸（WebP 等读不到时为 0），用于预估图片 token（ADR-432）。
	Width, Height int
}

// AgentImageModel 是 AgentModel 的可选扩展：本次用途选用的模型能否接收图片（cmd：以模型的 "支持读图" 开关为准，ADR-430）。
type AgentImageModel interface {
	SupportsImages(ctx context.Context, purpose string) bool
}

// agentModelSupportsImages 报告当前注入的模型（按任务用途选用）能否看图。
func agentModelSupportsImages(ctx context.Context, m AgentModel, task *Task) bool {
	im, ok := m.(AgentImageModel)
	return ok && im.SupportsImages(ctx, agentModelPurpose(task))
}

// agentAttachImages 加载本次请求要交给模型的图片（不修改入参切片中的块）：
//   - 最后一条消息中带 ImageRef 的工具结果（read_file 读图，只在紧随其后的那次调用发送，ADR-311）；
//   - 任意消息中的图片块（员工附件，ADR-432；只有当前任务的用户消息带图片块），同一任务内每次调用都发送，最多 5 张。
func (s *Service) agentAttachImages(ctx context.Context, task *Task, msgs []AgentMessage, enabled bool) []AgentMessage {
	if !enabled || len(msgs) == 0 || task == nil {
		return msgs
	}
	want := func(i int, b AgentContentBlock) bool {
		if b.ImageRef == "" {
			return false
		}
		return b.Type == AgentBlockImage || (i == len(msgs)-1 && b.Type == AgentBlockToolResult)
	}
	need := false
	for i, m := range msgs {
		for _, b := range m.Content {
			need = need || want(i, b)
		}
	}
	if !need {
		return msgs
	}
	dir, ok, err := s.assistantWorkspaceFor(ctx, task.UserID, false)
	if err != nil || !ok {
		return msgs
	}
	out := make([]AgentMessage, len(msgs))
	userImages := 0
	for i, m := range msgs {
		out[i] = m
		changed := false
		var content []AgentContentBlock
		for j, b := range m.Content {
			if !want(i, b) {
				continue
			}
			if b.Type == AgentBlockImage {
				if userImages >= agentUserImagesMax {
					continue
				}
				userImages++
			}
			img := agentLoadImage(dir, b.ImageRef)
			if img == nil {
				continue
			}
			if !changed {
				content = make([]AgentContentBlock, len(m.Content))
				copy(content, m.Content)
				changed = true
			}
			content[j].Images = []AgentImage{*img}
		}
		if changed {
			out[i] = AgentMessage{Role: m.Role, Content: content}
		}
	}
	return out
}

func agentLoadImage(dir, rel string) *AgentImage {
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, fi, err := agentOpenRegular(root, rel)
	if err != nil {
		return nil
	}
	defer f.Close()
	if fi.Size() > agentReadImageMaxBytes {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, agentReadImageMaxBytes+1))
	if err != nil || int64(len(data)) > agentReadImageMaxBytes {
		return nil
	}
	mt := mimetype.Detect(data).String()
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		img := &AgentImage{MediaType: mt, Data: data}
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			if max(cfg.Width, cfg.Height) > agentImageMaxSide {
				return nil // 提供方拒绝超大尺寸的图片（ADR-432）
			}
			img.Width, img.Height = cfg.Width, cfg.Height
		}
		return img
	}
	return nil
}
