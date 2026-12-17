package data

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/expr"
)

// TestDefaultValueMyDepartment：默认值 $my_department 取写入者的主部门（第 6.3、7.2 节）；没有主部门时不填。
func TestDefaultValueMyDepartment(t *testing.T) {
	s := &Service{}
	dept := uuid.NewString()
	w := &wctx{actor: uuid.New(), euser: &expr.User{PrimaryDepartment: dept}}
	if got := s.defaultValue(w, "$my_department"); got != dept {
		t.Fatalf("$my_department = %v，期望 %s", got, dept)
	}
	w.euser = &expr.User{}
	if got := s.defaultValue(w, "$my_department"); got != nil {
		t.Fatalf("没有主部门时应为 nil，得到 %v", got)
	}
	w.euser = nil
	if got := s.defaultValue(w, "$my_department"); got != nil {
		t.Fatalf("没有用户上下文时应为 nil，得到 %v", got)
	}
}
