package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 待我处理（ADR-246，第 20.6.7 节第 5 条）：
//   - platform.confirmation.list：本人待决定的人工确认（仅界面），标题业务化；
//   - platform.me.pending：助理在等你 / 待你确认 / 待办与审批 / 浏览器确认的数量与前 5 条，AI 工作台、原工作台、移动端共用。

//go:embed me_pending.sql
var mePendingSQLText string

var mePendingSQL = parseNamedSQL(mePendingSQLText)

func mePendingQ(name string) string { return namedQ(mePendingSQL, "me_pending.sql", name) }

const (
	mePendingItems     = 5
	mePendingBlockedIn = 7 * 24 * time.Hour // 被暂停的对话只在 7 天内算 "在等你"
)

type pendingConfirmationOut struct {
	ID             uuid.UUID  `json:"id"`
	Title          string     `json:"title"`
	App            string     `json:"app,omitempty"`
	AppName        string     `json:"appName,omitempty"`
	ClientName     string     `json:"clientName"`
	Source         string     `json:"source"` // agent | client
	Risk           string     `json:"risk"`
	Preview        string     `json:"preview,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	ExpiresAt      time.Time  `json:"expiresAt"`
	TaskID         *uuid.UUID `json:"taskId,omitempty"`
	ConversationID *uuid.UUID `json:"conversationId,omitempty"`
}

type pendingAssistantOut struct {
	ConversationID    uuid.UUID  `json:"conversationId"`
	TaskID            uuid.UUID  `json:"taskId"`
	ConversationTitle string     `json:"conversationTitle"`
	Kind              string     `json:"kind"` // question | command | confirm | blocked
	Title             string     `json:"title"`
	Goal              string     `json:"goal"`
	Since             time.Time  `json:"since"`
	ExpiresAt         *time.Time `json:"expiresAt,omitempty"`
}

func (s *Service) mePendingSpecs() []contract.CapabilitySpec {
	conf := `{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"title":{"type":"string"},"app":{"type":"string"},"appName":{"type":"string"},` +
		`"clientName":{"type":"string"},"source":{"type":"string","enum":["agent","client"]},"risk":{"type":"string"},"preview":{"type":"string"},` +
		`"createdAt":` + dateTime + `,"expiresAt":` + dateTime + `,"taskId":{"type":"string","format":"uuid"},"conversationId":{"type":"string","format":"uuid"}},` +
		`"required":["id","title","clientName","source","risk","createdAt","expiresAt"]}`
	list := querySpec("platform.confirmation.list", "我的待确认",
		"列出本人待决定、尚未过期的人工确认（MCP、API、CLI 客户端与助理发起的），新的在前；标题用业务语言说明要做什么。",
		prop("limit", `{"type":"integer","minimum":1,"maximum":50,"default":20}`),
		outSchema(`"items":{"type":"array","items":`+conf+`},"count":{"type":"integer","minimum":0}`, "items", "count"),
		s.confirmationList, ex("我的待确认", `{}`, ""))
	uiOnly(&list)

	asst := `{"type":"object","properties":{"conversationId":{"type":"string","format":"uuid"},"taskId":{"type":"string","format":"uuid"},` +
		`"conversationTitle":{"type":"string"},"kind":{"type":"string","enum":["question","command","confirm","blocked"]},"title":{"type":"string"},` +
		`"goal":{"type":"string"},"since":` + dateTime + `,"expiresAt":` + dateTime + `},"required":["conversationId","taskId","kind","title","since"]}`
	group := func(items string, extra string) string {
		return `{"type":"object","properties":{"count":{"type":"integer","minimum":0},"items":{"type":"array","items":` + items + `}` + extra + `},"required":["count","items"]}`
	}
	pending := querySpec("platform.me.pending", "待我处理",
		"汇总本人需要处理的事：助理在等你的对话（追问、命令审批、待确认、被暂停）、客户端发起的待确认、待办与审批、浏览器待确认，各返回数量与最近 5 条。",
		"", outSchema(`"total":{"type":"integer","minimum":0},"assistant":`+group(asst, "")+`,"confirmations":`+group(conf, "")+
			`,"todos":`+group(`{"type":"object"}`, `,"approvals":{"type":"integer","minimum":0}`)+
			`,"browser":{"type":"object","properties":{"count":{"type":"integer","minimum":0}},"required":["count"]}`,
			"total", "assistant", "confirmations", "todos", "browser"),
		s.mePending, ex("待我处理", `{}`, ""))
	uiOnly(&pending)
	return []contract.CapabilitySpec{list, pending}
}

// listPendingConfirmationsTx 返回本人未过期的待确认（limit 条）。
func (s *Service) listPendingConfirmationsTx(ctx context.Context, tx pgx.Tx, user uuid.UUID, limit int) ([]pendingConfirmationOut, error) {
	rows, err := tx.Query(ctx, mePendingQ("confirmation_list"), user, s.d.Now(), limit)
	if err != nil {
		return nil, fmt.Errorf("读取待确认: %w", err)
	}
	type row struct {
		out            pendingConfirmationOut
		capID, client  string
		channel        string
		preview        *string
		taskID, convID *uuid.UUID
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.out.ID, &r.capID, &r.client, &r.channel, &r.out.Risk, &r.preview, &r.out.CreatedAt, &r.out.ExpiresAt, &r.taskID, &r.convID); err != nil {
			rows.Close()
			return nil, err
		}
		rs = append(rs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]pendingConfirmationOut, 0, len(rs))
	for _, r := range rs {
		o := r.out
		pv := ""
		if r.preview != nil {
			pv = *r.preview
		}
		o.Title = s.confirmationPhraseTx(ctx, tx, r.capID, pv)
		o.App = appOfCapability(r.capID)
		if s.d.Catalog != nil {
			if info, ok := s.d.Catalog.CapabilityInfo(r.capID); ok {
				o.App = info.App
			}
		}
		if o.App != "" {
			o.AppName = o.App
			var n string
			if err := tx.QueryRow(ctx, agentNotifyQ("app_name"), o.App).Scan(&n); err == nil && n != "" {
				o.AppName = n
			}
		}
		name, err := clientName(ctx, tx, r.client, contract.Channel(r.channel))
		if err != nil {
			return nil, err
		}
		o.ClientName, o.Source = name, "client"
		if contract.Channel(r.channel) == contract.ChannelAgent {
			o.Source, o.TaskID, o.ConversationID = "agent", r.taskID, r.convID
		}
		if r.preview != nil {
			o.Preview = *r.preview
		}
		out = append(out, o)
	}
	return out, nil
}

func (s *Service) confirmationList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	var items []pendingConfirmationOut
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		items, err = s.listPendingConfirmationsTx(ctx, tx, c.Principal.UserID, in.Limit)
		return err
	}); err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items, "count": len(items)}), nil
}

// assistantWaitingTx 返回在等本人的助理对话（不含等他人审批的）。
func (s *Service) assistantWaitingTx(ctx context.Context, tx pgx.Tx, user uuid.UUID) ([]pendingAssistantOut, error) {
	rows, err := tx.Query(ctx, mePendingQ("assistant_waiting"), user, s.d.Now().Add(-mePendingBlockedIn))
	if err != nil {
		return nil, fmt.Errorf("读取在等你的对话: %w", err)
	}
	type row struct {
		task    Task
		title   string
		waiting []byte
		updated time.Time
	}
	var rs []row
	for rows.Next() {
		var r row
		var state string
		if err := rows.Scan(&r.task.ID, &r.task.ConversationID, &r.title, &state, &r.task.Goal, &r.waiting, &r.updated); err != nil {
			rows.Close()
			return nil, err
		}
		r.task.State, r.task.UserID = TaskState(state), user
		rs = append(rs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []pendingAssistantOut{}
	for _, r := range rs {
		o := pendingAssistantOut{ConversationID: r.task.ConversationID, TaskID: r.task.ID, ConversationTitle: r.title, Goal: r.task.Goal, Since: r.updated}
		if r.task.State == TaskBlocked {
			o.Kind, o.Title = "blocked", "助理已暂停，等你决定是否继续："+truncRunes(r.task.Goal, 40)
			out = append(out, o)
			continue
		}
		var w WaitingFor
		if len(r.waiting) == 0 || json.Unmarshal(r.waiting, &w) != nil {
			continue
		}
		n, err := s.waitNoticeTx(ctx, tx, &r.task, &w)
		if err != nil {
			return nil, err
		}
		if n.skip {
			continue
		}
		exp := w.ExpiresAt
		o.Title, o.ExpiresAt = n.title, &exp
		switch {
		case w.Type == WaitingApproval || w.Type == WaitingConfirmation:
			o.Kind = "confirm"
		case n.title == "助理想执行一条命令，需要你允许":
			o.Kind = "command"
		default:
			o.Kind = "question"
		}
		out = append(out, o)
	}
	return out, nil
}

func (s *Service) mePending(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	user := c.Principal.UserID
	var asst []pendingAssistantOut
	var confs []pendingConfirmationOut
	todoItems := []todoOut{}
	todoCount, approvals := 0, 0
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if asst, err = s.assistantWaitingTx(ctx, tx, user); err != nil {
			return err
		}
		all, err := s.listPendingConfirmationsTx(ctx, tx, user, 50)
		if err != nil {
			return err
		}
		confs = []pendingConfirmationOut{}
		for _, cf := range all {
			if cf.Source != "agent" { // 助理发起的确认在 assistant 组里处理
				confs = append(confs, cf)
			}
		}
		rows, err := tx.Query(ctx, todoQ("todo_count"), user)
		if err != nil {
			return err
		}
		for rows.Next() {
			var src, app string
			var n int
			if err := rows.Scan(&src, &app, &n); err != nil {
				rows.Close()
				return err
			}
			todoCount += n
			if src == TodoSourceApproval {
				approvals += n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, todoQ("todo_list"), user, TodoOpen, "", "", time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), uuid.Max, mePendingItems)
		if err != nil {
			return err
		}
		todoItems, err = pgx.CollectRows(rows, scanTodoRow)
		return err
	})
	if err != nil {
		return nil, err
	}
	browser := 0
	if s.d.Browser != nil {
		if items, err := s.d.Browser.ListBrowserConfirmations(ctx, user); err == nil {
			browser = len(items)
		}
	}
	head := func(n int) int { return min(n, mePendingItems) }
	if todoItems == nil {
		todoItems = []todoOut{}
	}
	return result(map[string]any{
		"total":         len(asst) + len(confs) + todoCount + browser,
		"assistant":     map[string]any{"count": len(asst), "items": asst[:head(len(asst))]},
		"confirmations": map[string]any{"count": len(confs), "items": confs[:head(len(confs))]},
		"todos":         map[string]any{"count": todoCount, "approvals": approvals, "items": todoItems},
		"browser":       map[string]any{"count": browser},
	}), nil
}
