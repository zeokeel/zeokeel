package federation

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

var (
	prefixRe  = regexp.MustCompile(`^[a-z][a-z0-9]{1,15}$`)
	toolKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// maxToolNameLen 是 MCP 工具名上限（规格第 10.2 节）。
const maxToolNameLen = 48

// ValidPrefix 报告外部服务命名空间前缀是否合法（规格第 10.14.1 节）。
func ValidPrefix(p string) bool { return prefixRe.MatchString(p) }

// CapabilityID 返回外部工具的能力 ID：platform.ext.<prefix>.<工具键>。
func CapabilityID(prefix, key string) string { return "platform.ext." + prefix + "." + key }

// ToolName 返回外部工具在平台端点上的 MCP 工具名：ext_<prefix>_<工具键>。
func ToolName(prefix, key string) string { return "ext_" + prefix + "_" + key }

// baseKey 把外部名规范化为 [a-z0-9_]：转小写、非法字符换成 _、合并连续 _、去掉首尾 _，数字开头加 t_。
func baseKey(name string) string {
	var b strings.Builder
	lastUnderscore := false
	for _, r := range strings.ToLower(name) {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !ok {
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
			continue
		}
		b.WriteRune(r)
		lastUnderscore = false
	}
	k := strings.Trim(b.String(), "_")
	if k != "" && k[0] >= '0' && k[0] <= '9' {
		k = "t_" + k
	}
	return k
}

func shortHash(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:3])
}

// assignKeys 为外部名分配工具键（规格第 10.14.1 节）；按 names 顺序，先到者保留基础键。
func assignKeys(prefix string, names []string) map[string]string {
	return assignKeysWith(prefix, nil, names)
}

// assignKeysWith 在已有映射（外部名 → 工具键，保持不变）之外为新名称分配不冲突的工具键。
func assignKeysWith(prefix string, existing map[string]string, names []string) map[string]string {
	out := map[string]string{}
	used := map[string]bool{}
	for n, k := range existing {
		out[n] = k
		used[k] = true
	}
	maxKey := maxToolNameLen - len(ToolName(prefix, ""))
	for _, n := range names {
		if _, ok := out[n]; ok {
			continue
		}
		k := baseKey(n)
		if k == "" || len(k) > maxKey || used[k] {
			suffix := "_" + shortHash(n)
			if k == "" {
				k = "t"
			}
			if len(k)+len(suffix) > maxKey {
				k = strings.TrimRight(k[:maxKey-len(suffix)], "_")
			}
			k += suffix
		}
		out[n] = k
		used[k] = true
	}
	return out
}
