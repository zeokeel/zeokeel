package adapt

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func TestAuthzInput(t *testing.T) {
	in := AuthzInput(fixtureApp(t, nil))
	if in.Key != fixtureKey || in.TimeZone != "Asia/Shanghai" {
		t.Fatalf("Key/TimeZone = %q %q", in.Key, in.TimeZone)
	}
	if !reflect.DeepEqual(in.AppActions, []string{"sync_all"}) {
		t.Fatalf("AppActions = %v", in.AppActions)
	}
	if len(in.Objects) != 2 || in.Objects[0].Name != "customer" || in.Objects[1].Name != "opportunity" {
		t.Fatalf("Objects = %+v", in.Objects)
	}
	cust := in.Objects[0]
	if cust.ID != "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401" || cust.StateField != "" || len(cust.Actions) != 0 {
		t.Fatalf("customer = %+v", cust)
	}
	wantCust := []authz.FieldInput{
		{Name: "name", Type: "text", MaxLength: 200},
		{Name: "level", Type: "enum"},
		{Name: "deal_total", Type: "money", Computed: true},
	}
	if !reflect.DeepEqual(cust.Fields, wantCust) {
		t.Fatalf("customer.Fields = %+v", cust.Fields)
	}
	opp := in.Objects[1]
	byName := map[string]authz.FieldInput{}
	for _, f := range opp.Fields {
		byName[f.Name] = f
	}
	checks := map[string]authz.FieldInput{
		"customer":   {Name: "customer", Type: "ref"},
		"reviewer":   {Name: "reviewer", Type: "user"},
		"watchers":   {Name: "watchers", Type: "multiuser", MaxItems: 5},
		"contacts":   {Name: "contacts", Type: "multiref"},
		"double":     {Name: "double", Type: "money", Computed: true},
		"code":       {Name: "code", Type: "autonumber", Computed: true},
		"close_date": {Name: "close_date", Type: "date"},
		"won":        {Name: "won", Type: "boolean"},
		"quantity":   {Name: "quantity", Type: "integer"},
		"rate":       {Name: "rate", Type: "decimal"},
	}
	for n, w := range checks {
		if byName[n] != w {
			t.Errorf("%s = %+v，期望 %+v", n, byName[n], w)
		}
	}
	if opp.Fields[0].Name != "name" || len(opp.Fields) != 16 {
		t.Fatalf("字段顺序/数量：%d %s", len(opp.Fields), opp.Fields[0].Name)
	}
	if opp.StateField != "stage" {
		t.Fatalf("StateField = %q", opp.StateField)
	}
	wantTr := []authz.TransitionInput{{Name: "quote"}, {Name: "lose", Roles: []string{"sales"}}}
	if !reflect.DeepEqual(opp.Transitions, wantTr) {
		t.Fatalf("Transitions = %+v", opp.Transitions)
	}
	if !reflect.DeepEqual(opp.Actions, []string{"recalc"}) {
		t.Fatalf("Actions = %v", opp.Actions)
	}
	if len(in.Roles) != 2 {
		t.Fatalf("Roles = %+v", in.Roles)
	}
	sales := in.Roles[0]
	if sales.Title != "销售" || in.Roles[1].Title != "经理" {
		t.Fatalf("角色标题应取 metadata.title：%q %q", sales.Title, in.Roles[1].Title)
	}
	if sales.Name != "sales" || sales.ID != "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430" || !reflect.DeepEqual(sales.AppActions, []string{"sync_all"}) {
		t.Fatalf("sales = %+v", sales)
	}
	wantPerms := []authz.PermissionInput{
		{Objects: []string{"customer"}, Actions: []string{"read"}},
		{Objects: []string{"opportunity"}, Actions: []string{"read", "create", "update", "lose"},
			Rows: []authz.RowInput{{Scope: "owner"}, {Scope: "field", Field: "watchers"},
				{Filter: "self.stage == 'won' && self.reviewer == user.id"}},
			Deny: []string{"secret"}, ReadOnly: []string{"amount", "rate"}},
		{Objects: []string{"opportunity"}, Actions: []string{"delete"}, Rows: []authz.RowInput{{Scope: "owner"}},
			When: "self.stage == 'lead'"},
	}
	if !reflect.DeepEqual(sales.Permissions, wantPerms) {
		t.Fatalf("sales.Permissions =\n%+v\n期望\n%+v", sales.Permissions, wantPerms)
	}
	mgr := in.Roles[1]
	if !reflect.DeepEqual(mgr.AppActions, []string{"*"}) || mgr.Permissions[0].Objects[0] != "*" {
		t.Fatalf("manager = %+v", mgr)
	}
}

// 没有 Application 资源时时区为空（authz 按 UTC）。
func TestAuthzInputNoApplication(t *testing.T) {
	in := AuthzInput(&dsl.App{Key: "x"})
	if in.Key != "x" || in.TimeZone != "" || len(in.Objects) != 0 {
		t.Fatalf("%+v", in)
	}
}

// 输入能被 authz.Compile 接受。
func TestAuthzInputCompiles(t *testing.T) {
	p, err := authz.Compile(authz.CompileInput{App: AuthzInput(fixtureApp(t, nil)), Engine: newChecker().Engine})
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := p.RoleIDByName("sales"); !ok || id != "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430" {
		t.Fatalf("sales = %q %v", id, ok)
	}
}
