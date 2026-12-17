package adapt

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

var _ data.Decider = (*DataDecider)(nil)

const (
	salesRole = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430"
	mgrRole   = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E431"
	deptA     = "01900000-0000-7000-8000-0000000000d1"
)

var (
	userSales = uuid.MustParse("01900000-0000-7000-8000-0000000000b1")
	userBoth  = uuid.MustParse("01900000-0000-7000-8000-0000000000b2")
	userAdmin = uuid.MustParse("01900000-0000-7000-8000-0000000000a1")
	userNone  = uuid.MustParse("01900000-0000-7000-8000-0000000000c1")
)

type fakeSubjects map[uuid.UUID]authz.Subject

func (f fakeSubjects) Subject(_ context.Context, app string, u uuid.UUID) (authz.Subject, error) {
	if app != fixtureKey {
		return authz.Subject{}, errors.New("no app")
	}
	s, ok := f[u]
	if !ok {
		return authz.Subject{UserID: u.String()}, nil
	}
	return s, nil
}

func newDecider(t *testing.T) *DataDecider {
	t.Helper()
	p, err := authz.Compile(authz.CompileInput{App: AuthzInput(fixtureApp(t, nil)), Engine: newChecker().Engine})
	if err != nil {
		t.Fatal(err)
	}
	return &DataDecider{
		Policies: func(app string) (*authz.Policy, bool) { return p, app == fixtureKey },
		Subjects: fakeSubjects{
			userSales: {UserID: userSales.String(), RoleIDs: []string{salesRole}, DeptIDs: []string{deptA}, PrimaryDept: deptA},
			userBoth:  {UserID: userBoth.String(), RoleIDs: []string{salesRole, mgrRole, "rol_gone"}},
			userAdmin: {UserID: userAdmin.String(), RoleIDs: []string{authz.AdminRoleID}},
		},
	}
}

func subj(t *testing.T, d *DataDecider, u uuid.UUID) *model.Subject {
	t.Helper()
	s, err := d.Subject(context.Background(), fixtureKey, &contract.Principal{UserID: u})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeciderSubject(t *testing.T) {
	d := newDecider(t)
	s := subj(t, d, userSales)
	want := &model.Subject{UserID: userSales.String(), RoleIDs: []string{salesRole}, RoleNames: []string{"sales"},
		DeptIDs: []string{deptA}, PrimaryDept: deptA}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("Subject = %+v", s)
	}
	// 已删除的角色只保留 ID；没有部门时为空数组
	s = subj(t, d, userBoth)
	if !reflect.DeepEqual(s.RoleNames, []string{"sales", "manager"}) || s.DeptIDs == nil || s.Admin {
		t.Fatalf("Subject = %+v", s)
	}
	s = subj(t, d, userAdmin)
	if !s.Admin || !reflect.DeepEqual(s.RoleNames, []string{"admin"}) {
		t.Fatalf("Subject = %+v", s)
	}
	if _, err := d.Subject(context.Background(), "other", &contract.Principal{UserID: userSales}); err == nil {
		t.Fatal("没有快照的应用应报错")
	}
}

