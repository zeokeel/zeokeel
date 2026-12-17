package platform

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 修改 search.custom_words 时在同一事务中为每个 active 应用入队检索重建（第 13.2.1 节、ADR-057）。
func TestSettingsUpdateCustomWordsEnqueuesReindex(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	e.isolateSettings(t, SettingSearchCustomWords, "site.name")
	active, stopped := appKey(), appKey()
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, 'x', 'active', $3, now())`,
		uuid.Must(uuid.NewV7()), active, contract.SystemUserID)
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, 'x', 'deleted', $3, now())`,
		uuid.Must(uuid.NewV7()), stopped, contract.SystemUserID)
	jobs := func(app string) int {
		return e.count(t, `SELECT count(*) FROM platform.job WHERE kind = $1 AND app_key = $2 AND status = 'queued' AND queue = 'backfill'`,
			SearchReindexJobKind, app)
	}

	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingSearchCustomWords, "value": []string{"泽珂云"}})
	if n := jobs(active); n != 1 {
		t.Fatalf("active 应用应入队 1 个重建任务，实际 %d", n)
	}
	if n := jobs(stopped); n != 0 {
		t.Fatalf("非 active 应用不入队，实际 %d", n)
	}
	// 排队中的任务去重（unique_key）；批量形式同样入队
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"values": map[string]any{SettingSearchCustomWords: []string{"泽珂云", "华东大区"}}})
	if n := jobs(active); n != 1 {
		t.Fatalf("排队中的重建任务不重复，实际 %d", n)
	}
	e.exec(t, `DELETE FROM platform.job WHERE kind = $1 AND app_key = $2`, SearchReindexJobKind, active)
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"values": map[string]any{SettingSearchCustomWords: []string{"华东大区"}}})
	if n := jobs(active); n != 1 {
		t.Fatalf("批量修改也入队，实际 %d", n)
	}
	// 其他设置不入队
	e.exec(t, `DELETE FROM platform.job WHERE kind = $1 AND app_key = $2`, SearchReindexJobKind, active)
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "site.name", "value": "测试站点"})
	if n := jobs(active); n != 0 {
		t.Fatalf("其他设置不入队，实际 %d", n)
	}
}
