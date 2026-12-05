// Port of DSH packages/connector/dingtalk/tests/{plugin,account,release,
// presentation,skills}.spec.ts over internal/cliaccounttest
// (tests/harness.ts).

package dingtalk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/cliaccounttest"
	"github.com/zeokeel/zeokeel/internal/nodeos"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	statusArgs = "auth status --format json"
	loginArgs  = "auth login --no-browser --format json"
	logoutArgs = "auth logout --profile corp-fixture:user-fixture"
	loginLink  = "https://login.dingtalk.com/oauth2/auth?client_id=fixture-client&state=fixture-state"
)

func statusReply(fields map[string]any) cliaccounttest.Reply {
	fields["success"] = true
	data, _ := json.MarshalIndent(fields, "", "  ")
	return cliaccounttest.Reply{Stdout: string(data) + "\n"}
}

var (
	connectedReply  = statusReply(map[string]any{"authenticated": true, "user_name": "测试用户", "corp_name": "测试组织", "corp_id": "corp-fixture", "user_id": "user-fixture"})
	namelessReply   = statusReply(map[string]any{"authenticated": true})
	signedOutReply  = statusReply(map[string]any{"authenticated": false, "message": "未登录"})
	expiredReply    = statusReply(map[string]any{"authenticated": false, "reason": "token_refresh_failed"})
	unverifiedReply = statusReply(map[string]any{"authenticated": false, "reason": "keychain_unavailable"})
)

