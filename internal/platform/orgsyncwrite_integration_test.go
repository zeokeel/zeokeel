package platform

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// seedSyncIdP 直接插入一个启用的 IdP（sync 为 JSON 文本，可为空串表示 NULL）。
func (e *testEnv) seedSyncIdP(t *testing.T, config, secret, sync string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	var sec, sy *string
	if secret != "" {
		sec = &secret
	}
	if sync != "" {
		sy = &sync
	}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.idp (id, kind, name, config, secret, enabled, sync) VALUES ($1, 'oidc', $2, $3, $4, true, $5)`,
			id, uniq("idp"), config, sec, sy)
		return err
	})
	return id
}

func (e *testEnv) syncAudits(t *testing.T, capID string, id uuid.UUID) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = $1 AND user_id = $2 AND args->>'source' = 'org_sync'
AND (args->>'id' = $3 OR result_summary->>'id' = $3)`, capID, contract.SystemUserID, id.String())
}

func TestSyncDepartmentsWriteClosureAndAudit(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	prefix := uniq("tsync") + ":"
	root, err := e.svc.SyncCreateDepartment(ctx, SyncDept{Code: prefix + "1", Name: "总部", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.svc.SyncCreateDepartment(ctx, SyncDept{Code: prefix + "2", Name: "研发", ParentID: &root, Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 1`, root, child); n != 1 {
		t.Fatalf("部门闭包未写入: %d", n)
	}
	if n := e.syncAudits(t, "platform.department.create", child); n != 1 {
		t.Fatalf("新建部门审计 = %d", n)
	}
	leader := e.seedUser(t, uniq("leader"))
	// 更新：改名、移到根、设置负责人。
	if err := e.svc.SyncUpdateDepartment(ctx, child, SyncDept{Code: prefix + "2", Name: "研发中心", Sort: 3, LeaderID: &leader}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department WHERE id = $1 AND name = '研发中心' AND parent_id IS NULL AND sort = 3 AND leader_id = $2`, child, leader); n != 1 {
		t.Fatal("部门未更新")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department_closure WHERE ancestor_id = $1 AND descendant_id = $2`, root, child); n != 0 {
		t.Fatal("移动后闭包未重算")
	}
	// 归档后再更新恢复为 active。
	if err := e.svc.SyncArchiveDepartment(ctx, child); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department WHERE id = $1 AND status = 'archived'`, child); n != 1 {
		t.Fatal("未归档")
	}
	if n := e.syncAudits(t, "platform.department.archive", child); n != 1 {
		t.Fatalf("归档审计 = %d", n)
	}
	if err := e.svc.SyncUpdateDepartment(ctx, child, SyncDept{Code: prefix + "2", Name: "研发中心", ParentID: &root, Sort: 3}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.department WHERE id = $1 AND status = 'active' AND parent_id = $2 AND leader_id IS NULL`, child, root); n != 1 {
		t.Fatal("未恢复为 active")
	}
	// 下面还有未归档的下级部门时拒绝归档。
	if err := e.svc.SyncArchiveDepartment(ctx, root); err == nil {
		t.Fatal("有下级部门时应拒绝归档")
	}
	st, err := e.svc.LoadSyncState(ctx, uuid.Must(uuid.NewV7()), prefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Departments) != 2 {
		t.Fatalf("按前缀读取部门 = %d", len(st.Departments))
	}
}

func TestSyncUsersWriteIdentityConflictDisable(t *testing.T) {
	rev := &testRevoker{}
	e := newTestEnv(t, func(d *Deps) { d.Revoker = rev })
	ctx := context.Background()
	idp := e.seedSyncIdP(t, `{"issuer":"https://idp.example.com","clientId":"c"}`, "", "")
	prefix := uniq("tsyncu") + ":"
	dept, err := e.svc.SyncCreateDepartment(ctx, SyncDept{Code: prefix + "1", Name: "部门"})
	if err != nil {
		t.Fatal(err)
	}
	name := uniq("zhang")
	u, err := e.svc.SyncCreateUser(ctx, idp, "sub-"+name, name, SyncUser{DisplayName: "张三", Email: name + "@example.com",
		Departments: []SyncMembership{{DeptID: dept, Primary: true, Title: "工程师"}}})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND status = 'active' AND password_hash IS NULL AND phone IS NULL`, u); n != 1 {
		t.Fatal("用户未创建")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_identity WHERE idp_id = $1 AND subject = $2 AND user_id = $3`, idp, "sub-"+name, u); n != 1 {
		t.Fatal("user_identity 未写入")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_department WHERE user_id = $1 AND dept_id = $2 AND is_primary AND title = '工程师'`, u, dept); n != 1 {
		t.Fatal("成员关系未写入")
	}
	if n := e.syncAudits(t, "platform.user.create", u); n != 1 {
		t.Fatalf("新建用户审计 = %d", n)
	}
	// 用户名冲突、email 冲突 → ErrSyncConflict。
	if _, err := e.svc.SyncCreateUser(ctx, idp, "sub-x"+name, name, SyncUser{DisplayName: "x"}); !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("用户名冲突应返回 ErrSyncConflict: %v", err)
	}
	other := e.seedUser(t, uniq("li"))
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.users SET email = $2 WHERE id = $1`, other, "dup"+name+"@example.com")
		return err
	})
	if err := e.svc.SyncUpdateUser(ctx, u, SyncUser{DisplayName: "张三", Email: "DUP" + name + "@example.com"}); !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("email 冲突应返回 ErrSyncConflict: %v", err)
	}
	// 更新：显示名、手机、清空成员关系。
	if err := e.svc.SyncUpdateUser(ctx, u, SyncUser{DisplayName: "张三丰", Phone: "13800000000"}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND display_name = '张三丰' AND phone = '13800000000' AND email IS NULL`, u); n != 1 {
		t.Fatal("用户未更新")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_department WHERE user_id = $1`, u); n != 0 {
		t.Fatal("成员关系未替换")
	}
	// 上级（闭包）。
	mgr, err := e.svc.SyncCreateUser(ctx, idp, "sub-m"+name, "m"+name, SyncUser{DisplayName: "经理"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SyncSetManager(ctx, u, &mgr); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 1`, mgr, u); n != 1 {
		t.Fatal("汇报闭包未写入")
	}
	if err := e.svc.SyncSetManager(ctx, mgr, &u); err == nil {
		t.Fatal("成环应返回错误")
	}
	// 停用：吊销会话与令牌；恢复。
	if err := e.svc.SyncSetUserActive(ctx, u, false); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND status = 'disabled'`, u); n != 1 {
		t.Fatal("未停用")
	}
	if !rev.has("sessions:"+u.String()) || !rev.has("grants:"+u.String()) {
		t.Fatal("停用时未吊销会话与令牌")
	}
	if n := e.syncAudits(t, "platform.user.disable", u); n != 1 {
		t.Fatalf("停用审计 = %d", n)
	}
	if err := e.svc.SyncSetUserActive(ctx, u, true); err != nil {
		t.Fatal(err)
	}
	st, err := e.svc.LoadSyncState(ctx, idp, prefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Users) != 2 {
		t.Fatalf("读取同步用户 = %d", len(st.Users))
	}
	for _, x := range st.Users {
		if x.ID == u && (!x.Active || x.ManagerID == nil || *x.ManagerID != mgr || x.Username != name || x.Phone != "13800000000") {
			t.Fatalf("同步用户状态不正确: %+v", x)
		}
	}
	// system 用户不可修改。
	if err := e.svc.SyncSetUserActive(ctx, contract.SystemUserID, false); err == nil {
		t.Fatal("system 用户不应被修改")
	}
}

func TestSyncCredentialsAndSchedule(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) {
		d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "enc:"), nil }
	})
	ctx := context.Background()
	idp := e.seedSyncIdP(t, `{"issuer":"https://idp.example.com","clientId":"app-key"}`, "enc:s3cret",
		`{"provider":"dingtalk","enabled":true,"schedule":"0 3 * * *"}`)
	cred, err := e.svc.IdPCredentials(ctx, idp)
	if err != nil {
		t.Fatal(err)
	}
	if cred.IdPID != idp.String() || cred.ClientID != "app-key" || cred.Secret != "s3cret" || cred.Kind != "oidc" ||
		cred.Sync.Provider != "dingtalk" || !cred.Sync.Enabled || cred.Config["issuer"] != "https://idp.example.com" {
		t.Fatalf("凭据 = %+v", cred)
	}
	if _, err := e.svc.IdPCredentials(ctx, uuid.Must(uuid.NewV7())); err == nil {
		t.Fatal("不存在的 IdP 应返回错误")
	}
	ts, err := e.svc.SyncTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range ts {
		found = found || (x.IdPID == idp && x.Sync.Schedule == "0 3 * * *")
	}
	if !found {
		t.Fatalf("SyncTargets 未包含该 IdP: %+v", ts)
	}
	key := "idp:" + idp.String() + ":abcd1234"
	if _, ok, err := e.svc.LastFire(ctx, key); err != nil || ok {
		t.Fatalf("新键应不存在: %v %v", ok, err)
	}
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	for range 2 { // 插入与更新
		if err := e.svc.SetLastFire(ctx, key, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Hour)
	}
	got, ok, err := e.svc.LastFire(ctx, key)
	if err != nil || !ok || !got.Equal(at.Add(-time.Hour)) {
		t.Fatalf("LastFire = %v %v %v", got, ok, err)
	}
	for range 2 { // 已有排队任务时不重复入队
		if err := e.svc.EnqueueIdPSync(ctx, idp); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE unique_key = $1 AND kind = 'idp.sync' AND queue = 'maintenance' AND status = 'queued'
AND payload->>'idpId' = $2`, "idp.sync:"+idp.String(), idp.String()); n != 1 {
		t.Fatalf("同步任务 = %d", n)
	}
}
