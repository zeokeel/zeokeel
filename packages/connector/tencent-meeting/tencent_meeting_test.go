// Port of DSH packages/connector/tencent-meeting/tests/{plugin,account,
// presentation,directory,skills}.spec.ts over internal/cliaccounttest
// (tests/harness.ts).

package tencentmeeting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/cliaccounttest"
	"github.com/zeokeel/zeokeel/internal/nodeos"
	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	statusArgs = "auth status"
	loginArgs  = "auth login --no-browser"
	logoutArgs = "auth logout"
	link       = "https://meeting.tencent.com/marketplace/tencentmeeting-cli-auth.html?code=fixture-code"
)

var (
	connected = cliaccounttest.Reply{Stdout: "Logged in\n  OpenId:  ou_fixture\n  UserName:  测试 用户\n" +
		"  AccessToken:  valid (expires at 2026-11-01 10:00:00, remaining 15d 0h 6m)\n" +
		"  RefreshToken: valid (expires at 2027-01-01 10:00:00, remaining 76d 0h 6m)\n"}
	notLoggedIn    = cliaccounttest.Reply{Stdout: "Not logged in. Please use 'tmeet auth login' to authenticate.\n"}
	sessionExpired = cliaccounttest.Reply{Stdout: "  Session has expired. Please use 'tmeet auth login' to re-authenticate.\n"}
	refreshExpired = cliaccounttest.Reply{Stdout: "Logged in\n  OpenId:  ou_fixture\n  AccessToken:  expired (at 2026-09-01 10:00:00)\n  RefreshToken: expired (at 2026-10-01 10:00:00)\n"}
	unverified     = cliaccounttest.Reply{Stdout: "Logged in\n  OpenId:  ou_fixture\n  AccessToken:  valid (expires at 2026-11-01 10:00:00, remaining 15d 0h 6m)\n" +
		"  RefreshToken: valid (expires at 2027-01-01 10:00:00, remaining 76d 0h 6m)\n"}
)

type fixture struct {
	host      *cliaccounttest.Host
	script    *cliaccounttest.Script
	binDir    string
	skillsDir string
	fiber     *cordis.Fiber
	handle    *cliaccount.CliAccountHandle
}

func start(t *testing.T, upstream map[string]any) *fixture {
	host := cliaccounttest.NewHost(t, upstream)
	f := &fixture{host: host, script: cliaccounttest.NewScript(), binDir: cliaccounttest.BinDir(t, PROGRAM), skillsDir: t.TempDir()}
	host.Subprocess.SetRespond(f.script.Respond)
	return f
}

func (f *fixture) load(t *testing.T, config Config) error {
	t.Helper()
	fiber, err := f.host.Load(Inject, func(ctx cordis.Context) error {
		handle, err := Apply(ctx, config)
		f.handle = handle
		return err
	})
	f.fiber = fiber
	return err
}

