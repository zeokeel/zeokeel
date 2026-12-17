package registry

import (
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

var (
	capabilityIDRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)
	toolNameRe     = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)
)

// MaxToolNameLen 是 MCP 工具名的最大长度（规格第 10.2 节）。
const MaxToolNameLen = 48

// ValidCapabilityID 报告能力 ID 是否符合 `<scope>.<path>`（小写、点分隔）的命名规则（规格第 10.2 节）。
func ValidCapabilityID(id string) bool { return capabilityIDRe.MatchString(id) }

// ValidToolName 报告 MCP 工具名是否只含 [a-z0-9_] 且不超过 48 字符（规格第 10.2 节）。
func ValidToolName(name string) bool { return toolNameRe.MatchString(name) }

// DefaultToolName 生成默认 MCP 工具名：去掉 `<app>.` 或 `platform.` 前缀，点换成下划线（规格第 10.2 节）。
// 工具名到能力 ID 的反向映射保存在快照中，不得用字符串拆分还原。
func DefaultToolName(scope contract.Scope, app, id string) string {
	prefix := "platform."
	if scope == contract.ScopeApp {
		prefix = app + "."
	}
	return strings.ReplaceAll(strings.TrimPrefix(id, prefix), ".", "_")
}
