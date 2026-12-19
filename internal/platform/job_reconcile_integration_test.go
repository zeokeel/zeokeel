package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 知识库整理的业务行与后台任务对账（ADR-474）：任务已 failed / 不存在时，queued / running 的整理行改为 failed 并写原因，
// 之后的导入不再合并到孤儿行而是重新排队；任务仍在排队的行不动。
func TestReconcileKBCompileOrphans(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm := principal(f.kbAdmin)
	ctx := context.Background()

	// 孤儿 1：排队中，任务已失败（认领事务出错且重试用尽）。
	a := uuid.MustParse(e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID})["id"].(string))
	e.exec(t, `UPDATE platform.job SET status = 'failed', finished_at = now() WHERE id = (SELECT job_id FROM platform.kb_compile WHERE id = $1)`, a)
	// 未对账前：新的整理请求合并到孤儿行。
	if again := e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID}); again["id"] != a.String() {
		t.Fatalf("对账前应合并到排队中的行: %v", again["id"])
	}
	n, err := e.svc.CountJobRowOrphans(ctx)
	if err != nil || n < 1 {
		t.Fatalf("对账前不一致数: %d %v", n, err)
	}
	fixed, err := e.svc.ReconcileJobRows(ctx)
	if err != nil || fixed < 1 {
		t.Fatalf("对账: %d %v", fixed, err)
	}
	var st, msg string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, error FROM platform.kb_compile WHERE id = $1`, a).Scan(&st, &msg)
	})
	if st != "failed" || msg == "" {
		t.Fatalf("孤儿行应改为 failed 并写原因: %s %q", st, msg)
	}
	// 对账后：重新排队得到新行与新任务。
	b := uuid.MustParse(e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID})["id"].(string))
	if b == a {
		t.Fatal("对账后应重新排队")
	}
	if e.count(t, `SELECT count(*) FROM platform.job j JOIN platform.kb_compile c ON c.job_id = j.id WHERE c.id = $1 AND j.status = 'queued'`, b) != 1 {
		t.Fatal("新整理应有排队中的任务")
	}

	// 孤儿 2：进程崩溃后停在 running，任务已被回收为 failed；孤儿 3：任务不存在。
	e.exec(t, `UPDATE platform.kb_compile SET status = 'running', started_at = now() WHERE id = $1`, b)
	e.exec(t, `UPDATE platform.job SET status = 'failed', finished_at = now() WHERE id = (SELECT job_id FROM platform.kb_compile WHERE id = $1)`, b)
	c := uuid.MustParse(e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID})["id"].(string))
	e.exec(t, `DELETE FROM platform.job WHERE id = (SELECT job_id FROM platform.kb_compile WHERE id = $1)`, c)
	// 正常行：任务仍在排队（另一个库）。
	f2 := e.mustInvoke(t, e.admin, "platform.kb.create", map[string]any{"name": uniq("另一库")})["id"]
	d := uuid.MustParse(e.mustInvoke(t, e.admin, "platform.kb.compile.start", map[string]any{"kbId": f2})["id"].(string))

	if _, err := e.svc.ReconcileJobRows(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]string{b: "failed", c: "failed", d: "queued"} {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT status FROM platform.kb_compile WHERE id = $1`, id).Scan(&st)
		})
		if st != want {
			t.Fatalf("整理 %s 状态 %s，期望 %s", id, st, want)
		}
	}
	// 已被对账改为 failed 的行，迟到的任务执行不再认领。
	res, err := kbRunJob(t, e, b)
	if err != nil || string(res) != `{"status":"failed"}` {
		t.Fatalf("迟到的任务: %s %v", res, err)
	}
}

// 离职交接的业务行与后台任务对账：任务已最终失败时交接改为 failed，同一人可以重新发起交接。
func TestReconcileHandoverOrphans(t *testing.T) {
	fh := newFakeHandover()
	e := newTestEnv(t, func(d *Deps) { d.Handover = fh })
	from, to := e.seedUser(t, uniq("rc_from")), e.seedUser(t, uniq("rc_to"))
	app := e.newAppWithSysTables(t)
	start := func() (uuid.UUID, uuid.UUID, error) {
		res, err := e.invoke(t, e.admin, "platform.user.handover", map[string]any{"userId": from, "toUserId": to, "apps": []string{app}})
		if err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		out := mustJSON(t, res.Value)
		return uuid.MustParse(out["id"].(string)), uuid.MustParse(out["jobId"].(string)), nil
	}
	hid, jobID, err := start()
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.handover SET status = 'running' WHERE id = $1`, hid)
	e.exec(t, `UPDATE platform.job SET status = 'failed', finished_at = now(), last_error = '租约过期（实例中断）' WHERE id = $1`, jobID)
	if _, _, err := start(); err == nil {
		t.Fatal("对账前应提示交接正在进行")
	}
	if _, err := e.svc.ReconcileJobRows(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.count(t, `SELECT count(*) FROM platform.handover WHERE id = $1 AND status = 'failed' AND finished_at IS NOT NULL`, hid) != 1 {
		t.Fatal("孤儿交接应改为 failed")
	}
	if _, _, err := start(); err != nil {
		t.Fatalf("对账后应可重新发起: %v", err)
	}
}