func loaded(t *testing.T) *fixture {
	f := start(t, nil)
	if err := f.load(t, Config{BinDir: f.binDir, SkillsDir: f.skillsDir}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) start(kind string) uica.ConnectorOperationID {
	return f.host.Start(TENCENT_MEETING_PACKAGE, kind)
}

func (f *fixture) settled(t *testing.T, id uica.ConnectorOperationID) cliaccount.CliAccountView {
	return cliaccounttest.Settled(t, f.handle, id)
}

func state(s string) TencentMeetingAccountState { return TencentMeetingAccountState{State: s} }

func failureOf(view cliaccount.CliAccountView) cliaccount.CliCommandFailure {
	failure, _ := view.Result.Failure.(cliaccount.CliCommandFailure)
	return failure
}

func TestConfig(t *testing.T) {
	config, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"binDir": "/opt/tmeet/bin", "skillsDir": "/opt/tmeet/skills"})
	if err != nil || config != (Config{BinDir: "/opt/tmeet/bin", SkillsDir: "/opt/tmeet/skills"}) {
		t.Fatal(config, err)
	}
	for _, bad := range []map[string]any{{"binDir": ""}, {"skillsDir": ""}} {
		if _, err := schemastery.Parse[Config](ConfigSchema, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPublishesEntrySkill(t *testing.T) {
	f := loaded(t)
	if names := f.host.SkillNames(); !reflect.DeepEqual(names, []string{"tencent-meeting/bundled/tencent-meeting"}) {
		t.Fatal(names)
	}
	entry, err := f.host.Skills.Get("tencent-meeting", skill.SkillViewOptions{})
	if err != nil || entry == nil {
		t.Fatal(entry, err)
	}
	for _, want := range []string{"`tmeet` 由腾讯会议插件安装，按当前 runtime context 给出的绝对路径运行，不要直接按名称运行", "跳过运行 `scripts/agent_init.py` 的要求"} {
		if !strings.Contains(entry.Content, want) {
			t.Fatal(want)
		}
	}
	if entry.ResourceBase == nil || filepath.Clean(entry.ResourceBase.Path) != filepath.Clean(f.skillsDir) {
		t.Fatal(entry.ResourceBase)
	}
}

func TestRuntimeContextPageAndWithdrawal(t *testing.T) {
	f := loaded(t)
	want := []llm.ContextSnapshotSection{{
		Name: "tencent-meeting:cli",
		Text: cliaccount.CliPathContextText(cliaccount.CliPathContext{
			Product: "Tencent Meeting", Program: "tmeet", Executable: filepath.Join(f.binDir, ExecutableFileName(nodeos.Platform())),
		}, nodeos.Platform()),
	}}
	if got := f.host.RequiredContext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if entries := f.host.Entries(); len(entries) != 1 || entries[0].PackageName != TENCENT_MEETING_PACKAGE {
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

func TestNoPathWhileGuideMissing(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	f := start(t, map[string]any{"skillsUrls": []any{"https://127.0.0.1:9"}, "skillsTimeoutMs": 5_000})
	if err := f.load(t, Config{BinDir: f.binDir}); err != nil {
		t.Fatal(err)
	}
	if got := f.host.RequiredContext(); len(got) != 0 {
		t.Fatal(got)
	}
	cliaccounttest.Eventually(t, "download warning", func() bool {
		return slices.Contains(f.host.Messages(cordis.LogWarn), "tencent-meeting: the upstream skills are not available")
	})
	if names := f.host.SkillNames(); len(names) != 0 {
		t.Fatal(names)
	}
}

func TestChecks(t *testing.T) {
	cases := []struct {
		name     string
		reply    cliaccounttest.Reply
		expected TencentMeetingAccountState
	}{
		{"a sign-in the server accepts", connected, TencentMeetingAccountState{State: "connected", UserName: "测试 用户"}},
		{"no sign-in", notLoggedIn, state("signed-out")},
		{"a sign-in the CLI cleared after a failed refresh", sessionExpired, state("signed-out")},
		{"a sign-in whose refresh token expired", refreshExpired, state("signed-out")},
		{"a stored sign-in the server did not confirm", unverified, state("unverified")},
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
}

func TestFailedCheckKeepsAccount(t *testing.T) {
	for _, reply := range []cliaccounttest.Reply{{ExitCode: cliaccounttest.Code(1), Stderr: "Error: failed to read user config"}, {Stdout: "Signed in as ou_fixture\n"}} {
		f := loaded(t)
		f.script.Replies(statusArgs, reply)
		view := f.settled(t, f.start(OperationCheck))
		exit := 0
		if reply.ExitCode != nil {
			exit = 1
		}
		if view.Account != state("unchecked") || view.Result.Outcome != "failed" || failureOf(view).Command != CommandAuthStatus || *failureOf(view).ExitCode != exit {
			t.Fatalf("%+v", view)
		}
	}
}

func TestSignInOffersOnlyTrustedLinks(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, connected)
	started := make(chan *cliaccounttest.Process, 1)
	f.script.Handle(loginArgs, func(p *cliaccounttest.Process) { started <- p })
	id := f.start(OperationSignIn)
	p := <-started
	p.Write("stderr", "authorize url: "+link+"\n")
	p.Write("stdout", "\nPlease open the following URL in your browser to authorize\n\n")
	p.Write("stdout", "authorize url: http://meeting.tencent.com/insecure\nauthorize url: https://evil.example/auth\n")
	p.Write("stdout", "authorize url: "+link+"\n\nwaiting for authorization...\n")
	cliaccounttest.Eventually(t, "link offered", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == link
	})
	p.Reply(cliaccounttest.Reply{Stdout: "Login successful. Start managing your meetings using tmeet.\n"})
	view := f.settled(t, id)
	if view.Account != (TencentMeetingAccountState{State: "connected", UserName: "测试 用户"}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); !reflect.DeepEqual(commands, []string{loginArgs, statusArgs}) {
		t.Fatal(commands)
	}
	if errs := f.host.Messages(cordis.LogError); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestSignInFailuresDoNotExposeOutput(t *testing.T) {
	cases := []struct {
		setup   func(s *cliaccounttest.Script)
		command string
		exit    int
	}{
		{func(s *cliaccounttest.Script) {
			s.Replies(loginArgs, cliaccounttest.Reply{ExitCode: cliaccounttest.Code(1), Stdout: "authorize url: " + link + "\n"})
		}, CommandAuthLogin, 1},
		{func(s *cliaccounttest.Script) {
			s.Replies(loginArgs, cliaccounttest.Reply{})
			s.Replies(statusArgs, unverified)
		}, CommandAuthStatus, 0},
	}
	for _, c := range cases {
		f := loaded(t)
		c.setup(f.script)
		view := f.settled(t, f.start(OperationSignIn))
		if view.Result.Outcome != "failed" || failureOf(view).Command != c.command || *failureOf(view).ExitCode != c.exit {
			t.Fatalf("%+v", view)
		}
		data, _ := json.Marshal([]any{view, f.host.Logs(cordis.LogError)})
		if strings.Contains(string(data), "fixture-code") {
			t.Fatal(string(data))
		}
	}
}

func TestCancelsSignIn(t *testing.T) {
	f := loaded(t)
	f.script.Handle(loginArgs, func(p *cliaccounttest.Process) { p.Write("stdout", "authorize url: "+link+"\n") })
	id := f.start(OperationSignIn)
	cliaccounttest.Eventually(t, "link offered", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == link
	})
	if err := f.host.Accounts.Cancel(TENCENT_MEETING_PACKAGE, id); err != nil {
		t.Fatal(err)
	}
	view := f.handle.Snapshot()
	if view.Account != state("unchecked") || view.Result == nil || view.Result.Outcome != "cancelled" || !f.host.Subprocess.Processes()[0].Terminated() {
		t.Fatalf("%+v", view)
	}
}

func TestSignsOutWithoutCancellation(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, notLoggedIn)
	started := make(chan *cliaccounttest.Process, 1)
	f.script.Handle(logoutArgs, func(p *cliaccounttest.Process) { started <- p })
	id := f.start(OperationSignOut)
	p := <-started
	if op := f.handle.Snapshot().Operation; op == nil || op.Phase != PhaseSigningOut || op.Cancellable {
		t.Fatal(op)
	}
	if err := f.host.Accounts.Cancel(TENCENT_MEETING_PACKAGE, id); err != nil {
		t.Fatal(err)
	}
	p.Reply(cliaccounttest.Reply{Stdout: "Logout success, welcome to use it again.\n"})
	view := f.settled(t, id)
	if view.Account != state("signed-out") || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); !reflect.DeepEqual(commands, []string{logoutArgs, statusArgs}) {
		t.Fatal(commands)
	}
}

func TestFailedSignOutDoesNotCheck(t *testing.T) {
	f := loaded(t)
	f.script.Replies(logoutArgs, cliaccounttest.Reply{ExitCode: cliaccounttest.Code(1), Stderr: "Error: logout failed"})
	view := f.settled(t, f.start(OperationSignOut))
	if view.Result.Outcome != "failed" || failureOf(view).Command != CommandAuthLogout {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); !reflect.DeepEqual(commands, []string{logoutArgs}) {
		t.Fatal(commands)
	}
}

func TestGuideDownloadThenCheck(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	f := start(t, map[string]any{"skillsUrls": []any{"https://127.0.0.1:9"}, "skillsTimeoutMs": 5_000})
	if err := f.load(t, Config{BinDir: f.binDir}); err != nil {
		t.Fatal(err)
	}
	view := f.settled(t, f.start(OperationCheck))
	if view.Account != state("not-installed") || len(f.host.Subprocess.Commands()) != 0 {
		t.Fatalf("%+v", view)
	}
	if err := os.MkdirAll(filepath.Join(home, "cache", "tencent-meeting", "skills-"+TMEET_SKILLS.Sha256[:16]), 0o755); err != nil {
		t.Fatal(err)
	}
	f.script.Replies(statusArgs, notLoggedIn)
	view = f.settled(t, f.start(OperationCheck))
	if view.Account != state("signed-out") || !reflect.DeepEqual(f.host.Subprocess.Commands(), []string{statusArgs}) {
		t.Fatalf("%+v", view)
	}
}

// presentation.spec.ts

var say = cliaccount.AccountText(dictionaries)

func zhOf(text any) string { return text.(map[string]any)["zh"].(string) }

func TestPresentation(t *testing.T) {
	op := uica.ConnectorOperationID("op")
	shown := PresentAccount(cliaccount.CliAccountView{Account: state("signed-out")}, say)
	if shown.Phase != "disconnected" || shown.Connect == nil || *shown.Connect != signInCommand {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: state("signed-out"), Operation: &uica.ConnectorOperation{ID: op, Kind: OperationSignIn, Phase: PhaseAuthorizing, Cancellable: true, AuthorizationURL: link}}, say)
	if zhOf(shown.Detail) != dictionaries["zh"]["detail.authorizing"] || len(shown.Buttons) != 2 || shown.Buttons[0].Command.Kind != "open" {
		t.Fatalf("%+v", shown)
	}
	// A sign-out never shows the authorization page.
	shown = PresentAccount(cliaccount.CliAccountView{Account: state("connected"), Operation: &uica.ConnectorOperation{ID: op, Kind: OperationSignOut, Phase: PhaseSigningOut, AuthorizationURL: link}}, say)
	if zhOf(shown.Status) != dictionaries["zh"]["step.signing-out"] || shown.Detail != nil || len(shown.Buttons) != 0 {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: TencentMeetingAccountState{State: "connected", UserName: "测试"}}, say)
	if shown.Phase != "connected" || !strings.Contains(zhOf(shown.Detail), "测试") || shown.Buttons[0].Command != signOutCommand || shown.Buttons[0].Confirm == nil {
		t.Fatalf("%+v", shown)
	}
	failed := &uica.ConnectorOperationResult{ID: op, Kind: OperationCheck, Outcome: "failed"}
	for _, account := range []TencentMeetingAccountState{state("unverified"), state("unchecked")} {
		shown = PresentAccount(cliaccount.CliAccountView{Account: account, Result: failed}, say)
		if shown.Phase != "unavailable" || zhOf(shown.Detail) != dictionaries["zh"]["detail.unavailable"] || shown.Buttons[0].Command != checkCommand {
			t.Fatalf("%+v", shown)
		}
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: state("not-installed")}, say)
	if zhOf(shown.Detail) != dictionaries["zh"]["detail.missing"] || shown.Failure != nil {
		t.Fatalf("%+v", shown)
	}
	if operations := Operations(say); len(operations) != 3 || operations[2].Kind != OperationSignOut || operations[2].Notice == nil {
		t.Fatal(operations)
	}
	for language, dictionary := range dictionaries {
		if len(dictionary) != len(textKeys) {
			t.Fatal(language)
		}
	}
}

