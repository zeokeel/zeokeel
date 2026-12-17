package authz

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

type countingLoader struct {
	calls int
	err   error
}

func (l *countingLoader) load(_ context.Context, app string, user uuid.UUID) (Subject, error) {
	l.calls++
	if l.err != nil {
		return Subject{}, l.err
	}
	return Subject{UserID: user.String(), RoleIDs: []string{"rol_" + app}, DeptIDs: []string{}}, nil
}

func newCachedSubjects(l *countingLoader, now *time.Time) *Subjects {
	s := NewSubjects(nil, SubjectsOptions{Now: func() time.Time { return *now }})
	s.load = l.load
	return s
}

// 有效角色按用户缓存 60 秒；成员变更时按应用失效（第 8.3 节）。
func TestSubjectsCache(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	l := &countingLoader{}
	s := newCachedSubjects(l, &now)
	u := uuid.New()
	got, err := s.Subject(ctx, "crm", u)
	if err != nil || !reflect.DeepEqual(got.RoleIDs, []string{"rol_crm"}) {
		t.Fatal(got, err)
	}
	s.Subject(ctx, "crm", u)
	if l.calls != 1 {
		t.Fatal("应命中缓存")
	}
	s.Subject(ctx, "hr", u)
	if l.calls != 2 {
		t.Fatal("不同应用分别缓存")
	}
	now = now.Add(59 * time.Second)
	s.Subject(ctx, "crm", u)
	if l.calls != 2 {
		t.Fatal("60 秒内命中")
	}
	now = now.Add(2 * time.Second)
	s.Subject(ctx, "crm", u)
	if l.calls != 3 {
		t.Fatal("过期后重新读取")
	}
	s.Subject(ctx, "hr", u) // hr 也已过期，重新读取（4）
	s.Invalidate("crm")
	s.Subject(ctx, "crm", u)
	s.Subject(ctx, "hr", u)
	if l.calls != 5 {
		t.Fatalf("只失效 crm：%d", l.calls)
	}
	s.HandleEvent(store.Event{Type: store.EventRolesChanged, App: "hr"})
	s.HandleEvent(store.Event{Type: store.EventSettingsChanged, App: "crm"})
	s.Subject(ctx, "crm", u)
	s.Subject(ctx, "hr", u)
	if l.calls != 6 {
		t.Fatalf("roles_changed 失效 hr：%d", l.calls)
	}
	s.InvalidateAll()
	s.Subject(ctx, "crm", u)
	if l.calls != 7 {
		t.Fatal("InvalidateAll")
	}
	// 不带 app 的 roles_changed 表示所有应用（第 4.3 节、第 8.3 节）
	s.Subject(ctx, "hr", u)
	if l.calls != 8 {
		t.Fatalf("前提：%d", l.calls)
	}
	s.HandleEvent(store.Event{Type: store.EventRolesChanged})
	s.Subject(ctx, "crm", u)
	s.Subject(ctx, "hr", u)
	if l.calls != 10 {
		t.Fatalf("不带 app 的 roles_changed 应使所有应用失效：%d", l.calls)
	}
	// 错误不缓存
	l.err = errors.New("boom")
	s.InvalidateAll()
	if _, err := s.Subject(ctx, "crm", u); err == nil {
		t.Fatal("应返回错误")
	}
	l.err = nil
	if _, err := s.Subject(ctx, "crm", u); err != nil {
		t.Fatal(err)
	}
	// 返回值是副本，调用方修改不影响缓存
	got, _ = s.Subject(ctx, "crm", u)
	got.RoleIDs[0] = "x"
	again, _ := s.Subject(ctx, "crm", u)
	if again.RoleIDs[0] != "rol_crm" {
		t.Fatal("缓存被修改")
	}
}

// system 用户隐式拥有 rol_admin，不读 role_binding（第 8.3 节）。
func TestSubjectsSystem(t *testing.T) {
	now := time.Now()
	l := &countingLoader{}
	s := newCachedSubjects(l, &now)
	got, err := s.Subject(context.Background(), "crm", contract.SystemUserID)
	if err != nil || !reflect.DeepEqual(got, SystemSubject()) || l.calls != 0 {
		t.Fatal(got, err)
	}
}

// 会话变量（第 4.2.3 节）。
func TestSessionFor(t *testing.T) {
	s := Subject{UserID: userA, RoleIDs: []string{roleSales}, DeptIDs: []string{deptA}}
	got := SessionFor(s, "req-1")
	want := store.Session{UserID: userA, RoleIDs: []string{roleSales}, DeptIDs: []string{deptA}, RequestID: "req-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if got := SessionFor(SystemSubject(), "r"); !reflect.DeepEqual(got, store.SystemSession("r")) {
		t.Fatalf("%+v %+v", got, store.SystemSession("r"))
	}
	empty := SessionFor(Subject{UserID: userA}, "r")
	if empty.RoleIDs == nil || empty.DeptIDs == nil {
		t.Fatal("空数组而非 nil")
	}
	now := time.Now()
	sub := newCachedSubjects(&countingLoader{}, &now)
	u := uuid.New()
	sess, err := sub.Session(context.Background(), "crm", u, "req")
	if err != nil || sess.UserID != u.String() || sess.RequestID != "req" || !reflect.DeepEqual(sess.RoleIDs, []string{"rol_crm"}) {
		t.Fatal(sess, err)
	}
}
