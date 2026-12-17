package contract

import "strings"

// ReverseAPIGroup 把 API 组名按 "." 分段后逆序拼接（paas.example.com → com.example.paas，第 5.2.4 节）。
// registry.ReverseAPIGroup、schema/naming.ReverseGroup、workflow.EventTypePrefix 共用这一份实现。
func ReverseAPIGroup(group string) string {
	parts := strings.Split(group, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}
