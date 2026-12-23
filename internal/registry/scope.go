package registry

import (
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// appAdminDomains 是需要 `app:<key>:admin` scope 的应用领域（规格第 8.2 节），不论 Kind。
var appAdminDomains = []string{"dsl", "migration", "role", "trash"}

// appAdminCapabilities 是需要 `app:<key>:admin` scope 的单个能力（去掉 `<app>.` 前缀）。
var appAdminCapabilities = []string{"bi.credentials.reset", "sql.query", "flow.cancel", "approval.reassign"}

// DefaultScopes 按规格第 8.2 节给出能力默认需要的 OAuth scope（满足其一即可）。
// 平台 mutation / job 默认需要 platform:admin；自助类能力（platform:write）须由领域包显式声明。
// `<app>.secret.*` 不属于任何 scope（只能由界面会话调用），返回 nil。
func DefaultScopes(scope contract.Scope, app, id string, kind contract.Kind) []string {
	if scope == contract.ScopePlatform {
		if kind == contract.KindQuery {
			return []string{"platform:read"}
		}
		return []string{"platform:admin"}
	}
	rest := strings.TrimPrefix(id, app+".")
	domain, _, _ := strings.Cut(rest, ".")
	if domain == "secret" {
		return nil
	}
	prefix := "app:" + app + ":"
	for _, d := range appAdminDomains {
		if domain == d {
			return []string{prefix + "admin"}
		}
	}
	for _, c := range appAdminCapabilities {
		if rest == c {
			return []string{prefix + "admin"}
		}
	}
	if kind == contract.KindQuery {
		return []string{prefix + "read"}
	}
	return []string{prefix + "write"}
}

// ScopeSatisfied 报告已授予的 scope 是否满足 need 中任一项（规格第 8.2 节）；实现在 contract（ADR-523：
// 平台能力的 handler 也要按应用 scope 收窄，例如 platform.search）。
func ScopeSatisfied(have, need []string) bool { return contract.ScopeSatisfied(have, need) }
