package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

func TestLatestSlot(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	last := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC) // 上海 11:00
	slot, ok, err := latestSlot("0 9 * * *", last, now, sh)
	if err != nil || !ok || !slot.Equal(time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("停机错过的触发只补最近一次，按应用时区: %v %v %v", slot, ok, err)
	}
	if _, ok, _ := latestSlot("0 9 * * *", slot, now, sh); ok {
		t.Fatal("已触发的计划时间不再触发")
	}
}

func (te *testEnv) scheduleState(t *testing.T, key string) (time.Time, bool) {
	t.Helper()
	var at time.Time
	found := true
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT last_fire_at FROM platform.schedule_state WHERE key = $1`, key).Scan(&at)
		if err == pgx.ErrNoRows {
			found = false
			return nil
		}
		return err
	})
	return at, found
}

func TestSchedulerFiresWorkflowCronOnce(t *testing.T) {
	te := newTestEnv(t)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.schedule_state`)
		return err
	})
	spec := `{"document": {"dsl": "1.1.0", "namespace": "` + te.app + `", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"},
	  "schedule": {"cron": "0 9 * * *"}, "do": [{"s": {"set": {"at": "${ input.scheduledAt }"}}}]}`
	te.publish(t, 1, wfResource("daily", "flw_d", spec))
	ctx := context.Background()
	sum := sha256.Sum256([]byte("0 9 * * * Asia/Shanghai"))
	key := "wf:" + te.app + ":flw_d:" + hex.EncodeToString(sum[:])[:8]
	t0 := time.Date(2026, 12, 8, 0, 30, 0, 0, time.UTC)
	if _, err := te.e.ScheduleOnce(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if at, ok := te.scheduleState(t, key); !ok || !at.Equal(t0) {
		t.Fatalf("新流程从当前时间开始计算: %v %v", at, ok)
	}
	// 停机两天后：只补最近一次
	t1 := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Go(func() {
			if _, err := te.e.ScheduleOnce(ctx, t1); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	jobs := te.jobs(t, KindWorkflowTrigger)
	if len(jobs) != 1 {
		t.Fatalf("应只入队一次: %d", len(jobs))
	}
	var p triggerPayload
	json.Unmarshal(jobs[0].Payload, &p)
	if p.ScheduledAt == nil || !p.ScheduledAt.Equal(time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", p)
	}
	if jobs[0].UniqueKey != key+":2026-12-10T01:00:00Z" {
		t.Fatal(jobs[0].UniqueKey)
	}
	te.runJobs(t, 5)
	if in := te.instances(t); len(in) != 1 || in[0].Status != FlowCompleted {
		t.Fatalf("%+v", in)
	}
}

func TestSchedulerSystemTasks(t *testing.T) {
	te := newTestEnv(t)
	ran := make(chan string, 10)
	te.e.AddSystemTask(SystemTask{Name: "probe", Cron: "*/10 * * * *", Run: func(context.Context) error { ran <- "probe"; return nil }})
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 1, 5, 0, 0, time.UTC)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.schedule_state; DELETE FROM platform.job WHERE kind = 'system.task'`)
		return err
	})
	te.e.ScheduleOnce(ctx, t0)
	te.e.ScheduleOnce(ctx, t0.Add(6*time.Minute))
	var n int
	var payload []byte
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.job WHERE kind = 'system.task' AND unique_key LIKE 'sys:probe:%'`).Scan(&n); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT payload FROM platform.job WHERE kind = 'system.task' AND unique_key = 'sys:probe:2026-12-10T01:10:00Z'`).Scan(&payload)
	})
	if n != 1 {
		t.Fatalf("%d", n)
	}
	// 内置任务全部登记（server.timezone 解释）
	names := map[string]bool{}
	for _, s := range te.e.SystemTasks() {
		names[s.Name] = true
	}
	for _, want := range []string{"idempotency_cleanup", "auth_cleanup", "quota_usage_cleanup", "record_share_cleanup", "outbox_job_cleanup", "partition_maintenance"} {
		if !names[want] {
			t.Fatalf("缺少内置任务 %s", want)
		}
	}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET app_key = $1, run_at = now() WHERE kind = 'system.task'`, te.app)
		return err
	})
	te.runJobs(t, 3)
	select {
	case <-ran:
	default:
		t.Fatal("系统任务未执行")
	}
}

func TestCleanupTasks(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	n := te.names
	// 测试用的应用幂等与共享表（迁移引擎创建）
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `CREATE TABLE `+n.SysSchema+`.idempotency (key text PRIMARY KEY, created_at timestamptz NOT NULL);
CREATE TABLE `+n.SysSchema+`.record_share (id uuid PRIMARY KEY, expires_at timestamptz);
GRANT SELECT, INSERT, UPDATE, DELETE ON `+n.SysSchema+`.idempotency, `+n.SysSchema+`.record_share TO `+n.RWRole)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+n.SysSchema+`.idempotency VALUES ('old', now() - interval '25 hours'), ('new', now());
INSERT INTO `+n.SysSchema+`.record_share VALUES (gen_random_uuid(), now() - interval '1 hour'), (gen_random_uuid(), NULL), (gen_random_uuid(), now() + interval '1 day');
INSERT INTO `+n.SysSchema+`.outbox (id, event, created_at, dispatched_at) VALUES
  (gen_random_uuid(), '{}', now() - interval '4 days', now() - interval '4 days'), (gen_random_uuid(), '{}', now() - interval '4 days', NULL)`)
		return err
	})
	// 平台表在共享部署中跨运行保留：本次运行的行用唯一的能力 ID、用户、键与确认 ID 标识（-count>1）
	tag := uuid.NewString()[:8]
	capID, quotaA, quotaB := "platform.x"+tag, uuid.New(), uuid.New()
	failA, failB := "user:a"+tag, "user:b"+tag
	c1, c2, c3 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	instLive, instGone := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
INSERT INTO platform.instance (id, hostname, version, roles, started_at, last_seen) VALUES
  ('`+instLive.String()+`', 'live', 'v', '{api}', now(), now() - interval '5 minutes'),
  ('`+instGone.String()+`', 'gone', 'v', '{api}', now() - interval '1 day', now() - interval '11 minutes');
INSERT INTO platform.idempotency (principal_id, client_id, capability_id, key, args_hash, status, created_at) VALUES
  (gen_random_uuid(), 'c', '`+capID+`', 'old', 'h', 'done', now() - interval '25 hours'),
  (gen_random_uuid(), 'c', '`+capID+`', 'new', 'h', 'done', now());
INSERT INTO platform.quota_usage (user_id, kind, day, used) VALUES ('`+quotaA.String()+`', 'export_rows', current_date - 31, 1), ('`+quotaB.String()+`', 'export_rows', current_date, 1);
INSERT INTO platform.login_failure VALUES ('`+failA+`', 3, now() - interval '25 hours', NULL), ('`+failB+`', 3, now(), NULL);
INSERT INTO platform.pending_confirmation (id, user_id, client_id, scopes, channel, capability_id, args, args_hash, risk, status, requires_reauth, created_at, expires_at, decided_at) VALUES
  ('`+c1.String()+`', gen_random_uuid(), 'c', '{}', 'ui', 'x', '{}', 'h', 'high', 'pending', false, now() - interval '20 minutes', now() - interval '10 minutes', NULL),
  ('`+c2.String()+`', gen_random_uuid(), 'c', '{}', 'ui', 'x', '{}', 'h', 'high', 'approved', false, now() - interval '20 minutes', now() + interval '1 minute', now() - interval '6 minutes'),
  ('`+c3.String()+`', gen_random_uuid(), 'c', '{}', 'ui', 'x', '{}', 'h', 'high', 'executed', false, now() - interval '30 hours', now() - interval '30 hours', now() - interval '25 hours')`)
		return err
	})
	for _, name := range []string{"idempotency_cleanup", "auth_cleanup", "quota_usage_cleanup", "record_share_cleanup", "outbox_job_cleanup"} {
		if err := te.e.RunSystemTask(ctx, name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	count := func(tx pgx.Tx, q string) int {
		var c int
		if err := tx.QueryRow(ctx, q).Scan(&c); err != nil {
			t.Fatal(q, err)
		}
		return c
	}
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if c := count(tx, `SELECT count(*) FROM `+n.SysSchema+`.idempotency`); c != 1 {
			t.Errorf("应用幂等 %d", c)
		}
		if c := count(tx, `SELECT count(*) FROM `+n.SysSchema+`.record_share`); c != 2 {
			t.Errorf("共享 %d", c)
		}
		if c := count(tx, `SELECT count(*) FROM `+n.SysSchema+`.outbox`); c != 1 {
			t.Errorf("outbox %d", c)
		}
		return nil
	})
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if c := count(tx, `SELECT count(*) FROM platform.idempotency WHERE capability_id = '`+capID+`'`); c != 1 {
			t.Errorf("平台幂等 %d", c)
		}
		if c := count(tx, `SELECT count(*) FROM platform.quota_usage WHERE kind = 'export_rows' AND user_id IN ('`+quotaA.String()+`', '`+quotaB.String()+`')`); c != 1 {
			t.Errorf("quota %d", c)
		}
		if c := count(tx, `SELECT count(*) FROM platform.login_failure WHERE key IN ('`+failA+`', '`+failB+`')`); c != 1 {
			t.Errorf("login_failure %d", c)
		}
		var s1, s2 string
		tx.QueryRow(ctx, `SELECT status FROM platform.pending_confirmation WHERE id = $1`, c1).Scan(&s1)
		tx.QueryRow(ctx, `SELECT status FROM platform.pending_confirmation WHERE id = $1`, c2).Scan(&s2)
		// 审计第十轮高 1：confirmation_stuck SQL 已移除；approved 超时由注入的 ConfirmCleanup（platform.CleanupConfirmations）
		// 按幂等表恢复/失败。本测试未注入钩子（纯 workflow 回退），approved 行保持 approved，不再被 SQL 直接置 failed。
		if s1 != "expired" || s2 != "approved" {
			t.Errorf("确认状态 %s %s（s2 应为 approved；恢复/失败由 ConfirmCleanup 负责）", s1, s2)
		}
		if c := count(tx, `SELECT count(*) FROM platform.pending_confirmation WHERE id = '`+c3.String()+`'`); c != 0 {
			t.Error("终态确认保留 24 小时后删除")
		}
		if c := count(tx, `SELECT count(*) FROM platform.instance WHERE id IN ('`+instLive.String()+`', '`+instGone.String()+`')`); c != 1 {
			t.Errorf("超过 10 分钟未上报的实例行应删除，余 %d", c)
		}
		_, err := tx.Exec(ctx, `DELETE FROM platform.instance WHERE id = '`+instLive.String()+`'`)
		return err
	})

	// 生产注入 ConfirmCleanup（cmd/zeokeel/wire_workflow.go → platform.CleanupConfirmations）后，approved 超时行经
	// auth_cleanup 定时任务收敛（无幂等记录 → failed；有 done 记录 → executed，见 platform 的 confirm_integration_test）。
	// 这里以等价钩子验证定时任务路径确实调用钩子并让 c2 收敛，而不是永久停在 approved。
	hookCalls := 0
	te.e.d.ConfirmCleanup = func(ctx context.Context) error {
		hookCalls++
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = 'failed', result = '{"error":"执行超时（进程中断）"}'
WHERE id = $1 AND status = 'approved' AND decided_at < now() - interval '5 minutes'`, c2)
			return err
		})
		return nil
	}
	t.Cleanup(func() { te.e.d.ConfirmCleanup = nil })
	if err := te.e.RunSystemTask(ctx, "auth_cleanup"); err != nil {
		t.Fatalf("auth_cleanup（注入钩子）: %v", err)
	}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var s2 string
		if err := tx.QueryRow(ctx, `SELECT status FROM platform.pending_confirmation WHERE id = $1`, c2).Scan(&s2); err != nil {
			return err
		}
		if hookCalls != 1 || s2 != "failed" {
			t.Errorf("注入 ConfirmCleanup 后 approved 超时应收敛为 failed：calls=%d status=%s", hookCalls, s2)
		}
		return nil
	})
}

