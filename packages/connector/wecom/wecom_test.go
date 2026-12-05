// Port of DSH packages/connector/wecom/tests/{plugin,account,presentation,
// directory,skills}.spec.ts over internal/cliaccounttest (tests/harness.ts).

package wecom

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
	statusArgs = "auth show"
	initArgs   = "auth init --noninteractive --no-browser"
	qrLink     = "https://work.weixin.qq.com/ai/qc/gen?source=wecom-cli&scode=fixture-scode"
)

var (
	authorized   = cliaccounttest.Reply{Stdout: "Status: authorized\nBot ID: bot-1\n"}
	unauthorized = cliaccounttest.Reply{Stdout: "Status: unauthorized\n"}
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

func (f *fixture) start(t *testing.T, kind string) uica.ConnectorOperationID {
	return f.host.Start(WECOM_PACKAGE, kind)
}

func (f *fixture) settled(t *testing.T, id uica.ConnectorOperationID) cliaccount.CliAccountView {
	return cliaccounttest.Settled(t, f.handle, id)
}

func TestConfig(t *testing.T) {
	config, err := schemastery.Parse[Config](ConfigSchema, map[string]any{})
	if err != nil || config != (Config{}) {
		t.Fatal(config, err)
	}
	config, err = schemastery.Parse[Config](ConfigSchema, map[string]any{"binDir": "/opt/wecom/bin", "skillsDir": "/opt/wecom/skills"})
	if err != nil || config != (Config{BinDir: "/opt/wecom/bin", SkillsDir: "/opt/wecom/skills"}) {
		t.Fatal(config, err)
	}
	for _, bad := range []map[string]any{{"binDir": ""}, {"skillsDir": ""}} {
		if _, err := schemastery.Parse[Config](ConfigSchema, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPublishesEntrySkillOverConfiguredGuides(t *testing.T) {
	f := loaded(t)
	if names := f.host.SkillNames(); !reflect.DeepEqual(names, []string{"wecom/bundled/wecom"}) {
		t.Fatal(names)
	}
	entry, err := f.host.Skills.Get("wecom", skill.SkillViewOptions{})
	if err != nil || entry == nil {
		t.Fatal(entry, err)
	}
	if !strings.Contains(entry.Content, "`wecom-cli` 由企业微信插件安装，按当前 runtime context 给出的绝对路径运行，不要直接按名称运行") {
		t.Fatal(entry.Content)
	}
	if entry.ResourceBase == nil || entry.ResourceBase.Kind != "directory" || filepath.Clean(entry.ResourceBase.Path) != filepath.Clean(f.skillsDir) {
		t.Fatal(entry.ResourceBase)
	}
	if other, _ := f.host.Skills.Get("wecomcli-shared", skill.SkillViewOptions{}); other != nil {
		t.Fatal(other)
	}
}

func TestNoPathNoSkillWhileGuidesMissing(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	f := start(t, map[string]any{"skillsUrls": []any{"https://127.0.0.1:9"}, "skillsTimeoutMs": 5_000})
	if err := f.load(t, Config{BinDir: f.binDir}); err != nil {
		t.Fatal(err)
	}
	if sections := f.host.RequiredContext(); len(sections) != 0 {
		t.Fatal(sections)
	}
	cliaccounttest.Eventually(t, "download warning", func() bool {
		return slices.Contains(f.host.Messages(cordis.LogWarn), "wecom: the upstream skills are not available")
	})
	if account := f.handle.Snapshot().Account; account != (WecomAccountState{State: "unchecked"}) {
		t.Fatal(account)
	}
	if names := f.host.SkillNames(); len(names) != 0 {
		t.Fatal(names)
	}
}

func TestRuntimeContextAndWithdrawal(t *testing.T) {
	f := loaded(t)
	want := []llm.ContextSnapshotSection{{
		Name: "wecom:cli",
		Text: cliaccount.CliPathContextText(cliaccount.CliPathContext{
			Product: "WeCom", Program: "wecom-cli", Executable: filepath.Join(f.binDir, ExecutableFileName(nodeos.Platform())), Scripts: true,
		}, nodeos.Platform()),
	}}
	if got := f.host.RequiredContext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	entries := f.host.Entries()
	if len(entries) != 1 || entries[0].Key != WECOM_PACKAGE || entries[0].PackageName != WECOM_PACKAGE {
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
		expected WecomAccountState
	}{
		{"an authorized bot", authorized, WecomAccountState{State: "authorized", BotID: "bot-1"}},
		{"an authorized bot whose id the CLI omits", cliaccounttest.Reply{Stdout: "Status: authorized\n"}, WecomAccountState{State: "authorized"}},
		{"no authorization", unauthorized, WecomAccountState{State: "unauthorized"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := loaded(t)
			f.script.Replies(statusArgs, c.reply)
			id := f.start(t, OperationCheck)
			view := f.settled(t, id)
			if view.Account != c.expected || view.Result.Outcome != "succeeded" {
				t.Fatalf("%+v", view)
			}
		})
	}
}

func TestFailedCheckKeepsStateAndReportsCommand(t *testing.T) {
	for _, reply := range []cliaccounttest.Reply{{ExitCode: cliaccounttest.Code(1), Stderr: "config unreadable"}, {Stdout: "expired\n"}} {
		f := loaded(t)
		f.script.Replies(statusArgs, reply)
		view := f.settled(t, f.start(t, OperationCheck))
		exit := 0
		if reply.ExitCode != nil {
			exit = *reply.ExitCode
		}
		failure, _ := view.Result.Failure.(cliaccount.CliCommandFailure)
		if view.Account != (WecomAccountState{State: "unchecked"}) || view.Result.Outcome != "failed" || failure.Command != CommandAuthStatus || *failure.ExitCode != exit {
			t.Fatalf("%+v", view)
		}
		if errs := f.host.Messages(cordis.LogError); len(errs) != 1 || !strings.Contains(errs[0], "wecom: account operation failed") {
			t.Fatal(errs)
		}
	}
}

func TestConnectOffersOnlyTrustedLinks(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, authorized)
	started := make(chan *cliaccounttest.Process, 1)
	f.script.Handle(initArgs, func(p *cliaccounttest.Process) { started <- p })
	id := f.start(t, OperationConnect)
	p := <-started
	if op := f.handle.Snapshot().Operation; op == nil || op.Phase != PhaseAuthorizing || !op.Cancellable {
		t.Fatal(op)
	}
	p.Write("stderr", "https://work.weixin.qq.com/ai/qc/gen?source=stderr\n")
	p.Write("stdout", "Scan the QR code with WeCom:\n  http://work.weixin.qq.com/insecure\nhttps://evil.example/qr\n")
	p.Write("stdout", qrLink+"\n")
	cliaccounttest.Eventually(t, "link offered", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == qrLink
	})
	p.Reply(cliaccounttest.Reply{Stdout: "Authorized\n"})
	view := f.settled(t, id)
	if view.Account != (WecomAccountState{State: "authorized", BotID: "bot-1"}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); !reflect.DeepEqual(commands, []string{initArgs, statusArgs}) {
		t.Fatal(commands)
	}
}

func TestConnectFailuresDoNotExposeOutput(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(s *cliaccounttest.Script)
		command string
		exit    int
	}{
		{"failed authorization", func(s *cliaccounttest.Script) {
			s.Replies(initArgs, cliaccounttest.Reply{ExitCode: cliaccounttest.Code(2), Stdout: qrLink + "\nscode=secret"})
		}, CommandAuthInit, 2},
		{"no bot", func(s *cliaccounttest.Script) {
			s.Replies(initArgs, cliaccounttest.Reply{})
			s.Replies(statusArgs, unauthorized)
		}, CommandAuthStatus, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := loaded(t)
			c.setup(f.script)
			view := f.settled(t, f.start(t, OperationConnect))
			failure, _ := view.Result.Failure.(cliaccount.CliCommandFailure)
			if view.Result.Outcome != "failed" || failure.Command != c.command || *failure.ExitCode != c.exit {
				t.Fatalf("%+v", view)
			}
			data, _ := json.Marshal([]any{view, f.host.Logs(cordis.LogError)})
			if strings.Contains(string(data), "scode") {
				t.Fatal(string(data))
			}
		})
	}
}

