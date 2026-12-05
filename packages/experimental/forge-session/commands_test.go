// Ports of DSH packages/experimental/forge-session/tests/commands.spec.ts. The
// spec imports `GH_COMMANDS` from the forge-github package; this port declares
// the same rule (and its selection logic) in the test file, because the GitHub
// provider is ported separately.

package forgesession

import (
	"encoding/json"
	"regexp"
	"testing"
)

var (
	ghRepository = regexp.MustCompile(`^(?:([a-z\d.-]+(?::\d+)?)\/)?([a-z\d_-]+)\/([a-z\d_.-]+)$`)
	ghPullURL    = regexp.MustCompile(`^(https?:\/\/[^\s/]+\/[^\s/]+\/[^\s/]+\/pull\/[1-9]\d*)(?:[/?#].*)?$`)
	ghHost       = regexp.MustCompile(`^[a-z\d.-]+(?::\d+)?$`)
	ghAPIPull    = regexp.MustCompile(`^\/?repos\/([^/\s?#]+)\/([^/\s?#]+)\/pulls\/([1-9]\d*)(?:[/?#].*)?$`)
	ghNumber     = regexp.MustCompile(`^[1-9]\d*$`)
)

// ghCommands is DSH `GH_COMMANDS` (version 2).
func ghCommands() *ForgeCommandRule {
	rule := &ForgeCommandRule{
		ID:                "gh",
		Version:           2,
		Executable:        "gh",
		Creates:           [][]string{{"pr", "create"}, {"pr", "new"}},
		ChangeRequestPath: `\/pull\/\d+`,
		URLMembers:        []string{"url"},
		References: ForgeCommandGroup{
			Subcommands: [][]string{{"pr", "view"}, {"pr", "edit"}, {"pr", "checkout"}},
			ValueOptions: []string{
				"--repo", "-R", "--json", "--jq", "-q", "--template", "-t", "--title", "--body", "-b", "--body-file", "-F", "--base",
				"-B", "--add-assignee", "--add-label", "--add-project", "--add-reviewer", "--milestone", "-m", "--remove-assignee",
				"--remove-label", "--remove-project", "--remove-reviewer", "--branch",
			},
			FlagOptions: []string{"--comments", "-c", "--web", "-w", "--detach", "-d", "--force", "-f", "--recurse-submodules", "--remove-milestone"},
		},
		APIRequests: ForgeCommandGroup{
			Subcommands: [][]string{{"api"}},
			ValueOptions: []string{
				"--hostname", "--method", "-X", "--field", "-F", "--raw-field", "-f", "--header", "-H", "--input", "--jq", "-q", "--template",
				"-t", "--preview", "-p", "--cache",
			},
			FlagOptions: []string{"--include", "-i", "--paginate", "--slurp", "--silent", "--verbose", "--allow-escape-sequences"},
		},
	}
	rule.Select = func(command ForgeCommandArguments, environment map[string]string) *ForgeCommandSelection {
		if command.Kind == KindAPIRequest {
			return selectAPIPullRequest(command, environment)
		}
		return selectPullRequest(command, environment)
	}
	return rule
}

func selectPullRequest(command ForgeCommandArguments, environment map[string]string) *ForgeCommandSelection {
	if len(command.Operands) != 1 {
		return nil
	}
	selector := command.Operands[0]
	if match := ghPullURL.FindStringSubmatch(selector); match != nil {
		return SelectURL(match[1])
	}
	repository := ""
	for index := len(command.Values) - 1; index >= 0; index-- {
		if command.Values[index][0] == "--repo" || command.Values[index][0] == "-R" {
			repository = command.Values[index][1]
			break
		}
	}
	if !ghNumber.MatchString(selector) || repository == "" {
		return nil
	}
	cleaned := regexp.MustCompile(`^https?://`).ReplaceAllString(repository, "")
	cleaned = regexp.MustCompile(`\.git$`).ReplaceAllString(cleaned, "")
	match := ghRepository.FindStringSubmatch(cleaned)
	if match == nil || match[3] == "." || match[3] == ".." {
		return nil
	}
	repoHost, owner, name := match[1], match[2], match[3]
	host := repoHost
	if host == "" {
		host = environment["GH_HOST"]
	}
	if host != "" && ghHost.MatchString(host) {
		return SelectURL("https://" + host + "/" + owner + "/" + name + "/pull/" + selector)
	}
	return SelectLookup(ghLookup(selector, repository))
}

