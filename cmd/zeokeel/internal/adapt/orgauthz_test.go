package adapt

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// M3（ADR-071、077）：scopedByDepartment 与 departmentField 传给 authz；Subject 的 RoleDepts 与职级传给 data。
func TestAuthzInputOrgScope(t *testing.T) {
	app := &dsl.App{Key: "x", Roles: []*dsl.Role{{Spec: dsl.RoleSpec{ScopedByDepartment: true, Permissions: []dsl.Permission{
		{Objects: []string{"o"}, Actions: []string{"read"}, Rows: []dsl.RowScope{{Scope: "departmentField", Field: "dept", IncludeChildren: true}}},
	}}}}}
	app.Roles[0].Metadata.Name = "mgr"
	in := AuthzInput(app)
	r := in.Roles[0]
	if !r.ScopedByDept || !reflect.DeepEqual(r.Permissions[0].Rows, []authz.RowInput{{Scope: "departmentField", Field: "dept", IncludeChildren: true}}) {
		t.Fatalf("%+v", r)
	}
}

func TestDeciderSubjectRoleDepts(t *testing.T) {
	d := newDecider(t)
	u := uuid.Must(uuid.NewV7())
	d.Subjects = fakeSubjects{u: {UserID: u.String(), RoleIDs: []string{salesRole}, DeptIDs: []string{deptA},
		RoleDepts: map[string][]string{salesRole: {"0193b2c4-0000-7000-8000-0000000000d9"}}, Level: 7}}
	s, err := d.Subject(context.Background(), fixtureKey, &contract.Principal{UserID: u})
	if err != nil {
		t.Fatal(err)
	}
	if s.Level != 7 || !reflect.DeepEqual(s.RoleDepts, map[string][]string{salesRole: {"0193b2c4-0000-7000-8000-0000000000d9"}}) {
		t.Fatalf("%+v", s)
	}
	if a := authzSubject(s); a.Level != 7 || !reflect.DeepEqual(a.RoleDepts, s.RoleDepts) {
		t.Fatalf("authzSubject = %+v", a)
	}
}
