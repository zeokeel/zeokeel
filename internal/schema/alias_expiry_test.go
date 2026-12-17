package schema_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// snapshotAliases 返回当前快照的原因与客户表的别名数。
func (a *svcApp) snapshotAliases() (string, int) {
	a.t.Helper()
	var reason string
	var raw []byte
	a.query(`SELECT s.reason, s.model FROM `+a.names.SysSchema+`.schema_snapshot s JOIN `+a.names.SysSchema+
		`.current_state c ON c.snapshot_no = s.snapshot_no`, []any{&reason, &raw})
	var m physical.Model
	if err := json.Unmarshal(raw, &m); err != nil {
		a.t.Fatal(err)
	}
	return reason, len(m.Tables[st.CustomerID].Aliases)
}

// 别名期满清理（第 6.5 节第 5 条、第 11.6 节）：别名只在快照元数据中，期满后由定时任务写入新快照
// （reason = alias_expiry，发 snapshot_changed 使注册表重建）；未期满或有迁移进行中时不动。
func TestExpireAliases(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	a.publish(st.Join(st.Application, st.Replace(st.Customer, "name: customer\n", "name: client\n")), schema.PublishOptions{})
	if _, n := a.snapshotAliases(); n != 1 {
		t.Fatalf("改名后别名数 = %d", n)
	}
	res, err := a.svc.ExpireAliases(ctx, a.key)
	if err != nil || res.Removed != 0 {
		t.Fatalf("未期满不清理: %+v %v", res, err)
	}
	a.now = a.now.Add(31 * 24 * time.Hour)
	// 有迁移进行中：跳过（下次再试）。
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key,
		st.Join(st.Application, st.Replace(st.Customer, "name: customer\n", "name: client\n")+phoneField))))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := a.svc.Publish(ctx, a.key, a.actor, saved.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := a.svc.ExpireAliases(ctx, a.key); err != nil || !res.Skipped {
		t.Fatalf("迁移进行中应跳过: %+v %v", res, err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err != nil {
		t.Fatal(err)
	}
	// 上面的发布已按期满去掉别名；手工把别名放回快照，模拟 "期满后没有再发布" 的应用。
	a.exec(`UPDATE ` + a.names.SysSchema + `.schema_snapshot SET model = jsonb_set(model, '{tables,` + st.CustomerID +
		`,aliases}', '[{"name":"customer","until":"2000-01-01T00:00:00Z"}]') WHERE snapshot_no = (SELECT snapshot_no FROM ` +
		a.names.SysSchema + `.current_state)`)
	res, err = a.svc.ExpireAliases(ctx, a.key)
	if err != nil || res.Removed != 1 || res.SnapshotNo == 0 {
		t.Fatalf("期满应清理: %+v %v", res, err)
	}
	if reason, n := a.snapshotAliases(); reason != "alias_expiry" || n != 0 {
		t.Fatalf("清理后快照 = %s %d", reason, n)
	}
	if res, err := a.svc.ExpireAliases(ctx, a.key); err != nil || res.Removed != 0 {
		t.Fatalf("再次执行应无变化: %+v %v", res, err)
	}
	a.assertNoDrift()
	// 定时任务处理器：按 payload 中的应用执行。
	if err := a.svc.HandleAliasExpiryJob(ctx, []byte(`{"app":"`+a.key+`"}`)); err != nil {
		t.Fatal(err)
	}
}
