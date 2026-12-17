package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ADR-093：notify.deliver 按接收人的通知偏好决定是否发邮件、推送 IM；站内通知总是写入。
func TestNotifyRespectsPreferences(t *testing.T) {
	te := newTestEnv(t)
	mailer := &fakeMailer{}
	te.deps.Mailer = mailer
	v := newIMVendor(t)
	off, emailOnly, def := uuid.New(), uuid.New(), uuid.New()
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for i, u := range []uuid.UUID{off, emailOnly, def} {
			name := "np" + u.String()[:8]
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at)
VALUES ($1, $2, $2, $3, 'active', now(), now())`, u, name, name+"@example.com"); err != nil {
				return err
			}
			_ = i
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.notify_pref (user_id, kind, channels) VALUES ($1, 'approval', '{}'), ($2, 'approval', '{email}')`,
			off, emailOnly)
		return err
	})
	te.withIM(t, v, IMTarget{IdPID: "idp-we", Kind: "wecom", ClientID: "ww-corp", AgentID: "1", Secret: "s", Kinds: []string{NotifyApproval},
		Users: map[uuid.UUID]string{off: "Off", emailOnly: "Mail", def: "Def"}})

	// 发送方不要求邮件：有偏好 email 的人仍收到邮件；IM 只推给偏好（或默认）包含 im 的人
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{off, emailOnly, def}, Kind: NotifyApproval, Title: "待审批"}, "np1")
	})
	te.runJobs(t, 5)
	if len(mailer.sent) != 1 || len(mailer.sent[0]) != 2 || !strings.HasPrefix(mailer.sent[0][1], "np"+emailOnly.String()[:8]) {
		t.Fatalf("邮件: %v", mailer.sent)
	}
	sends := v.all()
	if len(sends) != 1 || sends[0]["touser"] != "Def" {
		t.Fatalf("IM: %v", sends)
	}
	if n := te.countPlatform(t, `SELECT count(*) FROM platform.notification WHERE user_id = ANY($1)`, []uuid.UUID{off, emailOnly, def}); n != 3 {
		t.Fatalf("站内通知总是写入: %d", n)
	}

	// 发送方要求邮件：没有偏好记录的人按旧规则收到邮件；偏好关闭邮件的人不收
	mailer.sent = nil
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{off, emailOnly, def}, Kind: NotifyApproval, Title: "待审批 2",
			Email: true}, "np2")
	})
	te.runJobs(t, 5)
	if len(mailer.sent) != 1 || len(mailer.sent[0]) != 3 {
		t.Fatalf("邮件（发送方要求）: %v", mailer.sent)
	}
	for _, to := range mailer.sent[0][1:] {
		if strings.HasPrefix(to, "np"+off.String()[:8]) {
			t.Fatalf("偏好关闭邮件的人不应收到: %v", mailer.sent)
		}
	}
}
