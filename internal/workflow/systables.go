package workflow

import (
	_ "embed"
	"strings"

	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed systables.sql
var sysTablesSQL string

// SysTablesDDL 返回流程引擎在 app_<key>_sys 中的建表与授权语句（outbox、flow_instance、flow_step、
// approval_instance、approval_task、webhook_state）。迁移引擎在应用创建第 4 步以 zeokeel_app_<key>_owner 执行（第 6.19.1 节）；
// 语句可重复执行（IF NOT EXISTS）。
func SysTablesDDL(key string) (string, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer("{{sys}}", n.SysSchema, "{{rw}}", n.RWRole).Replace(sysTablesSQL), nil
}
