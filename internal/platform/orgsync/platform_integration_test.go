package orgsync_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

var pseq atomic.Int64

// revoker 是测试用的 AuthRevoker（生产由 cmd/zeokeel 适配 auth / oauth）。
type revoker struct{ users []string }

func (r *revoker) RevokeUserSessions(ctx context.Context, db store.DBTX, userID string) error {
	r.users = append(r.users, userID)
	_, err := db.Exec(ctx, `DELETE FROM platform.web_session WHERE user_id = $1`, userID)
	return err
}

func (r *revoker) RevokeUserGrants(context.Context, store.DBTX, string, time.Time) error { return nil }
func (r *revoker) RevokeConsent(context.Context, store.DBTX, string, string, string, time.Time) error {
	return nil
}
func (r *revoker) RevokeClient(context.Context, store.DBTX, string, time.Time) error { return nil }

type pgEnv struct {
	env *storetest.Env
	svc *platform.Service
	rev *revoker
}

func newPG(t *testing.T) *pgEnv {
	t.Helper()
	env := storetest.New(t)
	rev := &revoker{}
	svc, err := platform.New(platform.Deps{DB: env.Runtime, Revoker: rev,
		DecryptSecret: func(c string) (string, error) { return "plain-" + c, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return &pgEnv{env: env, svc: svc, rev: rev}
}

func (p *pgEnv) query(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	if err := store.InTx(context.Background(), p.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, fn); err != nil {
		t.Fatal(err)
	}
}

func (p *pgEnv) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	p.query(t, func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(&n) })
	return n
}

func (p *pgEnv) seedIdP(t *testing.T, provider string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.idp (id, kind, name, config, secret, enabled, sync)
VALUES ($1, 'oidc', $2, '{"issuer":"https://idp.example.com","clientId":"ck"}', 'enc', true, $3)`,
			id, "idp-"+provider, fmt.Sprintf(`{"provider":%q,"enabled":true,"schedule":"0 2 * * *"}`, provider))
		return err
	})
	return id
}

// deptRow 返回部门的名称、上级 code 与状态。
func (p *pgEnv) dept(t *testing.T, code string) (name, parent, status string) {
	t.Helper()
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT d.name, coalesce(pd.code, ''), d.status FROM platform.department d
LEFT JOIN platform.department pd ON pd.id = d.parent_id WHERE d.code = $1`, code).Scan(&name, &parent, &status)
	})
	return
}

func (p *pgEnv) userBySub(t *testing.T, idp uuid.UUID, sub string) (id uuid.UUID, status string) {
	t.Helper()
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT u.id, u.status FROM platform.user_identity i JOIN platform.users u ON u.id = i.user_id
WHERE i.idp_id = $1 AND i.subject = $2`, idp, sub).Scan(&id, &status)
	})
	return
}

// memberships 返回用户的成员关系（"<dept code>[*]:<title>"，主部门带 *）。
func (p *pgEnv) memberships(t *testing.T, user uuid.UUID) []string {
	t.Helper()
	var out []string
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT d.code, ud.is_primary, coalesce(ud.title, '') FROM platform.user_department ud
JOIN platform.department d ON d.id = ud.dept_id WHERE ud.user_id = $1`, user)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var code, title string
			var primary bool
			if err := rows.Scan(&code, &primary, &title); err != nil {
				return err
			}
			if primary {
				code += "*"
			}
			out = append(out, code+":"+title)
		}
		return rows.Err()
	})
	slices.Sort(out)
	return out
}

