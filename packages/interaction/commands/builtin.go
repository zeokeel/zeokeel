// Port of DSH packages/interaction/commands/src/builtin.ts
// (`@deepseek-ai/dsh-commands/builtin`).
//
// First-party command identities and input spellings shared by Host and
// Client adapters.

package commands

// BuiltinCommandName is a stable first-party capability, independent of its
// registered command name.
type BuiltinCommandName string

// The builtin capabilities, in DSH declaration order.
const (
	BuiltinGoal       BuiltinCommandName = "goal"
	BuiltinPlan       BuiltinCommandName = "plan"
	BuiltinFeedback   BuiltinCommandName = "feedback"
	BuiltinCompact    BuiltinCommandName = "compact"
	BuiltinPermission BuiltinCommandName = "permission"
	BuiltinExport     BuiltinCommandName = "export"
)

var builtinOrder = []BuiltinCommandName{BuiltinGoal, BuiltinPlan, BuiltinFeedback, BuiltinCompact, BuiltinPermission, BuiltinExport}

var builtins = map[BuiltinCommandName]CommandDefinitionId{
	BuiltinGoal:       "@deepseek-ai/dsh-command-goal",
	BuiltinPlan:       "@deepseek-ai/dsh-plan-mode",
	BuiltinFeedback:   "@deepseek-ai/dsh-command-feedback",
	BuiltinCompact:    "@deepseek-ai/dsh-command-compact",
	BuiltinPermission: "@deepseek-ai/dsh-permission-presets",
	BuiltinExport:     "@deepseek-ai/dsh-session-log-export",
}

// BuiltinDefinitionID is the definition identity of one builtin capability.
func BuiltinDefinitionID(name BuiltinCommandName) CommandDefinitionId { return builtins[name] }

// BuiltinCommandTokens are the English ("en") and Simplified Chinese ("zh")
// spellings recognized by command input.
var BuiltinCommandTokens = map[string]map[BuiltinCommandName]string{
	"en": {BuiltinGoal: "goal", BuiltinPlan: "plan", BuiltinFeedback: "feedback", BuiltinCompact: "compact", BuiltinPermission: "permission", BuiltinExport: "export"},
	"zh": {BuiltinGoal: "目标", BuiltinPlan: "计划", BuiltinFeedback: "反馈", BuiltinCompact: "压缩", BuiltinPermission: "权限", BuiltinExport: "导出"},
}

// tokenAliases maps zh then en spellings to their capability (later wins,
// as DSH's Map construction).
var tokenAliases = func() map[string]BuiltinCommandName {
	aliases := map[string]BuiltinCommandName{}
	for _, name := range builtinOrder {
		aliases[BuiltinCommandTokens["zh"][name]] = name
		aliases[BuiltinCommandTokens["en"][name]] = name
	}
	return aliases
}()

// BuiltinCommandNameOf identifies a first-party definition after scoped
// shadowing; ok false for another definition.
func BuiltinCommandNameOf(descriptor CommandDescriptor) (BuiltinCommandName, bool) {
	for _, name := range builtinOrder {
		if descriptor.DefinitionID == builtins[name] {
			return name, true
		}
	}
	return "", false
}

// ResolveCommand resolves typed spelling (name without its leading slash)
// without overriding an exact scoped command name: aliases only select their
// first-party definition. It returns the index into descriptors, or -1.
func ResolveCommand(token string, descriptors []CommandDescriptor) int {
	for i, descriptor := range descriptors {
		if descriptor.Name == token {
			return i
		}
	}
	name, ok := tokenAliases[token]
	if !ok {
		return -1
	}
	for i, descriptor := range descriptors {
		if descriptor.DefinitionID == builtins[name] {
			return i
		}
	}
	return -1
}
