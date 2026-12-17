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

// scopeLevel 把 scope 拆成资源与级别（read < write < admin）；不是分级 scope 时 level 为 0。
func scopeLevel(s string) (resource string, level int) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, 0
	}
	switch s[i+1:] {
	case "read":
		return s[:i], 1
	case "write":
		return s[:i], 2
	case "admin":
		return s[:i], 3
	}
	return s, 0
}

// ScopeSatisfied 报告已授予的 scope 是否满足 need 中任一项（规格第 8.2 节）。
// admin 包含 write，write 包含 read；need 中资源段为 `*`（例如 `app:*:read`）时匹配任意应用。
// need 为空时一律不满足（这样的能力不经 MCP 调用）。
func ScopeSatisfied(have, need []string) bool {
	for _, n := range need {
		nres, nlv := scopeLevel(n)
		for _, h := range have {
			hres, hlv := scopeLevel(h)
			if nlv == 0 || hlv == 0 {
				if n == h {
					return true
				}
				continue
			}
			if hlv >= nlv && resourceMatch(nres, hres) {
				return true
			}
		}
	}
	return false
}

func resourceMatch(pattern, res string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == res
	}
	ps, rs := strings.Split(pattern, ":"), strings.Split(res, ":")
	if len(ps) != len(rs) {
		return false
	}
	for i := range ps {
		if ps[i] != "*" && ps[i] != rs[i] {
			return false
		}
	}
	return true
}