func entries(t *testing.T, d *DataDecider, u uuid.UUID, object, action string) []model.Entry {
	t.Helper()
	es, err := d.Entries(context.Background(), fixtureKey, subj(t, d, u), object, action, "t")
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestDeciderEntriesAdmin(t *testing.T) {
	es := entries(t, newDecider(t), userAdmin, "opportunity", "delete")
	if len(es) != 1 || es[0].Rows.SQL != "true" || len(es[0].Rows.Args) != 0 || es[0].Deny != nil || es[0].When != nil {
		t.Fatalf("admin = %+v", es)
	}
}

func TestDeciderEntriesSales(t *testing.T) {
	d := newDecider(t)
	es := entries(t, d, userSales, "customer", "read")
	if len(es) != 1 || es[0].Rows.SQL != "true" || len(es[0].Rows.Args) != 0 {
		t.Fatalf("customer read = %+v", es)
	}
	if es := entries(t, d, userSales, "customer", "update"); len(es) != 0 {
		t.Fatalf("customer update = %+v", es)
	}
	es = entries(t, d, userSales, "opportunity", "read")
	if len(es) != 1 {
		t.Fatalf("opportunity read = %+v", es)
	}
	e := es[0]
	for _, s := range []string{`t."owner_id" = $1::uuid`, `$1::uuid = ANY(t."watchers")`, `t.stage = $2`} {
		if !strings.Contains(e.Rows.SQL, s) {
			t.Fatalf("Rows = %s，缺少 %s", e.Rows.SQL, s)
		}
	}
	if strings.Contains(e.Rows.SQL, "record_share") {
		t.Fatalf("条目谓词不应含共享（由 data 加入）：%s", e.Rows.SQL)
	}
	if e.Rows.Args[0] != userSales.String() || maxParam(e.Rows.SQL) != len(e.Rows.Args) {
		t.Fatalf("Args = %v，SQL = %s", e.Rows.Args, e.Rows.SQL)
	}
	if !reflect.DeepEqual(e.Deny, []string{"secret"}) || !reflect.DeepEqual(e.ReadOnly, []string{"amount", "rate"}) || e.When != nil {
		t.Fatalf("entry = %+v", e)
	}
	// 带 when 的 delete 条目
	es = entries(t, d, userSales, "opportunity", "delete")
	if len(es) != 1 || es[0].When == nil || es[0].When.Source() != "self.stage == 'lead'" ||
		es[0].Rows.SQL != `coalesce((t."owner_id" = $1::uuid), false)` {
		t.Fatalf("delete = %+v", es)
	}
	// 流转
	if es := entries(t, d, userSales, "opportunity", "lose"); len(es) != 1 {
		t.Fatalf("lose = %+v", es)
	}
	if es := entries(t, d, userNone, "opportunity", "read"); len(es) != 0 {
		t.Fatalf("无角色 = %+v", es)
	}
}

// 多个条目共用 ActionCheck 的参数：每个条目各自从 $1 编号，只保留用到的参数。
func TestDeciderEntriesRenumber(t *testing.T) {
	es := entries(t, newDecider(t), userBoth, "opportunity", "read")
	if len(es) != 2 {
		t.Fatalf("entries = %+v", es)
	}
	for i, e := range es {
		if maxParam(e.Rows.SQL) != len(e.Rows.Args) || !strings.Contains(e.Rows.SQL, "$1") {
			t.Fatalf("entry %d: %s %v", i, e.Rows.SQL, e.Rows.Args)
		}
	}
	// manager 的部门范围：部门 ID 数组参数
	if !strings.Contains(es[1].Rows.SQL, "department_closure") || len(es[1].Rows.Args) != 1 {
		t.Fatalf("manager = %s %v", es[1].Rows.SQL, es[1].Rows.Args)
	}
	if ids, ok := es[1].Rows.Args[0].([]string); !ok || len(ids) != 0 {
		t.Fatalf("manager args = %#v", es[1].Rows.Args)
	}
}

func TestDeciderErrors(t *testing.T) {
	d := newDecider(t)
	s := subj(t, d, userSales)
	if _, err := d.Entries(context.Background(), "other", s, "opportunity", "read", "t"); err == nil {
		t.Fatal("未知应用应报错")
	}
	if _, err := d.Entries(context.Background(), fixtureKey, s, "nope", "read", "t"); err == nil {
		t.Fatal("未知对象应报错")
	}
}

func TestDeciderFileUpload(t *testing.T) {
	d := newDecider(t)
	ctx := context.Background()
	ok, err := d.FileUploadAllowed(ctx, fixtureKey, subj(t, d, userSales), "opportunity", "contract_file")
	if err != nil || !ok {
		t.Fatalf("sales 上传 = %v %v", ok, err)
	}
	ok, _ = d.FileUploadAllowed(ctx, fixtureKey, subj(t, d, userNone), "opportunity", "contract_file")
	if ok {
		t.Fatal("无角色不能上传")
	}
	if _, err := d.FileUploadAllowed(ctx, "other", subj(t, d, userSales), "opportunity", "contract_file"); err == nil {
		t.Fatal("未知应用应报错")
	}
}

func TestRenumber(t *testing.T) {
	sql, args := renumber(`a = $3 AND b = '$2 it''s' AND "c$1" = $10 AND d = $3`, []any{"x1", "x2", "x3", 4, 5, 6, 7, 8, 9, "x10"})
	if sql != `a = $1 AND b = '$2 it''s' AND "c$1" = $2 AND d = $1` || !reflect.DeepEqual(args, []any{"x3", "x10"}) {
		t.Fatalf("%s %v", sql, args)
	}
	sql, args = renumber("$5 = $1", []any{"a"})
	if sql != "$5 = $1" || !reflect.DeepEqual(args, []any{"a"}) {
		t.Fatalf("越界参数：%s %v", sql, args)
	}
	sql, args = renumber("true", []any{"x"})
	if sql != "true" || len(args) != 0 {
		t.Fatalf("%s %v", sql, args)
	}
}

// maxParam 返回 SQL 中最大的 $n（忽略引号内）。
func maxParam(sql string) int {
	n := 0
	_ = renumberFunc(sql, func(i int) int {
		if i > n {
			n = i
		}
		return i
	})
	return n
}

func TestDataDeciderFileUploadAllowed(t *testing.T) {
	d := newDecider(t)
	ctx := context.Background()
	sales, err := d.Subject(ctx, fixtureKey, &contract.Principal{UserID: userSales})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := d.FileUploadAllowed(ctx, fixtureKey, sales, "opportunity", "contract_file"); err != nil || !ok {
		t.Fatalf("销售可向商机上传合同：%v %v", ok, err)
	}
	if ok, _ := d.FileUploadAllowed(ctx, fixtureKey, sales, "customer", "name"); ok {
		t.Fatal("客户只读：不能上传")
	}
	none, _ := d.Subject(ctx, fixtureKey, &contract.Principal{UserID: userNone})
	if ok, _ := d.FileUploadAllowed(ctx, fixtureKey, none, "opportunity", "contract_file"); ok {
		t.Fatal("没有角色：不能上传")
	}
	if _, err := d.FileUploadAllowed(ctx, "other", sales, "opportunity", "contract_file"); err == nil {
		t.Fatal("未加载的应用应报错")
	}
}

// 测试环境的 "以角色视角试用"（第 6.20.3 节）：应用管理员的有效角色替换为 ActAs 角色，Admin = false。
func TestDeciderSubjectActAs(t *testing.T) {
	d := newDecider(t)
	p := &contract.Principal{UserID: userAdmin, Env: contract.EnvTest, ActAs: "sales"}
	s, err := d.Subject(context.Background(), fixtureKey, p)
	if err != nil || s.Admin || !reflect.DeepEqual(s.RoleIDs, []string{salesRole}) || s.UserID != userAdmin.String() {
		t.Fatalf("%+v %v", s, err)
	}
	p.UserID = userSales
	if _, err := d.Subject(context.Background(), fixtureKey, p); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非管理员：%v", err)
	}
}

