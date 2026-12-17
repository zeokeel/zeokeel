package platform

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// 大工具输出落盘（第 21.8.7 节，ADR-313；ADR-360 修订）：web_fetch 的网页超过本次返回长度时，把完整正文写入员工工作区
// 任务归档区 .zeokeel/runs/<任务 ID>/web-<调用 ID>.txt（与沙箱命令完整输出同一目录，ADR-297），结果附路径，
// 助理可用 read_file 分段读取或 search_files 搜索。单个文件上限 2 MB（超出部分截断并注明）。

const agentSpillHint = "完整内容已保存到工作区，可用 read_file 分段读取（offset / limit）或 search_files 搜索，不必反复抓取"

// agentSpillName 把模型给的调用 ID 规整为文件名片段。
func agentSpillName(callID string) string {
	var b strings.Builder
	for _, r := range callID {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return uuid.NewString()[:8]
	}
	return b.String()
}

// agentSpillText 把文本写入任务归档区 .zeokeel/runs/<任务 ID>/<name>；返回沙箱内绝对路径与字节数。失败返回空路径（不影响工具结果）。
func (s *Service) agentSpillText(ctx context.Context, task *Task, name, text string) (string, int64) {
	if task == nil || task.UserID == uuid.Nil || text == "" {
		return "", 0
	}
	ws, ok, err := s.assistantWorkspaceFor(ctx, task.UserID, true)
	if err != nil || !ok {
		return "", 0
	}
	data := []byte(text)
	if len(data) > agentWriteMaxBytes-200 {
		data = append(trimPartialUTF8(data[:agentWriteMaxBytes-200]), []byte("\n…（内容超过上限，后面的部分已截断）\n")...)
	}
	rel := agentRunsRel(task.ID) + "/" + name
	if err := ensureWorkspaceSubdirs(ws, agentRunsRel(task.ID)); err != nil {
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "创建任务归档目录失败", "task", task.ID, "err", err)
		}
		return "", 0
	}
	out, err := agentWriteFile(ctx, ws, agentWriteFileIn{Path: rel, Content: string(data)}, nil)
	if err != nil {
		// 同名文件已存在（同一调用 ID 重放）：覆盖写
		if root, rerr := agentOpenWorkspace(ws); rerr == nil {
			fi, serr := agentLstatChain(root, rel)
			_ = root.Close()
			if serr == nil && fi.Mode().IsRegular() {
				out, err = agentWriteFile(ctx, ws, agentWriteFileIn{Path: rel, Content: string(data)}, newAgentFileStamp(rel, fi))
			}
		}
	}
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "保存完整输出到工作区失败", "task", task.ID, "err", err)
		}
		return "", 0
	}
	return out.Path, out.Bytes
}
