package authz

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 6.20.6 节：测试环境中的有效角色 = 测试环境绑定 ∪ 隐式 rol_admin（当且仅当正式版有效角色含 rol_admin）。
func TestSubjectsTestEnvImplicitAdmin(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	admin, member, outsider := uuid.New(), uuid.New(), uuid.New()
	loads := map[string]int{}
	s := NewSubjects(nil, SubjectsOptions{Now: func() time.Time { return now }})
	s.load = func(_ context.Context, app string, u uuid.UUID) (Subject, error) {
		loads[app]++
		sub := Subject{UserID: u.String(), RoleIDs: []string{}, DeptIDs: []string{}}
		switch {
		case app == "crm" && u == admin:
			sub.RoleIDs = []string{AdminRoleID, "rol_sales"}
		case app == "crm@test" && u == member:
			sub.RoleIDs = []string{"rol_trial"}
		case app == "crm@test" && u == admin:
			sub.RoleIDs = []string{"rol_trial"}
		}
		return sub, nil
	}
	got, err := s.Subject(ctx, "crm@test", admin)
	if err != nil || !slices.Equal(got.RoleIDs, []string{"rol_trial", AdminRoleID}) {
		t.Fatalf("正式版管理员在测试环境隐式为管理员：%v %v", got.RoleIDs, err)
	}
	got, _ = s.Subject(ctx, "crm@test", member)
	if !slices.Equal(got.RoleIDs, []string{"rol_trial"}) {
		t.Fatalf("测试成员只有测试绑定：%v", got.RoleIDs)
	}
	got, _ = s.Subject(ctx, "crm@test", outsider)
	if len(got.RoleIDs) != 0 {
		t.Fatalf("非成员没有任何角色：%v", got.RoleIDs)
	}
	// 正式版的其他角色（rol_sales）不带入测试环境
	if got, _ := s.Subject(ctx, "crm@test", admin); slices.Contains(got.RoleIDs, "rol_sales") {
		t.Fatal("只有 rol_admin 隐式带入")
	}

	// 正式版 roles_changed 使两个环境的缓存都失效；测试环境 roles_changed 只失效测试环境
	before := loads["crm@test"]
	s.HandleEvent(store.Event{Type: store.EventRolesChanged, App: "crm"})
	s.Subject(ctx, "crm@test", member)
	if loads["crm@test"] != before+1 {
		t.Fatal("正式版成员变化应使测试环境缓存失效")
	}
	prod := loads["crm"]
	s.Subject(ctx, "crm", admin)
	s.HandleEvent(store.Event{Type: store.EventRolesChanged, App: "crm", Env: "test"})
	s.Subject(ctx, "crm", admin)
	s.Subject(ctx, "crm@test", member)
	if loads["crm"] != prod+1 || loads["crm@test"] != before+2 {
		t.Fatalf("测试环境 roles_changed 只失效测试环境：prod %d→%d test %d", prod, loads["crm"], loads["crm@test"])
	}
}

// 第 6.20.3 节："以角色视角试用"：有效角色替换为该角色，用户 ID 不变。
func TestSubjectForPrincipalActAs(t *testing.T) {
	ctx := context.Background()
	u := uuid.New()
	s := NewSubjects(nil, SubjectsOptions{})
	s.load = func(_ context.Context, app string, user uuid.UUID) (Subject, error) {
		return Subject{UserID: user.String(), RoleIDs: []string{AdminRoleID}, DeptIDs: []string{"d1"}}, nil
	}
	pol := &Policy{roleByName: map[string]string{"sales": "rol_sales"}}
	p := &contract.Principal{UserID: u, Env: contract.EnvTest, ActAs: "sales"}
	got, err := s.ForPrincipal(ctx, "crm", p, pol)
	if err != nil || !slices.Equal(got.RoleIDs, []string{"rol_sales"}) || got.UserID != u.String() || !slices.Equal(got.DeptIDs, []string{"d1"}) {
		t.Fatalf("%+v %v", got, err)
	}
	// 角色不存在：forbidden
	p.ActAs = "nobody"
	if _, err := s.ForPrincipal(ctx, "crm", p, pol); !isForbidden(err) {
		t.Fatalf("未知角色：%v", err)
	}
	// admin 视角即本人（不裁剪）
	p.ActAs = "admin"
	if got, err := s.ForPrincipal(ctx, "crm", p, pol); err != nil || !slices.Equal(got.RoleIDs, []string{AdminRoleID}) {
		t.Fatalf("%v %v", got.RoleIDs, err)
	}
	// 非应用管理员：forbidden
	s2 := NewSubjects(nil, SubjectsOptions{})
	s2.load = func(_ context.Context, app string, user uuid.UUID) (Subject, error) {
		return Subject{UserID: user.String(), RoleIDs: []string{"rol_sales"}}, nil
	}
	p.ActAs = "sales"
	if _, err := s2.ForPrincipal(ctx, "crm", p, pol); !isForbidden(err) {
		t.Fatalf("非管理员：%v", err)
	}
	// 正式版：forbidden
	p.Env = contract.EnvProd
	if _, err := s.ForPrincipal(ctx, "crm", p, pol); !isForbidden(err) {
		t.Fatalf("正式版：%v", err)
	}
	// 不带 ActAs：按 Env 选择应用引用
	p.ActAs, p.Env = "", contract.EnvTest
	var seen string
	s.load = func(_ context.Context, app string, user uuid.UUID) (Subject, error) {
		seen = app
		return Subject{UserID: user.String()}, nil
	}
	s.InvalidateAll()
	if _, err := s.ForPrincipal(ctx, "crm", p, pol); err != nil || seen != "crm" {
		// 先读测试环境，再读正式版判断隐式管理员：最后一次加载为正式版
		t.Fatalf("%q %v", seen, err)
	}
}

func isForbidden(err error) bool {
	ce, ok := err.(*contract.Error)
	return ok && ce.Code == contract.CodeForbidden
}
