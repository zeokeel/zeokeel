package orgsync_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

// memWriter 是内存中的平台用户与部门（模拟 cmd/zeokeel 中基于 platform 根包的适配器）。
type memWriter struct {
	depts       map[uuid.UUID]*orgsync.DeptState
	users       map[uuid.UUID]*orgsync.UserState
	identities  map[string]uuid.UUID // subject → user（本 IdP）
	usernames   map[string]bool      // 全部用户名（含手工用户）
	emails      map[string]uuid.UUID
	log         []string
	failArchive map[uuid.UUID]bool
	failManager bool
}

func newMem() *memWriter {
	return &memWriter{depts: map[uuid.UUID]*orgsync.DeptState{}, users: map[uuid.UUID]*orgsync.UserState{},
		identities: map[string]uuid.UUID{}, usernames: map[string]bool{}, emails: map[string]uuid.UUID{}, failArchive: map[uuid.UUID]bool{}}
}

func (m *memWriter) Load(_ context.Context, _ uuid.UUID, prefix string) (*orgsync.State, error) {
	st := &orgsync.State{}
	for _, d := range m.depts {
		if strings.HasPrefix(d.Code, prefix) {
			st.Departments = append(st.Departments, *d)
		}
	}
	for _, id := range m.identities {
		u := *m.users[id]
		u.Departments = slices.Clone(u.Departments)
		st.Users = append(st.Users, u)
	}
	return st, nil
}

func (m *memWriter) CreateDepartment(_ context.Context, d orgsync.Dept) (uuid.UUID, error) {
	id := uuid.New()
	m.depts[id] = &orgsync.DeptState{ID: id, Dept: d}
	m.log = append(m.log, "create dept "+d.Code)
	return id, nil
}

func (m *memWriter) UpdateDepartment(_ context.Context, id uuid.UUID, d orgsync.Dept) error {
	m.depts[id].Dept = d
	m.depts[id].Archived = false
	m.log = append(m.log, "update dept "+d.Code)
	return nil
}

func (m *memWriter) ArchiveDepartment(_ context.Context, id uuid.UUID) error {
	if m.failArchive[id] {
		return errors.New("部门下还有未归档的下级部门")
	}
	m.depts[id].Archived = true
	m.log = append(m.log, "archive dept "+m.depts[id].Code)
	return nil
}

func (m *memWriter) CreateUser(_ context.Context, _ uuid.UUID, subject, username string, u orgsync.User) (uuid.UUID, error) {
	if m.usernames[username] {
		return uuid.Nil, fmt.Errorf("用户名已存在: %w", orgsync.ErrConflict)
	}
	if _, ok := m.emails[u.Email]; ok && u.Email != "" {
		return uuid.Nil, fmt.Errorf("email 已存在: %w", orgsync.ErrConflict)
	}
	id := uuid.New()
	m.users[id] = &orgsync.UserState{ID: id, Subject: subject, Username: username, User: u, Active: true}
	m.identities[subject] = id
	m.usernames[username] = true
	if u.Email != "" {
		m.emails[u.Email] = id
	}
	m.log = append(m.log, "create user "+username)
	return id, nil
}

func (m *memWriter) UpdateUser(_ context.Context, id uuid.UUID, u orgsync.User) error {
	if o, ok := m.emails[u.Email]; ok && u.Email != "" && o != id {
		return fmt.Errorf("email 已存在: %w", orgsync.ErrConflict)
	}
	old := m.users[id]
	delete(m.emails, old.Email)
	old.User = u
	if u.Email != "" {
		m.emails[u.Email] = id
	}
	m.log = append(m.log, "update user "+old.Username)
	return nil
}

func (m *memWriter) SetUserActive(_ context.Context, id uuid.UUID, active bool) error {
	m.users[id].Active = active
	m.log = append(m.log, fmt.Sprintf("active %s %v", m.users[id].Username, active))
	return nil
}

func (m *memWriter) SetManager(_ context.Context, id uuid.UUID, mgr *uuid.UUID) error {
	if m.failManager {
		return errors.New("汇报关系成环")
	}
	m.users[id].ManagerID = mgr
	m.log = append(m.log, "manager "+m.users[id].Username)
	return nil
}

func (m *memWriter) deptByCode(code string) *orgsync.DeptState {
	for _, d := range m.depts {
		if d.Code == code {
			return d
		}
	}
	return nil
}

