package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// 存储错误。
var (
	ErrNotFound = errors.New("会话不存在")
	// ErrConcurrentTurn 表示本轮开始后同一会话已保存了其他轮次（并发轮次）。
	ErrConcurrentTurn = errors.New("同一会话中有并发的对话轮次")
	// ErrDuplicateTurn 表示同一用户在同一应用中已用该幂等键保存过轮次（并发重试）。
	ErrDuplicateTurn = errors.New("幂等键已使用")
)

// Conversation 是一次对话：绑定一个应用与一个用户（第 14.1 节）。
type Conversation struct {
	ID     uuid.UUID
	App    string
	UserID uuid.UUID
	Title  string
	// ClarifyRounds 是连续未产生草稿变更的轮次数（澄清最多 3 轮，第 14.3 节第 ② 步）。
	ClarifyRounds int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// StoredMessage 是会话中保存的一条消息（platform.assistant_message 的一行）。
type StoredMessage struct {
	Message
	Seq       int // 会话内序号，从 1 起
	CreatedAt time.Time
	// Result 只在每个轮次的最后一条消息上非空：本轮的 ChatOutput（界面据此还原整轮回复）。
	Result json.RawMessage
	key    string // 幂等键（只在 MemoryStore 中使用）
}

// Turn 是一个对话轮次要保存的内容。
type Turn struct {
	// New 表示新会话：会话与首个轮次在同一事务中创建。
	New bool
	// BaseSeq 是本轮开始时会话已有的消息数；保存时不一致表示有并发轮次（ErrConcurrentTurn）。
	BaseSeq        int
	Messages       []Message
	ClarifyRounds  int
	IdempotencyKey string          // 可为空；保存在本轮最后一条消息上
	Result         json.RawMessage // 本轮结果；保存在本轮最后一条消息上
	At             time.Time
}

// Store 保存会话与消息（platform.assistant_conversation / assistant_message，第 4.5.8 节）。
// 实现：PGStore（cmd/zeokeel 注入）；MemoryStore 供测试与单实例开发使用。
type Store interface {
	// GetConversation 不存在时返回 ErrNotFound。
	GetConversation(ctx context.Context, id uuid.UUID) (*Conversation, error)
	// ListConversations 按最近更新时间降序返回用户在应用中的至多 limit 个会话。
	ListConversations(ctx context.Context, app string, userID uuid.UUID, limit int) ([]Conversation, error)
	// DeleteConversation 删除会话及其消息；不存在时返回 ErrNotFound。
	DeleteConversation(ctx context.Context, id uuid.UUID) error
	// Messages 按序号返回会话的全部消息；会话不存在时返回 ErrNotFound。
	Messages(ctx context.Context, id uuid.UUID) ([]StoredMessage, error)
	// TurnResult 返回该用户在该应用中以幂等键保存的轮次结果（新建会话的重试同样能找到）。
	TurnResult(ctx context.Context, app string, userID uuid.UUID, key string) (json.RawMessage, bool, error)
	// SaveTurn 原子地保存一个轮次：t.New 时创建会话 conv（已存在时报错）；否则锁定会话行（SELECT … FOR UPDATE），
	// 会话不存在返回 ErrNotFound，消息数不等于 t.BaseSeq 返回 ErrConcurrentTurn。
	// 幂等键已被该用户在该应用中使用时返回 ErrDuplicateTurn。成功时追加消息并更新 ClarifyRounds 与 UpdatedAt。
	SaveTurn(ctx context.Context, conv *Conversation, t Turn) error
}

// UsageCounter 记录全平台每日 token 用量（assistant.max_tokens_per_day，第 14.2 节）。day 为平台时区的自然日零点。
type UsageCounter interface {
	TokensUsed(ctx context.Context, day time.Time) (int64, error)
	AddTokens(ctx context.Context, day time.Time, n int64) error
}

// MemoryStore 是 Store 与 UsageCounter 的内存实现（并发安全）。
type MemoryStore struct {
	mu    sync.Mutex
	convs map[uuid.UUID]*Conversation
	msgs  map[uuid.UUID][]StoredMessage
	keys  map[uuid.UUID]map[string]bool // 会话 → 已用幂等键
	usage map[string]int64
}

// NewMemoryStore 创建内存存储。
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		convs: map[uuid.UUID]*Conversation{}, msgs: map[uuid.UUID][]StoredMessage{},
		keys: map[uuid.UUID]map[string]bool{}, usage: map[string]int64{},
	}
}