func selectAPIPullRequest(command ForgeCommandArguments, environment map[string]string) *ForgeCommandSelection {
	if len(command.Operands) != 1 {
		return nil
	}
	match := ghAPIPull.FindStringSubmatch(command.Operands[0])
	if match == nil {
		return nil
	}
	owner, name, number := match[1], match[2], match[3]
	if owner+"/"+name == "{owner}/{repo}" || owner+"/"+name == ":owner/:repo" {
		return SelectLookup(ghLookup(number))
	}
	repository := ghRepository.FindStringSubmatch(owner + "/" + name)
	if repository == nil || name == "." || name == ".." {
		return nil
	}
	host := ""
	for index := len(command.Values) - 1; index >= 0; index-- {
		if command.Values[index][0] == "--hostname" {
			host = command.Values[index][1]
			break
		}
	}
	if host == "" {
		host = environment["GH_HOST"]
	}
	if host == "" {
		return SelectLookup(ghLookup(number, owner+"/"+name))
	}
	if !ghHost.MatchString(host) {
		return nil
	}
	return SelectURL("https://" + host + "/" + owner + "/" + name + "/pull/" + number)
}

func ghLookup(number string, repository ...string) []string {
	words := []string{"gh", "pr", "view", number}
	if len(repository) > 0 {
		words = append(words, "--repo", repository[0])
	}
	return append(words, "--json", "url", "--jq", ".url")
}

// teaCommands names pull requests with a URL operand only.
func teaCommands() *ForgeCommandRule {
	return &ForgeCommandRule{
		ID:                "tea",
		Version:           1,
		Executable:        "tea",
		Creates:           [][]string{},
		ChangeRequestPath: `\/pulls\/\d+`,
		References:        ForgeCommandGroup{Subcommands: [][]string{{"pulls", "checkout"}}},
		APIRequests:       ForgeCommandGroup{},
		Select: func(command ForgeCommandArguments, _ map[string]string) *ForgeCommandSelection {
			if len(command.Operands) == 1 && len(command.Operands[0]) > 8 && command.Operands[0][:8] == "https://" {
				return SelectURL(command.Operands[0])
			}
			return nil
		},
	}
}

func TestReadsTheStringCommandArgument(t *testing.T) {
	if got := commandOf(`{"command":"git push","description":"push"}`); got == nil || *got != "git push" {
		t.Fatalf("got %v", got)
	}
	for _, raw := range []string{
		`{"command":`,
		`"git push"`,
		`null`,
		`{"cmd":"git push"}`,
		`{"command":["git","push"]}`,
	} {
		if got := commandOf(raw); got != nil {
			t.Fatalf("%s: got %q", raw, *got)
		}
	}
}

