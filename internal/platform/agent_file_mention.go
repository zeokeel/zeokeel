package platform

import (
	"context"
	"fmt"
	"strings"
)

// 员工消息里提到的工作区文件概况（第 21.8.7 节，ADR-314）：随消息上传的附件（ADR-431）与消息中出现的 uploads/… 等路径，
// 系统提示【员工提到的文件】段列出类型、大小与行数 / 页数 / 工作表数，助理据此一次决定读取范围。

const agentMentionMaxFiles = 5

// agentFileSummaryCacheMax 是文件概况缓存的项数上限。
const agentFileSummaryCacheMax = 1024

// agentFileSummaryCache 缓存文件概况（键含修改时间与大小，文件变了自然失效）；只缓存读取成功的结果。
// bounded: LRU，最多 agentFileSummaryCacheMax 项。
var agentFileSummaryCache = newLRUCache[string, string](agentFileSummaryCacheMax)

func (s *Service) agentMentionedFilesPrompt(ctx context.Context, task *Task) string {
	if task == nil {
		return ""
	}
	// 随消息上传的附件（ADR-431）优先列出
	attached := map[string]bool{}
	for _, a := range agentTaskAttachments(agentUsedMap(task)) {
		attached[a.Path] = true
	}
	if len(attached) == 0 && !strings.ContainsAny(task.Goal, "./") {
		return ""
	}
	dir, ok, err := s.assistantWorkspaceDir(task.UserID)
	if err != nil || !ok {
		return ""
	}
	files, _, err := listWorkspaceFiles(ctx, dir, 0, nil)
	if err != nil || len(files) == 0 {
		return ""
	}
	goal := task.Goal
	var picked []workspaceFile
	seen := map[string]bool{}
	pick := func(match func(workspaceFile) bool) {
		for _, f := range files {
			if len(picked) >= agentMentionMaxFiles {
				return
			}
			if !seen[f.Path] && match(f) {
				seen[f.Path] = true
				picked = append(picked, f)
			}
		}
	}
	pick(func(f workspaceFile) bool { return attached[f.Path] })
	// 再按完整路径匹配（较长的路径优先，避免 a.yaml 抢先匹配 a.yaml.bak 的前缀），再按足够独特的文件名匹配
	pick(func(f workspaceFile) bool { return strings.Contains(goal, f.Path) })
	pick(func(f workspaceFile) bool {
		return len([]rune(f.Name)) >= 5 && strings.Contains(f.Name, ".") && strings.Contains(goal, f.Name)
	})
	if len(picked) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range picked {
		b.WriteString("- ")
		b.WriteString(f.Path)
		b.WriteString("（")
		b.WriteString(s.agentFileSummary(ctx, dir, f))
		b.WriteString("）\n")
	}
	return b.String()
}

// agentFileSummary 返回 "YAML，53.1 KB，1480 行" 形式的概况。
func (s *Service) agentFileSummary(ctx context.Context, dir string, f workspaceFile) string {
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d", dir, f.Path, f.ModifiedAt.UnixNano(), f.Bytes)
	if v, ok := agentFileSummaryCache.Get(key); ok {
		return v
	}
	parts := []string{agentFileTypeName(f.Name), agentFormatSize(f.Bytes)}
	out, err := agentReadFile(ctx, dir, agentReadFileIn{Path: f.Path, Limit: 1, MaxChars: agentReadMinMaxChars})
	if err == nil {
		switch out.Kind {
		case "text", "json":
			if out.Encoding != "" && out.Encoding != "utf-8" {
				parts = append(parts, "编码 "+strings.ToUpper(out.Encoding))
			}
			parts = append(parts, fmt.Sprintf("%d 行", out.TotalLines))
		case "table":
			parts = append(parts, fmt.Sprintf("%d 列，%d 行数据", len(out.Columns), out.TotalRows))
		case "workbook":
			names := make([]string, 0, len(out.Sheets))
			for _, sh := range out.Sheets {
				names = append(names, fmt.Sprintf("%s（%d 行）", sh.Name, sh.Rows))
			}
			parts = append(parts, fmt.Sprintf("%d 个工作表：%s", len(out.Sheets), strings.Join(names, "、")))
		case "document":
			parts = append(parts, fmt.Sprintf("约 %d 段文字", out.TotalLines))
		case "slides":
			parts = append(parts, fmt.Sprintf("%d 页", out.Slides))
		case "pdf":
			parts = append(parts, fmt.Sprintf("%d 页", out.TotalPages))
		case "image":
			if out.Width > 0 {
				parts = append(parts, fmt.Sprintf("%d×%d", out.Width, out.Height))
			}
		case "binary":
			parts = append(parts, "二进制，不能直接读取")
		}
	}
	v := strings.Join(parts, "，")
	if err == nil {
		agentFileSummaryCache.Put(key, v) // 读取失败（文件正在写入、暂时不可读等）不缓存，下次重新读取
	}
	return v
}
