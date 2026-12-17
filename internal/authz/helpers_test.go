package authz

import (
	"slices"
	"strconv"

	"github.com/zeokeel/zeokeel/internal/expr"
)

var testEngine = expr.NewEngine(expr.EngineOptions{})

// crmApp 是测试用的应用模型（相当于一份 CRM DSL 经 cmd/zeokeel 适配后的输入），每次调用返回新副本。
func crmApp(key string) AppInput {
	return AppInput{
		Key:        key,
		TimeZone:   "Asia/Shanghai",
		AppActions: []string{"calc_forecast"},
		Objects: []ObjectInput{
			{Name: "customer", ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401", Fields: []FieldInput{
				{Name: "name", Type: "text", MaxLength: 200},
				{Name: "level", Type: "enum"},
				{Name: "phone", Type: "text", MaxLength: 50},
			}},
			{Name: "opportunity", ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E410", Fields: []FieldInput{
				{Name: "name", Type: "text", MaxLength: 200},
				{Name: "amount", Type: "money"},
				{Name: "discount", Type: "decimal"},
				{Name: "sales", Type: "user"},
				{Name: "members", Type: "multiuser"},
				{Name: "stage", Type: "enum"},
				{Name: "code", Type: "autonumber", Computed: true},
			},
				StateField:  "stage",
				Transitions: []TransitionInput{{Name: "win"}, {Name: "lose", Roles: []string{"sales_manager"}}},
				Actions:     []string{"recalc"},
			},
		},
		Roles: []RoleInput{
			{Name: "sales", ID: roleSales, AppActions: []string{"calc_forecast"}, Permissions: []PermissionInput{
				{Objects: []string{"customer"}, Actions: []string{"read", "create", "update"},
					Rows: []RowInput{{Scope: "owner"}}, Deny: []string{"phone"}},
				{Objects: []string{"opportunity"}, Actions: []string{"read", "create", "update"},
					Rows: []RowInput{{Scope: "owner"}}, ReadOnly: []string{"amount"}},
				{Objects: []string{"customer"}, Actions: []string{"read", "assign"},
					Rows: []RowInput{{Filter: "!has(self.owner_id)"}}},
				{Objects: []string{"opportunity"}, Actions: []string{"win", "lose"}, Rows: []RowInput{{Scope: "owner"}},
					When: "!has(self.discount) || self.discount <= 0.2 || user.hasRole('sales_manager')"},
			}},
			{Name: "sales_manager", ID: roleManager, Permissions: []PermissionInput{
				{Objects: []string{"opportunity"}, Actions: []string{"read", "update", "delete"}, Rows: []RowInput{
					{Scope: "subordinates"}, {Scope: "created_by_me"}, {Scope: "field", Field: "members"}, {Scope: "field", Field: "sales"}}},
				{Objects: []string{"customer"}, Actions: []string{"read"}, Rows: []RowInput{{Scope: "department"}}},
			}},
			{Name: "viewer", ID: roleViewer, AppActions: []string{"*"}, Permissions: []PermissionInput{
				{Objects: []string{"*"}, Actions: []string{"read"}},
			}},
			{Name: "big_deals", ID: roleBig, Permissions: []PermissionInput{
				{Objects: []string{"opportunity"}, Actions: []string{"*"},
					Rows: []RowInput{{Filter: "self.amount >= 100000.0 && user.id in self.members"}}},
			}},
		},
	}
}

// role 返回名为 name 的角色输入（测试中修改用）。
func (a *AppInput) role(name string) *RoleInput {
	for i := range a.Roles {
		if a.Roles[i].Name == name {
			return &a.Roles[i]
		}
	}
	panic(name)
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }
