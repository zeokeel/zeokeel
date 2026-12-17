package platform

import (
	"testing"
	"time"

	"github.com/google/uuid"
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
