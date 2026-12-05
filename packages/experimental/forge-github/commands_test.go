// Port of DSH packages/experimental/forge-github/tests/commands.spec.ts.
//
// The spec compiles `GH_COMMANDS` with forge-session's rule compiler; this port
// checks the same rule's declaration and its `Select` decisions directly,
// because `compileRules` is unexported in the forge-session package.

package forgegithub

import (
	"reflect"
	"testing"

	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
)

// selectCommand runs the rule's Select over parsed arguments.
func selectCommand(rule *forgesession.ForgeCommandRule, command forgesession.ForgeCommandArguments, environment map[string]string) *forgesession.ForgeCommandSelection {
	return rule.Select(command, environment)
}

func TestGhCommandsDeclaration(t *testing.T) {
	rule := GhCommands()
	if rule.ID != "gh" || rule.Version != 2 || rule.Executable != "gh" {
		t.Fatalf("rule = %+v", rule)
	}
	if !reflect.DeepEqual(rule.Creates, [][]string{{"pr", "create"}, {"pr", "new"}}) {
		t.Fatalf("creates = %v", rule.Creates)
	}
	if rule.ChangeRequestPath != `\/pull\/\d+` || !reflect.DeepEqual(rule.URLMembers, []string{"url"}) {
		t.Fatalf("path/url members = %q %v", rule.ChangeRequestPath, rule.URLMembers)
	}
	for _, subcommand := range [][]string{{"pr", "view"}, {"pr", "edit"}, {"pr", "checkout"}} {
		found := false
		for _, candidate := range rule.References.Subcommands {
			if reflect.DeepEqual(candidate, subcommand) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing reference %v", subcommand)
		}
	}
	if len(rule.APIRequests.Subcommands) != 1 || !reflect.DeepEqual(rule.APIRequests.Subcommands[0], []string{"api"}) {
		t.Fatalf("api subcommands = %v", rule.APIRequests.Subcommands)
	}
}

// referenceCommand builds one parsed reference command.
func referenceCommand(operands []string, values [][2]string) forgesession.ForgeCommandArguments {
	return forgesession.ForgeCommandArguments{Kind: forgesession.KindReference, Operands: operands, Values: values}
}

// apiCommand builds one parsed API request command.
func apiCommand(operands []string, values [][2]string) forgesession.ForgeCommandArguments {
	return forgesession.ForgeCommandArguments{Kind: forgesession.KindAPIRequest, Operands: operands, Values: values}
}

func TestGhCommandSelectsPullRequests(t *testing.T) {
	url := "https://ghe.example/octo/demo/pull/5960"
	rule := GhCommands()
	cases := []struct {
		command forgesession.ForgeCommandArguments
		env     map[string]string
		want    *forgesession.ForgeCommandSelection
	}{
		{referenceCommand([]string{"5960"}, [][2]string{{"--repo", "ghe.example/octo/demo"}}), nil, forgesession.SelectURL(url)},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "ghe.example/octo/demo"}}), nil, forgesession.SelectURL(url)},
		{referenceCommand([]string{"5960"}, [][2]string{{"--repo", "octo/demo"}}), map[string]string{"GH_HOST": "ghe.example"},
			forgesession.SelectURL(url)},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "ghe.example/octo/demo"}}), map[string]string{"GH_HOST": "other.example"},
			forgesession.SelectURL(url)},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "https://ghe.example/octo/demo.git"}}), nil, forgesession.SelectURL(url)},
		{referenceCommand([]string{url + "/files"}, nil), nil, forgesession.SelectURL(url)},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "octo/demo"}}), nil,
			forgesession.SelectLookup([]string{"gh", "pr", "view", "5960", "--repo", "octo/demo", "--json", "url", "--jq", ".url"})},
	}
	for _, entry := range cases {
		if got := selectCommand(rule, entry.command, entry.env); !reflect.DeepEqual(got, entry.want) {
			t.Fatalf("%v: got %+v, want %+v", entry.command, got, entry.want)
		}
	}
}

func TestGhCommandNamesNothingForUnsupportedInputs(t *testing.T) {
	rule := GhCommands()
	cases := []struct {
		command forgesession.ForgeCommandArguments
	}{
		{referenceCommand([]string{"topic"}, [][2]string{{"-R", "ghe.example/octo/demo"}})},
		{referenceCommand([]string{"-"}, [][2]string{{"-R", "ghe.example/octo/demo"}})},
		{referenceCommand([]string{"1", "2"}, [][2]string{{"-R", "ghe.example/octo/demo"}})},
		{referenceCommand([]string{"5960"}, nil)},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "bad/repo/extra/path"}})},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "ghe.example/octo/.."}})},
		{referenceCommand([]string{"5960"}, [][2]string{{"-R", "ghe*example/octo/demo"}})},
		{referenceCommand(nil, nil)},
	}
	for _, entry := range cases {
		if got := selectCommand(rule, entry.command, nil); got != nil {
			t.Fatalf("%v: got %+v", entry.command, got)
		}
	}
}

func TestGhAPINamesPullRequests(t *testing.T) {
	rule := GhCommands()
	cases := []struct {
		command forgesession.ForgeCommandArguments
		env     map[string]string
		want    *forgesession.ForgeCommandSelection
	}{
		{apiCommand([]string{"repos/octo/demo/pulls/5960"}, [][2]string{{"--hostname", "ghe.example"}}),
			nil, forgesession.SelectURL("https://ghe.example/octo/demo/pull/5960")},
		{apiCommand([]string{"repos/octo/demo/pulls/5960/files"}, nil), map[string]string{"GH_HOST": "ghe.example"},
			forgesession.SelectURL("https://ghe.example/octo/demo/pull/5960")},
		{apiCommand([]string{"/repos/octo/demo/pulls/5960/reviews"}, [][2]string{{"--hostname", "github.com"}}),
			nil, forgesession.SelectURL("https://github.com/octo/demo/pull/5960")},
		{apiCommand([]string{"repos/octo/demo/pulls/12"}, nil), nil,
			forgesession.SelectLookup([]string{"gh", "pr", "view", "12", "--repo", "octo/demo", "--json", "url", "--jq", ".url"})},
		{apiCommand([]string{"repos/{owner}/{repo}/pulls/12/comments"}, nil), nil,
			forgesession.SelectLookup([]string{"gh", "pr", "view", "12", "--json", "url", "--jq", ".url"})},
		{apiCommand([]string{"repos/:owner/:repo/pulls/12"}, nil), nil,
			forgesession.SelectLookup([]string{"gh", "pr", "view", "12", "--json", "url", "--jq", ".url"})},
	}
	for _, entry := range cases {
		if got := selectCommand(rule, entry.command, entry.env); !reflect.DeepEqual(got, entry.want) {
			t.Fatalf("%v: got %+v, want %+v", entry.command, got, entry.want)
		}
	}
	for _, operand := range []string{"repos/octo/demo/pulls", "repos/octo/demo/issues/7", "repos/octo/../pulls/7",
		"repos/oc%20to/demo/pulls/7", "repos/octo/demo/pulls/99999999999999999999", "graphql"} {
		if got := selectCommand(rule, apiCommand([]string{operand}, [][2]string{{"--hostname", "ghe.example"}}), nil); got != nil {
			t.Fatalf("%s: got %+v", operand, got)
		}
	}
	if got := selectCommand(rule, apiCommand([]string{"repos/octo/demo/pulls/7"}, [][2]string{{"--hostname", "https://ghe.example"}}), nil); got != nil {
		t.Fatalf("scheme host: %+v", got)
	}
}
