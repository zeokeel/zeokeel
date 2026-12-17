package main

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/store"
)

// app_owner_hygiene（第 15.2.1 节，ADR-227）：负责人超过 3 人、经用户组 / 部门授予、没有负责人时警告，逐个应用列出原因。
func TestOwnerHygieneCheck(t *testing.T) {
	c := ownerHygieneCheck([]appOwnerStats{
		{App: "ok", Name: "正常", Stats: authz.OwnerStats{Count: 2}},
		{App: "many", Name: "多人", Stats: authz.OwnerStats{Count: 5}},
		{App: "grp", Name: "经组", Stats: authz.OwnerStats{Count: 2, Indirect: 1}},
		{App: "none", Name: "无主", Stats: authz.OwnerStats{}},
	}, nil)
	if c.ID != "app_owner_hygiene" || c.Status != store.StatusWarning || len(c.Details) != 3 {
		t.Fatalf("%+v", c)
	}
	all := strings.Join(c.Details, "\n")
	for _, want := range []string{"多人（many）：负责人 5 人", "经组（grp）：经用户组或部门授予", "无主（none）：没有应用负责人"} {
		if !strings.Contains(all, want) {
			t.Errorf("缺少 %q：%s", want, all)
		}
	}
	if strings.Contains(all, "正常") {
		t.Error(all)
	}
	if c := ownerHygieneCheck([]appOwnerStats{{App: "ok", Stats: authz.OwnerStats{Count: 1}}}, nil); c.Status != store.StatusOK {
		t.Fatalf("%+v", c)
	}
	if c := ownerHygieneCheck(nil, []string{"x：读取失败"}); c.Status != store.StatusWarning || len(c.Details) != 1 {
		t.Fatalf("%+v", c)
	}
}