func TestPartitionMaintenance(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// 调用日志属于网络日志（ADR-525）：默认保留 180 天，40 天前的分区保留，200 天前的删除
	recent := now.AddDate(0, 0, -40)
	recentName := "call_log_" + recent.Format("20060102")
	old := now.AddDate(0, 0, -200)
	oldName := "call_log_" + old.Format("20060102")
	// 过期分区
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		for _, d := range []time.Time{old, recent} {
			if err := store.EnsureDailyPartitions(ctx, tx, store.PlatformSchema, "call_log", d, 0); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 助理行为记录（ADR-476）：删掉第 3 个月的预建分区，由维护任务补建
	m3a := time.Date(now.Year(), now.Month()+3, 1, 0, 0, 0, 0, time.UTC)
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP TABLE IF EXISTS platform.agent_activity_`+m3a.Format("200601"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := te.e.RunSystemTask(ctx, "partition_maintenance"); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		var ok bool
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok)
		})
		return ok
	}
	if exists("platform." + oldName) {
		t.Fatal("过期分区应删除")
	}
	if !exists("platform." + recentName) {
		t.Fatal("调用日志默认保留 180 天，40 天前的分区不应删除（ADR-525）")
	}
	future := now.AddDate(0, 0, 7)
	if !exists("platform.call_log_" + future.Format("20060102")) {
		t.Fatal("应预建未来 7 天分区")
	}
	m3 := time.Date(now.Year(), now.Month()+3, 1, 0, 0, 0, 0, time.UTC)
	if !exists("platform.audit_" + m3.Format("200601")) {
		t.Fatal("应预建未来 3 个月审计分区")
	}
	if !exists("platform.agent_activity_" + m3.Format("200601")) {
		t.Fatal("应预建未来 3 个月助理行为记录分区（ADR-476）")
	}
}

// 网络日志（ADR-525）：出网记录纳入每日分区维护；有兜底分区的表也能删除过期分区；
// 保留天数设置低于 180 天时按 180 天执行；所有分区表都有兜底分区。
func TestPartitionMaintenanceNetworkLogs(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	month := func(k int) time.Time {
		return time.Date(now.Year(), now.Month()+time.Month(k), 1, 0, 0, 0, 0, time.UTC)
	}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, k := range []string{"audit.retention_days", "agent.activity_retention_days"} {
			if err := store.PutSetting(ctx, tx, k, 30, "", now); err != nil {
				return err
			}
		}
		return nil
	})
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		for _, tbl := range []string{"audit", "agent_activity", "sandbox_egress"} {
			for _, k := range []int{-9, -3} {
				if err := store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, tbl, month(k), 0); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `DROP TABLE IF EXISTS platform.sandbox_egress_`+month(3).Format("200601"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := te.e.RunSystemTask(ctx, "partition_maintenance"); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		var ok bool
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok)
		})
		return ok
	}
	for _, tbl := range []string{"audit", "agent_activity", "sandbox_egress"} {
		if exists("platform." + tbl + "_" + month(-9).Format("200601")) {
			t.Errorf("%s：9 个月前的分区应删除", tbl)
		}
		if !exists("platform." + tbl + "_" + month(-3).Format("200601")) {
			t.Errorf("%s：保留天数不得低于 180 天，3 个月前的分区不应删除", tbl)
		}
		if !exists("platform." + tbl + "_default") {
			t.Errorf("%s 应有兜底分区", tbl)
		}
	}
	if !exists("platform.sandbox_egress_" + month(3).Format("200601")) {
		t.Error("应预建未来 3 个月出网记录分区")
	}
	if !exists("platform.call_log_default") {
		t.Error("调用日志应有兜底分区")
	}
}

// 单项调度失败（这里用含 NUL 字节的键让数据库报错并中止当前语句）只跳过该项：其他项照常入队，整轮不回滚。
func TestSchedulerSkipsFailingItem(t *testing.T) {
	te := newTestEnv(t)
	te.e.AddSystemTask(SystemTask{Name: "bad\x00task", Cron: "*/10 * * * *", Run: func(context.Context) error { return nil }})
	te.e.AddSystemTask(SystemTask{Name: "probe2", Cron: "*/10 * * * *", Run: func(context.Context) error { return nil }})
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 1, 5, 0, 0, time.UTC)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.schedule_state; DELETE FROM platform.job WHERE kind = 'system.task'`)
		return err
	})
	if _, err := te.e.ScheduleOnce(ctx, t0); err != nil {
		t.Fatalf("单项失败不应让整轮失败: %v", err)
	}
	if _, ok := te.scheduleState(t, "sys:probe2"); !ok {
		t.Fatal("其他项的调度状态应已写入")
	}
	fired, err := te.e.ScheduleOnce(ctx, t0.Add(6*time.Minute))
	if err != nil {
		t.Fatalf("单项失败不应让整轮失败: %v", err)
	}
	if fired == 0 {
		t.Fatal("其他项应照常触发")
	}
	var n int
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.job WHERE kind = 'system.task' AND unique_key = 'sys:probe2:2026-12-10T01:10:00Z'`).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("probe2 应入队一次: %d", n)
	}
}

// 启动时预建分区（ADR-525）：EnsurePartitions 只补建分区、不删除；RunScheduler 启动时先执行一次。
func TestEnsurePartitionsOnStart(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	futureTime := time.Date(now.Year(), now.Month()+3, 1, 0, 0, 0, 0, time.UTC)
	future := futureTime.Format("200601")
	old := time.Date(now.Year(), now.Month()-12, 1, 0, 0, 0, 0, time.UTC)
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		if err := store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, "sandbox_egress", old, 0); err != nil {
			return err
		}
		// 共享测试库的建库时间可能早于当前月（跨月时预建的未来分区不覆盖 future）：先确保它存在再删，
		// 否则 DROP 不存在的表会失败，也测不到 EnsurePartitions 补建。
		if err := store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, "sandbox_egress", futureTime, 0); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DROP TABLE platform.sandbox_egress_`+future+`; DROP TABLE platform.call_log_default`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := te.e.EnsurePartitions(ctx); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		var ok bool
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok)
		})
		return ok
	}
	if !exists("platform.sandbox_egress_"+future) || !exists("platform.call_log_default") {
		t.Fatal("启动时应补建未来分区与兜底分区")
	}
	if !exists("platform.sandbox_egress_" + old.Format("200601")) {
		t.Fatal("启动时只补建、不删除过期分区")
	}
}

