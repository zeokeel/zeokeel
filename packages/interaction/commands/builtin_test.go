// Port of DSH packages/interaction/commands/tests/builtin.spec.ts.

package commands

import "testing"

func TestBuiltinCommandResolutionFollowsIdentity(t *testing.T) {
	for _, c := range []struct {
		name BuiltinCommandName
		id   CommandDefinitionId
	}{
		{BuiltinGoal, "@deepseek-ai/dsh-command-goal"},
		{BuiltinPlan, "@deepseek-ai/dsh-plan-mode"},
		{BuiltinFeedback, "@deepseek-ai/dsh-command-feedback"},
		{BuiltinCompact, "@deepseek-ai/dsh-command-compact"},
		{BuiltinPermission, "@deepseek-ai/dsh-permission-presets"},
		{BuiltinExport, "@deepseek-ai/dsh-session-log-export"},
	} {
		descriptor := CommandDescriptor{Name: "renamed-" + string(c.name), DefinitionID: c.id, Description: "Renamed command"}
		if name, ok := BuiltinCommandNameOf(descriptor); !ok || name != c.name {
			t.Fatal(c.name, name)
		}
		for _, token := range []string{BuiltinCommandTokens["en"][c.name], BuiltinCommandTokens["zh"][c.name], descriptor.Name} {
			if ResolveCommand(token, []CommandDescriptor{descriptor}) != 0 {
				t.Fatal(c.name, token)
			}
		}
	}
}

func TestBuiltinRetainsExactNamePriority(t *testing.T) {
	builtin := CommandDescriptor{Name: "planning", DefinitionID: "@deepseek-ai/dsh-plan-mode", Description: "Plan"}
	replacement := CommandDescriptor{Name: "plan", DefinitionID: "example/plan", Description: "Other command"}
	both := []CommandDescriptor{builtin, replacement}
	if ResolveCommand("plan", both) != 1 {
		t.Fatal("exact name lost")
	}
	if _, ok := BuiltinCommandNameOf(replacement); ok {
		t.Fatal("replacement is builtin")
	}
	if ResolveCommand("计划", both) != 0 || ResolveCommand("missing", []CommandDescriptor{builtin}) != -1 || ResolveCommand("plan", nil) != -1 {
		t.Fatal("alias resolution")
	}
}
