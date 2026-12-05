//go:build !windows

// Port of DSH packages/boot/plugin-market/tests/repository-cache.spec.ts.
//
// Partial clones of real local repositories: reads, README lookup, limits,
// eviction, and Git failures, including a stalled Git fixture. The DSH spec's
// Node helper scripts (an SSH stand-in and a stalled Git) are POSIX shell
// scripts here, so the file runs where `sh` does.

package pluginmarket

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
)

type cacheFixture struct {
	t    *testing.T
	root string
	mu   sync.Mutex
	all  []*RepositoryCache
}

func newCacheFixture(t *testing.T) *cacheFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	// Git quotes fixture paths in the refusals the cache classifies, and the
	// cache reads a network failure word such as `SSL` or `TLS` anywhere in
	// that output. The random part of the root is hexadecimal, which spells
	// none of these words; a test name in t.TempDir can.
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	root := filepath.Join(os.TempDir(), "dsh-plugin-market-repositories-"+hex.EncodeToString(random))
	if err := os.MkdirAll(filepath.Join(root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Git reads no configuration of the developer running the tests.
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "home"))
	f := &cacheFixture{t: t, root: root}
	t.Cleanup(func() {
		f.mu.Lock()
		all := f.all
		f.mu.Unlock()
		for _, cache := range all {
			cache.Settled()
		}
		_ = os.RemoveAll(root)
	})
	return f
}

func (f *cacheFixture) path(parts ...string) string {
	return filepath.Join(append([]string{f.root}, parts...)...)
}

// git runs fixture Git, which ignores inherited overrides and user
// configuration, with background maintenance disabled.
func (f *cacheFixture) git(dir string, args ...string) string {
	f.t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
		"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	command.Dir = dir
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			env = append(env, entry)
		}
	}
	command.Env = append(env, "HOME="+f.path("home"), "XDG_CONFIG_HOME="+f.path("home"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := command.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type sourceRepository struct {
	url, commit, dir string
}

func fileURL(path string) string { return "file://" + filepath.ToSlash(path) }

// repository commits files on the default branch of a repository served as a
// `file:` URL.
func (f *cacheFixture) repository(name string, files map[string]string) sourceRepository {
	f.t.Helper()
	dir := f.path("sources", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.git(dir, "init", "--quiet", "--initial-branch=main")
	// A partial fetch from a local repository needs the server side to accept
	// object filters.
	f.git(dir, "config", "uploadpack.allowFilter", "true")
	f.git(dir, "config", "uploadpack.allowAnySHA1InWant", "true")
	for path, contents := range files {
		f.write(filepath.Join(dir, path), contents)
	}
	f.git(dir, "add", "-A")
	f.git(dir, "commit", "--quiet", "-m", "init")
	return sourceRepository{url: fileURL(dir), commit: f.git(dir, "rev-parse", "HEAD"), dir: dir}
}

func (f *cacheFixture) write(path, contents string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *cacheFixture) commitChange(source sourceRepository, path, contents, message string) {
	f.write(filepath.Join(source.dir, path), contents)
	f.git(source.dir, "commit", "--quiet", "-am", message)
}

func (f *cacheFixture) cache(edit func(*RepositoryCacheOptions)) *RepositoryCache {
	options := RepositoryCacheOptions{
		Dir: f.path("cache"), MaxRepositoryBytes: 10 * 1024 * 1024, MaxCacheBytes: 100 * 1024 * 1024,
		Timeout: 30 * time.Second, TTL: time.Minute, Transports: []string{"file", "ssh"}, Lifetime: context.Background(), SizePoll: time.Millisecond,
	}
	if edit != nil {
		edit(&options)
	}
	cache := NewRepositoryCache(options)
	f.mu.Lock()
	f.all = append(f.all, cache)
	f.mu.Unlock()
	return cache
}

func (f *cacheFixture) entries(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".lock") {
			names = append(names, entry.Name())
		}
	}
	return names
}

// cloneName is the cache directory name of a repository URL.
func cloneName(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])[:24]
}