// 网络日志保留天数设为 0 表示永久保留（ADR-525）：过期分区不删除。
func TestPartitionMaintenanceKeepForever(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := time.Date(now.Year()-2, now.Month(), 1, 0, 0, 0, 0, time.UTC)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := store.PutSetting(ctx, tx, "audit.retention_days", 0, "", now); err != nil {
			return err
		}
		// 设置校验接受 0.0 这类整数值的小数写法，jsonb 原样保存：也按 0（永久）处理，不能回落到默认值
		_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('call_log.retention_days', '0.0'::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
		return err
	})
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		if err := store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, "audit", old, 0); err != nil {
			return err
		}
		return store.EnsureDailyPartitions(ctx, tx, store.PlatformSchema, "call_log", old, 0)
	}); err != nil {
		t.Fatal(err)
	}
	if err := te.e.RunSystemTask(ctx, "partition_maintenance"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"platform.audit_" + old.Format("200601"), "platform.call_log_" + old.Format("20060102")} {
		var ok bool
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok)
		})
		if !ok {
			t.Errorf("保留天数为 0（永久）时不应删除 %s", name)
		}
	}
}

// 运行记录表（ADR-530）按 retention.records_days 删除整月过期的分区（不少于 30 天；0 = 永久保留）。
func TestPartitionMaintenanceRunRecords(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := time.Date(now.Year()-1, now.Month(), 1, 0, 0, 0, 0, time.UTC)
	recent := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, "retention.records_days", 40, "", now)
	})
	tables := []string{"notification", "connector_call", "sandbox_exec_result", "user_runtime_event", "agent_auto_rule_hit"}
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		for _, tbl := range tables {
			if err := store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, tbl, old, 0); err != nil {
				return err
			}
			if err := store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, tbl, recent, 0); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := te.e.RunSystemTask(ctx, "partition_maintenance"); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		var ok bool
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok)
		})
		return ok
	}
	for _, tbl := range tables {
		if exists("platform." + tbl + "_" + old.Format("200601")) {
			t.Errorf("%s：超过保留天数的分区应删除", tbl)
		}
		if !exists("platform." + tbl + "_" + recent.Format("200601")) {
			t.Errorf("%s：保留期内的分区不应删除", tbl)
		}
	}
}