// skillsDir is a directory laid out as `multi/` in dws-skills.zip.
func skillsDir(t *testing.T) string {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "dingtalk-shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dingtalk-shared", "SKILL.md"), []byte("---\nname: dingtalk-shared\ndescription: fixture guide\n---\n\n# Fixture guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

type fixture struct {
	host      *cliaccounttest.Host
	script    *cliaccounttest.Script
	home      string
	binDir    string
	skillsDir string
	fiber     *cordis.Fiber
	release   *DwsRelease
	handle    *cliaccount.CliAccountHandle
}

func start(t *testing.T) *fixture {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	host := cliaccounttest.NewHost(t, nil)
	f := &fixture{host: host, script: cliaccounttest.NewScript(), home: home, binDir: cliaccounttest.BinDir(t, PROGRAM), skillsDir: skillsDir(t)}
	host.Subprocess.SetRespond(f.script.Respond)
	return f
}

func (f *fixture) load(t *testing.T, config Config, manifest *DwsReleaseManifest) error {
	t.Helper()
	if config.ReleaseURLs == nil {
		config.ReleaseURLs = []string{"https://releases.invalid/download"}
	}
	if config.ReleaseTimeoutMs == 0 {
		config.ReleaseTimeoutMs = 5_000
	}
	fiber, err := f.host.Load(Inject, func(ctx cordis.Context) error {
		release, handle, err := Apply(ctx, config, manifest)
		f.release, f.handle = release, handle
		return err
	})
	f.fiber = fiber
	return err
}

func loaded(t *testing.T) *fixture {
	f := start(t)
	f.script.Replies(statusArgs, signedOutReply)
	if err := f.load(t, Config{BinDir: f.binDir, SkillsDir: f.skillsDir}, nil); err != nil {
		t.Fatal(err)
	}
	// The load-time check settles before each case scripts its own.
	cliaccounttest.Eventually(t, "load check", func() bool { return f.handle.Snapshot().Result != nil })
	return f
}

func (f *fixture) start(kind string) uica.ConnectorOperationID {
	return f.host.Start(DINGTALK_PACKAGE, kind)
}

func (f *fixture) settled(t *testing.T, id uica.ConnectorOperationID) cliaccount.CliAccountView {
	return cliaccounttest.Settled(t, f.handle, id)
}

func TestConfig(t *testing.T) {
	config, err := schemastery.Parse[Config](ConfigSchema, map[string]any{})
	if err != nil || config.ReleaseTimeoutMs != 300_000 || !reflect.DeepEqual(config.ReleaseURLs, []string{
		"https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/releases/download",
		"https://gitee.com/dingtalk-real-ai/dingtalk-workspace-cli/releases/download",
	}) {
		t.Fatal(config, err)
	}
	base := map[string]any{"releaseUrls": []any{"https://releases.invalid/download"}, "releaseTimeoutMs": 5_000}
	with := func(key string, value any) map[string]any {
		out := map[string]any{}
		for k, v := range base {
			out[k] = v
		}
		out[key] = value
		return out
	}
	if config, err := schemastery.Parse[Config](ConfigSchema, with("releaseUrls", []any{"https://mirror.example/dws/"})); err != nil || config.ReleaseURLs[0] != "https://mirror.example/dws/" {
		t.Fatal(config, err)
	}
	for _, bad := range []string{
		"http://releases.example/download", "https://releases.example/?a=1", "https://releases.example/#a", "https://user@releases.example",
		"https://releases.example:bad", "https://[", "https://:",
	} {
		if _, err := schemastery.Parse[Config](ConfigSchema, with("releaseUrls", []any{bad})); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []map[string]any{
		with("releaseUrls", []any{}), with("releaseTimeoutMs", 0), with("releaseTimeoutMs", 1500.5), with("binDir", ""), with("skillsDir", ""),
	} {
		if _, err := schemastery.Parse[Config](ConfigSchema, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPublishesEntrySkillWithGuides(t *testing.T) {
	f := loaded(t)
	if names := f.host.SkillNames(); !reflect.DeepEqual(names, []string{"dingtalk/bundled/dingtalk"}) {
		t.Fatal(names)
	}
	entry, err := f.host.Skills.Get("dingtalk", skill.SkillViewOptions{})
	if err != nil || entry == nil {
		t.Fatal(entry, err)
	}
	for _, want := range []string{"`dws` 由钉钉插件下载，按当前 runtime context 给出的绝对路径运行，不要直接按名称运行", "不要运行 `dws skill setup`"} {
		if !strings.Contains(entry.Content, want) {
			t.Fatal(want)
		}
	}
	base := filepath.FromSlash(entry.ResourceBase.Path)
	if entry.ResourceBase.Kind != "directory" || !regexp.MustCompile(`[\\/]cache[\\/]dingtalk[\\/]skill-[0-9a-f]{16}[\\/]dingtalk$`).MatchString(base) {
		t.Fatal(entry.ResourceBase)
	}
	if data, err := os.ReadFile(filepath.Join(base, "guides", "dingtalk-shared", "SKILL.md")); err != nil || !strings.Contains(string(data), "# Fixture guide") {
		t.Fatal(string(data), err)
	}
	if other, _ := f.host.Skills.Get("dingtalk-shared", skill.SkillViewOptions{}); other != nil {
		t.Fatal(other)
	}
}

func TestProfileCacheDirectoryAndPrune(t *testing.T) {
	f := start(t)
	owned := filepath.Join(f.home, "cache", "dingtalk", "web")
	if err := os.MkdirAll(filepath.Join(owned, "dws-skills-0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Ctx.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{Name: "web", Home: f.home}); err != nil {
		t.Fatal(err)
	}
	f.script.Replies(statusArgs, signedOutReply)
	if err := f.load(t, Config{BinDir: f.binDir, SkillsDir: f.skillsDir}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.release.SkillRoot, owned+string(filepath.Separator)+"skill-") {
		t.Fatal(f.release.SkillRoot)
	}
	cliaccounttest.Eventually(t, "pruned", func() bool {
		entries, _ := os.ReadDir(owned)
		return len(entries) == 1 && entries[0].Name() == filepath.Base(f.release.SkillRoot)
	})
}

func TestRuntimeContextPageAndWithdrawal(t *testing.T) {
	f := loaded(t)
	want := []llm.ContextSnapshotSection{{
		Name: "dingtalk:cli",
		Text: cliaccount.CliPathContextText(cliaccount.CliPathContext{
			Product: "DingTalk", Program: "dws", Executable: filepath.Join(f.binDir, ExecutableFileName(nodeos.Platform())), Scripts: true,
		}, nodeos.Platform()),
	}}
	if got := f.host.RequiredContext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if entries := f.host.Entries(); len(entries) != 1 || entries[0].PackageName != DINGTALK_PACKAGE {
		t.Fatal(entries)
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := f.host.RequiredContext(); len(got) != 0 {
		t.Fatal(got)
	}
	if names := f.host.SkillNames(); len(names) != 0 {
		t.Fatal(names)
	}
	if entries := f.host.Entries(); len(entries) != 0 {
		t.Fatal(entries)
	}
}

func TestChecks(t *testing.T) {
	cases := []struct {
		name     string
		reply    cliaccounttest.Reply
		expected DingtalkAccountState
	}{
		{"a signed-in account", connectedReply, DingtalkAccountState{State: "connected", UserName: "测试用户", CorpName: "测试组织"}},
		{"an account without names", namelessReply, DingtalkAccountState{State: "connected"}},
		{"no sign-in", signedOutReply, DingtalkAccountState{State: "signed-out"}},
		{"an expired sign-in", expiredReply, DingtalkAccountState{State: "signed-out"}},
		{"an inconclusive sign-in", unverifiedReply, DingtalkAccountState{State: "unverified"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := loaded(t)
			f.script.Replies(statusArgs, c.reply)
			view := f.settled(t, f.start(OperationCheck))
			if view.Account != c.expected || view.Result.Outcome != "succeeded" {
				t.Fatalf("%+v", view)
			}
		})
	}
	f := loaded(t)
	f.script.Replies(statusArgs, cliaccounttest.Reply{Stdout: "not json"})
	view := f.settled(t, f.start(OperationCheck))
	if view.Result.Outcome != "failed" || view.Account != (DingtalkAccountState{State: "signed-out"}) {
		t.Fatalf("%+v", view)
	}
}

func TestSignInAndSignOut(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, connectedReply)
	started := make(chan *cliaccounttest.Process, 1)
	f.script.Handle(loginArgs, func(p *cliaccounttest.Process) { started <- p })
	id := f.start(OperationSignIn)
	p := <-started
	p.Write("stdout", loginLink+"\n")
	p.Write("stderr", "  https://evil.example/auth\n  "+loginLink+"\n")
	cliaccounttest.Eventually(t, "link", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == loginLink
	})
	p.Reply(cliaccounttest.Reply{})
	view := f.settled(t, id)
	if view.Account != (DingtalkAccountState{State: "connected", UserName: "测试用户", CorpName: "测试组织"}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	f.script.Replies(statusArgs, signedOutReply)
	f.script.Replies(logoutArgs, cliaccounttest.Reply{})
	view = f.settled(t, f.start(OperationSignOut))
	if view.Account != (DingtalkAccountState{State: "signed-out"}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	// No account is signed in now, so a sign-out runs no command.
	view = f.settled(t, f.start(OperationSignOut))
	if view.Result.Outcome != "failed" || view.Result.Failure != nil {
		t.Fatalf("%+v", view)
	}
	commands := f.host.Subprocess.Commands()
	if commands[len(commands)-1] != statusArgs || slices.Index(commands, logoutArgs) < 0 {
		t.Fatal(commands)
	}
}

func TestSignInFailure(t *testing.T) {
	f := loaded(t)
	f.script.Replies(loginArgs, cliaccounttest.Reply{ExitCode: cliaccounttest.Code(2), Stderr: "  " + loginLink + "\n"})
	view := f.settled(t, f.start(OperationSignIn))
	failure, _ := view.Result.Failure.(cliaccount.CliCommandFailure)
	if view.Result.Outcome != "failed" || failure.Command != CommandAuthLogin || *failure.ExitCode != 2 {
		t.Fatalf("%+v", view)
	}
	data, _ := json.Marshal([]any{view, f.host.Logs(cordis.LogError)})
	if strings.Contains(string(data), "fixture-state") {
		t.Fatal(string(data))
	}
}

// release.spec.ts

const version = "9.9.9"

func pinned(name string, data []byte) DwsArchive {
	sum := sha256.Sum256(data)
	return DwsArchive{Name: name, Bytes: int64(len(data)), Sha256: hex.EncodeToString(sum[:])}
}

func tarGz(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		mode := int64(0o644)
		if name == file {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(content))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func zipped(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	_ = zw.Close()
	return buf.Bytes()
}

type server struct {
	*httptest.Server
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
}

func newServer(t *testing.T) *server {
	s := &server{routes: map[string]http.HandlerFunc{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		route := s.routes[r.URL.Path]
		s.mu.Unlock()
		if route == nil {
			http.NotFound(w, r)
			return
		}
		route(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) serve(prefix, name string, body []byte) {
	s.mu.Lock()
	s.routes["/"+prefix+"/v"+version+"/"+name] = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}
	s.mu.Unlock()
}

func manifestOf(name string, archive, skills []byte) *DwsReleaseManifest {
	return &DwsReleaseManifest{Version: version, Archives: map[string]DwsArchive{platformKey(): pinned(name, archive)}, Skills: pinned("dws-skills.zip", skills)}
}

func releaseLogger(t *testing.T) (*cordis.Logger, func() []string) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root.Logger(), func() []string {
		var out []string
		for _, record := range root.LoggerService().Records() {
			if record.Level == cordis.LogWarn {
				out = append(out, record.Message)
			}
		}
		return out
	}
}

func TestReleaseLocations(t *testing.T) {
	if ExecutableFileName("win32") != "dws.exe" || ExecutableFileName("linux") != "dws" {
		t.Fatal("names")
	}
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	empty := t.TempDir()
	if _, err := NewDwsRelease(DwsReleaseOptions{BinDir: empty}, nil, nil); err == nil || err.Error() != "dingtalk: "+filepath.Join(empty, file)+" is not executable; set binDir to a directory containing an executable "+file {
		t.Fatal(err)
	}
	original := platformKey
	t.Cleanup(func() { platformKey = original })
	platformKey = func() string { return "fixture-platform" }
	if _, err := NewDwsRelease(DwsReleaseOptions{}, nil, nil); err == nil || err.Error() != "dingtalk: dws 1.0.64 has no release archive for fixture-platform; set binDir" {
		t.Fatal(err)
	}
	if _, err := NewDwsRelease(DwsReleaseOptions{BinDir: cliaccounttest.BinDir(t, PROGRAM), SkillsDir: filepath.Join(empty, "missing")}, nil, nil); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatal(err)
	}
}

func TestDownloadsFromNextSourceAndPublishes(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	logger, warnings := releaseLogger(t)
	archive := tarGz(t, map[string]string{file: "#!/bin/sh\n", "README.md": "readme"})
	skills := zipped(t, map[string]string{"multi/dingtalk-shared/SKILL.md": "# shared\n", "LICENSE": "MIT\n", "NOTICE": "n\n", "single/x.md": "skip"})
	s := newServer(t)
	s.serve("good", "dws-fixture.tar.gz", archive)
	s.serve("good", "dws-skills.zip", skills)
	release, err := NewDwsRelease(DwsReleaseOptions{ReleaseURLs: []string{s.URL + "/bad", s.URL + "/good/"}, ReleaseTimeoutMs: 5_000}, logger, manifestOf("dws-fixture.tar.gz", archive, skills))
	if err != nil {
		t.Fatal(err)
	}
	if release.Installed() {
		t.Fatal("installed before download")
	}
	if err := release.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !release.Installed() {
		t.Fatal("not installed")
	}
	if data, _ := os.ReadFile(filepath.Join(release.Directory, "README.md")); string(data) != "readme" {
		t.Fatal(string(data))
	}
	guides := filepath.Join(release.SkillRoot, "dingtalk", "guides")
	for name, content := range map[string]string{"dingtalk-shared/SKILL.md": "# shared\n", "LICENSE": "MIT\n", "NOTICE": "n\n"} {
		if data, err := os.ReadFile(filepath.Join(guides, filepath.FromSlash(name))); err != nil || string(data) != content {
			t.Fatal(name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(guides, "single")); err == nil {
		t.Fatal("kept single/")
	}
	if w := warnings(); len(w) != 2 || !strings.HasPrefix(w[0], "dingtalk: downloading dws-fixture.tar.gz from http://127.0.0.1") {
		t.Fatal(w)
	}
}

func TestRefusesMismatchedArchivesAndStopsAtAbort(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	logger, warnings := releaseLogger(t)
	archive := tarGz(t, map[string]string{file: "x"})
	s := newServer(t)
	s.serve("length", "dws-fixture.tar.gz", append(archive, 0))
	tampered := append([]byte(nil), archive...)
	tampered[len(tampered)-1] ^= 0xff
	s.serve("digest", "dws-fixture.tar.gz", tampered)
	release, err := NewDwsRelease(DwsReleaseOptions{SkillsDir: skillsDir(t), ReleaseURLs: []string{s.URL + "/length", s.URL + "/digest"}, ReleaseTimeoutMs: 5_000}, logger, manifestOf("dws-fixture.tar.gz", archive, nil))
	if err != nil {
		t.Fatal(err)
	}
	err = release.Install(context.Background())
	if err == nil || !strings.HasPrefix(err.Error(), "dingtalk: could not download dws-fixture.tar.gz of dws 9.9.9 from any release URL") || !strings.Contains(err.Error(), "does not match the pinned dws-fixture.tar.gz of dws 9.9.9") {
		t.Fatal(err)
	}
	if w := warnings(); w[len(w)-1] != "dingtalk: could not install dws and its skills" {
		t.Fatal(w)
	}
	// An abort stops without trying the next source or warning.
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s.mu.Lock()
	s.routes["/slow/v"+version+"/dws-fixture.tar.gz"] = func(http.ResponseWriter, *http.Request) { <-hold }
	s.mu.Unlock()
	release, _ = NewDwsRelease(DwsReleaseOptions{SkillsDir: skillsDir(t), ReleaseURLs: []string{s.URL + "/slow", s.URL + "/digest"}, ReleaseTimeoutMs: 5_000}, logger, manifestOf("dws-fixture.tar.gz", archive, nil))
	before := len(warnings())
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("stop")
	time.AfterFunc(50*time.Millisecond, func() { cancel(reason) })
	if err := release.Install(signal); !errors.Is(err, reason) {
		t.Fatal(err)
	}
	if len(warnings()) != before {
		t.Fatal(warnings())
	}
}

func TestTimeoutTriesNextSource(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	logger, _ := releaseLogger(t)
	archive := tarGz(t, map[string]string{file: "x"})
	s := newServer(t)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s.mu.Lock()
	s.routes["/slow/v"+version+"/dws-fixture.tar.gz"] = func(http.ResponseWriter, *http.Request) { <-hold }
	s.mu.Unlock()
	s.serve("good", "dws-fixture.tar.gz", archive)
	release, _ := NewDwsRelease(DwsReleaseOptions{SkillsDir: skillsDir(t), ReleaseURLs: []string{s.URL + "/slow", s.URL + "/good"}, ReleaseTimeoutMs: 100}, logger, manifestOf("dws-fixture.tar.gz", archive, nil))
	if err := release.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestZipExecutableAndArchiveWithoutDws(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	logger, _ := releaseLogger(t)
	s := newServer(t)
	archive := zipped(t, map[string]string{file: "exe", "other.txt": "x"})
	s.serve("p", "dws-fixture.zip", archive)
	release, _ := NewDwsRelease(DwsReleaseOptions{SkillsDir: skillsDir(t), ReleaseURLs: []string{s.URL + "/p"}, ReleaseTimeoutMs: 5_000}, logger, manifestOf("dws-fixture.zip", archive, nil))
	if err := release.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(release.Directory, "other.txt")); err == nil {
		t.Fatal("kept other files of a zip")
	}
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	empty := tarGz(t, map[string]string{"README.md": "x"})
	s.serve("e", "dws-empty.tar.gz", empty)
	release, _ = NewDwsRelease(DwsReleaseOptions{SkillsDir: skillsDir(t), ReleaseURLs: []string{s.URL + "/e"}, ReleaseTimeoutMs: 5_000}, logger, manifestOf("dws-empty.tar.gz", empty, nil))
	if err := release.Install(context.Background()); err == nil || err.Error() != "dingtalk: dws-empty.tar.gz holds no executable "+file {
		t.Fatal(err)
	}
}

func TestRefusesUnsafeSkillPaths(t *testing.T) {
	for _, name := range []string{"multi/../escape.md", "multi//empty.md", "multi/./dot.md", `multi/back\slash.md`} {
		into := t.TempDir()
		err := unpackSkills(zipped(t, map[string]string{name: "x"}), into)
		if err == nil || err.Error() != "dingtalk: dws-skills.zip holds the unsafe path "+name {
			t.Fatal(name, err)
		}
	}
}

func TestPruneKeepsEarlierWhileNotInstalled(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	owned := filepath.Join(home, "cache", "dingtalk", "web")
	earlier := []string{"dws-1.0.0-" + platformKey(), "dws-skills-1.0.0", "skill-0123456789abcdef", "unrelated"}
	for _, name := range earlier {
		_ = os.MkdirAll(filepath.Join(owned, name), 0o755)
	}
	profile := &DwsProfile{Home: home, Name: "web"}
	release, err := NewDwsRelease(DwsReleaseOptions{ReleaseURLs: []string{"http://127.0.0.1:9"}, ReleaseTimeoutMs: 1_000, Profile: profile}, nil, manifestOf("x.tar.gz", []byte("x"), []byte("y")))
	if err != nil {
		t.Fatal(err)
	}
	release.Prune()
	if entries, _ := os.ReadDir(owned); len(entries) != len(earlier) {
		t.Fatal(entries)
	}
	// With binDir and skillsDir in place, the release is installed and the earlier ones go, once.
	release, err = NewDwsRelease(DwsReleaseOptions{BinDir: cliaccounttest.BinDir(t, PROGRAM), SkillsDir: skillsDir(t), Profile: profile}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	release.Prune()
	var names []string
	entries, _ := os.ReadDir(owned)
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !reflect.DeepEqual(names, []string{filepath.Base(release.SkillRoot), "unrelated"}) {
		t.Fatal(names)
	}
	_ = os.MkdirAll(filepath.Join(owned, "dws-skills-0.0.1"), 0o755)
	release.Prune()
	if _, err := os.Stat(filepath.Join(owned, "dws-skills-0.0.1")); err != nil {
		t.Fatal("pruned twice")
	}
}

func TestSharedCacheIsNeverPruned(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	cache := filepath.Join(home, "cache", "dingtalk")
	_ = os.MkdirAll(filepath.Join(cache, "dws-skills-1.0.0"), 0o755)
	release, err := NewDwsRelease(DwsReleaseOptions{BinDir: cliaccounttest.BinDir(t, PROGRAM), SkillsDir: skillsDir(t)}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	release.Prune()
	if _, err := os.Stat(filepath.Join(cache, "dws-skills-1.0.0")); err != nil {
		t.Fatal(err)
	}
}

// presentation.spec.ts

var say = cliaccount.AccountText(dictionaries)

func zhOf(text any) string { return text.(map[string]any)["zh"].(string) }

func TestPresentation(t *testing.T) {
	op := uica.ConnectorOperationID("op")
	shown := PresentAccount(cliaccount.CliAccountView{Account: DingtalkAccountState{State: "connected", UserName: "测试用户", CorpName: "测试组织"}}, say)
	if len(shown.Buttons) != 2 || shown.Buttons[0].Command != signInCommand || shown.Buttons[1].Confirm == nil || !strings.Contains(zhOf(shown.Detail), "测试组织") {
		t.Fatalf("%+v", shown)
	}
	if shown := PresentAccount(cliaccount.CliAccountView{Account: DingtalkAccountState{State: "connected", UserName: "测试用户"}}, say); zhOf(shown.Detail) != strings.ReplaceAll(dictionaries["zh"]["detail.connectedAs"], "{name}", "测试用户") {
		t.Fatalf("%+v", shown)
	}
	if shown := PresentAccount(cliaccount.CliAccountView{Account: DingtalkAccountState{State: "connected"}}, say); zhOf(shown.Detail) != dictionaries["zh"]["detail.connected"] {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: DingtalkAccountState{State: "signed-out"}, Result: &uica.ConnectorOperationResult{ID: op, Kind: OperationSignIn, Outcome: "failed"}}, say)
	if zhOf(shown.Failure.Text) != dictionaries["zh"]["failed.signIn"] {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: DingtalkAccountState{State: "signed-out"}, Result: &uica.ConnectorOperationResult{ID: op, Kind: OperationSignOut, Outcome: "failed"}}, say)
	if zhOf(shown.Failure.Text) != dictionaries["zh"]["failed"] {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: DingtalkAccountState{State: "unchecked"}, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationCheck, Phase: PhaseDownloading, Cancellable: true}}, say)
	if zhOf(shown.Status) != dictionaries["zh"]["step.downloading"] || len(shown.Buttons) != 1 {
		t.Fatalf("%+v", shown)
	}
	for language, dictionary := range dictionaries {
		if len(dictionary) != len(textKeys) {
			t.Fatal(language)
		}
	}
}

// skills.spec.ts

func TestEntrySkill(t *testing.T) {
	entries, _ := packagedSkills.ReadDir("skills")
	if len(entries) != 1 || entries[0].Name() != "dingtalk" {
		t.Fatal(entries)
	}
	data, _ := packagedSkills.ReadFile("skills/dingtalk/SKILL.md")
	text := string(data)
	body := text[strings.Index(text[4:], "\n---\n")+4+len("\n---\n"):]
	if n := len([]rune(skill.RenderSkillContent("dingtalk", "dingtalk", &skill.SkillResourceBase{Kind: "directory", Path: "/skills"}, body))); n >= 8192 {
		t.Fatal(n)
	}
	var indexed []string
	for _, match := range regexp.MustCompile("(?m)^- `([a-z-]+)`：").FindAllStringSubmatch(body, -1) {
		indexed = append(indexed, match[1])
	}
	slices.Sort(indexed)
	upstream := []string{
		"dingtalk-aicard", "dingtalk-aisearch", "dingtalk-aitable", "dingtalk-calendar", "dingtalk-chat", "dingtalk-contact",
		"dingtalk-doc", "dingtalk-drive", "dingtalk-event", "dingtalk-mail", "dingtalk-minutes", "dingtalk-misc",
		"dingtalk-shared", "dingtalk-tag", "dingtalk-todo", "dingtalk-wiki",
	}
	if !reflect.DeepEqual(indexed, upstream) {
		t.Fatal(indexed)
	}
}