func TestCancelsWhileWaitingForScan(t *testing.T) {
	f := loaded(t)
	f.script.Handle(initArgs, func(p *cliaccounttest.Process) { p.Write("stdout", qrLink+"\n") })
	id := f.start(t, OperationConnect)
	cliaccounttest.Eventually(t, "link offered", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == qrLink
	})
	if err := f.host.Accounts.Cancel(WECOM_PACKAGE, "other"); err != nil {
		t.Fatal(err)
	}
	if op := f.handle.Snapshot().Operation; op == nil || op.Phase != PhaseAuthorizing {
		t.Fatal(op)
	}
	if err := f.host.Accounts.Cancel(WECOM_PACKAGE, id); err != nil {
		t.Fatal(err)
	}
	view := f.handle.Snapshot()
	if view.Account != (WecomAccountState{State: "unchecked"}) || view.Operation != nil || view.Result == nil || view.Result.Outcome != "cancelled" {
		t.Fatalf("%+v", view)
	}
	if !f.host.Subprocess.Processes()[0].Terminated() {
		t.Fatal("not terminated")
	}
}

func TestGuidesNotInstalledWithoutCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	f := start(t, map[string]any{"skillsUrls": []any{"https://127.0.0.1:9"}, "skillsTimeoutMs": 5_000})
	if err := f.load(t, Config{BinDir: f.binDir}); err != nil {
		t.Fatal(err)
	}
	id := f.start(t, OperationCheck)
	view := f.settled(t, id)
	if view.Account != (WecomAccountState{State: "not-installed"}) || view.Result.Outcome != "failed" {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); len(commands) != 0 {
		t.Fatal(commands)
	}
	// The guides arrive the way another process publishes them.
	if err := os.MkdirAll(filepath.Join(home, "cache", "wecom", "skills-"+WECOM_SKILLS.Sha256[:16]), 0o755); err != nil {
		t.Fatal(err)
	}
	f.script.Replies(statusArgs, authorized)
	view = f.settled(t, f.start(t, OperationCheck))
	if view.Account != (WecomAccountState{State: "authorized", BotID: "bot-1"}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); !reflect.DeepEqual(commands, []string{statusArgs}) {
		t.Fatal(commands)
	}
}

