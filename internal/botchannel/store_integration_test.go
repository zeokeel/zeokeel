package botchannel

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

func newBotWithChannels(t *testing.T, env *storetest.Env, kinds map[string]bool) (uuid.UUID, map[string]uuid.UUID) {
	t.Helper()
	bot := uuid.New()
	ids := map[string]uuid.UUID{}
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{RequestID: "test"}},
		func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.bot (id, name, fallback_text, enabled, created_at, updated_at)
VALUES ($1, $2, '查不到', true, now(), now())`, bot, "渠道测试"+bot.String()[:8]); err != nil {
				return err
			}
			for kind, enabled := range kinds {
				id := uuid.New()
				ids[kind] = id
				if _, err := tx.Exec(ctx, `INSERT INTO platform.bot_channel (id, bot_id, kind, enabled, status, created_at, updated_at)
VALUES ($1, $2, $3, $4, CASE WHEN $4 THEN 'pending' ELSE 'off' END, now(), now())`, id, bot, kind, enabled); err != nil {
					return err
				}
			}
			return nil
		})
	require.NoError(t, err)
	return bot, ids
}

func TestPGStore_LeasesAndStatuses(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	s := NewPGStore(env.Runtime)
	ctx := context.Background()
	bot, ids := newBotWithChannels(t, env, map[string]bool{KindWeCom: true, KindFeishu: true, KindDingTalk: false, "web": true})
	now := time.Now()
	all := []uuid.UUID{ids[KindWeCom], ids[KindFeishu], ids[KindDingTalk]}

	got, err := s.Claim(ctx, all, "inst-a", now.Add(time.Minute))
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{ids[KindWeCom], ids[KindFeishu]}, got, "只认领启用的渠道")

	got, err = s.Claim(ctx, all, "inst-b", now.Add(time.Minute))
	require.NoError(t, err)
	assert.Empty(t, got, "别的实例持有未过期的租约时认领不到")

	got, err = s.Claim(ctx, all, "inst-a", now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Len(t, got, 2, "自己可以续约")

	sts, err := s.Statuses(ctx, bot)
	require.NoError(t, err)
	require.Len(t, sts, 3, "只列钉钉 / 飞书 / 企业微信渠道")
	for _, st := range sts {
		assert.Equal(t, st.Kind != KindDingTalk, st.Running, "%s", st.Kind)
	}

	require.NoError(t, s.Release(ctx, []uuid.UUID{ids[KindWeCom]}, "inst-b"), "释放别人的租约无效果")
	got, err = s.Claim(ctx, []uuid.UUID{ids[KindWeCom]}, "inst-b", now.Add(time.Minute))
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, s.Release(ctx, []uuid.UUID{ids[KindWeCom]}, "inst-a"))
	got, err = s.Claim(ctx, []uuid.UUID{ids[KindWeCom]}, "inst-b", now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{ids[KindWeCom]}, got, "释放后别的实例可以认领")

	// 过期的租约可以被接管
	got, err = s.Claim(ctx, []uuid.UUID{ids[KindFeishu]}, "inst-c", now.Add(3*time.Minute).Add(time.Second))
	require.NoError(t, err)
	assert.Empty(t, got)
	s.now = func() time.Time { return now.Add(3 * time.Minute) }
	got, err = s.Claim(ctx, []uuid.UUID{ids[KindFeishu]}, "inst-c", now.Add(4*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{ids[KindFeishu]}, got)
}