// GetConversation 实现 Store。
func (s *MemoryStore) GetConversation(_ context.Context, id uuid.UUID) (*Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *c
	return &cp, nil
}

// ListConversations 实现 Store。
func (s *MemoryStore) ListConversations(_ context.Context, app string, userID uuid.UUID, limit int) ([]Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Conversation{}
	for _, c := range s.convs {
		if c.App == app && c.UserID == userID {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID.String() > out[j].ID.String()
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// DeleteConversation 实现 Store。
func (s *MemoryStore) DeleteConversation(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.convs[id]; !ok {
		return ErrNotFound
	}
	delete(s.convs, id)
	delete(s.msgs, id)
	delete(s.keys, id)
	return nil
}

// Messages 实现 Store。
func (s *MemoryStore) Messages(_ context.Context, id uuid.UUID) ([]StoredMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.convs[id]; !ok {
		return nil, ErrNotFound
	}
	out := make([]StoredMessage, len(s.msgs[id]))
	for i, m := range s.msgs[id] {
		out[i] = m
		out[i].Message = cloneMessages([]Message{m.Message})[0]
		out[i].Result = append(json.RawMessage(nil), m.Result...)
		if m.Result == nil {
			out[i].Result = nil
		}
	}
	return out, nil
}

// TurnResult 实现 Store。
func (s *MemoryStore) TurnResult(_ context.Context, app string, userID uuid.UUID, key string) (json.RawMessage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.turnResult(app, userID, key)
	return r, ok, nil
}

func (s *MemoryStore) turnResult(app string, userID uuid.UUID, key string) (json.RawMessage, bool) {
	for id, keys := range s.keys {
		c := s.convs[id]
		if c == nil || c.App != app || c.UserID != userID || !keys[key] {
			continue
		}
		for _, m := range s.msgs[id] {
			if m.key == key {
				return append(json.RawMessage(nil), m.Result...), true
			}
		}
	}
	return nil, false
}

// SaveTurn 实现 Store。
func (s *MemoryStore) SaveTurn(_ context.Context, conv *Conversation, t Turn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, exists := s.convs[conv.ID]
	switch {
	case t.New && exists:
		return fmt.Errorf("会话 %s 已存在", conv.ID)
	case !t.New && !exists:
		return ErrNotFound
	case !t.New && len(s.msgs[conv.ID]) != t.BaseSeq:
		return ErrConcurrentTurn
	}
	owner := conv
	if exists {
		owner = c
	}
	if t.IdempotencyKey != "" {
		if _, dup := s.turnResult(owner.App, owner.UserID, t.IdempotencyKey); dup {
			return ErrDuplicateTurn
		}
	}
	if t.New {
		cp := *conv
		c = &cp
		s.convs[conv.ID] = c
	}
	for i, m := range rowsOf(t) {
		m.Seq = t.BaseSeq + i + 1
		s.msgs[conv.ID] = append(s.msgs[conv.ID], m)
	}
	if t.IdempotencyKey != "" {
		if s.keys[conv.ID] == nil {
			s.keys[conv.ID] = map[string]bool{}
		}
		s.keys[conv.ID][t.IdempotencyKey] = true
	}
	c.ClarifyRounds, c.UpdatedAt = t.ClarifyRounds, t.At
	return nil
}

// rowsOf 把轮次展开为待保存的消息行：幂等键与结果放在最后一条上。
func rowsOf(t Turn) []StoredMessage {
	out := make([]StoredMessage, len(t.Messages))
	for i, m := range cloneMessages(t.Messages) {
		out[i] = StoredMessage{Message: m, CreatedAt: t.At}
	}
	if n := len(out); n > 0 {
		out[n-1].Result = append(json.RawMessage(nil), t.Result...)
		if t.Result == nil {
			out[n-1].Result = nil
		}
		out[n-1].key = t.IdempotencyKey
	}
	return out
}

// TokensUsed 实现 UsageCounter。
func (s *MemoryStore) TokensUsed(_ context.Context, day time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage[day.Format(time.DateOnly)], nil
}

// AddTokens 实现 UsageCounter。
func (s *MemoryStore) AddTokens(_ context.Context, day time.Time, n int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage[day.Format(time.DateOnly)] += n
	return nil
}

func cloneMessages(in []Message) []Message {
	out := make([]Message, len(in))
	for i, m := range in {
		out[i] = Message{Role: m.Role, Content: append([]Block(nil), m.Content...)}
	}
	return out
}
