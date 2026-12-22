package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// 【当前信息】自动注入（ADR-502）：日期时间、员工姓名与部门之外，还有公司名称（组织架构的根部门）、
// 员工的身份与应用角色、界面语言（员工在偏好里选过时）。员工不用写任何东西。
func TestAgentCurrentInfoInjected(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("info_user"))
	root, dept := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	company := uniq("示例科技有限公司")
	e.exec(t, `INSERT INTO platform.department (id, name, parent_id, status, sort) VALUES ($1, $2, NULL, 'active', 0)`, root, company)
	e.exec(t, `INSERT INTO platform.department (id, name, parent_id, status, sort) VALUES ($1, '华东销售部', $2, 'active', 0)`, dept, root)
	e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, user, dept)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('app_creator', 'user', $1)`, user)
	e.mustInvoke(t, principal(user), "platform.ui.preferences.set", map[string]any{"key": "locale", "value": "en-US"})

	sys, _, _ := e.svc.agentPersonaTurn(ctx, &Task{ID: uuid.New(), UserID: user, Goal: "写一封邮件", CreatedAt: e.svc.d.Now()})
	for _, want := range []string{"【当前信息】", "华东销售部", "公司：" + company, "身份：应用构建者", "界面语言：English"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("缺少 %q：\n%s", want, sys)
		}
	}

	// 没有身份、没选过语言时不写这两项
	other := e.seedUser(t, uniq("info_other"))
	sys, _, _ = e.svc.agentPersonaTurn(ctx, &Task{ID: uuid.New(), UserID: other, Goal: "你好", CreatedAt: e.svc.d.Now()})
	if strings.Contains(sys, "身份：") || strings.Contains(sys, "界面语言：") {
		t.Fatalf("没有身份 / 语言时不写：\n%s", sys)
	}
}
