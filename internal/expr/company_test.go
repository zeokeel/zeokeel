package expr

import (
	"reflect"
	"testing"
)

// 组织内多公司（ADR-095）：user.company 为主公司（没有时不出现），user.companies 为所属公司列表（默认空）。
func TestEvalUserCompany(t *testing.T) {
	with := &User{ID: "u1", Company: "c1", Companies: []string{"c1", "c2"}}
	without := &User{ID: "u2"}
	cases := []struct {
		src  string
		user *User
		want any
	}{
		{"user.company", with, "c1"},
		{"has(user.company)", with, true},
		{"has(user.company)", without, false},
		{"user.companies", with, []any{"c1", "c2"}},
		{"'c2' in user.companies", with, true},
		{"size(user.companies)", without, int64(0)},
	}
	for _, c := range cases {
		got, err := evalOne(t, Decls{}, c.src, Activation{User: c.user})
		if err != nil {
			t.Fatalf("%q：%v", c.src, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q = %#v，期望 %#v", c.src, got, c.want)
		}
	}
	env := mustEnv(t, Decls{})
	if _, err := env.Compile("user.company == 1", AnyResult); err == nil {
		t.Error("user.company 应为 string")
	}
}
