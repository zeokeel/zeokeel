package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 应用能力的能力级授权（第 8.11 节 "应用能力" 表、第 8.4 节动作对照表）。
func TestCapabilityAllowed(t *testing.T) {
	p := compileFixture(t)
	cases := []struct {
		roles []string
		id    string
		want  bool
	}{
		// 对象能力：动词 → 动作
		{[]string{roleSales}, "crm.opportunity.query", true},
		{[]string{roleSales}, "crm.opportunity.get", true},
		{[]string{roleSales}, "crm.opportunity.aggregate", true},
		{[]string{roleSales}, "crm.opportunity.print", true}, // 打印需要 read（ADR-087）
		{[]string{roleViewer}, "crm.opportunity.print", true},
		{nil, "crm.opportunity.print", false},
		{[]string{roleSales}, "crm.opportunity.create", true},
		{[]string{roleSales}, "crm.opportunity.update", true},
		{[]string{roleSales}, "crm.opportunity.bulk_update", true},
		{[]string{roleSales}, "crm.opportunity.delete", false},
		{[]string{roleManager}, "crm.opportunity.delete", true},
		{[]string{roleManager}, "crm.opportunity.bulk_delete", true},
		{[]string{roleManager}, "crm.opportunity.restore", false},
		{[]string{roleSales}, "crm.customer.assign", true},
		{[]string{roleSales}, "crm.opportunity.assign", false},
		{[]string{roleSales}, "crm.opportunity.win", true},
		{[]string{roleSales}, "crm.opportunity.bulk_transition", true},
		{[]string{roleViewer}, "crm.opportunity.bulk_transition", false},
		{[]string{roleSales}, "crm.opportunity.recalc", false},
		{[]string{roleBig}, "crm.opportunity.recalc", true},
		{[]string{roleSales}, "crm.opportunity.import", true},
		{[]string{roleViewer}, "crm.opportunity.import", false},
		{[]string{roleViewer}, "crm.opportunity.export", false},
		{[]string{roleBig}, "crm.opportunity.export", true},
		{[]string{roleBig}, "crm.opportunity.history", true},
		{[]string{roleBig}, "crm.opportunity.share", true},
		{[]string{roleBig}, "crm.opportunity.unshare", true},
		{[]string{roleBig}, "crm.opportunity.shares", true},
		{[]string{roleSales}, "crm.opportunity.share", false},
		{[]string{roleSales}, "crm.opportunity.nonsense", false},
		{[]string{AdminRoleID}, "crm.opportunity.delete", true},
		{nil, "crm.opportunity.query", false},
		// 应用级 Action
		{[]string{roleSales}, "crm.calc_forecast", true},
		{[]string{roleManager}, "crm.calc_forecast", false},
		// 有任一有效角色
		{[]string{roleManager}, "crm.ui.manifest", true},
		{[]string{roleManager}, "crm.search", true},
		{[]string{roleManager}, "crm.catalog.search", true},
		{[]string{roleManager}, "crm.catalog.invoke", true},
		{[]string{roleManager}, "crm.assistant.chat", true},
		// 助手状态与本人会话同 chat（第 14.5.1 节、ADR-056）
		{[]string{roleManager}, "crm.assistant.status", true},
		{[]string{roleViewer}, "crm.assistant.conversation.list", true},
		{[]string{roleViewer}, "crm.assistant.conversation.get", true},
		{[]string{roleViewer}, "crm.assistant.conversation.delete", true},
		{nil, "crm.assistant.status", false},
		{[]string{roleViewer}, "crm.assistant.other", false},
		{nil, "crm.ui.manifest", false},
		{[]string{"rol_deleted"}, "crm.ui.manifest", false},
		// 已登录用户，handler 内判定
		{nil, "crm.approval.list_tasks", true},
		{nil, "crm.sla.get", false},                 // 没有任何读权限：不出现在能力列表与助手索引中
		{[]string{roleViewer}, "crm.sla.get", true}, // 具体记录可读由 handler 经 <object>.get 判定
		{[]string{roleViewer}, "crm.sla.other", false},
		{nil, "crm.approval.list_instances", true},
		{nil, "crm.approval.get", true},
		{nil, "crm.approval.decide", true},
		{nil, "crm.approval.withdraw", true},
		{nil, "crm.job.get", true},
		{nil, "crm.job.cancel", true},
		{nil, "crm.file.get", true},
		{nil, "crm.comment.list", true},
		// view.save / delete：对任一对象有授予 read 的条目（第 8.11 节；具体对象由 handler 判定）
		{nil, "crm.view.save", false},
		{nil, "crm.view.delete", false},
		{[]string{"rol_gone"}, "crm.view.save", false},
		{[]string{roleSales}, "crm.view.save", true},
		{[]string{roleViewer}, "crm.view.delete", true},
		{[]string{AdminRoleID}, "crm.view.save", true},
		{[]string{roleSales}, "crm.view.other", false},
		// file.upload：有授予 create 或 update 的条目
		{[]string{roleSales}, "crm.file.upload", true},
		{[]string{roleViewer}, "crm.file.upload", false},
		// 应用 admin
		{[]string{roleSales}, "crm.approval.reassign", false},
		{[]string{AdminRoleID}, "crm.approval.reassign", true},
		{[]string{roleSales}, "crm.dsl.draft.save", false},
		{[]string{AdminRoleID}, "crm.dsl.draft.save", true},
		{[]string{AdminRoleID}, "crm.migration.list", true},
		{[]string{roleViewer}, "crm.role.bind", false},
		{[]string{roleViewer}, "crm.trash.list", false},
		{[]string{roleViewer}, "crm.flow.list", false},
		{[]string{AdminRoleID}, "crm.bi.credentials.reset", true},
		// 未列出：仅 admin
		{[]string{roleViewer}, "crm.unknown.thing", false},
		{[]string{AdminRoleID}, "crm.unknown.thing", true},
		{[]string{AdminRoleID}, "crm.nothing", false},
		// 其他应用
		{[]string{AdminRoleID}, "hr.opportunity.query", false},
		{[]string{AdminRoleID}, "crm", false},
	}
	for _, c := range cases {
		if got := p.CapabilityAllowed(subj(c.roles...), c.id); got != c.want {
			t.Errorf("%v %s = %v", c.roles, c.id, got)
		}
	}
}

type fakePolicies map[string]*Policy

func (f fakePolicies) Policy(app string) (*Policy, bool) { p, ok := f[app]; return p, ok }

type fakeSubjects struct {
	roles map[uuid.UUID][]string
	err   error
	calls int
}

func (f *fakeSubjects) Subject(_ context.Context, app string, user uuid.UUID) (Subject, error) {
	f.calls++
	if f.err != nil {
		return Subject{}, f.err
	}
	if user == contract.SystemUserID {
		return SystemSubject(), nil
	}
	return Subject{UserID: user.String(), RoleIDs: f.roles[user]}, nil
}

type fakePlatform struct{ ids []string }

func (f *fakePlatform) CanInvoke(_ context.Context, _ *contract.Principal, id string) (bool, error) {
	f.ids = append(f.ids, id)
	return id == "platform.user.me", nil
}

func TestDeciderCanInvoke(t *testing.T) {
	ctx := context.Background()
	u := uuid.New()
	subs := &fakeSubjects{roles: map[uuid.UUID][]string{u: {roleSales}}}
	plat := &fakePlatform{}
	d := NewDecider(fakePolicies{"crm": compileFixture(t)}, subs, plat)
	pr := &contract.Principal{UserID: u, Channel: contract.ChannelMCP}
	cases := []struct {
		p    *contract.Principal
		id   string
		want bool
	}{
		{pr, "crm.opportunity.query", true},
		{pr, "crm.opportunity.delete", false},
		{pr, "hr.opportunity.query", false}, // 应用快照未加载
		{pr, "platform.user.me", true},      // 交给平台授权器
		{pr, "platform.user.list", false},
		{nil, "crm.opportunity.query", false},
		{&contract.Principal{UserID: contract.SystemUserID, Channel: contract.ChannelWorkflow, App: "crm"}, "crm.opportunity.delete", true},
		{&contract.Principal{UserID: contract.SystemUserID, Channel: contract.ChannelWorkflow, App: "hr"}, "crm.opportunity.delete", false},
	}
	for _, c := range cases {
		got, err := d.CanInvoke(ctx, c.p, c.id)
		if err != nil || got != c.want {
			t.Errorf("%s = %v, %v", c.id, got, err)
		}
	}
	if len(plat.ids) != 2 {
		t.Fatal(plat.ids)
	}
	subs.err = errors.New("boom")
	if _, err := d.CanInvoke(ctx, pr, "crm.opportunity.query"); err == nil {
		t.Fatal("读取角色失败应返回错误")
	}
	if ok, err := NewDecider(fakePolicies{}, subs, nil).CanInvoke(ctx, pr, "platform.user.me"); ok || err == nil {
		t.Fatal("未注入平台授权器")
	}
}

