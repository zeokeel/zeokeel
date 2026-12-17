package workflow

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/workflow/script"
)

// 脚本的 ctx.user 与 CEL 的 user 同源：含主公司与所属公司（ADR-095）。
func TestScriptUserOf(t *testing.T) {
	u := &expr.User{ID: "u1", Roles: []string{"r"}, Departments: []string{"d1"}, PrimaryDepartment: "d1", Company: "c1", Companies: []string{"c1"}}
	want := script.User{ID: "u1", Roles: []string{"r"}, Departments: []string{"d1"}, PrimaryDepartment: "d1", Company: "c1", Companies: []string{"c1"}}
	if got := scriptUserOf(u); !reflect.DeepEqual(got, want) {
		t.Fatalf("scriptUserOf = %+v", got)
	}
	if got := scriptUserOf(nil); !reflect.DeepEqual(got, script.User{}) {
		t.Fatalf("nil 用户 = %+v", got)
	}
}
