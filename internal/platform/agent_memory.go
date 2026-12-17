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

// 助理记忆（第 21.14.2～21.14.4 节，ADR-257～259）：长期记忆（fact / preference）+ 每日工作日志（daily）。
// 只属于员工本人：能力只操作 Principal.UserID 的数据，运行时工具只操作 task.UserID 的数据。

const (
	AgentMemoryFact       = "fact"
	AgentMemoryPreference = "preference"
	AgentMemoryDaily      = "daily"

	AgentMemorySourceUser         = "user"
	AgentMemorySourceConversation = "conversation"
	AgentMemorySourceExternal     = "external"

	agentMemoryContentMaxRunes = 500
	agentMemoryMaxLongTerm     = 500
	agentMemoryInjectMax       = 5
	agentMemoryInjectMaxChars  = 1500
	agentMemoryListMax         = 100
)

//go:embed agent_memory.sql
var agentMemorySQLText string

var agentMemorySQL = parseNamedSQL(agentMemorySQLText)

func memoryQ(name string) string { return namedQ(agentMemorySQL, "agent_memory.sql", name) }

// agentMemoryItem 是一条记忆（对外 JSON）。
type agentMemoryItem struct {
	ID           uuid.UUID `json:"id"`
	Kind         string    `json:"kind"`
	Day          string    `json:"day,omitempty"`
	Content      string    `json:"content"`
	Source       string    `json:"source"`
	SourceDetail string    `json:"sourceDetail,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func agentMemoryKindLabel(kind string) string {
	switch kind {
	case AgentMemoryPreference:
		return "偏好"
	case AgentMemoryDaily:
		return "工作日志"
	}
	return "事实"
}

func scanAgentMemory(r pgx.Row, extra ...any) (agentMemoryItem, error) {
	var m agentMemoryItem
	var day *time.Time
	dest := append([]any{&m.ID, &m.Kind, &day, &m.Content, &m.Source, &m.SourceDetail, &m.CreatedAt, &m.UpdatedAt}, extra...)
	if err := r.Scan(dest...); err != nil {
		return m, err
	}
	if day != nil {
		m.Day = day.Format(time.DateOnly)
	}
	return m, nil
}

// agentMemoryKinds 把筛选条件展开为类别集合：long_term = fact + preference。
func agentMemoryKinds(kind string) ([]string, error) {
	switch kind {
	case "", "all":
		return []string{AgentMemoryFact, AgentMemoryPreference, AgentMemoryDaily}, nil
	case "long_term":
		return []string{AgentMemoryFact, AgentMemoryPreference}, nil
	case AgentMemoryFact, AgentMemoryPreference, AgentMemoryDaily:
		return []string{kind}, nil
	}
	return nil, validation("kind", reasonInvalid, "记忆类别只能是 long_term、fact、preference、daily")
}

// queryAgentMemoriesTx 列出或检索本人的记忆。query 为空时按时间倒序；like=true 时额外做子串匹配（员工页面搜索）。
func queryAgentMemoriesTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, kinds []string, query string, like bool, limit, offset int) ([]agentMemoryItem, int, error) {
	var rows pgx.Rows
	var err error
	query = strings.TrimSpace(query)
	if query == "" {
		rows, err = tx.Query(ctx, memoryQ("agent_memory_list"), userID, kinds, limit, offset)
	} else {
		var pattern *string
		if like {
			p := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
			pattern = &p
		}
		rows, err = tx.Query(ctx, memoryQ("agent_memory_search"), userID, agentMemoryTSQuery(query), pattern, kinds, limit, offset)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("读取记忆: %w", err)
	}
	defer rows.Close()
	items := []agentMemoryItem{}
	total := 0
	for rows.Next() {
		m, err := scanAgentMemory(rows, &total)
		if err != nil {
			return nil, 0, fmt.Errorf("读取记忆: %w", err)
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("读取记忆: %w", err)
	}
	return items, total, nil
}

// agentMemoryAudit 写记忆操作的平台审计：只记 ID、类别、字数与来源（ADR-259，不含正文）。
func (s *Service) agentMemoryAudit(ctx context.Context, tx pgx.Tx, userID uuid.UUID, clientID string, channel contract.Channel, capID string, args map[string]any) error {
	b, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("编码记忆审计: %w", err)
	}
	uid := userID
	var client, ch *string
	if clientID != "" {
		client = &clientID
	}
	if channel != "" {
		c := string(channel)
		ch = &c
	}
	if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
		ID: s.d.NewID(), At: s.d.Now(), UserID: &uid, ClientID: client, Channel: ch, CapabilityID: capID,
		Outcome: auditOK, Args: b, ResultSummary: json.RawMessage(`{}`),
	}); err != nil {
		return fmt.Errorf("写记忆审计: %w", err)
	}
	return nil
}

func normalizeAgentMemoryContent(raw string) (string, error) {
	c := strings.TrimSpace(raw)
	if c == "" {
		return "", validation("content", reasonRequired, "记忆内容不能为空")
	}
	if utf8.RuneCountInString(c) > agentMemoryContentMaxRunes {
		return "", validation("content", reasonInvalid, "每条记忆不能超过 500 字")
	}
	return c, nil
}

func normalizeAgentLongTermKind(kind string) (string, error) {
	switch kind {
	case "", AgentMemoryFact:
		return AgentMemoryFact, nil
	case AgentMemoryPreference:
		return AgentMemoryPreference, nil
	}
	return "", validation("kind", reasonInvalid, "记忆类别只能是 fact（事实）或 preference（偏好）")
}

// saveAgentMemoryTx 保存一条长期记忆：内容相同的已有条目直接返回（existing=true）；超过条数上限返回 conflict。
func (s *Service) saveAgentMemoryTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, kind, content, source, detail string, taskID *uuid.UUID) (agentMemoryItem, bool, error) {
	if m, err := scanAgentMemory(tx.QueryRow(ctx, memoryQ("agent_memory_find_same"), userID, content)); err == nil {
		return m, true, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return agentMemoryItem{}, false, fmt.Errorf("检查重复记忆: %w", err)
	}
	counts, err := readAgentMemoryCountsTx(ctx, tx, userID)
	if err != nil {
		return agentMemoryItem{}, false, err
	}
	if counts.LongTerm >= agentMemoryMaxLongTerm {
		return agentMemoryItem{}, false, contract.Errorf(contract.CodeConflict, "记忆已满（最多 %d 条），请到「助理记得什么」清理后再保存", agentMemoryMaxLongTerm)
	}
	now := s.d.Now()
	id := s.d.NewID()
	if _, err := tx.Exec(ctx, memoryQ("agent_memory_insert"), id, userID, kind, content, source, detail, taskID, agentMemoryTSText(content), now); err != nil {
		return agentMemoryItem{}, false, fmt.Errorf("保存记忆: %w", err)
	}
	return agentMemoryItem{ID: id, Kind: kind, Content: content, Source: source, SourceDetail: detail, CreatedAt: now, UpdatedAt: now}, false, nil
}

// ---- 能力（只在界面暴露，只操作本人）----

const agentMemoryItemSchema = `{"type":"object","properties":{"id":` + uuidType + `,"kind":{"type":"string","enum":["fact","preference","daily"]},` +
	`"day":{"type":"string","format":"date"},"content":{"type":"string"},"source":{"type":"string","enum":["user","conversation","external"]},` +
	`"sourceDetail":{"type":"string"},"createdAt":` + dateTime + `,"updatedAt":` + dateTime + `},"required":["id","kind","content","source","createdAt","updatedAt"]}`

func (s *Service) agentMemorySpecs() []contract.CapabilitySpec {
	exID, exID2 := "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6a", "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6b"
	exItem := `{"id":"` + exID + `","kind":"fact","content":"我负责华东区","source":"conversation","createdAt":"2026-12-15T09:00:00Z","updatedAt":"2026-12-15T09:00:00Z"}`
	list := querySpec("platform.agent.memory.list", "助理记得什么",
		"列出本人助理的记忆：kind=long_term（事实与偏好）或 daily（工作日志）；给出 query 时按关键词相关度排序（也匹配包含该文字的条目）。只返回本人的记忆。",
		prop("kind", `{"type":"string","enum":["all","long_term","fact","preference","daily"]}`)+","+prop("query", `{"type":"string","maxLength":200}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":100,"default":50}`)+","+prop("offset", `{"type":"integer","minimum":0,"maximum":10000}`),
		outSchema(`"items":{"type":"array","items":`+agentMemoryItemSchema+`},"total":{"type":"integer"}`, "items", "total"),
		s.agentMemoryList, ex("长期记忆", `{"kind":"long_term"}`, `{"items":[`+exItem+`],"total":1}`))
	uiOnly(&list)

	itemOut := agentMemoryItemSchema
	create := mutationSpec("platform.agent.memory.create", "新增一条记忆",
		"员工本人新增一条长期记忆（事实或偏好，≤ 500 字）。", contract.RiskLow, false,
		prop("kind", `{"type":"string","enum":["fact","preference"]}`)+","+prop("content", `{"type":"string","minLength":1,"maxLength":500}`),
		itemOut, []string{"content"}, s.agentMemoryCreate, ex("记住负责区域", `{"kind":"fact","content":"我负责华东区"}`, exItem))
	uiOnly(&create)
	create.Scopes = []string{"platform:write"}

	update := mutationSpec("platform.agent.memory.update", "修改一条记忆",
		"员工本人修改一条记忆的内容（长期记忆 ≤ 500 字，工作日志 ≤ 4000 字）或类别；修改后来源标记为「你写的」。", contract.RiskLow, false,
		prop("id", uuidType)+","+prop("kind", `{"type":"string","enum":["fact","preference"]}`)+","+prop("content", `{"type":"string","minLength":1,"maxLength":4000}`),
		itemOut, []string{"id", "content"}, s.agentMemoryUpdate, ex("修改", `{"id":"`+exID+`","content":"我负责华东区和华南区"}`, ""))
	uiOnly(&update)
	update.Scopes = []string{"platform:write"}

	del := mutationSpec("platform.agent.memory.delete", "删除一条记忆",
		"员工本人删除一条记忆（也用于对话中「已记住」的撤销）；立即物理删除。", contract.RiskLow, true,
		prop("id", uuidType), outSchema(`"id":`+uuidType+`,"deleted":{"type":"boolean"}`, "id", "deleted"),
		[]string{"id"}, s.agentMemoryDelete, ex("撤销", `{"id":"`+exID2+`"}`, `{"id":"`+exID2+`","deleted":true}`))
	uiOnly(&del)
	del.Scopes = []string{"platform:write"}

	clear := mutationSpec("platform.agent.memory.clear", "清除助理的记忆",
		"员工本人清除全部记忆（kind 省略）或只清除长期记忆 / 工作日志；不可恢复。", contract.RiskMedium, true,
		prop("kind", `{"type":"string","enum":["all","long_term","daily"]}`), outSchema(`"deleted":{"type":"integer"}`, "deleted"),
		nil, s.agentMemoryClear, ex("清除工作日志", `{"kind":"daily"}`, `{"deleted":12}`))
	uiOnly(&clear)
	clear.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, create, update, del, clear}
}

func (s *Service) agentMemoryList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind   string `json:"kind"`
		Query  string `json:"query"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	kinds, err := agentMemoryKinds(in.Kind)
	if err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	in.Limit = min(in.Limit, agentMemoryListMax)
	var items []agentMemoryItem
	total := 0
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		items, total, err = queryAgentMemoriesTx(ctx, tx, c.Principal.UserID, kinds, in.Query, true, in.Limit, max(in.Offset, 0))
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items, "total": total}), nil
}

func (s *Service) agentMemoryCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind    string `json:"kind"`
		Content string `json:"content"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	kind, err := normalizeAgentLongTermKind(in.Kind)
	if err != nil {
		return nil, err
	}
	content, err := normalizeAgentMemoryContent(in.Content)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		m, _, err := s.saveAgentMemoryTx(ctx, tx, c.Principal.UserID, kind, content, AgentMemorySourceUser, "", nil)
		if err != nil {
			return nil, err
		}
		args, _ := json.Marshal(map[string]any{"id": m.ID, "kind": kind, "chars": utf8.RuneCountInString(content)})
		return &outcome{Value: m, Ident: map[string]any{"id": m.ID}, AuditArgs: args}, nil
	})
}

func (s *Service) agentMemoryUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID      uuid.UUID `json:"id"`
		Kind    string    `json:"kind"`
		Content string    `json:"content"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return nil, validation("content", reasonRequired, "记忆内容不能为空")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := scanAgentMemory(tx.QueryRow(ctx, memoryQ("agent_memory_get"), in.ID, c.Principal.UserID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("记忆")
		}
		if err != nil {
			return nil, fmt.Errorf("读取记忆: %w", err)
		}
		kind := cur.Kind
		if cur.Kind == AgentMemoryDaily {
			if utf8.RuneCountInString(content) > 4000 {
				return nil, validation("content", reasonInvalid, "工作日志不能超过 4000 字")
			}
		} else {
			if content, err = normalizeAgentMemoryContent(content); err != nil {
				return nil, err
			}
			if in.Kind != "" {
				if kind, err = normalizeAgentLongTermKind(in.Kind); err != nil {
					return nil, err
				}
			}
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, memoryQ("agent_memory_update"), in.ID, c.Principal.UserID, content, kind, agentMemoryTSText(content), now); err != nil {
			return nil, fmt.Errorf("修改记忆: %w", err)
		}
		cur.Kind, cur.Content, cur.Source, cur.SourceDetail, cur.UpdatedAt = kind, content, AgentMemorySourceUser, "", now
		args, _ := json.Marshal(map[string]any{"id": in.ID, "kind": kind, "chars": utf8.RuneCountInString(content)})
		return &outcome{Value: cur, Ident: map[string]any{"id": in.ID}, AuditArgs: args}, nil
	})
}

func (s *Service) agentMemoryDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var kind string
		var chars int
		err := tx.QueryRow(ctx, memoryQ("agent_memory_delete"), in.ID, c.Principal.UserID).Scan(&kind, &chars)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("记忆")
		}
		if err != nil {
			return nil, fmt.Errorf("删除记忆: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"id": in.ID, "kind": kind, "chars": chars})
		v := map[string]any{"id": in.ID, "deleted": true}
		return &outcome{Value: v, AuditArgs: args}, nil
	})
}

func (s *Service) agentMemoryClear(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind string `json:"kind"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	kinds, err := agentMemoryKinds(in.Kind)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		tag, err := tx.Exec(ctx, memoryQ("agent_memory_clear"), c.Principal.UserID, kinds)
		if err != nil {
			return nil, fmt.Errorf("清除记忆: %w", err)
		}
		v := map[string]any{"deleted": tag.RowsAffected()}
		args, _ := json.Marshal(map[string]any{"kinds": kinds})
		return &outcome{Value: v, AuditArgs: args}, nil
	})
}