func TestPlatformStoreReconcileEndToEnd(t *testing.T) {
	p := newPG(t)
	ctx := context.Background()
	provider := fmt.Sprintf("tsync%d", pseq.Add(1))
	idp := p.seedIdP(t, provider)
	ps := &orgsync.PlatformStore{P: p.svc}
	code := func(id string) string { return orgsync.DeptCode(provider, id) }
	u := func(sub string) string { return provider + "_" + sub }

	dir := &platform.Directory{
		Departments: []platform.DirectoryDepartment{
			{Code: code("2"), ParentCode: code("1"), Name: "研发部", Sort: 2, LeaderSub: "bob"},
			{Code: code("1"), Name: "总部", Sort: 1, LeaderSub: "alice"},
			{Code: code("3"), ParentCode: code("1"), Name: "市场部", Sort: 3},
		},
		Users: []platform.DirectoryUser{
			{Subject: "alice", Username: u("alice"), DisplayName: "Alice", Email: u("alice") + "@example.com", Active: true,
				Departments: []platform.DirectoryMembership{{Code: code("1"), Primary: true, Title: "CEO"}}},
			{Subject: "bob", Username: u("bob"), DisplayName: "Bob", ManagerSub: "alice", Active: true,
				Departments: []platform.DirectoryMembership{{Code: code("2"), Primary: true, Title: "经理"}, {Code: code("3"), Title: "顾问"}}},
			{Subject: "carol", Username: u("carol"), DisplayName: "Carol", ManagerSub: "bob", Active: true,
				Departments: []platform.DirectoryMembership{{Code: code("3"), Primary: true}}},
		},
	}
	r, err := orgsync.Reconcile(ctx, ps, idp, provider, dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.DepartmentsCreated != 3 || r.UsersCreated != 3 || len(r.Errors) != 0 {
		t.Fatalf("首次同步报告 = %+v", r)
	}
	if name, parent, status := p.dept(t, code("2")); name != "研发部" || parent != code("1") || status != "active" {
		t.Fatalf("研发部 = %s %s %s", name, parent, status)
	}
	alice, _ := p.userBySub(t, idp, "alice")
	bob, _ := p.userBySub(t, idp, "bob")
	carol, _ := p.userBySub(t, idp, "carol")
	if got := p.memberships(t, bob); !slices.Equal(got, []string{code("2") + "*:经理", code("3") + ":顾问"}) {
		t.Fatalf("bob 成员关系 = %v", got)
	}
	if n := p.count(t, `SELECT count(*) FROM platform.department WHERE code = $1 AND leader_id = $2`, code("1"), alice); n != 1 {
		t.Fatal("总部负责人未设置")
	}
	if n := p.count(t, `SELECT count(*) FROM platform.user_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 2`, alice, carol); n != 1 {
		t.Fatal("汇报关系闭包未写入")
	}
	if n := p.count(t, `SELECT count(*) FROM platform.department_closure c JOIN platform.department a ON a.id = c.ancestor_id
JOIN platform.department d ON d.id = c.descendant_id WHERE a.code = $1 AND d.code = $2 AND c.depth = 1`, code("1"), code("3")); n != 1 {
		t.Fatal("部门闭包未写入")
	}

	// 第二次同步：carol 离职（消失）、市场部撤销、研发部改名并移到根；bob 只在研发部。
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at)
VALUES ($1, $2, now(), '{pwd}', now(), now(), now() + interval '1 hour')`, uuid.NewString(), carol)
		return err
	})
	dir.Departments = []platform.DirectoryDepartment{
		{Code: code("1"), Name: "总部", Sort: 1, LeaderSub: "alice"},
		{Code: code("2"), Name: "研发中心", Sort: 2, LeaderSub: "bob"},
	}
	dir.Users = []platform.DirectoryUser{
		dir.Users[0],
		{Subject: "bob", Username: u("bob"), DisplayName: "Bob", ManagerSub: "alice", Active: true,
			Departments: []platform.DirectoryMembership{{Code: code("2"), Primary: true, Title: "总监"}}},
	}
	r, err = orgsync.Reconcile(ctx, ps, idp, provider, dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.UsersDisabled != 1 || r.DepartmentsArchived != 1 || r.DepartmentsUpdated != 1 || r.UsersUpdated != 1 || len(r.Errors) != 0 {
		t.Fatalf("第二次同步报告 = %+v", r)
	}
	if _, status := p.userBySub(t, idp, "carol"); status != "disabled" {
		t.Fatalf("carol 状态 = %s", status)
	}
	if !slices.Contains(p.rev.users, carol.String()) || p.count(t, `SELECT count(*) FROM platform.web_session WHERE user_id = $1`, carol) != 0 {
		t.Fatal("离职人员的会话未吊销")
	}
	if name, parent, status := p.dept(t, code("2")); name != "研发中心" || parent != "" || status != "active" {
		t.Fatalf("研发中心 = %s %s %s", name, parent, status)
	}
	if _, _, status := p.dept(t, code("3")); status != "archived" {
		t.Fatalf("市场部状态 = %s", status)
	}
	if got := p.memberships(t, bob); !slices.Equal(got, []string{code("2") + "*:总监"}) {
		t.Fatalf("bob 成员关系 = %v", got)
	}
	if n := p.count(t, `SELECT count(*) FROM platform.audit WHERE user_id = '00000000-0000-7000-8000-000000000001'
AND capability_id = 'platform.user.disable' AND args->>'source' = 'org_sync' AND args->>'id' = $1`, carol.String()); n != 1 {
		t.Fatal("停用未写审计")
	}

	// 第三次同步无变化。
	r, err = orgsync.Reconcile(ctx, ps, idp, provider, dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.DepartmentsCreated+r.DepartmentsUpdated+r.DepartmentsArchived+r.UsersCreated+r.UsersUpdated+r.UsersDisabled != 0 || len(r.Errors) != 0 {
		t.Fatalf("无变化时报告应为空: %+v", r)
	}

	// 凭据与调度存储。
	cred, err := ps.Credentials(ctx, idp)
	if err != nil || cred.Secret != "plain-enc" || cred.ClientID != "ck" || cred.Sync.Provider != provider {
		t.Fatalf("凭据 = %+v %v", cred, err)
	}
	ts, err := ps.Targets(ctx)
	if err != nil || !slices.ContainsFunc(ts, func(x orgsync.Target) bool { return x.IdPID == idp && x.Sync.Enabled }) {
		t.Fatalf("Targets = %+v %v", ts, err)
	}
	sch := &orgsync.Scheduler{Store: ps, Now: func() time.Time { return time.Date(2026, 3, 1, 1, 0, 0, 0, time.UTC) }}
	if _, err := sch.Tick(ctx); err != nil { // 新键：只记录
		t.Fatal(err)
	}
	sch.Now = func() time.Time { return time.Date(2026, 3, 1, 2, 30, 0, 0, time.UTC) }
	if _, err := sch.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := p.count(t, `SELECT count(*) FROM platform.job WHERE unique_key = $1 AND status = 'queued'`, "idp.sync:"+idp.String()); n != 1 {
		t.Fatalf("定时入队 = %d", n)
	}
}

func TestPlatformStoreCreateUserConflict(t *testing.T) {
	p := newPG(t)
	ctx := context.Background()
	provider := fmt.Sprintf("tsync%d", pseq.Add(1))
	idp := p.seedIdP(t, provider)
	taken := provider + "_dup"
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $2, 'active', now(), now())`, uuid.Must(uuid.NewV7()), taken)
		return err
	})
	r, err := orgsync.Reconcile(ctx, &orgsync.PlatformStore{P: p.svc}, idp, provider, &platform.Directory{Users: []platform.DirectoryUser{
		{Subject: "dup", Username: taken, DisplayName: "重名", Active: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if r.UsersCreated != 0 || len(r.Errors) != 1 || !strings.HasPrefix(r.Errors[0], "用户名冲突") {
		t.Fatalf("冲突报告 = %+v", r)
	}
}

// ADR-076：同步检测到离职（handoverTo = manager）时，自动以其上级为接收人创建离职交接并入队任务。
func TestSyncerDepartureCreatesHandover(t *testing.T) {
	p := newPG(t)
	ctx := context.Background()
	provider := fmt.Sprintf("tsync%d", pseq.Add(1))
	idp := p.seedIdP(t, provider)
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.idp SET sync = sync || '{"handoverTo":"manager"}' WHERE id = $1`, idp)
		return err
	})
	u := func(sub string) string { return provider + "_" + sub }
	dir := &platform.Directory{Users: []platform.DirectoryUser{
		{Subject: "boss", Username: u("boss"), DisplayName: "Boss", Active: true},
		{Subject: "emp", Username: u("emp"), DisplayName: "Emp", ManagerSub: "boss", Active: true},
	}}
	src := &fakeSource{provider: provider, dir: dir}
	ps := &orgsync.PlatformStore{P: p.svc}
	s := &orgsync.Syncer{Sources: []platform.DirectorySource{src}, Creds: ps, Writer: ps}
	if _, err := s.Sync(ctx, idp); err != nil {
		t.Fatal(err)
	}
	src.dir = &platform.Directory{Users: dir.Users[:1]} // emp 从目录中消失
	r, err := s.Sync(ctx, idp)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Departed) != 1 || r.Departed[0].HandoverID == nil || len(r.Errors) != 0 {
		t.Fatalf("报告 %+v", r)
	}
	if p.count(t, `SELECT count(*) FROM platform.handover h JOIN platform.users f ON f.id = h.from_user JOIN platform.users m ON m.id = h.to_user
 JOIN platform.job j ON j.id = h.job_id
 WHERE h.id = $1 AND f.username = $2 AND m.username = $3 AND j.kind = 'platform.handover' AND f.status = 'disabled' AND f.left_at IS NOT NULL`,
		*r.Departed[0].HandoverID, u("emp"), u("boss")) != 1 {
		t.Fatal("未创建交接或未入队")
	}
}

// 组织同步写岗位（ADR-079）：配置岗位映射时按编码建岗位并整体替换；未配置时保留手工岗位。
func TestPlatformStoreReconcilePositions(t *testing.T) {
	p := newPG(t)
	ctx := context.Background()
	provider := fmt.Sprintf("tpos%d", pseq.Add(1))
	idp := p.seedIdP(t, provider)
	ps := &orgsync.PlatformStore{P: p.svc}
	code := func(id string) string { return orgsync.DeptCode(provider, id) }
	mgr, adv := provider+"_MGR", provider+"_ADV"
	dir := &platform.Directory{PositionsMapped: true,
		Departments: []platform.DirectoryDepartment{{Code: code("1"), Name: "总部"}, {Code: code("2"), ParentCode: code("1"), Name: "研发部"}},
		Users: []platform.DirectoryUser{{Subject: "bob", Username: provider + "_bob", DisplayName: "Bob", Active: true,
			Departments: []platform.DirectoryMembership{{Code: code("1"), Title: "顾问", PositionCode: adv}, {Code: code("2"), Primary: true, Title: "经理", PositionCode: mgr}}}},
	}
	if r, err := orgsync.Reconcile(ctx, ps, idp, provider, dir); err != nil || len(r.Errors) != 0 {
		t.Fatalf("err=%v report=%+v", err, r)
	}
	bob, _ := p.userBySub(t, idp, "bob")
	held := func() []string {
		var out []string
		p.query(t, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT p.code || '@' || d.code || CASE WHEN up.is_primary THEN '*' ELSE '' END
FROM platform.user_position up JOIN platform.position p ON p.id = up.position_id JOIN platform.department d ON d.id = up.department_id
WHERE up.user_id = $1`, bob)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var s string
				if err := rows.Scan(&s); err != nil {
					return err
				}
				out = append(out, s)
			}
			return rows.Err()
		})
		slices.Sort(out)
		return out
	}
	want := []string{adv + "@" + code("1"), mgr + "@" + code("2") + "*"}
	slices.Sort(want)
	if got := held(); !slices.Equal(got, want) {
		t.Fatalf("岗位 %v，期望 %v", got, want)
	}
	if n := p.count(t, `SELECT count(*) FROM platform.position WHERE code = ANY($1) AND status = 'active'`, []string{mgr, adv}); n != 2 {
		t.Fatalf("自动新建岗位 %d", n)
	}
	audits := func() int {
		return p.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.user.set_positions' AND args->>'id' = $1`, bob.String())
	}
	before := audits()
	if before == 0 {
		t.Fatal("岗位写入应写审计")
	}
	// 重复同步：与现状相同，不写入、不写审计
	if _, err := orgsync.Reconcile(ctx, ps, idp, provider, dir); err != nil {
		t.Fatal(err)
	}
	if audits() != before {
		t.Fatal("岗位未变化时不应再写审计")
	}
	// 未配置岗位映射：不动已有岗位
	dir.PositionsMapped = false
	dir.Users[0].Departments[1].PositionCode = ""
	if _, err := orgsync.Reconcile(ctx, ps, idp, provider, dir); err != nil {
		t.Fatal(err)
	}
	if got := held(); !slices.Equal(got, want) {
		t.Fatalf("未配置映射时岗位被改为 %v", got)
	}
	// 配置映射且职务不再映射：整体替换
	dir.PositionsMapped = true
	if _, err := orgsync.Reconcile(ctx, ps, idp, provider, dir); err != nil {
		t.Fatal(err)
	}
	if got := held(); !slices.Equal(got, []string{adv + "@" + code("1") + "*"}) {
		t.Fatalf("替换后岗位 %v", got)
	}
}
