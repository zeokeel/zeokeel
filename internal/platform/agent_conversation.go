package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 个人助理会话 platform.assistant.conversation.list / get / rename（workbench 契约；仅界面、仅本人）。
// 刷新页面后由会话列表与详情恢复对话：消息取 assistant_message（user 由 personal.chat 写入，assistant 在任务 done 后写入），
// 任务取该会话的 agent_task。非本人、不存在或非 personal 会话一律 not_found「会话不存在」（不泄露存在性）。

const (
	conversationListDefault  = 30
	conversationListMax      = 100
	conversationMessageLimit = 200
	conversationTaskLimit    = 200
	conversationTitleMax     = 80
)

//go:embed agent_conversation.sql
var assistantConversationSQLText string

var assistantConversationSQL = parseNamedSQL(assistantConversationSQLText)

func conversationQ(name string) string {
	return namedQ(assistantConversationSQL, "agent_conversation.sql", name)
}

type conversationTaskRef struct {
	ID    uuid.UUID `json:"id"`
	State TaskState `json:"state"`
	Goal  string    `json:"goal"`
	// UpdatedAt 是任务最近一次状态变化的时间（fix8 X3：停止后等待自动标题时，前端按它短轮询会话列表）。
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

type conversationListItem struct {
	ID        uuid.UUID            `json:"id"`
	Title     string               `json:"title"`
	CreatedAt time.Time            `json:"createdAt"`
	UpdatedAt time.Time            `json:"updatedAt"`
	LastTask  *conversationTaskRef `json:"lastTask,omitempty"`
	// TitleSource：message（等待自动生成）/ auto / user（ADR-333）
	TitleSource string `json:"titleSource"`
}

type conversationMessage struct {
	Seq       int        `json:"seq"`
	Role      string     `json:"role"`
	Text      string     `json:"text"`
	TaskID    *uuid.UUID `json:"taskId,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	// Attachments 是用户消息随附的附件（ADR-431）；旧消息没有。
	Attachments []agentAttachment `json:"attachments,omitempty"`
}

type conversationTask struct {
	ID         uuid.UUID       `json:"id"`
	Goal       string          `json:"goal"`
	State      TaskState       `json:"state"`
	Origin     TaskOrigin      `json:"origin"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	Error      json.RawMessage `json:"error,omitempty"`
	WaitingFor json.RawMessage `json:"waitingFor,omitempty"`
}

type conversationDetail struct {
	ID        uuid.UUID             `json:"id"`
	Title     string                `json:"title"`
	CreatedAt time.Time             `json:"createdAt"`
	UpdatedAt time.Time             `json:"updatedAt"`
	Messages  []conversationMessage `json:"messages"`
	Tasks     []conversationTask    `json:"tasks"`
	// CommandRule 是会话级命令规则（「本次对话内都允许」，ADR-242）；无规则时省略。
	CommandRule *conversationCommandRule `json:"commandRule,omitempty"`
}

// messageText 拼接消息 content 中 type=text 的块（多块以换行连接）。
func messageText(content []byte) string {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	texts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.Type == "text" && p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func nonNullJSON(b []byte) json.RawMessage {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	return json.RawMessage(b)
}

func (s *Service) assistantConversationSpecs() []contract.CapabilitySpec {
	convID := prop("conversationId", uuidType)
	taskRef := `{"type":"object","properties":{"id":` + uuidType + `,"state":` + agentTaskStateEnum + `,"goal":{"type":"string"},"updatedAt":` + dateTime + `},"required":["id","state","goal"]}`
	itemProps := `"id":` + uuidType + `,"title":{"type":"string"},"createdAt":` + dateTime + `,"updatedAt":` + dateTime
	itemOut := outSchema(itemProps+`,"lastTask":`+taskRef+`,"titleSource":{"type":"string","enum":["message","auto","user"]}`, "id", "title", "createdAt", "updatedAt")
	msgOut := outSchema(`"seq":{"type":"integer"},"role":{"type":"string","enum":["user","assistant"]},"text":{"type":"string"},"taskId":`+uuidType+`,"createdAt":`+dateTime+
		`,"attachments":{"type":"array","description":"用户消息随附的附件（ADR-431）；旧消息没有","items":{"type":"object","properties":{"path":{"type":"string"},"name":{"type":"string"},"size":{"type":"integer"},"mediaType":{"type":"string"},"kind":{"type":"string","enum":["image","file"]},"width":{"type":"integer"},"height":{"type":"integer"}},"required":["path","name","kind"]}}`,
		"seq", "role", "text", "createdAt")
	taskOut := outSchema(`"id":`+uuidType+`,"goal":{"type":"string"},"state":`+agentTaskStateEnum+`,"origin":`+agentTaskOriginEnum+
		`,"createdAt":`+dateTime+`,"updatedAt":`+dateTime+`,"error":{"type":"object"},"waitingFor":{"type":"object"}`,
		"id", "goal", "state", "origin", "createdAt", "updatedAt")
	exConv := agentTaskExampleConversation

	list := querySpec("platform.assistant.conversation.list", "我的助理会话",
		"列出本人的个人助理会话，最近更新的在前；每个会话附带最新一个任务（lastTask）的状态与目标。q 按标题搜索（包含即命中，不区分大小写）。",
		prop("limit", `{"type":"integer","minimum":1,"maximum":100,"default":30}`)+","+prop("q", `{"type":"string","maxLength":80}`),
		outSchema(`"items":{"type":"array","items":`+itemOut+`}`, "items"), s.assistantConversationList,
		ex("我的会话", `{}`, `{"items":[{"id":"`+exConv+`","title":"示例会话","createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:05:00Z",`+
			`"lastTask":{"id":"`+agentTaskExampleDone+`","state":"done","goal":"整理上季度合同并发给法务"}}]}`))
	uiOnly(&list)

	get := querySpec("platform.assistant.conversation.get", "助理会话详情",
		"读取本人的一个个人助理会话：最近 200 条消息（seq 升序，text 为文本内容，taskId 为对应任务）与该会话的任务（创建时间升序）；"+
			"员工在本会话选择过「本次对话内都允许」执行命令时返回 commandRule。"+
			"会话不存在或不属于本人时返回 not_found。",
		convID,
		outSchema(itemProps+`,"messages":{"type":"array","items":`+msgOut+`},"tasks":{"type":"array","items":`+taskOut+`}`+
			`,"commandRule":{"type":"object","properties":{"allowCommands":{"type":"boolean"},"grantedAt":`+dateTime+`,"grantedBy":`+uuidType+`},"required":["allowCommands"]}`,
			"id", "title", "createdAt", "updatedAt", "messages", "tasks"),
		s.assistantConversationGet,
		ex("打开会话", `{"conversationId":"`+exConv+`"}`,
			`{"id":"`+exConv+`","title":"示例会话","createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:05:00Z",`+
				`"messages":[{"seq":1,"role":"user","text":"整理上季度合同并发给法务","taskId":"`+agentTaskExampleDone+`","createdAt":"2026-12-14T09:00:00Z"},`+
				`{"seq":2,"role":"assistant","text":"已整理 12 份合同并发给法务","taskId":"`+agentTaskExampleDone+`","createdAt":"2026-12-14T09:05:00Z"}],`+
				`"tasks":[{"id":"`+agentTaskExampleDone+`","goal":"整理上季度合同并发给法务","state":"done","origin":"user_directive","createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:05:00Z"}]}`))
	get.Input = json.RawMessage(objSchema(convID, "conversationId"))
	uiOnly(&get)

	rename := mutationSpec("platform.assistant.conversation.rename", "重命名助理会话",
		"修改本人个人助理会话的标题（1–80 个字符）。",
		contract.RiskLow, false,
		convID+","+prop("title", `{"type":"string","minLength":1,"maxLength":80}`),
		outSchema(`"id":`+uuidType+`,"title":{"type":"string"}`, "id", "title"),
		[]string{"conversationId", "title"}, s.assistantConversationRename,
		ex("重命名", `{"conversationId":"`+exConv+`","title":"上季度合同整理"}`, `{"id":"`+exConv+`","title":"上季度合同整理"}`))
	uiOnly(&rename)
	rename.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, get, rename}
}

func (s *Service) assistantConversationList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Limit int    `json:"limit"`
		Q     string `json:"q"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = conversationListDefault
	}
	limit = min(limit, conversationListMax)
	items := []conversationListItem{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, conversationQ("assistant_conversation_list"), c.Principal.UserID, limit, store.EscapeLike(strings.TrimSpace(in.Q)))
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (conversationListItem, error) {
			var it conversationListItem
			var taskID *uuid.UUID
			var state, goal *string
			var taskUpdated *time.Time
			if err := r.Scan(&it.ID, &it.Title, &it.CreatedAt, &it.UpdatedAt, &taskID, &state, &goal, &it.TitleSource, &taskUpdated); err != nil {
				return it, err
			}
			if taskID != nil && state != nil && goal != nil {
				it.LastTask = &conversationTaskRef{ID: *taskID, State: TaskState(*state), Goal: *goal, UpdatedAt: taskUpdated}
			}
			return it, nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取助理会话: %w", err)
	}
	if items == nil {
		items = []conversationListItem{}
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) assistantConversationGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID uuid.UUID `json:"conversationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	out := conversationDetail{ID: in.ConversationID, Messages: []conversationMessage{}, Tasks: []conversationTask{}}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var owner uuid.UUID
		var kind string
		var rule []byte
		err := tx.QueryRow(ctx, conversationQ("assistant_conversation_get"), in.ConversationID).
			Scan(&owner, &kind, &out.Title, &out.CreatedAt, &out.UpdatedAt, &rule)
		out.CommandRule = parseCommandRule(rule)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (owner != c.Principal.UserID || kind != "personal")) {
			return notFound("会话")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, conversationQ("assistant_conversation_messages"), in.ConversationID, conversationMessageLimit)
		if err != nil {
			return err
		}
		msgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (conversationMessage, error) {
			var m conversationMessage
			var content []byte
			var taskID *string
			if err := r.Scan(&m.Seq, &m.Role, &content, &taskID, &m.CreatedAt); err != nil {
				return m, err
			}
			m.Text = messageText(content)
			if m.Role == "user" {
				m.Attachments = messageAttachments(content)
			}
			if taskID != nil {
				if id, err := uuid.Parse(*taskID); err == nil {
					m.TaskID = &id
				}
			}
			return m, nil
		})
		if err != nil {
			return err
		}
		out.Messages = append(out.Messages, msgs...)
		rows, err = tx.Query(ctx, conversationQ("assistant_conversation_tasks"), in.ConversationID, conversationTaskLimit)
		if err != nil {
			return err
		}
		tasks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (conversationTask, error) {
			var t conversationTask
			var state, origin string
			var errRaw, waiting []byte
			if err := r.Scan(&t.ID, &t.Goal, &state, &origin, &t.CreatedAt, &t.UpdatedAt, &errRaw, &waiting); err != nil {
				return t, err
			}
			t.State, t.Origin = TaskState(state), TaskOrigin(origin)
			t.Error, t.WaitingFor = nonNullJSON(errRaw), nonNullJSON(waiting)
			return t, nil
		})
		if err != nil {
			return err
		}
		out.Tasks = append(out.Tasks, tasks...)
		return nil
	})
	if err != nil {
		if ce := contract.AsError(err); ce != nil {
			return nil, ce
		}
		return nil, fmt.Errorf("读取助理会话: %w", err)
	}
	return result(out), nil
}

func (s *Service) assistantConversationRename(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID uuid.UUID `json:"conversationId"`
		Title          string    `json:"title"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, validation("title", reasonRequired, "标题不能为空")
	}
	if utf8.RuneCountInString(title) > conversationTitleMax {
		return nil, validation("title", reasonInvalid, fmt.Sprintf("标题不得超过 %d 个字符", conversationTitleMax))
	}
	out := map[string]any{"id": in.ConversationID, "title": title}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var owner uuid.UUID
		var kind string
		err := tx.QueryRow(ctx, conversationQ("assistant_conversation_lock"), in.ConversationID).Scan(&owner, &kind)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (owner != c.Principal.UserID || kind != "personal")) {
			return nil, notFound("会话")
		}
		if err != nil {
			return nil, fmt.Errorf("读取会话: %w", err)
		}
		if _, err := tx.Exec(ctx, conversationQ("assistant_conversation_rename"), in.ConversationID, title); err != nil {
			return nil, fmt.Errorf("重命名会话: %w", err)
		}
		return &outcome{Value: out}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}
