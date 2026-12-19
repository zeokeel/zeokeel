package mcpserver

import "strings"

// scope 等级：同一前缀（platform 或 app:<key>）下 admin ⊇ write ⊇ read（规格第 8.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var scopeRank = map[string]int{"read": 1, "write": 2, "admin": 3}

// splitScope 把 "app:crm:write" 拆为前缀 "app:crm" 与等级 2；不是分级 scope 时 rank 为 0。
func splitScope(s string) (prefix string, rank int) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, 0
	}
	r, ok := scopeRank[s[i+1:]]
	if !ok {
		return s, 0
	}
	return s[:i], r
}

// scopeSatisfied 报告已授予的 scope 是否满足 required 中的任意一个（满足其一即可，规格第 10.1.1 节）。
// 空的 required 视为无需 scope。
func scopeSatisfied(granted, required []string) bool {
	if len(required) == 0 {
		return true
	}
	for _, req := range required {
		rp, rr := splitScope(req)
		for _, g := range granted {
			if g == req {
				return true
			}
			gp, gr := splitScope(g)
			if rr > 0 && gr >= rr && gp == rp {
				return true
			}
		}
	}
	return false
}

// weakestScope 返回 required 中权限最小的一个（用于 WWW-Authenticate 的 scope 参数）。
func weakestScope(required []string) string {
	best, bestRank := "", 1<<30
	for _, s := range required {
		_, r := splitScope(s)
		if r == 0 {
			r = 1 << 20
		}
		if r < bestRank {
			best, bestRank = s, r
		}
	}
	return best
}
