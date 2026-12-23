package contract

import "strings"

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
