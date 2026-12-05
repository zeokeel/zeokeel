// Port of DSH packages/experimental/forge-github/tests/urls.spec.ts.

package forgegithub

import "testing"

func TestParseRemoteURL(t *testing.T) {
	cases := []struct {
		url  string
		want GitHubLocation
	}{
		{"https://github.com/octo/demo.git", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"https://user:secret@GitHub.com/octo/demo", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"http://github.com/octo/demo/", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"ssh://git@github.com:22/octo/demo.git", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"https://ghe.example.com:8443/team/repo.git", GitHubLocation{Host: "ghe.example.com:8443", Owner: "team", Name: "repo"}},
		{"http://ghe.example.com:8080/team/repo", GitHubLocation{Host: "ghe.example.com:8080", Owner: "team", Name: "repo"}},
		{"SSH://git@ghe.example.com:7999/team/repo.git", GitHubLocation{Host: "ghe.example.com", Owner: "team", Name: "repo"}},
		{"git://github.com/octo/demo", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"git@github.com:octo/demo.git", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"github.com:octo/demo.git", GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}},
		{"  git@ghe.corp.example:team/svc.GIT  ", GitHubLocation{Host: "ghe.corp.example", Owner: "team", Name: "svc"}},
		{"https://github.com/octo/my.repo-name_1.git", GitHubLocation{Host: "github.com", Owner: "octo", Name: "my.repo-name_1"}},
	}
	for _, entry := range cases {
		got, ok := ParseRemoteURL(entry.url)
		if !ok || got != entry.want {
			t.Fatalf("ParseRemoteURL(%q) = %+v, %v; want %+v", entry.url, got, ok, entry.want)
		}
	}
}

func TestParseRemoteURLRejects(t *testing.T) {
	for _, url := range []string{
		"https://github.com/octo",
		"https://github.com/octo/demo/extra",
		"/local/path/repo.git",
		"file:///tmp/repo.git",
		"C:/repo",
		"git@github.com:octo/../demo",
		"git@github.com:../demo",
		"https://github.com/oc to/demo",
		"not a url",
	} {
		if got, ok := ParseRemoteURL(url); ok {
			t.Fatalf("ParseRemoteURL(%q) = %+v, want no location", url, got)
		}
	}
}

func TestIsSegment(t *testing.T) {
	if IsSegment(".") || IsSegment("..") {
		t.Fatal("dot segments are not permitted")
	}
	if !IsSegment("demo.js") {
		t.Fatal("demo.js must be permitted")
	}
}

func TestParsePullRequestURL(t *testing.T) {
	remote, ok := ParseRemoteURL("https://ghe.example.com:8443/team/repo.git")
	if !ok {
		t.Fatal("remote not parsed")
	}
	got, ok := ParsePullRequestURL("https://ghe.example.com:8443/team/repo/pull/1")
	if !ok || got.GitHubLocation != remote || got.Number != 1 {
		t.Fatalf("custom port: %+v %v", got, ok)
	}
	cases := []struct {
		url  string
		want PullRequestLocation
	}{
		{"https://github.com/octo/demo/pull/12", PullRequestLocation{GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}, 12}},
		{"https://GITHUB.com/octo/demo/pull/12/files?diff=split#top", PullRequestLocation{GitHubLocation{Host: "github.com", Owner: "octo", Name: "demo"}, 12}},
		{"http://ghe.corp.example/team/svc/pull/3", PullRequestLocation{GitHubLocation{Host: "ghe.corp.example", Owner: "team", Name: "svc"}, 3}},
	}
	for _, entry := range cases {
		got, ok := ParsePullRequestURL(entry.url)
		if !ok || got != entry.want {
			t.Fatalf("ParsePullRequestURL(%q) = %+v, %v; want %+v", entry.url, got, ok, entry.want)
		}
	}
	for _, url := range []string{
		"https://github.com/octo/demo/issues/12",
		"https://github.com/octo/demo/pull/0",
		"https://github.com/octo/demo/pull/99999999999999999999",
		"https://github.com/o o/demo/pull/1",
		"https://github.com/octo/demo/pulls/1",
	} {
		if got, ok := ParsePullRequestURL(url); ok {
			t.Fatalf("ParsePullRequestURL(%q) = %+v, want none", url, got)
		}
	}
}

func TestEncodeURIPath(t *testing.T) {
	if got := encodedPath("docs/中文 notes/#1.md"); got != "docs/%E4%B8%AD%E6%96%87%20notes/%231.md" {
		t.Fatalf("encodedPath = %q", got)
	}
}