// 业务管理员（第 8.3.1 节）：BizAdmin 标志；读条目为全部行，写没有条目；角色名不含被 DSL 遮蔽的内置名。
func TestDeciderSubjectBizAdmin(t *testing.T) {
	d := newDecider(t)
	biz := uuid.MustParse("01900000-0000-7000-8000-0000000000e1")
	d.Subjects.(fakeSubjects)[biz] = authz.Subject{UserID: biz.String(), RoleIDs: []string{authz.BizAdminRoleID}}
	s, err := d.Subject(context.Background(), fixtureKey, &contract.Principal{UserID: biz})
	if err != nil || !s.BizAdmin || s.Admin || !reflect.DeepEqual(s.RoleNames, []string{"biz_admin"}) {
		t.Fatalf("%+v %v", s, err)
	}
	es, err := d.Entries(context.Background(), fixtureKey, s, "customer", "read", "t")
	if err != nil || len(es) != 1 || es[0].Rows.SQL != "true" {
		t.Fatalf("%+v %v", es, err)
	}
	if es, _ := d.Entries(context.Background(), fixtureKey, s, "customer", "update", "t"); len(es) != 0 {
		t.Fatalf("业务管理员没有写条目：%+v", es)
	}
}

// 对象标题与 DSL 默认角色进入 authz 输入（role.list 的 summary 与 default）。
func TestAuthzInputTitleAndDefault(t *testing.T) {
	in := AuthzInput(fixtureApp(t, nil))
	for _, o := range in.Objects {
		if o.Title == "" {
			t.Fatalf("对象 %s 缺少标题", o.Name)
		}
	}
}
