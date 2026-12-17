package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeRoleAdminSource struct {
	ex       authz.Explanation
	assigned string
}

func (f *fakeRoleAdminSource) Explain(context.Context, string, uuid.UUID) (authz.Explanation, error) {
	return f.ex, nil
}

func (f *fakeRoleAdminSource) AssignOwner(_ context.Context, app string, _, _ uuid.UUID, reason, _ string) (bool, error) {
	f.assigned = app + "/" + reason
	return true, nil
}

func (f *fakeRoleAdminSource) OwnerCount(context.Context, string) (int, error) { return 2, nil }

func TestAppRoleAdminAdapter(t *testing.T) {
	src := &fakeRoleAdminSource{ex: authz.Explanation{Roles: []authz.ExplainedRole{{ID: "rol_developer", Name: "developer", Title: "应用开发者", Level: "developer",
		Sources: []authz.RoleSource{{Type: "group", ID: "g1", Name: "信息化组"}}}}}}
	a := appRoleAdmin{roles: func() roleAdminSource { return src }}
	ex, err := a.Explain(context.Background(), "asset", uuid.New())
	if err != nil || len(ex.Roles) != 1 || ex.Roles[0].Sources[0].Name != "信息化组" || ex.Test != nil {
		t.Fatalf("Explain 转换: %+v %v", ex, err)
	}
	if created, err := a.AssignOwner(context.Background(), "asset", uuid.New(), uuid.New(), "离职", "r"); err != nil || !created || src.assigned != "asset/离职" {
		t.Fatalf("AssignOwner: %v %v %s", created, err, src.assigned)
	}
	if n, err := a.OwnerCount(context.Background(), "asset"); err != nil || n != 2 {
		t.Fatalf("OwnerCount: %d %v", n, err)
	}
	// authz.Roles 尚未创建：unavailable
	_, err = appRoleAdmin{roles: func() roleAdminSource { return nil }}.OwnerCount(context.Background(), "asset")
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeUnavailable {
		t.Fatalf("未就绪应为 unavailable: %v", err)
	}
}
