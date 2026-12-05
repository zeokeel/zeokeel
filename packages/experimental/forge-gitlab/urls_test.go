// Port of DSH tests/urls.spec.ts.

package forgegitlab

import (
	"reflect"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

func TestParsesGitLabRemoteURLs(t *testing.T) {
	cases := []struct {
		url  string
		want GitLabLocation
	}{
		{"https://gitlab.com/group/app.git", GitLabLocation{Host: "gitlab.com", Owner: "group", Name: "app"}},
		{"https://user@GitLab.Example.test:8443/group/sub/app/", GitLabLocation{Host: "gitlab.example.test:8443", Owner: "group/sub", Name: "app"}},
		{"ssh://git@gitlab.example.test:8022/group/sub/app.git", GitLabLocation{Host: "gitlab.example.test", Owner: "group/sub", Name: "app"}},
		{"git://gitlab.example.test/group/app", GitLabLocation{Host: "gitlab.example.test", Owner: "group", Name: "app"}},
		{"git@gitlab.example.test:group/sub/app.git", GitLabLocation{Host: "gitlab.example.test", Owner: "group/sub", Name: "app"}},
	}
	for _, entry := range cases {
		got, ok := ParseRemoteURL(entry.url)
		if !ok || got != entry.want {
			t.Errorf("ParseRemoteURL(%q) = %+v, %v; want %+v", entry.url, got, ok, entry.want)
		}
	}
}

func TestRefusesOtherRemotes(t *testing.T) {
	for _, url := range []string{
		"/local/repo",
		"https://gitlab.com/app",
		"https://gitlab.com/group/../app",
		"git@gitlab.com:group/a b",
		"file:///srv/app.git",
	} {
		if got, ok := ParseRemoteURL(url); ok {
			t.Errorf("ParseRemoteURL(%q) = %+v; want refused", url, got)
		}
	}
}

func TestParsesMergeRequestPagesWithNestedGroupsAndSuffixes(t *testing.T) {
	got, ok := ParseMergeRequestURL("https://GitLab.example.test/group/sub/app/-/merge_requests/12/diffs?view=inline#note_1")
	want := IssueLocation{GitLabLocation: GitLabLocation{Host: "gitlab.example.test", Owner: "group/sub", Name: "app"}, Number: 12}
	if !ok || got != want {
		t.Errorf("got %+v, %v; want %+v", got, ok, want)
	}
	got, ok = ParseMergeRequestURL("https://gitlab.com/group/app/-/merge_requests/3")
	want = IssueLocation{GitLabLocation: GitLabLocation{Host: "gitlab.com", Owner: "group", Name: "app"}, Number: 3}
	if !ok || got != want {
		t.Errorf("got %+v, %v; want %+v", got, ok, want)
	}
}

func TestRefusesOtherURLsAsMergeRequests(t *testing.T) {
	for _, url := range []string{
		"https://gitlab.com/group/app/merge_requests/3",
		"https://gitlab.com/app/-/merge_requests/3",
		"https://gitlab.com/group/app/-/merge_requests/0",
		"https://gitlab.com/group/app/-/merge_requests/99999999999999999999",
		"https://gitlab.com/group/app/-/issues/3",
	} {
		if got, ok := ParseMergeRequestURL(url); ok {
			t.Errorf("ParseMergeRequestURL(%q) = %+v; want refused", url, got)
		}
	}
}

func TestParsesIssueAndWorkItemPages(t *testing.T) {
	cases := []struct {
		url    string
		want   GitLabLocation
		number int
	}{
		{"https://gitlab.com/group/app/-/issues/7", GitLabLocation{Host: "gitlab.com", Owner: "group", Name: "app"}, 7},
		{"https://gitlab.com/group/sub/app/-/work_items/8#note", GitLabLocation{Host: "gitlab.com", Owner: "group/sub", Name: "app"}, 8},
	}
	for _, entry := range cases {
		got, ok := ParseIssueURL(entry.url)
		if !ok || got.GitLabLocation != entry.want || got.Number != entry.number {
			t.Errorf("ParseIssueURL(%q) = %+v, %v", entry.url, got, ok)
		}
	}
	for _, url := range []string{"https://gitlab.com/app/-/issues/7", "https://gitlab.com/group/app/issues/7"} {
		if got, ok := ParseIssueURL(url); ok {
			t.Errorf("ParseIssueURL(%q) = %+v; want refused", url, got)
		}
	}
}

func TestChecksAndEncodesTheProjectPath(t *testing.T) {
	project, err := CheckedProject(merge(4))
	if err != nil || project != "group/sub/app" {
		t.Fatalf("CheckedProject = %q, %v", project, err)
	}
	path, err := MergeRequestPath(merge(4))
	if err != nil || path != "projects/group%2Fsub%2Fapp/merge_requests/4" {
		t.Fatalf("MergeRequestPath = %q, %v", path, err)
	}
	want := forge.ForgeRepository{Forge: "gitlab", Host: "gitlab.com", Owner: "group", Name: "app"}
	if got := RepositoryOf(GitLabLocation{Host: "gitlab.com", Owner: "group", Name: "app"}); got != want {
		t.Errorf("RepositoryOf = %+v; want %+v", got, want)
	}
}

func TestRefusesAReferenceThatCannotBeInlined(t *testing.T) {
	cases := []struct {
		ref     forge.ChangeRequestRef
		message string
	}{
		{merge(1, forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group/..", Name: "app"}),
			`forge-gitlab: invalid project "group/../app"`},
		{merge(1, forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group/sub", Name: "a b"}),
			`forge-gitlab: invalid project "group/sub/a b"`},
		{merge(0), "forge-gitlab: invalid merge request number 0"},
		{merge(-2), "forge-gitlab: invalid merge request number -2"},
	}
	for _, entry := range cases {
		_, err := CheckedProject(entry.ref)
		if err == nil || err.Error() != entry.message {
			t.Errorf("CheckedProject(%+v) error = %v; want %q", entry.ref, err, entry.message)
		}
	}
}

func TestEncodesEachPathSegmentAndChecksSegments(t *testing.T) {
	if got := EncodedPath("docs/a b/#1.md"); got != "docs/a%20b/%231.md" {
		t.Errorf("EncodedPath = %q", got)
	}
	if !IsSegment("app.v2") || IsSegment(".") || IsSegment("..") || IsSegment("a/b") {
		t.Error("IsSegment disagrees with GitLab's segment rule")
	}
}

func TestResolvesUploadedAvatars(t *testing.T) {
	path := "/uploads/lin.png"
	if got := AvatarURLOf(host, &path); got == nil || *got != "https://"+host+"/uploads/lin.png" {
		t.Errorf("AvatarURLOf(path) = %v", got)
	}
	absolute := "https://avatar/lin"
	if got := AvatarURLOf(host, &absolute); got == nil || *got != absolute {
		t.Errorf("AvatarURLOf(absolute) = %v", got)
	}
	if got := AvatarURLOf(host, nil); got != nil {
		t.Errorf("AvatarURLOf(nil) = %v", got)
	}
	if !reflect.DeepEqual(EncodedPath(""), "") {
		t.Error("EncodedPath(\"\") is not empty")
	}
	_ = strings.TrimSpace("")
}
