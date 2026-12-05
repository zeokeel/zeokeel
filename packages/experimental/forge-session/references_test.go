// Ports of DSH packages/experimental/forge-session/tests/references.spec.ts.

package forgesession

import (
	"regexp"
	"testing"
)

var ghNamed = regexp.MustCompile(`\bgh\b`)

func TestSplitsACommandLineIntoSimpleCommands(t *testing.T) {
	cases := []struct {
		command string
		want    []SimpleCommand
	}{
		{
			`GH_HOST=ghe.example gh pr view 5960 -R "octo/demo" 2>&1 | head -200`,
			[]SimpleCommand{
				{Assignments: []string{"GH_HOST=ghe.example"}, Executable: "gh", Words: []string{"pr", "view", "5960", "-R", "octo/demo"}, Standalone: true},
				{Assignments: []string{}, Executable: "head", Words: []string{"-200"}},
			},
		},
		{
			`env 'GH_CONFIG_DIR=/tmp/gh config' gh pr view 12`,
			[]SimpleCommand{
				{Assignments: []string{"GH_CONFIG_DIR=/tmp/gh config"}, Executable: "gh", Words: []string{"pr", "view", "12"}, Standalone: true},
			},
		},
	}
	for _, entry := range cases {
		sameJSON(t, entry.command, simpleCommands(entry.command, ghNamed), entry.want)
	}
}

func TestMarksNoCommandStandaloneWhenTheLineRunsAnotherCommand(t *testing.T) {
	for _, command := range []string{
		"cd repo && gh pr view 1",
		"gh pr view 1; ls",
		"gh pr view 1 || true",
		"gh pr view 1 &",
		"gh pr view 1 | custom",
		"gh pr view 1 | (cat)",
	} {
		for _, simple := range simpleCommands(command, ghNamed) {
			if simple.Standalone {
				t.Fatalf("%q marked standalone", command)
			}
		}
	}
	commands := simpleCommands("gh pr view 1 |& tail -1", ghNamed)
	got := []bool{}
	for _, simple := range commands {
		got = append(got, simple.Standalone)
	}
	sameJSON(t, "standalone", got, []bool{true, false})
}

func TestLeavesOutACommandWithAnotherOperatorAndAWordListWithoutAnExecutable(t *testing.T) {
	sameJSON(t, "redirect", simpleCommands("gh pr view 1 > out.txt && gh pr view 2", ghNamed), []SimpleCommand{
		{Assignments: []string{}, Executable: "gh", Words: []string{"pr", "view", "2"}},
	})
	executables := []string{}
	for _, simple := range simpleCommands("env A=1 && gh pr view 2", ghNamed) {
		executables = append(executables, simple.Executable)
	}
	sameJSON(t, "assignments", executables, []string{"gh"})
}

func TestYieldsNothingForExpansionSubstitutionOrUnbalancedQuoting(t *testing.T) {
	for _, command := range []string{
		"ls -la",
		"gh pr view $PR",
		"gh pr view $(cat number)",
		"gh pr view `cat number`",
		`gh pr view "5960`,
		"gh pr view 5960\n--repo octo/demo",
	} {
		if got := simpleCommands(command, ghNamed); len(got) != 0 {
			t.Fatalf("%q yielded %+v", command, got)
		}
	}
}
