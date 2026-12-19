package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 离职清理（21.17.3，ADR-476）：员工停用后立即停止其助理任务（内容保留）；离职满 agent.offboard_retention_days（默认 30 天）
// 后删除个人助理内容（对话、任务、记忆、人设、定时任务、规则、授权令牌），agent_activity 保留；在职员工不受影响；重复执行无副作用。
func TestAgentOffboardPurge(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingAgentOffboardRetentionDays)
	ctx := context.Background()
	gone := e.seedUser(t, uniq("off_u"))
	stay := e.seedUser(t, uniq("off_s"))
	seed := func(user uuid.UUID) *Task {
		conv := e.seedAgentConversation(t, user)
		task := e.createAgentTask(t, user, conv)
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.agent_memory (id, user_id, kind, content, source, tokens, created_at, updated_at)
VALUES ($1, $2, 'fact', '喜欢简洁的回复', 'user', to_tsvector('simple', 'x'), now(), now())`, uuid.Must(uuid.NewV7()), user)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO platform.agent_profile (user_id, name, created_at, updated_at) VALUES ($1, '小助', now(), now())`, user)
			return err
		})
		return task
	}
	goneTask, stayTask := seed(gone), seed(stay)
	// 子任务把结论写进主任务黑板（created_by_task_id 指向子任务，外键不级联）：删除任务时不能因此失败
	child := e.createAgentTask(t, gone, goneTask.ConversationID, func(in *CreateTaskInput) { in.ParentTaskID = &goneTask.ID })
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.agent_blackboard (id, user_id, task_id, key, kind, value, created_by_task_id, created_at)
VALUES ($1, $2, $3, 'subtask:1', 'result', '{}'::jsonb, $4, now())`, uuid.Must(uuid.NewV7()), gone, goneTask.ID, child.ID)
		return err
	})
	count := func(user uuid.UUID) map[string]int {
		t.Helper()
		out := map[string]int{}
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			for name, q := range map[string]string{
				"conv":     `SELECT count(*) FROM platform.assistant_conversation WHERE user_id = $1`,
				"task":     `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`,
				"memory":   `SELECT count(*) FROM platform.agent_memory WHERE user_id = $1`,
				"profile":  `SELECT count(*) FROM platform.agent_profile WHERE user_id = $1`,
				"grant":    `SELECT count(*) FROM platform.agent_grant_token WHERE user_id = $1`,
				"activity": `SELECT count(*) FROM platform.agent_activity WHERE user_id = $1`,
			} {
				var n int
				if err := tx.QueryRow(ctx, q, user).Scan(&n); err != nil {
					return err
				}
				out[name] = n
			}
			return nil
		})
		return out
	}
	state := func(id uuid.UUID) TaskState {
		t.Helper()
		task, err := e.svc.GetTask(ctx, id)
		if err != nil {
			t.Fatalf("GetTask: %v", err)
		}
		return task.State
	}

	// 1) 停用当天：停止任务，内容保留
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.users SET status = 'disabled', left_at = now() WHERE id = $1`, gone)
		return err
	})
	res, err := e.svc.PurgeOffboardedAgentData(ctx)
	if err != nil {
		t.Fatalf("PurgeOffboardedAgentData: %v", err)
	}
	if res.TasksStopped < 1 || state(goneTask.ID) != TaskCancelled || state(stayTask.ID) != TaskQueued {
		t.Fatalf("停用后应只停止离职员工的任务：%+v gone=%s stay=%s", res, state(goneTask.ID), state(stayTask.ID))
	}
	if c := count(gone); c["conv"] != 1 || c["task"] != 2 || c["memory"] != 1 {
		t.Fatalf("保留期内内容不删：%v", c)
	}

	// 2) 离职满 30 天：删除个人助理内容；行为记录保留；在职员工不受影响
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.users SET left_at = now() - interval '31 days' WHERE id = $1`, gone)
		return err
	})
	if res, err = e.svc.PurgeOffboardedAgentData(ctx); err != nil || res.UsersPurged != 1 {
		t.Fatalf("应清理 1 名离职员工：%+v %v", res, err)
	}
	c := count(gone)
	for _, k := range []string{"conv", "task", "memory", "profile", "grant"} {
		if c[k] != 0 {
			t.Fatalf("离职满保留期后 %s 应删除：%v", k, c)
		}
	}
	if c["activity"] == 0 {
		t.Fatalf("agent_activity 不随离职清理删除：%v", c)
	}
	if s := count(stay); s["conv"] != 1 || s["task"] != 1 || s["memory"] != 1 || s["profile"] != 1 {
		t.Fatalf("在职员工不受影响：%v", s)
	}
	if res, err = e.svc.PurgeOffboardedAgentData(ctx); err != nil || res.UsersPurged != 0 {
		t.Fatalf("重复执行不应再清理：%+v %v", res, err)
	}

	// 3) 保留天数可设置：设为 60 天时 31 天前离职的员工不清理
	other := e.seedUser(t, uniq("off_k"))
	seed(other)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE platform.users SET status = 'disabled', left_at = now() - interval '31 days' WHERE id = $1`, other); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, '60', now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, SettingAgentOffboardRetentionDays)
		return err
	})
	if _, err := e.svc.PurgeOffboardedAgentData(ctx); err != nil {
		t.Fatalf("PurgeOffboardedAgentData: %v", err)
	}
	if c := count(other); c["conv"] != 1 {
		t.Fatalf("保留 60 天时不应清理：%v", c)
	}
}
