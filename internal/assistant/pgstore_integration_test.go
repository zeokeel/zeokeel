package assistant

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

func newPGUser(t *testing.T, env *storetest.Env) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, '测试', 'active', now(), now())`, id, "u"+id.String())
		return err
	})
	require.NoError(t, err)
	return id
}

func TestPGStoreContract(t *testing.T) {
	env := storetest.New(t)
	s := NewPGStore(env.Runtime)
	runStoreContract(t, storeFixture{store: s, usage: s, newUser: func(t *testing.T) uuid.UUID { return newPGUser(t, env) }})
}

// 同一会话的并发保存：会话行加锁（SELECT … FOR UPDATE），只有一个成功，序号不重复。
func TestPGStoreConcurrentSaveTurn(t *testing.T) {
	env := storetest.New(t)
	s := NewPGStore(env.Runtime)
	ctx := context.Background()
	now := time.Now()
	c := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "crm", UserID: newPGUser(t, env), Title: "t", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, s.SaveTurn(ctx, c, Turn{New: true, Messages: []Message{userMsg("a")}, At: now}))

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			errs[i] = s.SaveTurn(ctx, c, Turn{BaseSeq: 1, Messages: []Message{userMsg("b"), assistantMsg("c")}, Result: json.RawMessage(`{}`), At: now})
		})
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else {
			require.ErrorIs(t, err, ErrConcurrentTurn)
		}
	}
	assert.Equal(t, 1, ok)
	msgs, err := s.Messages(ctx, c.ID)
	require.NoError(t, err)
	assert.Len(t, msgs, 3)

	// 新会话的并发重试（同一幂等键）：只建一个会话
	u := newPGUser(t, env)
	for i := range n {
		wg.Go(func() {
			nc := &Conversation{ID: uuid.Must(uuid.NewV7()), App: "crm", UserID: u, Title: "t", CreatedAt: now, UpdatedAt: now}
			errs[i] = s.SaveTurn(ctx, nc, Turn{New: true, Messages: []Message{userMsg("x")}, IdempotencyKey: "same", Result: json.RawMessage(`{}`), At: now})
		})
	}
	wg.Wait()
	ok = 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else {
			require.ErrorIs(t, err, ErrDuplicateTurn)
		}
	}
	assert.Equal(t, 1, ok)
	list, err := s.ListConversations(ctx, "crm", u, 10)
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

// 每日用量记在 platform.quota_usage（system 用户，kind = assistant_tokens）。
func TestPGStoreUsageRow(t *testing.T) {
	env := storetest.New(t)
	s := NewPGStore(env.Runtime)
	ctx := context.Background()
	day := time.Date(2031, 5, 6, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	read := func() int64 {
		var used int64
		err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT coalesce(sum(used), 0) FROM platform.quota_usage WHERE user_id = $1 AND kind = 'assistant_tokens' AND day = '2031-05-06'`,
				store.SystemUserID).Scan(&used)
		})
		require.NoError(t, err)
		return used
	}
	before := read() // 按增量比较（共享部署中跨运行累计，-count>1）
	require.NoError(t, s.AddTokens(ctx, day, 42))
	assert.EqualValues(t, before+42, read())
}

// 审计 H3 / ADR-197：每日 token 配额原子预占/结算。在途预占与已结算用量分开记：
// 已结算用量达到上限才返回 budget_exceeded（明天再试）；只是在途预占占满时返回可重试的 rate_limited（稍后重试），消除假性限流。
func TestPGStoreAtomicUsageReserveSettle(t *testing.T) {
	env := storetest.New(t)
	s := NewPGStore(env.Runtime)
	ctx := context.Background()
	day := time.Date(2031, 5, 7, 0, 0, 0, 0, time.UTC)
	require.NoError(t, s.ReserveTokens(ctx, day, 100, 40))
	used, err := s.TokensUsed(ctx, day)
	require.NoError(t, err)
	require.Equal(t, int64(0), used, "在途预占不计入已用")
	require.NoError(t, s.ReserveTokens(ctx, day, 100, 70), "已用+在途 < 上限时放行（最后一次调用允许超出自身用量）")
	err = s.ReserveTokens(ctx, day, 100, 10)
	ce := contract.AsError(err)
	require.NotNil(t, ce)
	require.Equal(t, contract.CodeRateLimited, ce.Code, "只是在途占满：稍后重试，而不是明天再试")
	require.True(t, ce.Retryable)
	require.LessOrEqual(t, ce.RetryAfterMs, int64(60_000))
	// 结算：预占 40 → 实际 15，预占 70 → 实际 20。
	require.NoError(t, s.SettleTokens(ctx, day, 40, 15))
	require.NoError(t, s.SettleTokens(ctx, day, 70, 20))
	used, _ = s.TokensUsed(ctx, day)
	require.Equal(t, int64(35), used)
	require.NoError(t, s.ReserveTokens(ctx, day, 100, 10), "在途结算后恢复余量")
	require.NoError(t, s.SettleTokens(ctx, day, 10, 0))
	require.NoError(t, s.AddTokens(ctx, day, 65))
	err = s.ReserveTokens(ctx, day, 100, 1)
	ce = contract.AsError(err)
	require.NotNil(t, ce)
	require.Equal(t, contract.CodeBudgetExceeded, ce.Code, "已结算用量达到上限：今日用完")

	// 并发：limit 100、每次预占 30 → 已用+在途 0/30/60/90 时放行 4 个，其余 6 个为在途占满（可重试）。
	day2 := day.AddDate(0, 0, 1)
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount, busyCount := 0, 0
	for range 10 {
		wg.Go(func() {
			e := s.ReserveTokens(ctx, day2, 100, 30)
			mu.Lock()
			defer mu.Unlock()
			if e == nil {
				okCount++
			} else if c := contract.AsError(e); c != nil && c.Code == contract.CodeRateLimited {
				busyCount++
			}
		})
	}
	wg.Wait()
	require.Equal(t, 4, okCount)
	require.Equal(t, 6, busyCount)
}