func TestStopsWorkOnDisposal(t *testing.T) {
	f := loaded(t)
	f.script.Handle(statusArgs, func(*cliaccounttest.Process) {})
	f.handle.Refresh()
	cliaccounttest.Eventually(t, "spawned", func() bool { return len(f.host.Subprocess.Processes()) == 1 })
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !f.host.Subprocess.Processes()[0].Terminated() {
		t.Fatal("not terminated")
	}
	if lookups := f.host.Subprocess.Lookups(); lookups[0].Command != filepath.Join(f.binDir, ExecutableFileName(nodeos.Platform())) {
		t.Fatal(lookups)
	}
}

// presentation.spec.ts

var say = cliaccount.AccountText(dictionaries)

func zhOf(text any) string { return text.(map[string]any)["zh"].(string) }

func TestPresentsNextStepForEachState(t *testing.T) {
	op := uica.ConnectorOperationID("op")
	unauth := WecomAccountState{State: "unauthorized"}
	shown := PresentAccount(cliaccount.CliAccountView{Account: unauth}, say)
	if shown.Phase != "disconnected" || zhOf(shown.Detail) != dictionaries["zh"]["detail.disconnected"] || shown.Connect == nil || *shown.Connect != connectCommand ||
		len(shown.Buttons) != 1 || shown.Buttons[0].Variant != "primary" {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: unauth, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationConnect, Phase: PhaseAuthorizing, Cancellable: true}}, say)
	if shown.Phase != "connecting" || zhOf(shown.Status) != dictionaries["zh"]["step.authorizing"] || shown.Detail != nil || len(shown.Buttons) != 1 || shown.Buttons[0].Command.Kind != "cancel" {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: unauth, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationConnect, Phase: PhaseAuthorizing, Cancellable: true, AuthorizationURL: "https://work.weixin.qq.com/qr"}}, say)
	if zhOf(shown.Detail) != dictionaries["zh"]["detail.authorizing"] || len(shown.Buttons) != 2 || shown.Buttons[0].Command.Kind != "open" || shown.Buttons[1].Command.Kind != "cancel" {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: unauth, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationConnect, Phase: "checking"}}, say)
	if zhOf(shown.Status) != dictionaries["zh"]["step.connecting"] || len(shown.Buttons) != 0 {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "authorized", BotID: "bot-1"}}, say)
	if shown.Phase != "connected" || shown.Buttons[0].Confirm == nil || len(shown.Notes) != 1 ||
		!reflect.DeepEqual([]string{zhOf(shown.Notes[0].Text), shown.Notes[0].Text.(map[string]any)["en"].(string)}, []string{"已绑定机器人：bot-1", "Bound bot: bot-1"}) {
		t.Fatalf("%+v", shown)
	}
	if notes := PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "authorized"}}, say).Notes; len(notes) != 0 {
		t.Fatal(notes)
	}
	for _, view := range []cliaccount.CliAccountView{
		{Account: WecomAccountState{State: "authorized"}, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationCheck, Phase: "checking"}},
		{Account: WecomAccountState{State: "unchecked"}},
	} {
		shown = PresentAccount(view, say)
		if shown.Phase != "checking" || zhOf(shown.Status) != dictionaries["zh"]["status.checking"] || len(shown.Buttons) != 0 || shown.Badge != nil {
			t.Fatalf("%+v", shown)
		}
	}
}