func (m *memWriter) userBySub(sub string) *orgsync.UserState {
	if id, ok := m.identities[sub]; ok {
		return m.users[id]
	}
	return nil
}

func sampleDir() *platform.Directory {
	return &platform.Directory{
		Departments: []platform.DirectoryDepartment{
			// 故意子部门在前：同步必须按树自上而下建。
			{Code: "wecom:3", ParentCode: "wecom:2", Name: "测试组", Sort: 80},
			{Code: "wecom:1", Name: "总部", Sort: 100},
			{Code: "wecom:2", ParentCode: "wecom:1", Name: "研发部", Sort: 90, LeaderSub: "zs"},
		},
		Users: []platform.DirectoryUser{
			{Subject: "zs", Username: "zhangsan", DisplayName: "张三", Email: "zs@example.com", Active: true,
				Departments: []platform.DirectoryMembership{{Code: "wecom:2", Primary: true, Title: "经理"}}},
			{Subject: "ls", Username: "lisi", DisplayName: "李四", ManagerSub: "zs", Active: true,
				Departments: []platform.DirectoryMembership{{Code: "wecom:3", Primary: true}}},
			{Subject: "ww", Username: "wangwu", DisplayName: "王五", Active: false},
		},
	}
}

var idp = uuid.MustParse("01900000-0000-7000-8000-0000000000aa")

func TestReconcileInitial(t *testing.T) {
	m := newMem()
	r, err := orgsync.Reconcile(context.Background(), m, idp, platform.SyncProviderWeCom, sampleDir())
	if err != nil {
		t.Fatal(err)
	}
	if r.DepartmentsCreated != 3 || r.UsersCreated != 2 || r.UsersDisabled != 0 || len(r.Errors) != 0 {
		t.Errorf("report = %+v", r)
	}
	d1, d2, d3 := m.deptByCode("wecom:1"), m.deptByCode("wecom:2"), m.deptByCode("wecom:3")
	if d1.ParentID != nil || *d2.ParentID != d1.ID || *d3.ParentID != d2.ID {
		t.Error("部门树")
	}
	zs, ls := m.userBySub("zs"), m.userBySub("ls")
	if zs == nil || ls == nil || m.userBySub("ww") != nil {
		t.Fatal("离职人员不新建")
	}
	if d2.LeaderID == nil || *d2.LeaderID != zs.ID {
		t.Error("部门负责人")
	}
	if ls.ManagerID == nil || *ls.ManagerID != zs.ID {
		t.Error("直属上级")
	}
	if len(zs.Departments) != 1 || zs.Departments[0] != (orgsync.Membership{DeptID: d2.ID, Primary: true, Title: "经理"}) {
		t.Errorf("成员关系 = %+v", zs.Departments)
	}
	// 再次同步无变化：不产生写入。
	m.log = nil
	r, err = orgsync.Reconcile(context.Background(), m, idp, platform.SyncProviderWeCom, sampleDir())
	if err != nil || len(m.log) != 0 || r.DepartmentsUpdated+r.UsersUpdated != 0 {
		t.Fatalf("无变化时不写：%v %v %+v", m.log, err, r)
	}
}

func TestReconcileChangesAndRemovals(t *testing.T) {
	m := newMem()
	ctx := context.Background()
	if _, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, sampleDir()); err != nil {
		t.Fatal(err)
	}
	// 手工部门（无 code）与手工成员关系不受影响。
	manual := uuid.New()
	m.depts[manual] = &orgsync.DeptState{ID: manual, Dept: orgsync.Dept{Name: "手工部门"}}
	zs := m.userBySub("zs")
	zs.Departments = append(zs.Departments, orgsync.Membership{DeptID: manual, Primary: false, Title: "兼职"})

	dir := sampleDir()
	dir.Departments = dir.Departments[1:]        // 测试组被删除
	dir.Departments[1].Name = "研发中心"             // 改名
	dir.Users[0].DisplayName = "张三丰"             // 改名
	dir.Users[1].Departments[0].Code = "wecom:2" // 李四调到研发部
	dir.Users = dir.Users[:2]
	dir.Users[0].Active = true
	// 李四离职
	dir.Users[1].Active = false
	r, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.DepartmentsArchived != 1 || r.DepartmentsUpdated != 1 || r.UsersUpdated != 1 || r.UsersDisabled != 1 {
		t.Errorf("report = %+v", r)
	}
	if !m.deptByCode("wecom:3").Archived || m.deptByCode("wecom:2").Name != "研发中心" || m.depts[manual].Archived {
		t.Error("部门变更")
	}
	zs = m.userBySub("zs")
	if zs.DisplayName != "张三丰" || len(zs.Departments) != 2 || !slices.ContainsFunc(zs.Departments, func(x orgsync.Membership) bool { return x.DeptID == manual }) {
		t.Errorf("张三：%+v", zs)
	}
	if m.userBySub("ls").Active {
		t.Error("离职人员停用")
	}
	// 外部删除（不在目录中）同样停用；重新出现时恢复。
	dir = sampleDir()
	dir.Users = dir.Users[1:2] // 只剩李四（在职）
	r, err = orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !m.userBySub("ls").Active || m.userBySub("zs").Active || r.UsersDisabled != 1 || r.UsersUpdated < 1 {
		t.Errorf("report = %+v, ls=%v zs=%v", r, m.userBySub("ls").Active, m.userBySub("zs").Active)
	}
	if m.deptByCode("wecom:3").Archived {
		t.Error("重新出现的部门恢复为 active")
	}
	if m.userBySub("ls").ManagerID != nil {
		t.Error("上级不在目录中（已停用）时置空")
	}
}

