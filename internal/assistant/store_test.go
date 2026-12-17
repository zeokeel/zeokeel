package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storeFixture 为 Store 契约测试提供存储实例与（已存在的）用户。
type storeFixture struct {
	store   Store
	usage   UsageCounter
	newUser func(t *testing.T) uuid.UUID
}

func userMsg(s string) Message { return Message{Role: RoleUser, Content: []Block{TextBlock(s)}} }
func assistantMsg(s string) Message {
	return Message{Role: RoleAssistant, Content: []Block{TextBlock(s)}}
}

// runStoreContract 是 MemoryStore 与 PGStore 共用的契约测试。
func runStoreContract(t *testing.T, f storeFixture) {
	ctx := context.Background()
	s := f.store
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)

	t.Run("会话生命周期", func(t *testing.T) {
		u := f.newUser(t)
		c := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "crm", UserID: u, Title: "加字段", CreatedAt: now, UpdatedAt: now}
		_, err := s.GetConversation(ctx, c.ID)
		require.ErrorIs(t, err, ErrNotFound)

		require.NoError(t, s.SaveTurn(ctx, c, Turn{New: true, Messages: []Message{userMsg("a"), assistantMsg("b")},
			ClarifyRounds: 1, IdempotencyKey: "k1", Result: json.RawMessage(`{"n":1}`), At: now}))
		require.NoError(t, s.SaveTurn(ctx, c, Turn{BaseSeq: 2, Messages: []Message{userMsg("c"), assistantMsg("d")},
			ClarifyRounds: 2, Result: json.RawMessage(`{"n":2}`), At: now.Add(time.Minute)}))

		got, err := s.GetConversation(ctx, c.ID)
		require.NoError(t, err)
		assert.Equal(t, "crm", got.App)
		assert.Equal(t, u, got.UserID)
		assert.Equal(t, "加字段", got.Title)
		assert.Equal(t, 2, got.ClarifyRounds)
		assert.True(t, now.Equal(got.CreatedAt))
		assert.True(t, now.Add(time.Minute).Equal(got.UpdatedAt))

		msgs, err := s.Messages(ctx, c.ID)
		require.NoError(t, err)
		require.Len(t, msgs, 4)
		for i, m := range msgs {
			assert.Equal(t, i+1, m.Seq)
		}
		assert.Equal(t, "a", msgs[0].Content[0].Text)
		assert.Equal(t, RoleAssistant, msgs[3].Role)
		assert.Nil(t, msgs[0].Result)
		assert.JSONEq(t, `{"n":1}`, string(msgs[1].Result), "结果保存在本轮最后一条消息上")
		assert.JSONEq(t, `{"n":2}`, string(msgs[3].Result))
		assert.True(t, now.Add(time.Minute).Equal(msgs[3].CreatedAt))

		r, ok, err := s.TurnResult(ctx, "crm", u, "k1")
		require.NoError(t, err)
		assert.True(t, ok)
		assert.JSONEq(t, `{"n":1}`, string(r))
		_, ok, _ = s.TurnResult(ctx, "crm", u, "k2")
		assert.False(t, ok)
		_, ok, _ = s.TurnResult(ctx, "oa", u, "k1")
		assert.False(t, ok, "幂等键按用户与应用隔离")
		_, ok, _ = s.TurnResult(ctx, "crm", uuid.New(), "k1")
		assert.False(t, ok)

		require.NoError(t, s.DeleteConversation(ctx, c.ID))
		_, err = s.GetConversation(ctx, c.ID)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = s.Messages(ctx, c.ID)
		require.ErrorIs(t, err, ErrNotFound)
		require.ErrorIs(t, s.DeleteConversation(ctx, c.ID), ErrNotFound)
	})

	t.Run("并发轮次与重复幂等键", func(t *testing.T) {
		u := f.newUser(t)
		c := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "crm", UserID: u, Title: "t", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, s.SaveTurn(ctx, c, Turn{New: true, Messages: []Message{userMsg("a")}, IdempotencyKey: "k1", Result: json.RawMessage(`{}`), At: now}))
		// 两个轮次都基于 1 条消息开始：先保存的成功，后保存的冲突
		require.NoError(t, s.SaveTurn(ctx, c, Turn{BaseSeq: 1, Messages: []Message{userMsg("b")}, Result: json.RawMessage(`{}`), At: now}))
		require.ErrorIs(t, s.SaveTurn(ctx, c, Turn{BaseSeq: 1, Messages: []Message{userMsg("c")}, Result: json.RawMessage(`{}`), At: now}), ErrConcurrentTurn)
		// 同一用户、同一应用的幂等键已保存过（包括在其他会话中）
		require.ErrorIs(t, s.SaveTurn(ctx, c, Turn{BaseSeq: 2, Messages: []Message{userMsg("d")}, IdempotencyKey: "k1", Result: json.RawMessage(`{}`), At: now}), ErrDuplicateTurn)
		c2 := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "crm", UserID: u, Title: "t2", CreatedAt: now, UpdatedAt: now}
		require.ErrorIs(t, s.SaveTurn(ctx, c2, Turn{New: true, Messages: []Message{userMsg("e")}, IdempotencyKey: "k1", Result: json.RawMessage(`{}`), At: now}), ErrDuplicateTurn)
		_, err := s.GetConversation(ctx, c2.ID)
		require.ErrorIs(t, err, ErrNotFound, "重复时不创建会话")
		// 会话已存在时以 New 保存、或会话不存在时追加
		require.Error(t, s.SaveTurn(ctx, c, Turn{New: true, Messages: []Message{userMsg("f")}, At: now}))
		require.ErrorIs(t, s.SaveTurn(ctx, c2, Turn{BaseSeq: 0, Messages: []Message{userMsg("g")}, At: now}), ErrNotFound)
		msgs, _ := s.Messages(ctx, c.ID)
		assert.Len(t, msgs, 2)
	})

	t.Run("会话列表", func(t *testing.T) {
		u := f.newUser(t)
		var ids []uuid.UUID
		for i := 0; i < 3; i++ {
			c := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "crm", UserID: u, Title: "t", CreatedAt: now, UpdatedAt: now.Add(time.Duration(i) * time.Minute)}
			require.NoError(t, s.SaveTurn(ctx, c, Turn{New: true, Messages: []Message{userMsg("x")}, At: c.UpdatedAt}))
			ids = append(ids, c.ID)
		}
		other := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "oa", UserID: u, Title: "t", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, s.SaveTurn(ctx, other, Turn{New: true, Messages: []Message{userMsg("x")}, At: now}))

		list, err := s.ListConversations(ctx, "crm", u, 10)
		require.NoError(t, err)
		require.Len(t, list, 3)
		assert.Equal(t, []uuid.UUID{ids[2], ids[1], ids[0]}, []uuid.UUID{list[0].ID, list[1].ID, list[2].ID}, "按最近更新排序")
		list, _ = s.ListConversations(ctx, "crm", u, 2)
		assert.Len(t, list, 2)
		list, _ = s.ListConversations(ctx, "crm", f.newUser(t), 10)
		assert.Empty(t, list)
	})

	t.Run("每日用量", func(t *testing.T) {
		d1 := time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)
		d2 := d1.AddDate(0, 0, 1)
		// 按增量比较：PG 实现在共享部署中跨运行（-count>1）累计同一天的用量
		base1, err := f.usage.TokensUsed(ctx, d1)
		require.NoError(t, err)
		base2, err := f.usage.TokensUsed(ctx, d2)
		require.NoError(t, err)
		require.NoError(t, f.usage.AddTokens(ctx, d1, 100))
		require.NoError(t, f.usage.AddTokens(ctx, d1, 50))
		require.NoError(t, f.usage.AddTokens(ctx, d2, 7))
		n, _ := f.usage.TokensUsed(ctx, d1)
		assert.EqualValues(t, base1+150, n)
		n, _ = f.usage.TokensUsed(ctx, d2)
		assert.EqualValues(t, base2+7, n)
	})
}

func TestMemoryStoreContract(t *testing.T) {
	m := NewMemoryStore()
	runStoreContract(t, storeFixture{store: m, usage: m, newUser: func(*testing.T) uuid.UUID { return uuid.New() }})
}

func TestMemoryStoreReturnsCopies(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	c := &Conversation{ID: uuid.New(), App: "crm", UserID: uuid.New()}
	require.NoError(t, s.SaveTurn(ctx, c, Turn{New: true, Messages: []Message{userMsg("a")}}))
	msgs, _ := s.Messages(ctx, c.ID)
	msgs[0].Content[0].Text = "x"
	again, _ := s.Messages(ctx, c.ID)
	assert.Equal(t, "a", again[0].Content[0].Text)
}