func TestPresentsFailuresAndDownload(t *testing.T) {
	op := uica.ConnectorOperationID("op")
	failed := &uica.ConnectorOperationResult{ID: op, Kind: OperationConnect, Outcome: "failed"}
	if PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "unauthorized"}, Result: failed}, say).Failure == nil {
		t.Fatal("no failure")
	}
	if PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "authorized"}, Result: failed}, say).Failure == nil {
		t.Fatal("no failure")
	}
	cancelled := &uica.ConnectorOperationResult{ID: op, Kind: OperationConnect, Outcome: "cancelled"}
	if PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "unauthorized"}, Result: cancelled}, say).Failure != nil {
		t.Fatal("failure")
	}
	shown := PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "unchecked"}, Result: &uica.ConnectorOperationResult{ID: op, Kind: OperationCheck, Outcome: "failed"}}, say)
	if shown.Phase != "unavailable" || zhOf(shown.Detail) != dictionaries["zh"]["detail.unavailable"] || shown.Buttons[0].Command != checkCommand {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "unchecked"}, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationCheck, Phase: PhaseDownloading, Cancellable: true}}, say)
	if shown.Phase != "checking" || zhOf(shown.Status) != dictionaries["zh"]["step.downloading"] || len(shown.Buttons) != 1 {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: WecomAccountState{State: "not-installed"}, Result: &uica.ConnectorOperationResult{ID: op, Kind: OperationCheck, Outcome: "failed"}}, say)
	if shown.Phase != "unavailable" || zhOf(shown.Detail) != dictionaries["zh"]["detail.missing"] || shown.Failure == nil {
		t.Fatalf("%+v", shown)
	}
	operations := Operations(say)
	if len(operations) != 2 || operations[0].Notice != nil || operations[1].Kind != OperationConnect {
		t.Fatal(operations)
	}
	if zhOf(Copy(say).Title) != dictionaries["zh"]["section.title"] {
		t.Fatal(Copy(say))
	}
}

func TestDictionariesHaveEveryKey(t *testing.T) {
	for language, dictionary := range dictionaries {
		for _, key := range textKeys {
			if dictionary[key] == "" {
				t.Fatal(language, key)
			}
		}
		if len(dictionary) != len(textKeys) {
			t.Fatal(language)
		}
	}
}

// directory.spec.ts

func TestDirectory(t *testing.T) {
	if ExecutableFileName("win32") != "wecom-cli.exe" || ExecutableFileName("darwin") != "wecom-cli" {
		t.Fatal("names")
	}
	bin := cliaccounttest.BinDir(t, PROGRAM)
	if got, err := ResolveCliExecutable(bin); err != nil || got != filepath.Join(bin, ExecutableFileName(nodeos.Platform())) {
		t.Fatal(got, err)
	}
	empty := t.TempDir()
	if _, err := ResolveCliExecutable(empty); err == nil || !strings.HasPrefix(err.Error(), "wecom: "+filepath.Join(empty, ExecutableFileName(nodeos.Platform()))+" is not executable; reinstall the plugin or set binDir") {
		t.Fatal(err)
	}
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	lookPath = func(string) (string, error) { return filepath.Join(bin, ExecutableFileName(nodeos.Platform())), nil }
	if got, err := ResolveCliExecutable(""); err != nil || got != filepath.Join(bin, ExecutableFileName(nodeos.Platform())) {
		t.Fatal(got, err)
	}
	lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	if _, err := ResolveCliExecutable(""); err == nil || !strings.HasPrefix(err.Error(), "wecom: @wecom/cli-"+nodeos.Platform()+"-"+nodeos.Arch()+" is not installed; @wecom/cli has no binary for this platform, or set binDir") {
		t.Fatal(err)
	}
}

// skills.spec.ts

func entryBody(t *testing.T) string {
	data, err := packagedSkills.ReadFile("skills/wecom/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	end := strings.Index(text[4:], "\n---\n") + 4
	return text[end+len("\n---\n"):]
}

func TestEntrySkill(t *testing.T) {
	entries, _ := packagedSkills.ReadDir("skills")
	if len(entries) != 1 || entries[0].Name() != "wecom" {
		t.Fatal(entries)
	}
	rendered := skill.RenderSkillContent("wecom", "wecom", &skill.SkillResourceBase{Kind: "directory", Path: "/skills/wecom"}, entryBody(t))
	if len([]rune(rendered)) >= 8192 {
		t.Fatal(len([]rune(rendered)))
	}
	pinned := []string{
		"wecomcli-calendar", "wecomcli-contact", "wecomcli-disk", "wecomcli-doc", "wecomcli-doc-manage", "wecomcli-email", "wecomcli-media",
		"wecomcli-meeting", "wecomcli-message", "wecomcli-pptx", "wecomcli-shared", "wecomcli-sheet", "wecomcli-smartpage", "wecomcli-smartsheet",
		"wecomcli-todo",
	}
	var indexed []string
	for _, match := range regexp.MustCompile("(?m)^- `(wecomcli-[a-z-]+)`：").FindAllStringSubmatch(entryBody(t), -1) {
		indexed = append(indexed, match[1])
	}
	slices.Sort(indexed)
	if !reflect.DeepEqual(indexed, pinned) {
		t.Fatal(indexed)
	}
}
