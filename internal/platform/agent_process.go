package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 处理过程与命令概括（第 21.3.4.6 节，ADR-367、368）：
//   - bash 工具增加可选参数 description：模型用一句中文概括命令在做什么，前端作为步骤标题（不再显示命令原文）；
//   - 工作日志里的回答去掉 Markdown 记号，只留文字；被重新生成 / 编辑重发替换掉的旧回答从工作日志里去掉。

// agentStepDescriptionMax：tool_started 里 description 的长度上限（字）。
const agentStepDescriptionMax = 120

// agentBashToolDescription 是 bash 工具的说明：要求模型每次填写 description。
const agentBashToolDescription = "在用户隔离沙箱执行 shell 命令（bash -lc）。当前目录是本对话的草稿区（$WORK，放中间文件），员工的工作区在 /mnt/workspace，交付文件写到 $OUTPUTS（/mnt/workspace/outputs）后用 present_files 提交，上传的文件在 $UPLOADS。命令可能有副作用并计入写操作预算；输出截断为 head/tail 摘要（超过 8KB 时完整输出保存在结果的 fullOutput/fullStderr 文件里，可用 read_file 分段读取或 search_files 搜索）；超时/非零退出码会如实返回。 每次调用都要填写 description：用一句中文概括这条命令在做什么（例如“统计 1 到 100 的质数”“把报告转换成 Word”），员工在对话里看到的是这句话，而不是命令原文。"

var (
	mdFence     = regexp.MustCompile("(?m)^\\s*(```|~~~).*$")
	mdTableSep  = regexp.MustCompile(`(?m)^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
	mdHeading   = regexp.MustCompile(`(?m)^\s{0,3}#{1,6}\s+`)
	mdQuote     = regexp.MustCompile(`(?m)^\s{0,3}>\s?`)
	mdBullet    = regexp.MustCompile(`(?m)^\s*([-*+]|\d+[.)])\s+`)
	mdRule      = regexp.MustCompile(`(?m)^\s*([-*_]\s*){3,}$`)
	mdImage     = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	mdLink      = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdEmphasis  = regexp.MustCompile(`(\*\*|__|~~)(.+?)(\*\*|__|~~)`)
	mdItalic    = regexp.MustCompile(`(^|[^\w*])\*([^*\n]+)\*`)
	mdCode      = regexp.MustCompile("`+([^`]*)`+")
	mdTablePipe = regexp.MustCompile(`\s*\|\s*`)
)

// agentMarkdownPlain 把 Markdown 回答压成纯文字（标题、表格、粗体、代码、链接等记号去掉，文字保留）。
func agentMarkdownPlain(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = mdFence.ReplaceAllString(s, "")
	s = mdTableSep.ReplaceAllString(s, "")
	s = mdRule.ReplaceAllString(s, "")
	s = mdHeading.ReplaceAllString(s, "")
	s = mdQuote.ReplaceAllString(s, "")
	s = mdBullet.ReplaceAllString(s, "")
	s = mdImage.ReplaceAllString(s, "$1")
	s = mdLink.ReplaceAllString(s, "$1")
	for i := 0; i < 3; i++ { // 嵌套的强调
		s = mdEmphasis.ReplaceAllString(s, "$2")
	}
	s = mdItalic.ReplaceAllString(s, "$1$2")
	s = mdCode.ReplaceAllString(s, "$1")
	// 表格行：去掉首尾竖线，中间竖线换成空格
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "|") || strings.HasSuffix(t, "|") || strings.Count(t, "|") >= 2 {
			t = strings.Trim(t, "|")
			lines[i] = strings.TrimSpace(mdTablePipe.ReplaceAllString(t, " "))
		}
	}
	return strings.Join(lines, "\n")
}

// agentDailyLogDrop 从一天的工作日志里去掉与 suffixes 匹配的行（"HH:MM" + suffix；每个 suffix 只去掉最早的一行）。
func agentDailyLogDrop(content string, suffixes []string) (string, bool) {
	lines := strings.Split(content, "\n")
	changed := false
	for _, suf := range suffixes {
		if strings.TrimSpace(suf) == "" {
			continue
		}
		for i, l := range lines {
			if len(l) == len(suf)+5 && strings.HasSuffix(l, suf) && agentHHMM(l[:5]) {
				lines = append(lines[:i], lines[i+1:]...)
				changed = true
				break
			}
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func agentHHMM(s string) bool {
	return len(s) == 5 && s[2] == ':' && s[0] >= '0' && s[0] <= '9' && s[1] >= '0' && s[1] <= '9' && s[3] >= '0' && s[3] <= '9' && s[4] >= '0' && s[4] <= '9'
}

//go:embed agent_process.sql
var agentProcessSQLText string

var agentProcessSQL = parseNamedSQL(agentProcessSQLText)

func processQ(name string) string { return namedQ(agentProcessSQL, "agent_process.sql", name) }

// agentDailyLogDropSupersededTx 在编辑重发 / 重新生成替换之前的轮次时（与 personalChatReplaceTx 同一事务），
// 把将被替换的回答从员工的工作日志里去掉（U7）：新回答完成时会另记一行。没有匹配时什么也不做。
func (s *Service) agentDailyLogDropSupersededTx(ctx context.Context, tx pgx.Tx, convID uuid.UUID, seq int) error {
	rows, err := tx.Query(ctx, processQ("superseded_answers"), convID, seq)
	if err != nil {
		return fmt.Errorf("读取将被替换的回答: %w", err)
	}
	type answer struct {
		userID  uuid.UUID
		goal    string
		content []byte
	}
	var answers []answer
	for rows.Next() {
		var a answer
		if err := rows.Scan(&a.userID, &a.goal, &a.content); err != nil {
			rows.Close()
			return err
		}
		answers = append(answers, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	byUser := map[uuid.UUID][]string{}
	for _, a := range answers {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(a.content, &parts) != nil {
			continue
		}
		var text strings.Builder
		for _, p := range parts {
			if p.Type == "text" {
				text.WriteString(p.Text)
			}
		}
		// 新旧两种写法都试：去 Markdown 之后的（ADR-367 之后）与原文的（之前写入的）
		byUser[a.userID] = append(byUser[a.userID],
			agentDailyLogLine("", a.goal, text.String()), agentDailyLogLineRaw("", a.goal, text.String()))
	}
	for userID, suffixes := range byUser {
		logs, err := tx.Query(ctx, processQ("recent_daily_logs"), userID)
		if err != nil {
			return fmt.Errorf("读取工作日志: %w", err)
		}
		type entry struct {
			id      uuid.UUID
			content string
		}
		var entries []entry
		for logs.Next() {
			var e entry
			if err := logs.Scan(&e.id, &e.content); err != nil {
				logs.Close()
				return err
			}
			entries = append(entries, e)
		}
		logs.Close()
		if err := logs.Err(); err != nil {
			return err
		}
		for _, e := range entries {
			next, changed := agentDailyLogDrop(e.content, suffixes)
			if !changed {
				continue
			}
			if strings.TrimSpace(next) == "" {
				_, err = tx.Exec(ctx, processQ("delete_daily_log"), e.id, userID)
			} else {
				_, err = tx.Exec(ctx, processQ("update_daily_log"), e.id, userID, next, agentMemoryTSText(next))
			}
			if err != nil {
				return fmt.Errorf("更新工作日志: %w", err)
			}
		}
	}
	return nil
}