func TestValidateRuleAcceptsWellFormedRules(t *testing.T) {
	if err := validateRule(ghCommands()); err != nil {
		t.Fatal(err)
	}
	if err := validateRule(teaCommands()); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRuleRejectsMalformedRules(t *testing.T) {
	cases := []struct {
		label  string
		mutate func(*ForgeCommandRule)
		want   string
	}{
		{"an empty id", func(rule *ForgeCommandRule) { rule.ID = " " }, "needs an id"},
		{"a zero version", func(rule *ForgeCommandRule) { rule.Version = 0 }, "positive integer version"},
		{"an executable with a path", func(rule *ForgeCommandRule) { rule.Executable = "/usr/bin/gh" }, "invalid executable"},
		{"an empty subcommand sequence", func(rule *ForgeCommandRule) { rule.References.Subcommands = [][]string{{}} }, "invalid subcommand"},
		{"an uppercase API subcommand", func(rule *ForgeCommandRule) { rule.APIRequests.Subcommands = [][]string{{"API"}} }, "invalid subcommand"},
		{"an uppercase subcommand", func(rule *ForgeCommandRule) { rule.Creates = [][]string{{"PR", "create"}} }, "invalid subcommand"},
		{"no subcommand", func(rule *ForgeCommandRule) {
			rule.Creates = nil
			rule.References.Subcommands = nil
			rule.APIRequests.Subcommands = nil
		}, "names no subcommand"},
		{"a malformed JSON member", func(rule *ForgeCommandRule) { rule.URLMembers = []string{"web url"} }, "invalid JSON member"},
		{"a malformed option", func(rule *ForgeCommandRule) {
			rule.References.FlagOptions = append(rule.References.FlagOptions, "---web")
		}, "invalid option"},
		{"an option in both lists", func(rule *ForgeCommandRule) {
			rule.APIRequests.FlagOptions = append(rule.APIRequests.FlagOptions, "--hostname")
		}, "both a value option and a flag"},
		{"an invalid page path", func(rule *ForgeCommandRule) { rule.ChangeRequestPath = "(" }, "invalid changeRequestPath"},
	}
	for _, entry := range cases {
		rule := ghCommands()
		entry.mutate(rule)
		err := validateRule(rule)
		if err == nil || !containsText(err.Error(), entry.want) {
			t.Fatalf("%s: got %v", entry.label, err)
		}
	}
}

func TestCompileRulesDeriveTheStateVersionFromIDsAndVersions(t *testing.T) {
	empty := compileRules(nil)
	if empty.Version < int64(FORGE_CHANGE_REQUESTS_VERSION)<<32 ||
		empty.Version >= int64(FORGE_CHANGE_REQUESTS_VERSION+1)<<32 {
		t.Fatalf("version %d", empty.Version)
	}
	gh := ghCommands()
	tea := teaCommands()
	if compileRules([]*ForgeCommandRule{gh, tea}).Version != compileRules([]*ForgeCommandRule{tea, gh}).Version {
		t.Fatal("order changed the version")
	}
	changed := ghCommands()
	changed.Version = 3
	versions := map[int64]bool{empty.Version: true, compileRules([]*ForgeCommandRule{gh}).Version: true, compileRules([]*ForgeCommandRule{changed}).Version: true}
	if len(versions) != 3 {
		t.Fatalf("versions %v", versions)
	}
}

func TestHintsAtRawArgumentsNamingAnExecutableOrAPush(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	if !rules.Hint.MatchString(`{"command":"gh pr create"}`) || !rules.Hint.MatchString(`{"command":"git push"}`) {
		t.Fatal("hint missed")
	}
	if rules.Hint.MatchString(`{"command":"ls"}`) {
		t.Fatal("hint matched ls")
	}
}

func TestClassifiesCommands(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	url := "https://github.com/octo/demo/pull/12"
	created := expectedEvidence(originPtr(OriginCreated), false, nil, []string{"gh"})
	referenced := expectedEvidence(originPtr(OriginReferenced), false, nil, []string{"gh"})
	pushed := expectedEvidence(nil, true, nil, nil)
	both := expectedEvidence(originPtr(OriginCreated), true, nil, []string{"gh"})
	cases := []struct {
		command string
		want    CommandEvidence
	}{
		{"gh pr create --fill", created},
		{"gh pr new -t title -b body", created},
		{"git push", pushed},
		{"git push -u origin HEAD", pushed},
		{"git -C ../checkout push origin feat", pushed},
		{"git -c credential.helper= push", pushed},
		{"git --no-pager push --force-with-lease", pushed},
		{"cd repo && git push && gh pr create --fill", both},
		{"gh pr view 12 --json url", referenced},
		{"gh pr view 12 --repo octo/demo --json number", referenced},
		{"gh -R octo/demo pr view 12", referenced},
		{"gh pr view '" + url + "' --json title", expectedEvidence(originPtr(OriginReferenced), false, []string{url}, []string{"gh"})},
		{"gh pr edit " + url + "/files --add-label bug", expectedEvidence(originPtr(OriginReferenced), false, []string{url}, []string{"gh"})},
		{"gh pr checkout " + url + " && git push", expectedEvidence(originPtr(OriginReferenced), true, []string{url}, []string{"gh"})},
		{"gh pr view --json url " + url, expectedEvidence(originPtr(OriginReferenced), false, []string{url}, []string{"gh"})},
		{"gh pr create --fill && gh pr view " + url, expectedEvidence(originPtr(OriginCreated), false, []string{url}, []string{"gh"})},
	}
	for _, entry := range cases {
		got := rules.Evidence(entry.command)
		if got == nil {
			t.Fatalf("%q: no evidence", entry.command)
		}
		sameJSON(t, entry.command, *got, entry.want)
	}
	for _, command := range []string{
		`git commit -m "push the fix"`,
		"git stash push -m wip",
		"gh pr list --head feat",
		"gh pr status",
		"git-push origin",
		"tea pulls create",
	} {
		if got := rules.Evidence(command); got != nil {
			t.Fatalf("%q: %+v", command, *got)
		}
	}
}

func TestRecognizesOnlyPushesWithoutRules(t *testing.T) {
	empty := compileRules(nil)
	if empty.Hint.MatchString(`{"command":"gh pr create"}`) {
		t.Fatal("hint matched without rules")
	}
	if empty.Evidence("gh pr create --fill") != nil {
		t.Fatal("create recognized without rules")
	}
	got := empty.Evidence("git push")
	if got == nil {
		t.Fatal("push not recognized")
	}
	sameJSON(t, "push", *got, expectedEvidence(nil, true, nil, nil))
	if len(empty.Named("gh pr view https://github.com/octo/demo/pull/1")) != 0 {
		t.Fatal("named without rules")
	}
}

func TestNamesChangeRequestsOfLiteralCommandsWithLookupsOnlyWhenStandalone(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	url := "https://github.com/octo/demo/pull/12"
	sameJSON(t, "direct", namedJSON(rules.Named("cd repo && gh pr view "+url)), []map[string]any{
		{"url": url, "rule": "gh", "kind": "reference"},
	})
	sameJSON(t, "lookup", namedJSON(rules.Named("gh pr view 12 -R octo/demo | head -5")), []map[string]any{
		{"lookup": "env gh pr view 12 --repo octo/demo --json url --jq .url", "rule": "gh", "kind": "reference"},
	})
	if len(rules.Named("cd repo && gh pr view 12 -R octo/demo")) != 1 {
		t.Fatal("not-standalone lookup still named")
	}
	if named := rules.Named("gh pr view topic -R octo/demo"); len(named) != 0 {
		t.Fatalf("named a branch: %+v", named)
	}
}

func TestParsesDeclaredOptionsInEachForm(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	url := "https://ghe.example/octo/demo/pull/1"
	for _, command := range []string{
		"gh pr view 1 --repo ghe.example/octo/demo --web",
		"gh pr view 1 --repo=ghe.example/octo/demo",
		"gh pr view 1 -Rghe.example/octo/demo",
	} {
		named := rules.Named(command)
		if len(named) != 1 || named[0].URL == nil || *named[0].URL != url {
			t.Fatalf("%q: %+v", command, named)
		}
	}
	for _, command := range []string{
		"gh pr view 1 -R ghe.example/octo/demo --unknown",
		"gh pr view 1 -X -R ghe.example/octo/demo",
		"gh pr view 1 --repo",
		"gh pr view - -R ghe.example/octo/demo",
	} {
		if named := rules.Named(command); len(named) != 0 {
			t.Fatalf("%q: %+v", command, named)
		}
	}
}

func TestBindsTheChangeRequestAnAPIRequestNamesWithoutReadingItsOutput(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	url := "https://github.com/octo/demo/pull/12"
	command := "gh api --hostname github.com repos/octo/demo/pulls/12/files"
	evidence := rules.Evidence(command)
	if evidence == nil {
		t.Fatal("no evidence")
	}
	sameJSON(t, "evidence", *evidence, expectedEvidence(originPtr(OriginReferenced), false, []string{url}, nil))
	sameJSON(t, "printed", rules.Printed(`{"url":"https://github.com/octo/demo/pull/3"}`, *evidence), []string{})
	if rules.Evidence("gh api --hostname github.com repos/octo/demo/pulls") != nil {
		t.Fatal("list API recognized")
	}
	combined := rules.Evidence(command + " && gh pr view 3 --repo octo/demo")
	if combined == nil || len(combined.Rules) != 1 || combined.Named[0] != url {
		t.Fatalf("combined %+v", combined)
	}
}

func TestReadsEveryPageURLOfTheMatchedRulesAfterACreation(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	url := "https://github.com/octo/demo/pull/12"
	text := url + "\n" +
		"see (https://github.com/octo/demo/pull/3/files) and https://github.com/octo/demo/pull/12\n" +
		"[link](http://ghe.corp.example/team/svc/pull/7)\n" +
		"https://github.com/octo/demo/pull/new/feat https://github.com/octo/demo/pull/12abc\n" +
		"https://tea.example/octo/demo/pulls/4"
	created := CommandEvidence{URLs: originPtr(OriginCreated), Rules: []string{"gh"}}
	sameJSON(t, "printed", rules.Printed(text, created), []string{url, "https://github.com/octo/demo/pull/3", "http://ghe.corp.example/team/svc/pull/7"})
	sameJSON(t, "no rules", rules.Printed(text, CommandEvidence{URLs: originPtr(OriginCreated)}), []string{})
}

func TestReadsTheURLAReferenceCommandPrintsForItsOwnChangeRequest(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	pull := func(number int) string { return "https://github.com/octo/demo/pull/" + itoa(number) }
	referenced := CommandEvidence{URLs: originPtr(OriginReferenced), Rules: []string{"gh"}}
	view := "title:\tAdd it\nstate:\tOPEN\nurl:\t" + pull(7) + "\n--\nStacked on " + pull(8) + "\n" + pull(9)
	sameJSON(t, "view", rules.Printed(view, referenced), []string{pull(7)})
	sameJSON(t, "bare", rules.Printed(pull(5)+"\n", referenced), []string{pull(5)})
	members := `{"number":6,"url":"` + pull(6) + `","body":"see ` + pull(8) + `","comments":[{"url":"` + pull(6) + `#issuecomment-1"}]}`
	sameJSON(t, "members", rules.Printed(members, referenced), []string{pull(6)})
	sameJSON(t, "trailing slash", rules.Printed("{\n  \"url\": \""+pull(4)+"/\"\n}", referenced), []string{pull(4)})
	sameJSON(t, "none", rules.Printed("Switched to branch 'feat'\n", referenced), []string{})
	sameJSON(t, "inline", rules.Printed("see "+pull(3)+" for details", referenced), []string{})
}

func TestAppliesARuleWithoutCreationsToItsReferencesAndLines(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{teaCommands()})
	page := "https://tea.example/octo/demo/pulls/4"
	if rules.Evidence("tea pulls create") != nil {
		t.Fatal("tea created")
	}
	evidence := rules.Evidence("tea pulls checkout " + page)
	sameJSON(t, "evidence", *evidence, expectedEvidence(originPtr(OriginReferenced), false, []string{page}, []string{"tea"}))
	sameJSON(t, "printed", rules.Printed(page+"\n"+`{"url":"`+page+`"}`, *evidence), []string{page})
}

