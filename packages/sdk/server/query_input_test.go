// Port of DSH packages/sdk/server/tests/query-input.spec.ts.

package sdkserver

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/interaction/commands"
)

func descriptors() []commands.CommandDescriptor {
	return []commands.CommandDescriptor{
		{Name: "compact", DefinitionID: "@deepseek-ai/dsh-command-compact", Description: "Compact"},
		{Name: "plan", DefinitionID: "@deepseek-ai/dsh-plan-mode", Description: "Plan"},
		{Name: "goal", DefinitionID: "@deepseek-ai/dsh-command-goal", Description: "Goal"},
		{Name: "permission", DefinitionID: "@deepseek-ai/dsh-permission-presets", Description: "Permission"},
		{Name: "feedback", DefinitionID: "@deepseek-ai/dsh-command-feedback", Description: "Feedback"},
		{Name: "export", DefinitionID: "@deepseek-ai/dsh-session-log-export", Description: "Export"},
	}
}

func TestQueryCommandRecognizesTheDesktopForm(t *testing.T) {
	cases := [][2]string{
		{"/compact", "/compact"},
		{" \n/compact \t", "/compact"},
		{"/压缩", "/compact"},
		{"/permission workspace-write", "/permission workspace-write"},
		{" \n/权限\tread-only \t", "/permission\tread-only"},
		{"/permission\ncustom-deployment-preset", "/permission\ncustom-deployment-preset"},
		{"/permission\rread-only", "/permission\rread-only"},
		{"/permission  missing extra", "/permission  missing extra"},
		{"/plan", "/plan"},
		{"/计划", "/plan"},
		{" \n/plan off\t ", "/plan off"},
		{"/计划\nDesign the change", "/plan\nDesign the change"},
		{"/plan  off extra", "/plan  off extra"},
		{"/goal", "/goal"},
		{"/目标", "/goal"},
		{"/目标\nfinish the task", "/goal\nfinish the task"},
		{"/goal edit new objective", "/goal edit new objective"},
		{"/goal pause", "/goal pause"},
		{"/goal resume", "/goal resume"},
		{"/goal clear", "/goal clear"},
	}
	for _, item := range cases {
		if got := QueryCommand(item[0], descriptors()); got != item[1] {
			t.Fatalf("QueryCommand(%q) = %q, want %q", item[0], got, item[1])
		}
	}
}

func TestQueryCommandNormalizesOnlyTheFirstUnicodeSeparator(t *testing.T) {
	cases := [][2]string{
		{"/plan\u3000Inspect\u3000the\nchange", "/plan Inspect\u3000the\nchange"},
		{"/计划\u00a0\t设计\u00a0方案", "/plan \t设计\u00a0方案"},
		{"/goal\u2003Finish\u3000the task", "/goal Finish\u3000the task"},
		{"/目标\u3000\u00a0完成任务", "/goal \u00a0完成任务"},
		{"/permission\u00a0read-only", "/permission read-only"},
		{"/权限\u202f\tread-only", "/permission \tread-only"},
	}
	for _, item := range cases {
		if got := QueryCommand(item[0], descriptors()); got != item[1] {
			t.Fatalf("QueryCommand(%q) = %q, want %q", item[0], got, item[1])
		}
	}
}

func TestQueryCommandLeavesOrdinaryTextAlone(t *testing.T) {
	cases := []string{
		"ordinary text", "/", "/unknown", "/usr/bin", "/COMPACT", "/模型", "/文件",
		"/compact extra", "/压缩 extra", "/export path", "/model extra", "/file path",
		"/plans inspect", "/goals finish", "/反馈 problem",
		"/permission", " \n/permission \t", "/权限", "/权限\n\t", "/permissions read-only",
		"/导出", "/export", "/model", "/file",
	}
	for _, text := range cases {
		if got := QueryCommand(text, descriptors()); got != "" {
			t.Fatalf("QueryCommand(%q) = %q, want ordinary text", text, got)
		}
	}
}

func TestQueryCommandDoesNotIdentifyUnrelatedScopedReplacements(t *testing.T) {
	replaced := []commands.CommandDescriptor{
		{Name: "compact", Description: "Scoped command"},
		{Name: "permission", Description: "Scoped permission"},
	}
	for _, text := range []string{"/compact", "/压缩", "/permission read-only", "/权限 read-only"} {
		if got := QueryCommand(text, replaced); got != "" {
			t.Fatalf("QueryCommand(%q) = %q, want ordinary text", text, got)
		}
	}
	scoped := []commands.CommandDescriptor{{Name: "plan", Description: "Scoped plan"}}
	if got := QueryCommand("/计划", scoped); got != "" {
		t.Fatalf("QueryCommand(/计划) = %q, want ordinary text", got)
	}
}

func TestQueryCommandLeavesOtherRegisteredCommandsUnchanged(t *testing.T) {
	if got := QueryCommand("/feedback", descriptors()); got != "" {
		t.Fatalf("/feedback = %q", got)
	}
	for _, text := range []string{"/goal", "/plan", "/compact", "/export", "/permission read-only"} {
		if got := QueryCommand(text, nil); got != "" {
			t.Fatalf("%q with no descriptors = %q", text, got)
		}
	}
	if got := QueryCommand("/压缩", []commands.CommandDescriptor{
		{Name: "prune", DefinitionID: "@deepseek-ai/dsh-command-compact", Description: "Renamed command"},
	}); got != "/prune" {
		t.Fatalf("/压缩 renamed compact = %q", got)
	}
	if got := QueryCommand("/权限 read-only", []commands.CommandDescriptor{
		{Name: "access", DefinitionID: "@deepseek-ai/dsh-permission-presets", Description: "Renamed permission"},
	}); got != "/access read-only" {
		t.Fatalf("/权限 read-only renamed permission = %q", got)
	}
	if got := QueryCommand("/计划", []commands.CommandDescriptor{
		{Name: "planning", DefinitionID: "@deepseek-ai/dsh-plan-mode", Description: "Renamed plan"},
	}); got != "/planning" {
		t.Fatalf("/计划 renamed plan = %q", got)
	}
	if got := QueryCommand("/目标", []commands.CommandDescriptor{{Name: "goal", Description: "Scoped goal"}}); got != "" {
		t.Fatalf("/目标 scoped goal = %q", got)
	}
}

func TestQueryCommandPreservesExactNamePriorityOverLocalizedAliases(t *testing.T) {
	shadowed := append(descriptors(), commands.CommandDescriptor{Name: "权限", Description: "Another definition"})
	if got := QueryCommand("/权限 read-only", shadowed); got != "" {
		t.Fatalf("/权限 read-only shadowed = %q, want ordinary text", got)
	}
}
