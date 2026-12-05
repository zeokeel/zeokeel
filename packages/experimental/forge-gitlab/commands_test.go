// Port of DSH tests/commands.spec.ts.

package forgegitlab

import (
	"reflect"
	"strings"
	"testing"

	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
)

const commandURL = "https://gitlab.example/group/sub/demo/-/merge_requests/42"

func compiledGitLabRules() forgesession.CommandRules {
	return forgesession.CompileRules([]*forgesession.ForgeCommandRule{GLABCommandRules})
}

// namedOf renders one selection as DSH's `{url, lookup, rule, kind}` record.
type namedRecord struct {
	URL    *string
	Lookup *string
	Rule   string
	Kind   forgesession.CommandKind
}

func namedBy(t *testing.T, command string) []namedRecord {
	t.Helper()
	named := compiledGitLabRules().Named(command)
	records := make([]namedRecord, 0, len(named))
	for _, entry := range named {
		records = append(records, namedRecord{URL: entry.URL, Lookup: entry.Lookup, Rule: entry.Rule, Kind: entry.Kind})
	}
	return records
}

func urlNamed(url string, kind forgesession.CommandKind) []namedRecord {
	return []namedRecord{{URL: &url, Rule: "glab", Kind: kind}}
}

func lookupNamed(lookup string, kind forgesession.CommandKind) []namedRecord {
	return []namedRecord{{Lookup: &lookup, Rule: "glab", Kind: kind}}
}

func TestNamesTheMergeRequestOfAReferenceCommand(t *testing.T) {
	commands := []string{
		"glab mr view " + commandURL,
		"glab mr checkout '" + commandURL + "/diffs?view=inline'",
		"glab mr update '" + commandURL + "#note_7' --ready --label bug",
		"glab mr view 42 -R https://gitlab.example/group/sub/demo",
		"glab mr view 42 --repo=https://gitlab.example/group/sub/demo.git -F json",
		"glab mr checkout -Rhttps://gitlab.example/group/sub/demo/ 42 --branch review",
		"glab mr update 42 --title \"Fix it\" --draft -R https://gitlab.example/group/sub/demo",
	}
	for _, command := range commands {
		want := urlNamed(commandURL, forgesession.KindReference)
		if got := namedBy(t, command); !reflect.DeepEqual(got, want) {
			t.Errorf("named(%q) = %+v; want %+v", command, got, want)
		}
	}
}

func TestKeepsAPlainHTTPProjectURL(t *testing.T) {
	want := urlNamed("http://gitlab.local:8080/team/app/-/merge_requests/3", forgesession.KindReference)
	if got := namedBy(t, "glab mr view 3 -R http://gitlab.local:8080/team/app"); !reflect.DeepEqual(got, want) {
		t.Fatalf("named = %+v; want %+v", got, want)
	}
}

func TestLooksUpOtherRepositoryFormsThroughGlab(t *testing.T) {
	want := lookupNamed("env glab mr view 42 --repo group/sub/demo --output json --jq .web_url", forgesession.KindReference)
	if got := namedBy(t, "glab mr view 42 -R group/sub/demo --comments 2>&1 | tail -40"); !reflect.DeepEqual(got, want) {
		t.Errorf("named = %+v; want %+v", got, want)
	}
	want = lookupNamed(`env GITLAB_HOST\=gitlab.example glab mr view 42 --repo git\@gitlab.example\:group/demo.git --output json --jq .web_url`,
		forgesession.KindReference)
	if got := namedBy(t, "GITLAB_HOST=gitlab.example glab mr update 42 -R git@gitlab.example:group/demo.git --ready"); !reflect.DeepEqual(got, want) {
		t.Errorf("named = %+v; want %+v", got, want)
	}
	want = lookupNamed(`env glab mr view 42 --repo https\://gitlab.example/group/../demo --output json --jq .web_url`,
		forgesession.KindReference)
	if got := namedBy(t, "glab mr view 42 -R https://gitlab.example/group/../demo"); !reflect.DeepEqual(got, want) {
		t.Errorf("named = %+v; want %+v", got, want)
	}
}

func TestNamesNothingForUnsupportedOrAmbiguousReferenceInput(t *testing.T) {
	for _, command := range []string{
		"glab mr view 42",
		"glab mr view feature-branch -R group/demo",
		"glab mr view 1 2 -R group/demo",
		"glab mr view 42 --unknown -R group/demo",
		"glab mr list -R group/demo",
		"glab mr view https://gitlab.example/group/demo/-/issues/42",
	} {
		if got := namedBy(t, command); len(got) != 0 {
			t.Errorf("named(%q) = %+v; want none", command, got)
		}
	}
}

func TestReadsTheMergeRequestURLsGlabPrints(t *testing.T) {
	rules := compiledGitLabRules()
	evidence := rules.Evidence("glab mr create --fill --yes")
	if evidence == nil {
		t.Fatal("evidence = nil; want a created-URL evidence")
	}
	if evidence.URLs == nil || *evidence.URLs != forgesession.OriginCreated || evidence.Pushes ||
		len(evidence.Named) != 0 || !reflect.DeepEqual(evidence.Rules, []string{"glab"}) {
		t.Fatalf("evidence = %+v", evidence)
	}
	created := strings.Join([]string{
		"Creating merge request for feat into main in group/sub/demo", "", "!42 Fix it (feat)", " " + commandURL,
	}, "\n")
	if got := rules.Printed(created, *evidence); !reflect.DeepEqual(got, []string{commandURL}) {
		t.Errorf("printed(created) = %v", got)
	}
	viewed := strings.Join([]string{
		"title:\tFix it", "number:\t42", "url:\t" + commandURL, "--",
		"Follows https://gitlab.example/group/sub/demo/-/merge_requests/41",
	}, "\n")
	referenced := forgesession.CommandEvidence{URLs: originPtr(forgesession.OriginReferenced), Rules: []string{"glab"}}
	if got := rules.Printed(viewed, referenced); !reflect.DeepEqual(got, []string{commandURL}) {
		t.Errorf("printed(viewed) = %v", got)
	}
	encoded := `{"iid":42,"web_url":"` + commandURL + `","author":{"web_url":"https://gitlab.example/octo"}}`
	if got := rules.Printed(encoded, referenced); !reflect.DeepEqual(got, []string{commandURL}) {
		t.Errorf("printed(json) = %v", got)
	}
	if got := rules.LookupURL(commandURL+"\n", "glab"); got == nil || *got != commandURL {
		t.Errorf("lookupUrl = %v", got)
	}
}