func TestAcceptsLookupOutputThatIsOnePageURLOfTheLookupRule(t *testing.T) {
	rules := compileRules([]*ForgeCommandRule{ghCommands()})
	url := "https://github.com/octo/demo/pull/12"
	for _, text := range []string{url + "\n", url + "/"} {
		if got := rules.LookupURL(text, "gh"); got == nil || *got != url {
			t.Fatalf("%q: %v", text, got)
		}
	}
	for _, text := range []string{url + "\n" + url, `{"url":"` + url + `"}`} {
		if got := rules.LookupURL(text, "gh"); got != nil {
			t.Fatalf("%q: %v", text, *got)
		}
	}
	if rules.LookupURL(url, "tea") != nil {
		t.Fatal("matched another rule")
	}
}

func TestReadsPushedBranchesUnderTheirRemote(t *testing.T) {
	text := "To github.com:octo/demo.git\n" +
		" * [new branch]      feat -> feat\n" +
		"   1a2b3c4..5d6e7f8  main -> main\n" +
		" + 1a2b3c4...5d6e7f8 topic -> topic (forced update)\n" +
		" = [up to date]      stable -> stable\n" +
		" * [new branch]      HEAD -> refs/heads/review"
	sameJSON(t, "pushed", pushedBranches(text), []PushedRef{
		{Remote: "github.com:octo/demo.git", Branch: "feat"},
		{Remote: "github.com:octo/demo.git", Branch: "main"},
		{Remote: "github.com:octo/demo.git", Branch: "topic"},
		{Remote: "github.com:octo/demo.git", Branch: "stable"},
		{Remote: "github.com:octo/demo.git", Branch: "review"},
	})
}