// directory.spec.ts

func TestDirectory(t *testing.T) {
	if ExecutableFileName("win32") != "tmeet.exe" || ExecutableFileName("linux") != "tmeet" {
		t.Fatal("names")
	}
	bin := cliaccounttest.BinDir(t, PROGRAM)
	if got, err := ResolveCliExecutable(bin); err != nil || got != filepath.Join(bin, ExecutableFileName(nodeos.Platform())) {
		t.Fatal(got, err)
	}
	empty := t.TempDir()
	file := ExecutableFileName(nodeos.Platform())
	if _, err := ResolveCliExecutable(empty); err == nil || !strings.HasPrefix(err.Error(), "tencent-meeting: "+filepath.Join(empty, file)+" is not executable; set binDir to a directory containing an executable "+file) {
		t.Fatal(err)
	}
	originalPlatform, originalLook := platform, lookPath
	t.Cleanup(func() { platform, lookPath = originalPlatform, originalLook })
	platform = func() string { return "linux-fixture-arch" }
	if _, err := ResolveCliExecutable(""); err == nil || err.Error() != "tencent-meeting: @tencentcloud/tmeet has no executable for linux-fixture-arch; set binDir" {
		t.Fatal(err)
	}
	platform = func() string { return "linux-x64" }
	lookPath = func(string) (string, error) { return filepath.Join(bin, file), nil }
	if got, err := ResolveCliExecutable(""); err != nil || got != filepath.Join(bin, file) {
		t.Fatal(got, err)
	}
}

// skills.spec.ts

func TestEntrySkill(t *testing.T) {
	entries, _ := packagedSkills.ReadDir("skills")
	if len(entries) != 1 || entries[0].Name() != "tencent-meeting" {
		t.Fatal(entries)
	}
	data, _ := packagedSkills.ReadFile("skills/tencent-meeting/SKILL.md")
	text := string(data)
	body := text[strings.Index(text[4:], "\n---\n")+4+len("\n---\n"):]
	rendered := skill.RenderSkillContent("tencent-meeting", "tencent-meeting", &skill.SkillResourceBase{Kind: "directory", Path: "/skills"}, body)
	if len([]rune(rendered)) >= 8192 {
		t.Fatal(len([]rune(rendered)))
	}
	var indexed []string
	for _, match := range regexp.MustCompile("(?m)^- `([a-z-]+)`：").FindAllStringSubmatch(body, -1) {
		indexed = append(indexed, match[1])
	}
	if !reflect.DeepEqual(indexed, []string{"tmeet-skill"}) {
		t.Fatal(indexed)
	}
}
