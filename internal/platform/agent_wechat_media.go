package platform

import (
	"context"
	_ "embed"
	"fmt"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// 微信收到的图片、文件、视频写入工作区 uploads/（第 21.12.5 节，ADR-477）：
//   - 在建任务的事务之前下载（CDN）、解密并保存（与 platform.assistant.file.upload 同一套暂存 + 改名，同名时改名不覆盖）；
//     先查消息是否已处理过，重复消息不下载；事务发现重复或失败时删掉本次保存的文件；
//   - 保存成功的文件作为本条消息的附件（与 personal.chat 的 attachments 同一存法，ADR-431），只有附件时任务目标为
//     "请查看附件：…"；
//   - 单个媒体 ≤ 20 MB、一条消息最多 10 个；下载失败、无法下载（语音没有转写等）或助理电脑未开启时回复说明与平台链接。

const (
	wechatMediaMaxBytes = 20 << 20
	wechatMediaUploadTo = workspaceDefaultUploadDir
)

//go:embed agent_wechat_media.sql
var wechatMediaSQLText string

var wechatMediaSQL = parseNamedSQL(wechatMediaSQLText)

func wechatMediaQ(name string) string { return namedQ(wechatMediaSQL, "agent_wechat_media.sql", name) }

// WechatMediaAPI 是微信媒体下载（*ilink.Client 满足；Deps.Wechat 未实现时媒体按无法下载处理）。
type WechatMediaAPI interface {
	DownloadMedia(ctx context.Context, cdnBase string, ref ilink.MediaRef, maxBytes int64) ([]byte, error)
}

// wechatMedia 是一条消息中媒体的处理结果。
type wechatMedia struct {
	dir         string
	saved       []string // 已保存的工作区相对路径
	attachments []agentAttachment
	failed      int  // 下载 / 保存失败或无法下载的项数
	unavailable bool // 助理电脑未开启
}

// failureNote 返回需要告诉员工的说明（没有问题时为空）。
func (m *wechatMedia) failureNote() string {
	switch {
	case m == nil:
		return ""
	case m.unavailable:
		return "助理电脑还没有开启，图片和文件暂时收不到。可以先发文字，或在平台对话里上传"
	case m.failed > 0 && len(m.attachments) > 0:
		return fmt.Sprintf("有 %d 项图片、文件或语音没有收到，其余的已交给助理。没收到的可以重新发送，或在平台对话里上传", m.failed)
	case m.failed > 0:
		return "这条消息里的图片、文件或语音没有收到。可以重新发送、改发文字，或在平台对话里上传"
	}
	return ""
}

// discard 删除本次保存的文件。
func (m *wechatMedia) discard(ctx context.Context) {
	if m == nil {
		return
	}
	for _, rel := range m.saved {
		_ = removeWorkspacePath(context.WithoutCancel(ctx), m.dir, rel)
	}
	m.saved, m.attachments = nil, nil
}

// wechatAnswerText 是带附件的追问回答：原文后附上已保存的文件。
func wechatAnswerText(text string, items []agentAttachment) string {
	if len(items) == 0 {
		return text
	}
	paths := make([]string, 0, len(items))
	for _, a := range items {
		paths = append(paths, a.Path)
	}
	note := "（随消息发来的文件已保存在工作区：" + strings.Join(paths, "、") + "）"
	if strings.TrimSpace(text) == "" {
		return note
	}
	return text + "\n" + note
}

// wechatSaveMedia 下载并保存消息中的媒体；没有媒体时返回 nil。
func (s *Service) wechatSaveMedia(ctx context.Context, b *wechatBinding, key string, m ilink.Message) *wechatMedia {
	if !m.HasMedia() {
		return nil
	}
	out := &wechatMedia{failed: m.UnsupportedMedia()}
	refs := m.MediaRefs()
	if len(refs) == 0 {
		return out
	}
	if len(refs) > agentAttachmentsMax {
		out.failed += len(refs) - agentAttachmentsMax
		refs = refs[:agentAttachmentsMax]
	}
	var seen bool
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, wechatMediaQ("wechat_inbound_seen"), b.ID, key).Scan(&seen)
	}); err != nil || seen {
		return nil // 重复消息（或读不到时交给事务去重）：不下载
	}
	api, ok := s.d.Wechat.(WechatMediaAPI)
	if !ok {
		out.failed += len(refs)
		return out
	}
	dir, avail, err := s.assistantWorkspaceFor(ctx, b.UserID, true)
	if err != nil || !avail {
		out.unavailable = true
		return out
	}
	out.dir = dir
	now := s.d.Now().In(s.routineLocation(""))
	var items []agentAttachment
	for _, ref := range refs {
		data, err := api.DownloadMedia(ctx, "", ref, wechatMediaMaxBytes)
		if err != nil {
			s.wechatMediaWarn(ctx, b, "下载微信媒体失败", err)
			out.failed++
			continue
		}
		f, err := writeWorkspaceUpload(ctx, dir, wechatMediaUploadTo, wechatMediaName(ref, data, now.Format("20060102-150405")), data)
		if err != nil {
			s.wechatMediaWarn(ctx, b, "保存微信媒体失败", err)
			out.failed++
			continue
		}
		out.saved = append(out.saved, f.Path)
		items = append(items, agentAttachment{Path: f.Path, Name: path.Base(f.Path)})
	}
	if len(items) > 0 {
		res, err := s.resolveAgentAttachments(ctx, b.UserID, items)
		if err != nil {
			s.wechatMediaWarn(ctx, b, "读取微信媒体信息失败", err)
			out.failed += len(items)
			out.discard(ctx)
			return out
		}
		out.attachments = res
	}
	return out
}

func (s *Service) wechatMediaWarn(ctx context.Context, b *wechatBinding, msg string, err error) {
	if s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, msg, "binding", b.ID, "err", err)
	}
}

// wechatMediaName 生成保存用的文件名：文件用原名（不合法时改用默认名），图片 / 视频为 "微信图片-<时间>.<扩展名>"。
func wechatMediaName(ref ilink.MediaRef, data []byte, stamp string) string {
	if ref.Kind == ilink.ItemFile && ref.FileName != "" && validateUploadName(ref.FileName) == nil {
		return ref.FileName
	}
	head := data[:min(len(data), agentAttachmentHeadBytes)]
	mt, _ := agentAttachmentType(head)
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
		"video/mp4": ".mp4", "video/quicktime": ".mov", "application/pdf": ".pdf"}[mt]
	switch ref.Kind {
	case ilink.ItemImage:
		if ext == "" {
			ext = ".jpg"
		}
		return "微信图片-" + stamp + ext
	case ilink.ItemVideo:
		if ext == "" {
			ext = ".mp4"
		}
		return "微信视频-" + stamp + ext
	}
	if e := path.Ext(ref.FileName); ext == "" && e != "" && validateUploadName("a"+e) == nil {
		ext = e
	}
	if ext == "" {
		ext = ".bin"
	}
	return "微信文件-" + stamp + ext
}

// items 返回已保存的附件（没有媒体时为 nil）。
func (m *wechatMedia) items() []agentAttachment {
	if m == nil {
		return nil
	}
	return m.attachments
}
