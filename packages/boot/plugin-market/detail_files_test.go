// Port of DSH packages/boot/plugin-market/tests/detail-files.spec.ts.

package pluginmarket

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
)

// cloneDouble is a clone cache double recording its calls.
type cloneDouble struct {
	mu        sync.Mutex
	calls     []string
	public    bool
	publicErr error
	read      *string
	readme    *string
}

func (c *cloneDouble) record(call string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, call)
}

func (c *cloneDouble) IsPublic(url string) (bool, error) {
	c.record("public " + url)
	return c.public, c.publicErr
}

func commitLabel(commit string) string {
	if commit == "" {
		return "undefined"
	}
	return commit
}

func (c *cloneDouble) Read(_ context.Context, url, commit, path string, _ int64) ([]byte, bool, error) {
	c.record(fmt.Sprintf("read %s %s %s", url, commitLabel(commit), path))
	if c.read == nil {
		return nil, false, nil
	}
	return []byte(*c.read), true, nil
}

func (c *cloneDouble) Readme(_ context.Context, url, commit, dir string, _ int64) (*plugindetail.FoundFile, error) {
	c.record(fmt.Sprintf("readme %s %s %s", url, commitLabel(commit), dir))
	if c.readme == nil {
		return nil, nil
	}
	return &plugindetail.FoundFile{Path: dir + "/README.md", Bytes: []byte(*c.readme)}, nil
}

func strp(value string) *string { return &value }

func cloneSettings(transport *routes, cache *cloneDouble) RepositoryFileOptions {
	return RepositoryFileOptions{
		RemoteFileOptions: plugindetail.RemoteFileOptions{Timeout: 5 * time.Second, Lifetime: context.Background(), Transport: transport},
		GitlabHosts:       []string{"gitlab.example"},
		Cache:             cache,
	}
}

var (
	repoGithub = RepositoryRef{Host: "github.com", Project: "o/r", URL: "https://github.com/o/r.git"}
	repoGitlab = RepositoryRef{Host: "gitlab.example", Project: "g/s/p", URL: "https://gitlab.example/g/s/p.git"}
	repoOther  = RepositoryRef{Host: "git.example", Project: "o/r", URL: "https://git.example/o/r.git"}
	commitA    = strings.Repeat("a", 40)
)

func readString(t *testing.T, files plugindetail.DetailFiles, path string) (string, bool) {
	t.Helper()
	bytes, found, err := files.Read(context.Background(), path, 100)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(bytes), found
}

func readmeOf(t *testing.T, files plugindetail.DetailFiles, dir string) string {
	t.Helper()
	found, err := files.Readme(context.Background(), dir, 100)
	if err != nil {
		t.Fatalf("readme %s: %v", dir, err)
	}
	if found == nil {
		return ""
	}
	return found.Path
}