func TestExcludesRejectedDeletedTagAndNonBranchRefs(t *testing.T) {
	text := "To https://github.com/octo/demo.git\n" +
		" ! [rejected]        feat -> feat (fetch first)\n" +
		" ! [remote rejected] main -> main (protected branch hook declined)\n" +
		" - [deleted]         old\n" +
		" * [new tag]         v1.0 -> v1.0\n" +
		" * [new reference]   HEAD -> refs/for/main\n" +
		"error: failed to push some refs to 'https://github.com/octo/demo.git'"
	sameJSON(t, "pushed", pushedBranches(text), []PushedRef{})
}

func TestAssignsEachRefLineToTheNearestPrecedingRemote(t *testing.T) {
	text := " * [new branch]      orphan -> orphan\n" +
		"To fake.test:octo/one.git\r\n" +
		" * [new branch]      feat -> feat\r\n" +
		"To fake.test:octo/two.git\n" +
		" * [new branch]      feat -> feat\n" +
		" * [new branch]      feat -> feat"
	sameJSON(t, "pushed", pushedBranches(text), []PushedRef{
		{Remote: "fake.test:octo/one.git", Branch: "feat"},
		{Remote: "fake.test:octo/two.git", Branch: "feat"},
	})
}

func TestSameChangeRequestURLIgnoresSchemeCaseQueryAndSlashes(t *testing.T) {
	if !sameChangeRequestURL("https://github.com/Octo/Demo/pull/1/", "http://github.com/octo/demo/pull/1?tab=checks#top") {
		t.Fatal("same page differed")
	}
	if sameChangeRequestURL("https://github.com/octo/demo/pull/1", "https://github.com/octo/demo/pull/10") {
		t.Fatal("different numbers matched")
	}
	if sameChangeRequestURL("https://github.com/octo/demo/pull/1", "https://github.com/octo/other/pull/1") {
		t.Fatal("different repositories matched")
	}
}

