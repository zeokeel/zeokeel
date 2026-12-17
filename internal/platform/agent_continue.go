package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 继续被停止的任务（ADR-372，fix5 N8）。
//
// 员工停止任务后点"继续"，界面发的是一条新消息，会建一个新任务；多轮历史只收已完成回合的文字，
// 被停止任务做过什么模型看不到，于是从头重做（走查：又跑了 19 步、70 秒）。这里在新任务读取对话历史时，
// 如果同一对话里紧挨着的上一个任务是被停止的，就把它已完成的步骤和已产出的文件写成一条说明，
// 放在本次员工消息之前，并明确"以下步骤已完成，不要重做"。员工停止后改问别的事时，这条说明只是事实陈述，不影响新问题。

//go:embed agent_continue.sql
var agentContinueSQLText string

var agentContinueSQL = parseNamedSQL(agentContinueSQLText)

func continueQ(name string) string { return namedQ(agentContinueSQL, "agent_continue.sql", name) }

const (
	agentContinueMaxSteps = 20
	agentContinueMaxFiles = 20
	agentContinueStepMax  = 120
)

// agentStoppedProgress 是被停止任务的进度摘要。
type agentStoppedProgress struct {
	Steps []string
	Files []string
}

// agentStoppedTaskNote 返回同一对话里上一个被停止任务的进度说明；上一个任务不是被停止的、或还没有完成任何步骤时返回空。
func (s *Service) agentStoppedTaskNote(ctx context.Context, task *Task) (string, error) {
	if task == nil || task.ConversationID == uuid.Nil {
		return "", nil
	}
	var prevID uuid.UUID
	var state string
	var started, ended time.Time
	var events []struct {
		typ     string
		payload []byte
	}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, continueQ("continue_prev_task"), task.ConversationID, task.ID, task.CreatedAt).Scan(&prevID, &state, &started, &ended)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if TaskState(state) != TaskCancelled {
			return nil
		}
		rows, err := tx.Query(ctx, continueQ("continue_task_events"), prevID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ev struct {
				typ     string
				payload []byte
			}
			if err := rows.Scan(&ev.typ, &ev.payload); err != nil {
				return err
			}
			events = append(events, ev)
		}
		return rows.Err()
	})
	if err != nil {
		return "", fmt.Errorf("读取被停止任务的进度: %w", err)
	}
	if TaskState(state) != TaskCancelled {
		return "", nil
	}
	p := agentStoppedProgressOf(events)
	// 命令生成的文件没有写文件事件：补上停止前这段时间里工作区新增或修改的文件（不含隐藏目录）
	if dir, ok, derr := s.assistantWorkspaceDir(task.UserID); derr == nil && ok {
		files, _, lerr := listWorkspaceFiles(ctx, dir, agentContinueMaxFiles, func(f workspaceFile) bool {
			return !f.ModifiedAt.Before(started.Truncate(time.Second)) && !f.ModifiedAt.After(task.CreatedAt)
		})
		if lerr == nil {
			for _, f := range files {
				p.addFile(f.Path)
			}
		}
	}
	return p.note(), nil
}

func (p *agentStoppedProgress) addFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" || len(p.Files) >= agentContinueMaxFiles {
		return
	}
	for _, f := range p.Files {
		if f == path {
			return
		}
	}
	p.Files = append(p.Files, path)
}

// agentStoppedProgressOf 从任务事件里取出已经成功完成的步骤（按完成顺序）与产出的文件。
// 开始了但没有结果、失败、被跳过或还在等待的步骤不算完成。
func agentStoppedProgressOf(events []struct {
	typ     string
	payload []byte
}) agentStoppedProgress {
	var p agentStoppedProgress
	started := map[string]map[string]any{}
	for _, ev := range events {
		var m map[string]any
		if json.Unmarshal(ev.payload, &m) != nil {
			continue
		}
		switch ev.typ {
		case TaskEventToolStarted:
			if id, _ := m["callId"].(string); id != "" {
				started[id] = m
			}
		case TaskEventToolResult:
			if ok, _ := m["ok"].(bool); !ok {
				continue
			}
			if skipped, _ := m["skipped"].(bool); skipped {
				continue
			}
			if st, _ := m["status"].(string); st != "" {
				continue // pending / waiting_user：还没有执行
			}
			id, _ := m["callId"].(string)
			if label := agentContinueStepLabel(started[id], m); label != "" && len(p.Steps) < agentContinueMaxSteps {
				p.Steps = append(p.Steps, label)
			}
			if f, ok := m["file"].(map[string]any); ok {
				if op, _ := f["op"].(string); op == "write" || op == "edit" {
					path, _ := f["path"].(string)
					p.addFile(path)
				}
			}
		case TaskEventFilesPresented:
			if files, ok := m["files"].([]any); ok {
				for _, x := range files {
					if f, ok := x.(map[string]any); ok {
						path, _ := f["path"].(string)
						p.addFile(path)
					}
				}
			}
		}
	}
	return p
}

// agentContinueStepLabel 是一步的说明：命令的中文概括 / 步骤标题，没有时用命令首行。
func agentContinueStepLabel(start, result map[string]any) string {
	pick := func(m map[string]any, k string) string {
		if m == nil {
			return ""
		}
		v, _ := m[k].(string)
		return strings.Join(strings.Fields(v), " ")
	}
	label := pick(start, "description")
	if label == "" {
		if cmd := pick(start, "command"); cmd != "" {
			label = "执行命令：" + cmd
		}
	}
	if label == "" {
		label = pick(start, "title")
	}
	if label == "" {
		label = pick(result, "capabilityId")
	}
	if f, ok := result["file"].(map[string]any); ok {
		if path, _ := f["path"].(string); path != "" && !strings.Contains(label, path) {
			label += "（" + path + "）"
		}
	}
	return truncateAgentRunes(label, agentContinueStepMax)
}

// note 生成给模型的说明；没有完成任何步骤、也没有产出文件时为空。
func (p agentStoppedProgress) note() string {
	if len(p.Steps) == 0 && len(p.Files) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【上一次任务被员工停止前的进度】")
	if len(p.Steps) > 0 {
		b.WriteString("以下步骤已完成，不要重做（结果仍然有效；员工要求继续时，从还没做完的地方接着做）：\n")
		for i, st := range p.Steps {
			fmt.Fprintf(&b, "%d. %s\n", i+1, st)
		}
	} else {
		b.WriteString("还没有完成任何步骤。\n")
	}
	if len(p.Files) > 0 {
		b.WriteString("已产出的文件（在员工工作区，可直接使用，不要重新生成）：\n")
		for _, f := range p.Files {
			b.WriteString("- " + f + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// agentInsertStoppedNote 把说明作为一条助理消息放在本次员工消息之前（历史末尾是本次消息时），否则追加在末尾。
func agentInsertStoppedNote(hist []AgentMessage, note, goal string) []AgentMessage {
	msg := AgentMessage{Role: AgentRoleAssistant, Content: []AgentContentBlock{{Type: AgentBlockText, Text: note}}}
	if n := len(hist); n > 0 && hist[n-1].Role == AgentRoleUser && strings.TrimSpace(agentFirstText(hist[n-1])) == strings.TrimSpace(goal) {
		out := append(append([]AgentMessage{}, hist[:n-1]...), msg)
		return append(out, hist[n-1])
	}
	return append(hist, msg)
}