// dirSize is the bytes of the regular files below a directory.
func dirSize(t *testing.T, dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func mustRead(t *testing.T, cache *RepositoryCache, url, commit, path string, maxBytes int64) string {
	t.Helper()
	content, found, err := cache.Read(context.Background(), url, commit, path, maxBytes)
	if err != nil || !found {
		t.Fatalf("read %s: found=%v err=%v", path, found, err)
	}
	return string(content)
}

func readme(t *testing.T, cache *RepositoryCache, url, commit, dir string) *plugindetail.FoundFile {
	t.Helper()
	found, err := cache.Readme(context.Background(), url, commit, dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// expectRejection checks err is a DetailFailure of reason whose message
// contains message.
func expectRejection(t *testing.T, err error, reason plugindetail.DetailFailureReason, message string) {
	t.Helper()
	expectDetailFailure(t, err, reason)
	if !strings.Contains(err.Error(), message) {
		t.Fatalf("error %q does not contain %q", err, message)
	}
}

func TestRepositoryCacheReadsFilesAtAPinnedCommitAndTheDefaultBranchFetchingContentsOnlyWhenRead(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("a", map[string]string{"packages/p/README.md": "# P", "packages/p/img/a.png": "png", "big.bin": strings.Repeat("x", 4096)})
	repositories := f.cache(nil)
	if got := mustRead(t, repositories, source.url, source.commit, "packages/p/img/a.png", 100); got != "png" {
		t.Fatal(got)
	}
	for _, path := range []string{"packages/p/missing.png", "packages/p"} {
		if _, found, err := repositories.Read(context.Background(), source.url, source.commit, path, 100); found || err != nil {
			t.Fatal(path, found, err)
		}
	}
	_, _, err := repositories.Read(context.Background(), source.url, source.commit, "big.bin", 100)
	expectDetailFailure(t, err, plugindetail.ReasonTooLarge)
	// A file over its read's size leaves the clone usable.
	if got := f.entries(f.path("cache")); len(got) != 1 {
		t.Fatal(got)
	}
	f.commitChange(source, "packages/p/README.md", "# P2", "second")
	if got := readme(t, repositories, source.url, "", "packages/p"); string(got.Bytes) != "# P2" {
		t.Fatal(got)
	}
	f.commitChange(source, "packages/p/README.md", "# P3", "third")
	// The default branch commit stays cached for the TTL.
	if got := readme(t, repositories, source.url, "", "packages/p"); string(got.Bytes) != "# P2" {
		t.Fatal(got)
	}
	if got := readme(t, repositories, source.url, source.commit, "packages/p/img"); got != nil {
		t.Fatal(got)
	}
	if got := readme(t, repositories, source.url, source.commit, "packages/p"); string(got.Bytes) != "# P" {
		t.Fatal(got)
	}
	repositories.Settled()
}

// sshStandIn makes GIT_SSH_COMMAND serve the repository at
// PLUGIN_MARKET_TEST_REPOSITORY through a real upload-pack process, without a
// listening SSH server.
func (f *cacheFixture) sshStandIn(repository string) {
	script := f.path("index-ssh.sh")
	f.write(script, "if [ \"$1\" = \"-G\" ]; then exit 0; fi\nexec git upload-pack \"$PLUGIN_MARKET_TEST_REPOSITORY\"\n")
	f.t.Setenv("PLUGIN_MARKET_TEST_SSH", script)
	f.t.Setenv("PLUGIN_MARKET_TEST_REPOSITORY", repository)
	f.t.Setenv("GIT_SSH_COMMAND", `sh "$PLUGIN_MARKET_TEST_SSH"`)
}

func TestRepositoryCacheRefreshesMovableGitIndexRefsAndPreservesPinnedCommits(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("index", map[string]string{"index.json": "first"})
	f.git(source.dir, "branch", "release/market")
	f.sshStandIn(source.dir)
	url := "https://git.example/team/index.git"
	f.write(f.path("home", ".gitconfig"), fmt.Sprintf("[url \"ssh://git@git.example/team/index.git\"]\n insteadOf = %s\n", url))
	repositories := f.cache(nil)
	read := func(ref string) string {
		t.Helper()
		content, found, err := repositories.ReadIndex(context.Background(), url, ref, "index.json", 100)
		if err != nil || !found {
			t.Fatal(ref, found, err)
		}
		return string(content)
	}
	if read("") != "first" || read("release/market") != "first" {
		t.Fatal("first")
	}
	f.commitChange(source, "index.json", "second", "second")
	if read("") != "second" || read("release/market") != "first" {
		t.Fatal("second")
	}
	f.git(source.dir, "branch", "--force", "release/market", "HEAD")
	if read("release/market") != "second" || read(source.commit) != "first" {
		t.Fatal("moved")
	}
}

func TestRepositoryCacheKeepsAnIndexOnItsConfiguredRemoteWhenADetailCloneSwitchedToSSH(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("fallback", map[string]string{"index.json": "{}"})
	url := "https://git.example/team/plugin.git"
	ssh := "ssh://git@git.example/team/plugin.git"
	config := f.path("home", ".gitconfig")
	rewrites := strings.Join([]string{
		`[url "http://127.0.0.1:1/plugin.git"]`, " insteadOf = " + url,
		fmt.Sprintf(`[url "%s"]`, source.url), " insteadOf = " + ssh, "",
	}, "\n")
	f.write(config, rewrites+"[protocol \"http\"]\n allow = never\n")
	repositories := f.cache(nil)
	if got := mustRead(t, repositories, url, "", "index.json", 100); got != "{}" {
		t.Fatal(got)
	}
	f.write(config, rewrites+"[protocol \"http\"]\n allow = always\n")
	_, _, err := repositories.ReadIndex(context.Background(), url, "", "index.json", 100)
	expectRejection(t, err, plugindetail.ReasonDenied, url+": git fetch")
	if !strings.Contains(err.Error(), "transport 'http' not allowed") {
		t.Fatal(err)
	}
	if got := f.entries(f.path("cache")); !reflect.DeepEqual(got, []string{cloneName(url)}) {
		t.Fatal(got)
	}
}

func TestRepositoryCachePicksTheReadmeOfARootDirectoryByNameOrderInAnyLetterCase(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("b", map[string]string{"readme.markdown": "second", "Readme.md": "first", "docs/readme": "plain"})
	repositories := f.cache(nil)
	if got := readme(t, repositories, source.url, source.commit, ""); got.Path != "Readme.md" {
		t.Fatal(got.Path)
	}
	if got := readme(t, repositories, source.url, source.commit, "docs"); got.Path != "docs/readme" {
		t.Fatal(got.Path)
	}
}

func TestRepositoryCacheAsksTheSmartHTTPEndpointWithoutCredentialsWhetherARepositoryIsPublicAndCachesTheAnswer(t *testing.T) {
	f := newCacheFixture(t)
	refs := func(name string) string {
		return "https://git.example/" + name + ".git/info/refs?service=git-upload-pack"
	}
	moved := respond(302, "")
	routes := serve(t, map[string]route{
		refs("public"):  ok("refs"),
		refs("private"): respond(401, "no"),
		refs("moved"): func(request *http.Request) (*http.Response, error) {
			response, _ := moved(request)
			response.Header.Set("Location", "/login")
			return response, nil
		},
		refs("broken"): respond(500, "no"),
		refs("down"):   fail(errOffline),
	})
	repositories := f.cache(func(options *RepositoryCacheOptions) { options.Transport = routes })
	answers := make(chan bool, 2)
	for range 2 {
		go func() {
			public, err := repositories.IsPublic("https://git.example/public.git")
			if err != nil {
				t.Error(err)
			}
			answers <- public
		}()
	}
	if !<-answers || !<-answers {
		t.Fatal("public")
	}
	for name, want := range map[string]bool{"public": true, "private": false, "moved": false} {
		if public, err := repositories.IsPublic("https://git.example/" + name + ".git"); err != nil || public != want {
			t.Fatal(name, public, err)
		}
	}
	_, err := repositories.IsPublic("https://git.example/broken.git")
	expectRejection(t, err, plugindetail.ReasonNetwork, "HTTP 500")
	_, err = repositories.IsPublic("https://git.example/down.git")
	expectRejection(t, err, plugindetail.ReasonNetwork, "offline")
	if got := routes.calls(); len(got) != 5 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheReportsAnUnreachableHostAsANetworkFailureAFailedLocalCommandAsAPlainErrorAndAMissingGit(t *testing.T) {
	f := newCacheFixture(t)
	t.Setenv("GIT_SSH_COMMAND", "ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=5")
	_, _, err := f.cache(nil).Read(context.Background(), "ssh://127.0.0.1:1/owner/repo.git", "", "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonNetwork, "git fetch")
	source := f.repository("t", map[string]string{"README.md": "x"})
	repositories := f.cache(nil)
	mustRead(t, repositories, source.url, source.commit, "README.md", 100)
	// A clone whose commit refs cannot be written fails a local command after
	// a successful fetch; that says nothing about the repository, and the
	// clone is deleted.
	clone := f.entries(f.path("cache"))[0]
	if err := os.RemoveAll(f.path("cache", clone, "refs", "dsh")); err != nil {
		t.Fatal(err)
	}
	f.write(f.path("cache", clone, "refs", "dsh"), "not a directory")
	f.commitChange(source, "README.md", "y", "next")
	_, _, err = repositories.Read(context.Background(), source.url, f.git(source.dir, "rev-parse", "HEAD"), "README.md", 100)
	if err == nil || !strings.Contains(err.Error(), "git update-ref") {
		t.Fatal(err)
	}
	if _, isFailure := plugindetail.AsDetailFailure(err); isFailure {
		t.Fatal("a local command failure is a DetailFailure")
	}
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
	other := f.repository("t2", map[string]string{"README.md": "x"})
	t.Setenv("PATH", f.path("no-git"))
	_, _, err = f.cache(nil).Read(context.Background(), other.url, other.commit, "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonGitUnavailable, "git --version")
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheReportsAStalledGitVersionCheckAsUnavailableBeforeInitializingAClone(t *testing.T) {
	f := newCacheFixture(t)
	bin := f.path("stalled-git")
	f.write(filepath.Join(bin, "git"), "#!/bin/sh\nexec sleep 30\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep is not installed")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(sleep))
	repositories := f.cache(func(options *RepositoryCacheOptions) { options.Timeout = 100 * time.Millisecond })
	_, _, err = repositories.Read(context.Background(), "https://git.example/stalled.git", "", "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonGitUnavailable, "timed out")
	if !strings.Contains(err.Error(), "git --version") {
		t.Fatal(err)
	}
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheReportsARepositoryGitCannotFetchAsDenied(t *testing.T) {
	f := newCacheFixture(t)
	repositories := f.cache(nil)
	_, _, err := repositories.Read(context.Background(), fileURL(f.path("missing")), "", "README.md", 100)
	expectDetailFailure(t, err, plugindetail.ReasonDenied)
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
	source := f.repository("d", map[string]string{"README.md": "x"})
	_, _, err = repositories.Read(context.Background(), source.url, strings.Repeat("f", 40), "README.md", 100)
	expectDetailFailure(t, err, plugindetail.ReasonDenied)
	mustRead(t, repositories, source.url, source.commit, "README.md", 100)
}

func TestRepositoryCacheFetchesOverSSHWhenGitRefusesTheHTTPSURLAndReportsTheHTTPSRefusalWhenSSHAlsoFails(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("ssh", map[string]string{"README.md": "over ssh", "a.png": "png"})
	// The cache allows no https transport, so Git refuses every https URL;
	// the SSH form, without the https port, reaches the source.
	f.write(f.path("home", ".gitconfig"), strings.Join([]string{
		fmt.Sprintf(`[url "%s"]`, source.url), " insteadOf = ssh://git@git.example/team/plugin.git",
		fmt.Sprintf(`[url "%s"]`, fileURL(f.path("missing"))), " insteadOf = ssh://git@git.example/team/other.git", "",
	}, "\n"))
	repositories := f.cache(nil)
	if got := mustRead(t, repositories, "https://git.example:8443/team/plugin.git", "", "README.md", 100); got != "over ssh" {
		t.Fatal(got)
	}
	// The clone keeps the SSH remote for file contents it downloads later.
	if got := mustRead(t, repositories, "https://git.example:8443/team/plugin.git", source.commit, "a.png", 100); got != "png" {
		t.Fatal(got)
	}
	// A refused SSH fetch reports both refusals.
	_, _, err := repositories.Read(context.Background(), "https://git.example/team/other.git", "", "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonDenied, "https://git.example/team/other.git: git fetch")
	if !strings.Contains(err.Error(), "ssh://git@git.example/team/other.git: git fetch") {
		t.Fatal(err)
	}
	// A missing commit on a clone that already fetches over SSH is not
	// retried.
	_, _, err = repositories.Read(context.Background(), "https://git.example:8443/team/plugin.git", strings.Repeat("f", 40), "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonDenied, "ssh://git@git.example/team/plugin.git: git fetch")
	if count := strings.Count(err.Error(), "git fetch"); count != 1 {
		t.Fatal(err)
	}
	// The SSH fetch keeps the repository limit.
	small := f.cache(func(options *RepositoryCacheOptions) {
		options.Dir, options.MaxRepositoryBytes, options.SizePoll = f.path("small"), 1, time.Hour
	})
	_, _, err = small.Read(context.Background(), "https://git.example/team/plugin.git", "", "README.md", 100)
	expectDetailFailure(t, err, plugindetail.ReasonTooLarge)
	// A URL with credentials or a query has no SSH form.
	for _, url := range []string{"https://user@git.example/team/plugin.git", "https://git.example/team/plugin.git?x=1"} {
		_, _, err := repositories.Read(context.Background(), url, "", "README.md", 100)
		expectRejection(t, err, plugindetail.ReasonDenied, url+": git fetch")
	}
}

func TestRepositoryCacheReportsAnSSHRetryThatCannotConnectAsANetworkFailureAndDoesNotRetryAnHTTPSURLThatCannotConnect(t *testing.T) {
	f := newCacheFixture(t)
	t.Setenv("GIT_SSH_COMMAND", "ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=5")
	for _, name := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"} {
		t.Setenv(name, "")
	}
	f.write(f.path("home", ".gitconfig"), strings.Join([]string{
		`[url "ssh://127.0.0.1:1/down.git"]`, " insteadOf = ssh://git@git.example/team/down.git",
		`[url "http://127.0.0.1:1/offline.git"]`, " insteadOf = https://git.example/team/offline.git",
		"[http]", " proxy =", "",
	}, "\n"))
	_, _, err := f.cache(nil).Read(context.Background(), "https://git.example/team/down.git", "", "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonNetwork, "https://git.example/team/down.git: git fetch")
	if !strings.Contains(err.Error(), "ssh://git@git.example/team/down.git: git fetch") {
		t.Fatal(err)
	}
	_, _, err = f.cache(func(options *RepositoryCacheOptions) { options.Transports = []string{"http", "ssh"} }).
		Read(context.Background(), "https://git.example/team/offline.git", "", "README.md", 100)
	expectDetailFailure(t, err, plugindetail.ReasonNetwork)
	if strings.Contains(err.Error(), "ssh://") {
		t.Fatal(err)
	}
}

func TestRepositoryCacheStopsAFetchOnceTheRepositoryGrowsPastItsLimitAndDeletesTheRepository(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("e", map[string]string{"README.md": "x"})
	// The empty repository already exceeds one byte, so the first size check
	// stops Git.
	_, _, err := f.cache(func(options *RepositoryCacheOptions) { options.MaxRepositoryBytes = 1 }).
		Read(context.Background(), source.url, source.commit, "README.md", 100)
	expectDetailFailure(t, err, plugindetail.ReasonTooLarge)
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheRefusesARepositoryThatACompletedFetchLeftPastItsLimit(t *testing.T) {
	f := newCacheFixture(t)
	// Distinct files make distinct trees, so the fetch adds one tree object
	// per directory.
	files := map[string]string{}
	for index := range 1000 {
		files[fmt.Sprintf("dir%d/f.txt", index)] = fmt.Sprint(index)
	}
	source := f.repository("e2", files)
	_, _, err := f.cache(func(options *RepositoryCacheOptions) { options.MaxRepositoryBytes, options.SizePoll = 4096, time.Hour }).
		Read(context.Background(), source.url, source.commit, "dir0/f.txt", 100)
	expectDetailFailure(t, err, plugindetail.ReasonTooLarge)
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheDeletesLeastRecentlyUsedRepositoriesBeyondTheCacheSizeAndStaleStagingDirectories(t *testing.T) {
	f := newCacheFixture(t)
	first := f.repository("f", map[string]string{"README.md": "first"})
	second := f.repository("g", map[string]string{"README.md": "second"})
	third := f.repository("h", map[string]string{"README.md": "third"})
	// The total holds one of these clones, not two.
	probe := f.cache(func(options *RepositoryCacheOptions) { options.Dir = f.path("probe") })
	mustRead(t, probe, first.url, first.commit, "README.md", 100)
	one := dirSize(t, f.path("probe"))
	repositories := f.cache(func(options *RepositoryCacheOptions) { options.MaxCacheBytes = one * 5 / 2 })
	if err := os.MkdirAll(f.path("cache", ".init-stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f.path("cache", ".init-stale"), time.Unix(0, 0), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.path("cache", ".init-running"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(f.path("cache", "stray.txt"), "not a repository")
	// An entry that disappears while it is measured no longer counts.
	if err := os.Symlink(f.path("gone"), f.path("cache", "vanished")); err != nil {
		t.Fatal(err)
	}
	mustRead(t, repositories, first.url, first.commit, "README.md", 100)
	var staging []string
	for _, name := range f.entries(f.path("cache")) {
		if strings.HasPrefix(name, ".init-") {
			staging = append(staging, name)
		}
	}
	if !reflect.DeepEqual(staging, []string{".init-running"}) {
		t.Fatal(staging)
	}
	for _, name := range []string{".init-running", "vanished", "stray.txt"} {
		if err := os.RemoveAll(f.path("cache", name)); err != nil {
			t.Fatal(err)
		}
	}
	mustRead(t, repositories, second.url, second.commit, "README.md", 100)
	repositories.Settled()
	if got := f.entries(f.path("cache")); len(got) != 2 {
		t.Fatal(got)
	}
	mustRead(t, repositories, third.url, third.commit, "README.md", 100)
	repositories.Settled()
	// The least recently used clone goes first; the two newer ones fit.
	got := f.entries(f.path("cache"))
	want := []string{cloneName(second.url), cloneName(third.url)}
	slices.Sort(got)
	slices.Sort(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	// A cached commit is read again without a fetch.
	mustRead(t, repositories, third.url, third.commit, "README.md", 100)
}

func TestRepositoryCacheCompletesConcurrentFetchesOfDifferentRepositoriesThatEachEvictTheOther(t *testing.T) {
	f := newCacheFixture(t)
	a := f.repository("ca", map[string]string{"README.md": "a"})
	b := f.repository("cb", map[string]string{"README.md": "b"})
	repositories := f.cache(func(options *RepositoryCacheOptions) { options.MaxCacheBytes = 1 })
	results := make([]string, 2)
	var group sync.WaitGroup
	for index, source := range []sourceRepository{a, b} {
		group.Add(1)
		go func() {
			defer group.Done()
			found, err := repositories.Readme(context.Background(), source.url, "", "", 100)
			if err != nil || found == nil {
				t.Error(found, err)
				return
			}
			results[index] = string(found.Bytes)
		}()
	}
	group.Wait()
	if !reflect.DeepEqual(results, []string{"a", "b"}) {
		t.Fatal(results)
	}
	repositories.Settled()
	if got := f.entries(f.path("cache")); len(got) > 1 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheReturnsABlobWhoseLastByteIsANewlineIntact(t *testing.T) {
	f := newCacheFixture(t)
	content := string([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a})
	source := f.repository("nl", map[string]string{"a.png": content})
	if got := mustRead(t, f.cache(nil), source.url, source.commit, "a.png", 100); got != content {
		t.Fatalf("%q", got)
	}
}

func TestRepositoryCacheEnforcesTheCacheTotalAfterABlobReadDeletingTheRepositoryInUseAfterItsReadWhenItAloneIsTooLarge(t *testing.T) {
	f := newCacheFixture(t)
	big := make([]byte, 200_000)
	_, _ = rand.Read(big)
	source := f.repository("blob", map[string]string{"README.md": "r", "big.bin": string(big)})
	repositories := f.cache(nil)
	mustRead(t, repositories, source.url, source.commit, "README.md", 100)
	repositories.Settled()
	if got := f.entries(f.path("cache")); len(got) != 1 {
		t.Fatal(got)
	}
	// The clone without contents fits; reading the large blob downloads it and
	// grows the repository past the total.
	small := f.cache(func(options *RepositoryCacheOptions) { options.MaxCacheBytes = 150_000 })
	if got := mustRead(t, small, source.url, source.commit, "big.bin", 300_000); !bytes.Equal([]byte(got), big) {
		t.Fatal(len(got))
	}
	// The deletion waits for the read that holds the repository, then runs.
	time.Sleep(50 * time.Millisecond)
	small.Settled()
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheSerializesOneRepositoryAcrossCachesThatShareTheDirectory(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("shared", map[string]string{"README.md": "shared"})
	caches := []*RepositoryCache{f.cache(nil), f.cache(nil)}
	results := make([]string, 2)
	var group sync.WaitGroup
	for index, cache := range caches {
		group.Add(1)
		go func() {
			defer group.Done()
			content, _, err := cache.Read(context.Background(), source.url, source.commit, "README.md", 100)
			if err != nil {
				t.Error(err)
			}
			results[index] = string(content)
		}()
	}
	group.Wait()
	if !reflect.DeepEqual(results, []string{"shared", "shared"}) {
		t.Fatal(results)
	}
	caches[0].Settled()
	caches[1].Settled()
	if got := f.entries(f.path("cache")); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheCancelsAGitIndexReadWaitingForTheRepository(t *testing.T) {
	for _, waiting := range []string{"in-process queue", "shared file lock"} {
		t.Run(waiting, func(t *testing.T) {
			f := newCacheFixture(t)
			source := f.repository("cancel-index", map[string]string{"index.json": "cached index"})
			url := "ssh://git@git.example/team/index.git"
			dir := f.path("cache", cloneName("index\x00"+url))
			if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
				t.Fatal(err)
			}
			f.git(f.root, "clone", "--bare", "--quiet", source.url, dir)
			f.git(dir, "update-ref", "refs/dsh/"+source.commit, source.commit)
			// A rebuilt cache must fail locally instead of trying to connect to
			// the example remote.
			f.write(f.path("home", ".gitconfig"), fmt.Sprintf("[url \"%s\"]\n insteadOf = %s\n", source.url, url))
			marker := filepath.Join(dir, "holder-marker")
			f.write(marker, "held")

			first := f.cache(nil)
			second := first
			if waiting == "shared file lock" {
				second = f.cache(nil)
			}
			original := withFileLock
			t.Cleanup(func() { withFileLock = original })
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(releaseAll)
			entered := make(chan struct{})
			attempted := make(chan context.Context, 1)
			var lockMu sync.Mutex
			var order []string
			calls := 0
			withFileLock = func(ctx context.Context, path string, operation func() (struct{}, error), wait time.Duration) error {
				lockMu.Lock()
				calls++
				call := calls
				lockMu.Unlock()
				switch call {
				case 1:
					return original(ctx, path, func() (struct{}, error) {
						close(entered)
						<-release
						result, err := operation()
						lockMu.Lock()
						order = append(order, "holder")
						lockMu.Unlock()
						return result, err
					}, wait)
				case 2:
					if waiting == "shared file lock" {
						attempted <- ctx
					}
				}
				return original(ctx, path, operation, wait)
			}
			read := func(cache *RepositoryCache, ctx context.Context) (string, error) {
				content, _, err := cache.ReadIndex(ctx, url, source.commit, "index.json", 100)
				return string(content), err
			}
			holder := make(chan string, 1)
			go func() {
				content, err := read(first, context.Background())
				if err != nil {
					t.Error(err)
				}
				holder <- content
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("holder did not take the lock")
			}
			cancellation, cancel := context.WithCancelCause(context.Background())
			rejected := make(chan error, 1)
			go func() { _, err := read(second, cancellation); rejected <- err }()
			var acquisition context.Context
			if waiting == "shared file lock" {
				select {
				case acquisition = <-attempted:
				case <-time.After(2 * time.Second):
					t.Fatal("second cache did not try the file lock")
				}
			} else {
				time.Sleep(20 * time.Millisecond)
			}
			reason := errors.New("index read cancelled")
			cancel(reason)
			var failure error
			select {
			case failure = <-rejected:
			case <-time.After(2 * time.Second):
				t.Fatal("cancelled read did not settle")
			}
			lockMu.Lock()
			wantCalls := 1
			if waiting == "shared file lock" {
				wantCalls = 2
			}
			if calls != wantCalls {
				t.Fatal(calls)
			}
			lockMu.Unlock()
			if acquisition != nil && acquisition.Err() == nil {
				t.Fatal("lock acquisition not cancelled")
			}
			if !errors.Is(failure, reason) {
				t.Fatal(failure)
			}
			for _, path := range []string{dir + ".lock", marker} {
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
			}
			live := make(chan string, 1)
			go func() {
				content, err := read(second, context.Background())
				if err != nil {
					t.Error(err)
				}
				lockMu.Lock()
				order = append(order, "live")
				lockMu.Unlock()
				live <- content
			}()
			releaseAll()
			if got := []string{<-holder, <-live}; !reflect.DeepEqual(got, []string{"cached index", "cached index"}) {
				t.Fatal(got)
			}
			lockMu.Lock()
			if !reflect.DeepEqual(order, []string{"holder", "live"}) {
				t.Fatal(order)
			}
			lockMu.Unlock()
			if _, err := os.Stat(marker); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRepositoryCacheStopsGitWhenTheCallerCancelsOrTheServiceIsDisposed(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("i", map[string]string{"README.md": "x"})
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	if _, _, err := f.cache(nil).Read(cancelled, source.url, source.commit, "README.md", 100); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatal(err)
	}
	disposed, dispose := context.WithCancelCause(context.Background())
	dispose(errors.New("disposed"))
	_, _, err := f.cache(func(options *RepositoryCacheOptions) { options.Lifetime = disposed }).
		Read(context.Background(), source.url, source.commit, "README.md", 100)
	if err == nil || !strings.Contains(err.Error(), "disposed") {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.path("cache")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRepositoryCacheReportsFileContentsGitCanNoLongerFetchAndDeletesTheCloneIgnoringAnInheritedGitDir(t *testing.T) {
	f := newCacheFixture(t)
	source := f.repository("j", map[string]string{"README.md": "x", "b.png": "b"})
	t.Setenv("GIT_DIR", f.path("elsewhere"))
	repositories := f.cache(nil)
	mustRead(t, repositories, source.url, source.commit, "README.md", 100)
	if err := os.RemoveAll(source.dir); err != nil {
		t.Fatal(err)
	}
	_, _, err := repositories.Read(context.Background(), source.url, source.commit, "b.png", 100)
	expectRejection(t, err, plugindetail.ReasonDenied, "git cat-file b.png")
	if got := f.entries(f.path("cache")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestRepositoryCacheFetchesACachedDefaultBranchCommitAgainAfterEvictionAndReportsACloneThatCanNoLongerFetchIt(t *testing.T) {
	f := newCacheFixture(t)
	first := f.repository("k", map[string]string{"README.md": "first"})
	second := f.repository("l", map[string]string{"README.md": "second"})
	repositories := f.cache(func(options *RepositoryCacheOptions) { options.MaxCacheBytes = 1 })
	mustRead(t, repositories, first.url, "", "README.md", 100)
	mustRead(t, repositories, second.url, "", "README.md", 100)
	if got := mustRead(t, repositories, first.url, "", "README.md", 100); got != "first" {
		t.Fatal(got)
	}
	clone := f.entries(f.path("cache"))[0]
	_ = os.RemoveAll(f.path("cache", clone, "objects", "pack"))
	_ = os.RemoveAll(first.dir)
	_, _, err := repositories.Read(context.Background(), first.url, "", "README.md", 100)
	expectRejection(t, err, plugindetail.ReasonDenied, "git fetch")
}