func originPtr(origin BindingOrigin) *BindingOrigin { return &origin }

// evidence builds an expected evidence with non-nil slices, as DSH's array
// literals are.
func expectedEvidence(urls *BindingOrigin, pushes bool, named, rules []string) CommandEvidence {
	value := CommandEvidence{URLs: urls, Pushes: pushes, Named: []string{}, Rules: []string{}}
	value.Named = append(value.Named, named...)
	value.Rules = append(value.Rules, rules...)
	return value
}

func namedJSON(named []NamedChangeRequest) []map[string]any {
	out := make([]map[string]any, 0, len(named))
	for _, entry := range named {
		value := map[string]any{"rule": entry.Rule, "kind": string(entry.Kind)}
		if entry.URL != nil {
			value["url"] = *entry.URL
		}
		if entry.Lookup != nil {
			value["lookup"] = *entry.Lookup
		}
		out = append(out, value)
	}
	return out
}

func containsText(value, sub string) bool {
	for index := 0; index+len(sub) <= len(value); index++ {
		if value[index:index+len(sub)] == sub {
			return true
		}
	}
	return false
}

// sameJSON compares through the canonical encoding (shared with the projection
// tests).
func sameJSON(t *testing.T, label string, got, want any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("%s:\n got %s\nwant %s", label, gotJSON, wantJSON)
	}
}