func TestReconcileManualPrimaryDemoted(t *testing.T) {
	m := newMem()
	ctx := context.Background()
	if _, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, sampleDir()); err != nil {
		t.Fatal(err)
	}
	manual := uuid.New()
	m.depts[manual] = &orgsync.DeptState{ID: manual, Dept: orgsync.Dept{Name: "手工部门"}}
	ls := m.userBySub("ls")
	ls.Departments = []orgsync.Membership{{DeptID: manual, Primary: true}}
	if _, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, sampleDir()); err != nil {
		t.Fatal(err)
	}
	for _, x := range m.userBySub("ls").Departments {
		if x.DeptID == manual && x.Primary {
			t.Error("外部有主部门时手工部门的 is_primary 置为 false")
		}
	}
}

func TestReconcileConflicts(t *testing.T) {
	m := newMem()
	m.usernames["zhangsan"] = true // 手工创建的同名本地账号
	other := uuid.New()
	m.emails["x@example.com"] = other
	ctx := context.Background()
	r, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, sampleDir())
	if err != nil {
		t.Fatal(err)
	}
	if m.userBySub("zs") != nil || r.UsersCreated != 1 || len(r.Errors) == 0 || !strings.Contains(strings.Join(r.Errors, ";"), "zhangsan") {
		t.Fatalf("用户名冲突跳过并记录：%+v", r)
	}
	if m.deptByCode("wecom:2").LeaderID != nil || m.userBySub("ls").ManagerID != nil {
		t.Error("引用被跳过的人员时置空")
	}
	// 更新时 email 冲突：其他字段照常更新，email 保持原值。
	dir := sampleDir()
	dir.Users[1].Email = "x@example.com"
	dir.Users[1].DisplayName = "李四四"
	r, err = orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, dir)
	if err != nil {
		t.Fatal(err)
	}
	ls := m.userBySub("ls")
	if ls.DisplayName != "李四四" || ls.Email != "" || len(r.Errors) < 2 {
		t.Fatalf("email 冲突：%+v %+v", ls, r)
	}
}

func TestReconcileItemErrors(t *testing.T) {
	m := newMem()
	ctx := context.Background()
	if _, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, sampleDir()); err != nil {
		t.Fatal(err)
	}
	m.failArchive[m.deptByCode("wecom:3").ID] = true
	m.failManager = true
	dir := sampleDir()
	dir.Departments = dir.Departments[1:]
	dir.Users[1].ManagerSub = ""
	r, err := orgsync.Reconcile(ctx, m, idp, platform.SyncProviderWeCom, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Errors) != 2 || r.DepartmentsArchived != 0 {
		t.Fatalf("单项错误只记录：%+v", r)
	}
}

func TestReconcileEmptyDirectoryRefused(t *testing.T) {
	m := newMem()
	if _, err := orgsync.Reconcile(context.Background(), m, idp, platform.SyncProviderWeCom, &platform.Directory{}); err == nil {
		t.Fatal("空目录应失败")
	}
	if len(m.log) != 0 {
		t.Fatal("不写入")
	}
}