// file.upload：对目标对象有授予 create 或 update 的条目，且目标字段在其中至少一个条目中可写（第 8.11 节）。
func TestFileUploadAllowed(t *testing.T) {
	p := compileFixture(t)
	cases := []struct {
		roles         []string
		object, field string
		want          bool
	}{
		{[]string{roleSales}, "opportunity", "name", true},
		{[]string{roleSales}, "opportunity", "amount", false}, // readOnly
		{[]string{roleSales, roleManager}, "opportunity", "amount", true},
		{[]string{roleSales}, "opportunity", "code", false}, // 自动编号永不可写
		{[]string{roleSales}, "customer", "phone", false},   // deny
		{[]string{roleViewer}, "customer", "name", false},
		{[]string{roleSales}, "opportunity", "ghost", false},
		{[]string{roleSales}, "ghost", "name", false},
	}
	for _, c := range cases {
		if got := p.FileUploadAllowed(subj(c.roles...), c.object, c.field); got != c.want {
			t.Errorf("%v %s.%s = %v", c.roles, c.object, c.field, got)
		}
	}
}

// 只有非 read 条目的角色不能保存视图。
func TestCapabilityAllowedViewNeedsRead(t *testing.T) {
	app := crmApp("crm")
	app.Roles = []RoleInput{{Name: "creator", ID: roleSales, Permissions: []PermissionInput{
		{Objects: []string{"customer"}, Actions: []string{"create"}}}}}
	p, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	s := Subject{UserID: "0193b0c0-7a1e-7000-8000-00000000a001", RoleIDs: []string{roleSales}}
	if p.CapabilityAllowed(s, "crm.view.save") || p.CapabilityAllowed(s, "crm.view.delete") {
		t.Fatal("没有 read 条目时应拒绝")
	}
}

// 测试环境（第 6.20.3、6.20.6 节）：按 Principal.Env 选择权限快照与有效角色；ActAs 替换有效角色。
func TestDeciderCanInvokeTestEnv(t *testing.T) {
	ctx := context.Background()
	u := uuid.New()
	var apps []string
	subs := &recordingSubjects{fakeSubjects: fakeSubjects{roles: map[uuid.UUID][]string{u: {AdminRoleID}}}, apps: &apps}
	d := NewDecider(fakePolicies{"crm@test": compileFixture(t)}, subs, nil)
	pr := &contract.Principal{UserID: u, Channel: contract.ChannelUI, Env: contract.EnvTest}
	if ok, err := d.CanInvoke(ctx, pr, "crm.opportunity.delete"); !ok || err != nil || apps[0] != "crm@test" {
		t.Fatalf("%v %v %v", ok, err, apps)
	}
	pr.Env = contract.EnvProd
	if ok, _ := d.CanInvoke(ctx, pr, "crm.opportunity.query"); ok {
		t.Fatal("正式版快照未加载")
	}
	// 以 sales 视角：不能删除
	pr.Env, pr.ActAs = contract.EnvTest, "sales"
	if ok, err := d.CanInvoke(ctx, pr, "crm.opportunity.delete"); ok || err != nil {
		t.Fatalf("以 sales 视角不能删除：%v %v", ok, err)
	}
	if ok, err := d.CanInvoke(ctx, pr, "crm.opportunity.query"); !ok || err != nil {
		t.Fatalf("以 sales 视角可以查询：%v %v", ok, err)
	}
}

type recordingSubjects struct {
	fakeSubjects
	apps *[]string
}

func (r *recordingSubjects) Subject(ctx context.Context, app string, user uuid.UUID) (Subject, error) {
	*r.apps = append(*r.apps, app)
	return r.fakeSubjects.Subject(ctx, app, user)
}
