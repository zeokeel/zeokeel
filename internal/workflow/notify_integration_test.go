package workflow

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

type fakeMailer struct {
	mu   sync.Mutex
	sent [][]string
}

func (m *fakeMailer) Send(_ context.Context, to []string, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, append([]string{subject}, to...))
	return nil
}

func TestNotifyDeliverOnceWithEmail(t *testing.T) {
	te := newTestEnv(t)
	mailer := &fakeMailer{}
	te.deps.Mailer = mailer
	te.rebuild(t)
	u1, u2 := uuid.New(), uuid.New()
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at) VALUES
($1, $3, 'A', $4, 'active', now(), now()), ($2, $5, 'B', NULL, 'active', now(), now())`, u1, u2, "u"+u1.String()[:8], u1.String()[:8]+"@example.com", "u"+u2.String()[:8])
		return err
	})
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1, u2}, Kind: NotifyApproval, Title: "待审批", Email: true}, "n1")
	})
	te.runJobs(t, 3)
	// 重放：通知与邮件都不重复
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'queued', run_at = now() WHERE kind = 'notify.deliver' AND app_key = $1`, te.app)
		return err
	})
	te.runJobs(t, 3)
	var n int
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.notification WHERE user_id IN ($1, $2)`, u1, u2).Scan(&n)
	})
	if n != 2 {
		t.Fatalf("每人一条站内通知: %d", n)
	}
	if len(mailer.sent) != 1 || len(mailer.sent[0]) != 2 || mailer.sent[0][1] != u1.String()[:8]+"@example.com" {
		t.Fatalf("邮件只发一次、只发给有邮箱的用户: %v", mailer.sent)
	}
}

func TestJobFinalFailureNotifiesCreator(t *testing.T) {
	te := newTestEnv(t)
	owner := uuid.New()
	j := &queue.Job{ID: uuid.New(), Kind: "data.import", AppKey: te.app, CreatedBy: owner}
	te.e.NotifyJobFailure(context.Background(), j, errors.New("文件格式错误"))
	te.e.NotifyJobFailure(context.Background(), j, errors.New("文件格式错误"))
	te.runJobs(t, 3)
	var n int
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'system'`, owner).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("%d", n)
	}
}

// TestJobFinalFailureNotifiesBusinessText：系统任务最终失败只通知平台管理员，通知用业务语言，
// 不含 SQL 原文与内部任务类型（ADR-040/041、ADR-102）；原文只在任务记录与日志中。
func TestJobFinalFailureNotifiesBusinessText(t *testing.T) {
	te := newTestEnv(t)
	admin := uuid.New()
	te.dir.padmins = []uuid.UUID{admin}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.app SET name = '固定资产台账' WHERE key = $1`, te.app)
		return err
	})
	j := &queue.Job{ID: uuid.New(), Kind: "system.task", AppKey: te.app + "@test", CreatedBy: uuid.MustParse(store.SystemUserID)}
	te.e.NotifyJobFailure(context.Background(), j, errors.New("asset@test: ERROR: column t.kind does not exist (SQLSTATE 42703)"))
	te.runJobs(t, 3)
	var title, body string
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT title, coalesce(body, '') FROM platform.notification WHERE user_id = $1 AND kind = 'system'`, admin).Scan(&title, &body)
	})
	for _, bad := range []string{"system.task", "SQLSTATE", "column", "ERROR"} {
		if strings.Contains(title+body, bad) {
			t.Fatalf("通知含内部内容 %q：%s / %s", bad, title, body)
		}
	}
	if !strings.Contains(title, "系统定时维护") || !strings.Contains(body, "测试版") || !strings.Contains(body, j.ID.String()[:8]) {
		t.Fatalf("通知应写明任务业务名、测试版与任务编号：%s / %s", title, body)
	}
	// 正文写应用名称，不写应用标识（ADR-140）
	if !strings.Contains(body, "应用「固定资产台账」（测试版）") || strings.Contains(body, "应用 "+te.app) {
		t.Fatalf("通知正文应使用应用名称：%s", body)
	}
}

// TestJobFinalFailureCreatorSeesBusinessError：用户任务失败通知提交人；业务错误（contract.Error）给出原因，内部错误不暴露原文。
func TestJobFinalFailureCreatorSeesBusinessError(t *testing.T) {
	te := newTestEnv(t)
	owner := uuid.New()
	j := &queue.Job{ID: uuid.New(), Kind: "data.import", AppKey: te.app, CreatedBy: owner}
	te.e.NotifyJobFailure(context.Background(), j, contract.Errorf(contract.CodeValidationFailed, "第 3 行缺少客户名称"))
	j2 := &queue.Job{ID: uuid.New(), Kind: "data.export", AppKey: te.app, CreatedBy: owner}
	te.e.NotifyJobFailure(context.Background(), j2, errors.New("ERROR: relation x does not exist (SQLSTATE 42P01)"))
	te.runJobs(t, 3)
	got := map[string]string{}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT title, coalesce(body, '') FROM platform.notification WHERE user_id = $1 AND kind = 'system'`, owner)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a, b string
			if err := rows.Scan(&a, &b); err != nil {
				return err
			}
			got[a] = b
		}
		return rows.Err()
	})
	if len(got) != 2 {
		t.Fatalf("%v", got)
	}
	for title, body := range got {
		switch {
		case strings.Contains(title, "导入数据"):
			if !strings.Contains(body, "第 3 行缺少客户名称") {
				t.Fatalf("业务错误应告知原因：%s", body)
			}
		case strings.Contains(title, "导出数据"):
			if strings.Contains(body, "SQLSTATE") || strings.Contains(body, "relation") {
				t.Fatalf("内部错误不暴露原文：%s", body)
			}
		default:
			t.Fatalf("标题应为业务名：%s", title)
		}
	}
}