func TestReconcileParentCycle(t *testing.T) {
	m := newMem()
	dir := &platform.Directory{Departments: []platform.DirectoryDepartment{
		{Code: "wecom:5", ParentCode: "wecom:6", Name: "A"},
		{Code: "wecom:6", ParentCode: "wecom:5", Name: "B"},
		{Code: "wecom:7", ParentCode: "wecom:404", Name: "C"},
	}}
	r, err := orgsync.Reconcile(context.Background(), m, idp, platform.SyncProviderWeCom, dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.DepartmentsCreated != 3 || len(r.Errors) != 2 {
		t.Fatalf("成环的部门作为顶级部门并记录：%+v", r)
	}
	if m.deptByCode("wecom:7").ParentID != nil {
		t.Error("上级不在目录中时为顶级")
	}
}

// posWriter 在 memWriter 上加岗位写入（orgsync.PositionWriter），记录每次整体替换。
type posWriter struct {
	*memWriter
	positions map[uuid.UUID][]platform.SyncPosition
	calls     int
}

func (p *posWriter) SetUserPositions(_ context.Context, id uuid.UUID, ps []platform.SyncPosition) error {
	p.calls++
	p.positions[id] = ps
	return nil
}

func TestReconcilePositions(t *testing.T) {
	dir := sampleDir()
	dir.PositionsMapped = true
	dir.Users[0].Departments = []platform.DirectoryMembership{
		{Code: "wecom:3", Title: "兼任", PositionCode: "QA"},
		{Code: "wecom:2", Primary: true, Title: "经理", PositionCode: "MGR"},
	}
	m := &posWriter{memWriter: newMem(), positions: map[uuid.UUID][]platform.SyncPosition{}}
	r, err := orgsync.Reconcile(context.Background(), m, idp, platform.SyncProviderLDAP, dir)
	if err != nil || len(r.Errors) != 0 {
		t.Fatalf("err=%v report=%+v", err, r)
	}
	zs, ls := m.userBySub("zs"), m.userBySub("ls")
	d2, d3 := m.deptByCode("wecom:2").ID, m.deptByCode("wecom:3").ID
	got := m.positions[zs.ID]
	want := []platform.SyncPosition{{Code: "MGR", DeptID: &d2, Primary: true}, {Code: "QA", DeptID: &d3}}
	if len(got) != 2 || got[0].Code != want[0].Code || *got[0].DeptID != d2 || !got[0].Primary ||
		got[1].Code != want[1].Code || *got[1].DeptID != d3 || got[1].Primary {
		t.Fatalf("张三岗位 %+v", got)
	}
	// 职务未映射的人员：岗位整体替换为空（清除以前同步的岗位）
	if ps, ok := m.positions[ls.ID]; !ok || len(ps) != 0 {
		t.Fatalf("李四岗位 %+v（应以空列表调用）", ps)
	}
	if m.calls != 2 {
		t.Fatalf("调用 %d 次（离职人员不写岗位）", m.calls)
	}

	// 目录没有岗位映射：不写岗位（避免覆盖手工维护的岗位）
	m2 := &posWriter{memWriter: newMem(), positions: map[uuid.UUID][]platform.SyncPosition{}}
	dir.PositionsMapped = false
	if _, err := orgsync.Reconcile(context.Background(), m2, idp, platform.SyncProviderLDAP, dir); err != nil {
		t.Fatal(err)
	}
	if m2.calls != 0 {
		t.Fatalf("未配置岗位映射时调用了 %d 次", m2.calls)
	}
}

// imWriter 在 memWriter 上加 IM 用户 ID 写入（orgsync.IMUserWriter，ADR-084）。
type imWriter struct {
	*memWriter
	got map[string]string
}

func (w *imWriter) SetIMUserIDs(_ context.Context, _ uuid.UUID, bySubject map[string]string) error {
	w.got = bySubject
	return nil
}

func TestReconcileWritesIMUserIDs(t *testing.T) {
	w := &imWriter{memWriter: newMem()}
	dir := &platform.Directory{Users: []platform.DirectoryUser{
		{Subject: "UN1", Username: "u1", DisplayName: "一", Active: true, IMUserID: "u1"},
		{Subject: "UN2", Username: "u2", DisplayName: "二", Active: true},
		{Subject: "UN3", Username: "u3", DisplayName: "三", Active: false, IMUserID: "u3"},
	}}
	if _, err := orgsync.Reconcile(context.Background(), w, uuid.New(), platform.SyncProviderDingTalk, dir); err != nil {
		t.Fatal(err)
	}
	if len(w.got) != 1 || w.got["UN1"] != "u1" {
		t.Fatalf("只写入在职且有 IM 用户 ID 的同步人员: %v", w.got)
	}
}