func TestRepositoryFilesReadPublicRepositoriesThroughSingleFileAPIs(t *testing.T) {
	transport := serve(t, map[string]route{
		"https://raw.githubusercontent.com/o/r/" + commitA + "/p/README.md":                           ok("# gh"),
		"https://raw.githubusercontent.com/o/r/HEAD/README.md":                                        respond(404, "no"),
		"https://raw.githubusercontent.com/o/r/HEAD/readme.md":                                        respond(404, "no"),
		"https://raw.githubusercontent.com/o/r/HEAD/Readme.md":                                        ok("# root"),
		"https://raw.githubusercontent.com/o/r/HEAD/missing.png":                                      respond(404, "no"),
		"https://gitlab.example/api/v4/projects/g%2Fs%2Fp/repository/files/guide%2Fa.md/raw?ref=HEAD": ok("# gl"),
		"https://raw.githubusercontent.com/o/r/HEAD/down.md":                                          respond(500, "down"),
	})
	cache := &cloneDouble{public: true}
	settings := cloneSettings(transport, cache)
	pinned := RepositoryFiles(repoGithub, commitA, settings)
	if pinned.Key() != "git:https://github.com/o/r.git#"+commitA {
		t.Fatalf("key = %s", pinned.Key())
	}
	if got := readmeOf(t, pinned, "p"); got != "p/README.md" {
		t.Fatalf("pinned readme = %q", got)
	}
	head := RepositoryFiles(repoGithub, "", settings)
	if got := readmeOf(t, head, ""); got != "Readme.md" {
		t.Fatalf("head readme = %q", got)
	}
	if _, found := readString(t, head, "missing.png"); found {
		t.Fatal("missing.png found")
	}
	_, _, err := head.Read(context.Background(), "down.md", 100)
	expectDetailFailure(t, err, plugindetail.ReasonNetwork)
	if text, _ := readString(t, RepositoryFiles(repoGitlab, "", settings), "guide/a.md"); text != "# gl" {
		t.Fatalf("gitlab = %q", text)
	}
	// Each ambiguous answer asks whether the repository is public; the clone
	// cache shares and caches that check.
	want := []string{"public https://github.com/o/r.git", "public https://github.com/o/r.git"}
	if !reflect.DeepEqual(cache.calls, want) {
		t.Fatalf("calls = %q", cache.calls)
	}
}

func TestRepositoryFilesReadPrivateAndAPILessRepositoriesFromTheClone(t *testing.T) {
	transport := serve(t, map[string]route{
		"https://raw.githubusercontent.com/o/r/HEAD/README.md": respond(404, "no"),
		"https://raw.githubusercontent.com/o/r/HEAD/a.png":     respond(403, "no"),
	})
	cache := &cloneDouble{read: strp("png"), readme: strp("# private")}
	settings := cloneSettings(transport, cache)
	files := RepositoryFiles(repoGithub, "", settings)
	if got := readmeOf(t, files, ""); got != "/README.md" {
		t.Fatalf("readme = %q", got)
	}
	if text, _ := readString(t, files, "a.png"); text != "png" {
		t.Fatalf("a.png = %q", text)
	}
	other := RepositoryFiles(repoOther, commitA, settings)
	if text, _ := readString(t, other, "b.png"); text != "png" {
		t.Fatalf("b.png = %q", text)
	}
	if got := readmeOf(t, other, "d"); got != "d/README.md" {
		t.Fatalf("other readme = %q", got)
	}
	want := []string{
		"public https://github.com/o/r.git",
		"readme https://github.com/o/r.git undefined ",
		"public https://github.com/o/r.git",
		"read https://github.com/o/r.git undefined a.png",
		"read https://git.example/o/r.git " + commitA + " b.png",
		"readme https://git.example/o/r.git " + commitA + " d",
	}
	if !reflect.DeepEqual(cache.calls, want) {
		t.Fatalf("calls = %q", cache.calls)
	}
	cleartext := RepositoryFiles(RepositoryRef{Host: "git.example", Project: "o/r", URL: "http://git.example/o/r.git"}, "", settings)
	if text, _ := readString(t, cleartext, "c.png"); text != "png" {
		t.Fatalf("c.png = %q", text)
	}
}

func TestRepositoryFilesReportAFailedAnonymousCheckAsTheReadFailure(t *testing.T) {
	transport := serve(t, map[string]route{"https://raw.githubusercontent.com/o/r/HEAD/a.md": respond(404, "no")})
	cache := &cloneDouble{publicErr: plugindetail.NewDetailFailure(plugindetail.ReasonNetwork, "offline", nil)}
	files := RepositoryFiles(repoGithub, "", cloneSettings(transport, cache))
	for range 2 {
		_, _, err := files.Read(context.Background(), "a.md", 100)
		expectDetailFailure(t, err, plugindetail.ReasonNetwork)
	}
	want := []string{"public https://github.com/o/r.git", "public https://github.com/o/r.git"}
	if !reflect.DeepEqual(cache.calls, want) {
		t.Fatalf("calls = %q", cache.calls)
	}
}
