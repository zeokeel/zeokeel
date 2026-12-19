package platform

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/store"
)

func TestSystemStatus(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) { d.Version = "1.2.3" })
	inst := uuid.Must(uuid.NewV7())
	stale := uuid.Must(uuid.NewV7())
	gone := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.instance (id, hostname, version, roles, started_at, last_seen, loaded) VALUES
 ($1, 'node-a', '1.2.3', '{api,worker}', now(), now(), '{"crm": 3}'), ($2, 'node-b', '1.2.2', '{api}', now() - interval '1 hour', now() - interval '5 minutes', '{}'),
 ($3, 'node-gone', '1.2.1', '{api,worker}', now() - interval '1 day', now() - interval '2 hours', '{}')`, inst, stale, gone)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.instance WHERE id IN ($1, $2, $3)`, inst, stale, gone) })
	e.seedJob(t, e.admin.UserID, "failed", "")

	st := e.mustInvoke(t, e.admin, "platform.system.status", nil)
	if st["version"] != "1.2.3" {
		t.Fatalf("version: %v", st)
	}
	alive := map[string]bool{}
	for _, it := range st["instances"].([]any) {
		m := it.(map[string]any)
		alive[m["hostname"].(string)] = m["alive"].(bool)
	}
	if !alive["node-a"] || alive["node-b"] {
		t.Fatalf("实例存活按 last_seen 判定（30 秒）: %v", alive)
	}
	if _, ok := alive["node-gone"]; ok {
		t.Fatalf("超过 10 分钟未上报的实例视为已退出，不列出: %v", alive)
	}
	db := st["database"].(map[string]any)
	if db["serverVersion"] == "" || db["schemaVersion"].(float64) <= 0 {
		t.Fatalf("database: %v", db)
	}
	jobs := st["jobs"].([]any)
	found := false
	for _, j := range jobs {
		m := j.(map[string]any)
		found = found || (m["queue"] == "import" && m["failed24h"].(float64) >= 1)
	}
	if !found {
		t.Fatalf("jobs: %v", jobs)
	}
	if _, err := time.Parse(time.RFC3339Nano, st["checkedAt"].(string)); err != nil {
		t.Fatal(err)
	}
	if st["apps"] == nil {
		t.Fatal("apps")
	}
}

// 系统状态的运维检查（ADR-481，补 ADR-474 第 8 项）：注入的 doctor 检查（sandbox_rootfs / disk_space / queue_health）
// 与近 24 小时最终失败的任务（类型、失败时间、last_error 截断）出现在 health.ops。
func TestSystemStatusOpsChecks(t *testing.T) {
	long := strings.Repeat("错", 600)
	e := newTestEnv(t, func(d *Deps) {
		d.OpsChecks = func(ctx context.Context) []store.Check {
			return []store.Check{
				{ID: "sandbox_rootfs", Name: "沙箱基础镜像存在", Status: store.StatusOK, Message: "基础镜像 abc"},
				{ID: "disk_space", Name: "数据目录磁盘剩余空间", Status: store.StatusWarning, Message: "剩余空间不足", Details: []string{"数据目录 /var：剩余 1.0 GiB（2.0%）"}},
				{ID: "queue_health", Name: "任务队列健康", Status: store.StatusOK},
			}
		}
	})
	id := e.seedJob(t, e.admin.UserID, "failed", "")
	e.exec(t, `UPDATE platform.job SET last_error = $2 WHERE id = $1`, id, long)
	old := e.seedJob(t, e.admin.UserID, "failed", "")
	e.exec(t, `UPDATE platform.job SET finished_at = now() - interval '2 days' WHERE id = $1`, old)

	st := e.mustInvoke(t, e.admin, "platform.system.status", nil)
	h, _ := st["health"].(map[string]any)
	ops, _ := h["ops"].(map[string]any)
	if ops == nil {
		t.Fatalf("health.ops 缺失: %v", h)
	}
	checks := ops["checks"].([]any)
	if len(checks) != 3 {
		t.Fatalf("checks = %v", checks)
	}
	disk := checks[1].(map[string]any)
	if disk["id"] != "disk_space" || disk["status"] != "warning" || len(disk["details"].([]any)) != 1 {
		t.Fatalf("disk_space = %v", disk)
	}
	var mine map[string]any
	for _, j := range ops["failedJobs"].([]any) {
		m := j.(map[string]any)
		if m["id"] == old.String() {
			t.Fatal("超过 24 小时的失败任务不列出")
		}
		if m["id"] == id.String() {
			mine = m
		}
	}
	if mine == nil || mine["kind"] != "data.import" || mine["queue"] != "import" || mine["finishedAt"] == nil {
		t.Fatalf("失败任务 = %v", ops["failedJobs"])
	}
	if le := mine["lastError"].(string); utf8.RuneCountInString(le) > 301 || !strings.HasPrefix(le, "错错") {
		t.Fatalf("lastError 应截断到 300 字: %d", utf8.RuneCountInString(le))
	}
}

// 未注入检查时 ops 只有失败任务（checks 为空数组）。
func TestSystemStatusOpsWithoutChecks(t *testing.T) {
	e := newTestEnv(t)
	st := e.mustInvoke(t, e.admin, "platform.system.status", nil)
	ops := st["health"].(map[string]any)["ops"].(map[string]any)
	if c, ok := ops["checks"].([]any); !ok || len(c) != 0 {
		t.Fatalf("checks = %v", ops["checks"])
	}
}