func TestNamesTheMergeRequestARESTPathNames(t *testing.T) {
	cases := []struct {
		command string
		url     string
	}{
		{`glab api --hostname gitlab.deepseek.com "projects/LegGasai%2Fjyc-test/merge_requests/3" 2>&1 | head -c 6000`,
			"https://gitlab.deepseek.com/LegGasai/jyc-test/-/merge_requests/3"},
		{"glab api --hostname gitlab.deepseek.com projects/LegGasai%2Fjyc-test/merge_requests/3/changes",
			"https://gitlab.deepseek.com/LegGasai/jyc-test/-/merge_requests/3"},
		{`glab api '/api/v4/projects/LegGasai%2Fjyc-test/merge_requests/4/notes?per_page=100' --hostname=gitlab.example --paginate`,
			"https://gitlab.example/LegGasai/jyc-test/-/merge_requests/4"},
		{`glab api -X POST -f body=LGTM -H "Accept: application/json" --hostname gitlab.example projects/LegGasai%2Fjyc-test/merge_requests/5/notes`,
			"https://gitlab.example/LegGasai/jyc-test/-/merge_requests/5"},
		{"glab api https://gitlab.example:8443/api/v4/projects/LegGasai%2Fjyc-test/merge_requests/6",
			"https://gitlab.example:8443/LegGasai/jyc-test/-/merge_requests/6"},
	}
	for _, entry := range cases {
		want := urlNamed(entry.url, forgesession.KindAPIRequest)
		if got := namedBy(t, entry.command); !reflect.DeepEqual(got, want) {
			t.Errorf("named(%q) = %+v; want %+v", entry.command, got, want)
		}
	}
}

func TestLooksUpAPathWithoutAHostThroughGlab(t *testing.T) {
	want := lookupNamed("env glab mr view 7 --repo group/sub/app --output json --jq .web_url", forgesession.KindAPIRequest)
	if got := namedBy(t, "glab api projects/group%2Fsub%2Fapp/merge_requests/7"); !reflect.DeepEqual(got, want) {
		t.Errorf("named = %+v; want %+v", got, want)
	}
	want = lookupNamed("env glab mr view 7 --output json --jq .web_url", forgesession.KindAPIRequest)
	if got := namedBy(t, "glab api projects/:fullpath/merge_requests/7/diffs"); !reflect.DeepEqual(got, want) {
		t.Errorf("named = %+v; want %+v", got, want)
	}
}

func TestNamesNothingForUnsupportedAPIPaths(t *testing.T) {
	for _, command := range []string{
		"glab api --hostname gitlab.example projects/group%2Fapp/merge_requests",
		"glab api --hostname gitlab.example projects/1680/merge_requests/3",
		"glab api --hostname gitlab.example projects/group%E0%2Fapp/merge_requests/3",
		"glab api --hostname gitlab.example projects/group%2F..%2Fapp/merge_requests/3",
		"glab api --hostname https://gitlab.example projects/group%2Fapp/merge_requests/3",
		"glab api --hostname gitlab.example projects/group%2Fapp/issues/3",
		"glab api --hostname gitlab.example projects/group%2Fapp/merge_requests/99999999999999999999",
		"glab api --bogus projects/group%2Fapp/merge_requests/3",
		"glab api graphql -f query=x",
		"glab api projects/group%2Fapp/merge_requests/3 projects/group%2Fapp/merge_requests/4",
	} {
		if got := namedBy(t, command); len(got) != 0 {
			t.Errorf("named(%q) = %+v; want none", command, got)
		}
	}
}

func TestBindsTheNamedMergeRequestWithoutReadingTheOutput(t *testing.T) {
	rules := compiledGitLabRules()
	command := "glab api --hostname gitlab.example projects/LegGasai%2Fjyc-test/merge_requests/3"
	evidence := rules.Evidence(command)
	if evidence == nil {
		t.Fatal("evidence = nil")
	}
	named := "https://gitlab.example/LegGasai/jyc-test/-/merge_requests/3"
	if evidence.URLs == nil || *evidence.URLs != forgesession.OriginReferenced || evidence.Pushes ||
		!reflect.DeepEqual(evidence.Named, []string{named}) || len(evidence.Rules) != 0 {
		t.Fatalf("evidence = %+v", evidence)
	}
	listed := `[{"iid":4,"web_url":"https://gitlab.example/LegGasai/jyc-test/-/merge_requests/4"}]`
	if got := rules.Printed(listed, *evidence); len(got) != 0 {
		t.Errorf("printed = %v; want none", got)
	}
	if rules.Evidence("glab api --hostname gitlab.example projects/LegGasai%2Fjyc-test/merge_requests") != nil {
		t.Error("evidence = non-nil for a path that names no merge request")
	}
}

// originPtr is a pointer to origin.
func originPtr(origin forgesession.BindingOrigin) *forgesession.BindingOrigin { return &origin }
