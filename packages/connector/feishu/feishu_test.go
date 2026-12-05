// Port of DSH packages/connector/feishu/tests/{plugin,account,cli,download,
// presentation,skills}.spec.ts over internal/cliaccounttest
// (tests/harness.ts).

package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/cliaccounttest"
	"github.com/zeokeel/zeokeel/internal/nodeos"
	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	cliaccount "github.com/zeokeel/zeokeel/packages/connector/cli-account"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	app           = FeishuAppID("cli_a")
	statusArgs    = "auth status --verify --json"
	initArgs      = "config init --new"
	loginArgs     = "auth login --json"
	logoutArgs    = "auth logout --json"
	loginLinkLine = `{"event":"device_authorization","verification_uri_complete":"https://accounts.feishu.cn/oauth/device?code=1"}`
)

func status(user map[string]any) cliaccounttest.Reply {
	data, _ := json.Marshal(map[string]any{"appId": app, "identities": map[string]any{"user": user}})
	return cliaccounttest.Reply{Stdout: string(data)}
}

func login(missing []string, openID string) string {
	if missing == nil {
		missing = []string{}
	}
	data, _ := json.Marshal(map[string]any{"event": "authorization_complete", "user_open_id": openID, "missing": missing})
	return string(data)
}

var (
	notConfiguredReply = cliaccounttest.Reply{ExitCode: cliaccounttest.Code(3), Stderr: `{"ok":false,"error":{"type":"config","subtype":"not_configured","message":"not configured"}}`}
	connectedReply     = status(map[string]any{"status": "ready", "available": true, "verified": true, "userName": "张三", "openId": "ou_1"})
	signedOutReply     = status(map[string]any{"status": "missing", "available": false})
)

type fixture struct {
	host   *cliaccounttest.Host
	script *cliaccounttest.Script
	binDir string
	fiber  *cordis.Fiber
	handle *cliaccount.CliAccountHandle
}

func start(t *testing.T) *fixture {
	host := cliaccounttest.NewHost(t, nil)
	f := &fixture{host: host, script: cliaccounttest.NewScript(), binDir: cliaccounttest.BinDir(t, PROGRAM)}
	host.Subprocess.SetRespond(f.script.Respond)
	return f
}

func (f *fixture) load(t *testing.T, config Config, cli *LarkCli) error {
	t.Helper()
	fiber, err := f.host.Load(Inject, func(ctx cordis.Context) error {
		handle, err := Apply(ctx, config, cli)
		f.handle = handle
		return err
	})
	f.fiber = fiber
	return err
}

func loaded(t *testing.T) *fixture {
	f := start(t)
	if err := f.load(t, Config{BinDir: f.binDir}, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) start(kind string) uica.ConnectorOperationID {
	return f.host.Start(FEISHU_PACKAGE, kind)
}

func (f *fixture) settled(t *testing.T, id uica.ConnectorOperationID) cliaccount.CliAccountView {
	return cliaccounttest.Settled(t, f.handle, id)
}

func failureOfView(view cliaccount.CliAccountView) cliaccount.CliCommandFailure {
	failure, _ := view.Result.Failure.(cliaccount.CliCommandFailure)
	return failure
}

func TestConfig(t *testing.T) {
	if config, err := schemastery.Parse[Config](ConfigSchema, map[string]any{}); err != nil || config != (Config{}) {
		t.Fatal(config, err)
	}
	if _, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"binDir": ""}); err == nil {
		t.Fatal("empty binDir")
	}
}

func TestListsSkillAndRuntimeContextAndWithdraws(t *testing.T) {
	f := loaded(t)
	if names := f.host.SkillNames(); !reflect.DeepEqual(names, []string{"feishu/bundled/feishu"}) {
		t.Fatal(names)
	}
	entry, err := f.host.Skills.Get("feishu", skill.SkillViewOptions{})
	if err != nil || entry == nil || entry.ResourceBase == nil || entry.ResourceBase.Kind != "opaque" {
		t.Fatal(entry, err)
	}
	if commands := f.host.Subprocess.Commands(); len(commands) != 0 {
		t.Fatal(commands)
	}
	want := []llm.ContextSnapshotSection{{
		Name: "feishu:cli",
		Text: cliaccount.CliPathContextText(cliaccount.CliPathContext{Product: "Feishu", Program: PROGRAM, Executable: filepath.Join(f.binDir, ExecutableFileName(nodeos.Platform()))}, nodeos.Platform()),
	}}
	if got := f.host.RequiredContext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if entries := f.host.Entries(); len(entries) != 1 || entries[0].PackageName != FEISHU_PACKAGE {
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
		expected FeishuAccountState
	}{
		{"no app", notConfiguredReply, FeishuAccountState{State: "unconfigured"}},
		{"a verified user", connectedReply, FeishuAccountState{State: "connected", AppID: app, UserName: "张三"}},
		{"a verified user without a name", status(map[string]any{"status": "ready", "available": true, "verified": true}), FeishuAccountState{State: "connected", AppID: app}},
		{"a missing user", signedOutReply, FeishuAccountState{State: "signed-out", AppID: app}},
		{"an expired user", status(map[string]any{"status": "needs_refresh", "available": true, "verified": false}), FeishuAccountState{State: "signed-out", AppID: app}},
		{"a failed verification", status(map[string]any{"status": "verify_failed", "available": true, "verified": false}), FeishuAccountState{State: "unverified", AppID: app}},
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

func TestCheckFailures(t *testing.T) {
	for _, reply := range []cliaccounttest.Reply{
		{ExitCode: cliaccounttest.Code(1), Stderr: `{"ok":false,"error":{"subtype":"network"}}`},
		{ExitCode: cliaccounttest.Code(1), Stderr: "boom"},
		{Stdout: "invalid-json-secret"},
	} {
		f := loaded(t)
		f.script.Replies(statusArgs, reply)
		view := f.settled(t, f.start(OperationCheck))
		if view.Account != (FeishuAccountState{State: "unchecked"}) || view.Result.Outcome != "failed" || failureOfView(view).Command != CommandAuthStatus {
			t.Fatalf("%+v", view)
		}
		data, _ := json.Marshal([]any{view, f.host.Logs(cordis.LogError)})
		if strings.Contains(string(data), "invalid-json-secret") {
			t.Fatal(string(data))
		}
	}
}

func TestLinksAppOffersFirstTrustedLink(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, signedOutReply)
	started := make(chan *cliaccounttest.Process, 1)
	f.script.Handle(initArgs, func(p *cliaccounttest.Process) { started <- p })
	id := f.start(OperationLinkApp)
	p := <-started
	if op := f.handle.Snapshot().Operation; op == nil || op.Phase != PhaseConfiguring || !op.Cancellable {
		t.Fatal(op)
	}
	p.Write("stderr", "Open this link:\n  http://open.feishu.cn/page/cli?x=1\n  https://evil.example/page\n")
	p.Write("stderr", "  https://open.feishu.cn/page/cli?x=2\n  https://open.feishu.cn/page/cli?x=3\n")
	cliaccounttest.Eventually(t, "link", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == "https://open.feishu.cn/page/cli?x=2"
	})
	p.Reply(cliaccounttest.Reply{})
	view := f.settled(t, id)
	if view.Account != (FeishuAccountState{State: "signed-out", AppID: app}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	if commands := f.host.Subprocess.Commands(); !reflect.DeepEqual(commands, []string{initArgs, statusArgs}) {
		t.Fatal(commands)
	}
}

func TestSetupDiagnosticsWithoutNativeOutput(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, notConfiguredReply)
	f.settled(t, f.start(OperationCheck))
	sensitive := "secret-in-native-output"
	f.script.Replies(initArgs, cliaccounttest.Reply{ExitCode: cliaccounttest.Code(5), Stdout: sensitive, Stderr: "QR\nhttps://open.feishu.cn/?user_code=" + sensitive + "\n"})
	view := f.settled(t, f.start(OperationLinkApp))
	if view.Account != (FeishuAccountState{State: "unconfigured"}) || failureOfView(view).Command != CommandConfigInit || *failureOfView(view).ExitCode != 5 {
		t.Fatalf("%+v", view)
	}
	data, _ := json.Marshal([]any{view, f.host.Logs(cordis.LogError)})
	if strings.Contains(string(data), sensitive) {
		t.Fatal(string(data))
	}
}

func TestSignsInWithUngrantedPermissions(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, connectedReply)
	started := make(chan *cliaccounttest.Process, 1)
	f.script.Handle(loginArgs, func(p *cliaccounttest.Process) { started <- p })
	id := f.start(OperationSignIn)
	p := <-started
	p.Write("stdout", "progress\n{\"event\":\"other\"}\n{\"event\":\"device_authorization\",\"verification_uri_complete\":\"not a url\"}\n"+loginLinkLine+"\n")
	cliaccounttest.Eventually(t, "link", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.AuthorizationURL == "https://accounts.feishu.cn/oauth/device?code=1"
	})
	p.Reply(cliaccounttest.Reply{Stdout: login([]string{"im:message"}, "ou_1") + "\n", ExitCode: cliaccounttest.Code(3)})
	view := f.settled(t, id)
	if view.Account != (FeishuAccountState{State: "connected", AppID: app, UserName: "张三"}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
}

func TestOperationFailures(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		replies map[string]cliaccounttest.Reply
	}{
		{"a failed app setup", OperationLinkApp, map[string]cliaccounttest.Reply{initArgs: {ExitCode: cliaccounttest.Code(1)}}},
		{"an app setup that left no app", OperationLinkApp, map[string]cliaccounttest.Reply{statusArgs: notConfiguredReply, initArgs: {}}},
		{"a sign-in without completion", OperationSignIn, map[string]cliaccounttest.Reply{loginArgs: {Stdout: loginLinkLine + "\n"}}},
		{"a failed sign-in", OperationSignIn, map[string]cliaccounttest.Reply{loginArgs: {Stdout: login(nil, "ou_1") + "\n", ExitCode: cliaccounttest.Code(1)}}},
		{"a partial sign-in that reports no missing permission", OperationSignIn, map[string]cliaccounttest.Reply{loginArgs: {Stdout: login(nil, "ou_1") + "\n", ExitCode: cliaccounttest.Code(3)}}},
		{"a different signed-in user", OperationSignIn, map[string]cliaccounttest.Reply{statusArgs: connectedReply, loginArgs: {Stdout: login(nil, "ou_2") + "\n"}}},
		{"an unverified sign-in", OperationSignIn, map[string]cliaccounttest.Reply{statusArgs: signedOutReply, loginArgs: {Stdout: login(nil, "ou_1") + "\n"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := loaded(t)
			for args, reply := range c.replies {
				f.script.Replies(args, reply)
			}
			view := f.settled(t, f.start(c.kind))
			if view.Result.Kind != c.kind || view.Result.Outcome != "failed" {
				t.Fatalf("%+v", view)
			}
		})
	}
}

func TestSignsOut(t *testing.T) {
	f := loaded(t)
	f.script.Replies(statusArgs, signedOutReply)
	f.script.Replies(logoutArgs, cliaccounttest.Reply{Stdout: `{"ok":true}`}, cliaccounttest.Reply{ExitCode: cliaccounttest.Code(1)})
	view := f.settled(t, f.start(OperationSignOut))
	if view.Account != (FeishuAccountState{State: "signed-out", AppID: app}) || view.Result.Outcome != "succeeded" {
		t.Fatalf("%+v", view)
	}
	view = f.settled(t, f.start(OperationSignOut))
	if view.Result.Outcome != "failed" || failureOfView(view).Command != CommandAuthLogout {
		t.Fatalf("%+v", view)
	}
}

// download.spec.ts: a missing lark-cli is installed after loading.

func TestDownloadsMissingCliAfterLoading(t *testing.T) {
	f := start(t)
	dir := t.TempDir()
	cli := &LarkCli{Executable: filepath.Join(dir, ExecutableFileName(nodeos.Platform())), logger: f.host.Ctx.Logger()}
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	cli.installer = func(context.Context) error {
		<-release
		return os.WriteFile(cli.Executable, nil, 0o755)
	}
	f.script.Replies(statusArgs, connectedReply)
	if err := f.load(t, Config{}, cli); err != nil {
		t.Fatal(err)
	}
	if names := f.host.SkillNames(); len(names) != 0 {
		t.Fatal(names)
	}
	if got := f.host.RequiredContext(); len(got) != 0 {
		t.Fatal(got)
	}
	cliaccounttest.Eventually(t, "downloading", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.Kind == OperationCheck && op.Phase == PhaseDownloading && op.Cancellable
	})
	op := f.handle.Snapshot().Operation
	releaseOnce.Do(func() { close(release) })
	view := f.settled(t, op.ID)
	if view.Account != (FeishuAccountState{State: "connected", AppID: app, UserName: "张三"}) {
		t.Fatalf("%+v", view)
	}
	if names := f.host.SkillNames(); !reflect.DeepEqual(names, []string{"feishu/bundled/feishu"}) {
		t.Fatal(names)
	}
	if got := f.host.RequiredContext(); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestFailedDownloadWarnsAndRetries(t *testing.T) {
	f := start(t)
	dir := t.TempDir()
	cli := &LarkCli{Executable: filepath.Join(dir, ExecutableFileName(nodeos.Platform())), logger: f.host.Ctx.Logger()}
	var attempts atomic.Int32
	cli.installer = func(context.Context) error {
		if attempts.Add(1) == 1 {
			return errors.New("offline")
		}
		return os.WriteFile(cli.Executable, nil, 0o755)
	}
	f.script.Replies(statusArgs, signedOutReply)
	if err := f.load(t, Config{}, cli); err != nil {
		t.Fatal(err)
	}
	// The first install attempt fails immediately, so the load-time check may
	// already have settled before this snapshot; the retained result carries
	// the same identity.
	var opID uica.ConnectorOperationID
	cliaccounttest.WaitFor(t, func() error {
		view := f.handle.Snapshot()
		if op := view.Operation; op != nil {
			opID = op.ID
			return nil
		}
		if result := view.Result; result != nil && result.Kind == OperationCheck {
			opID = result.ID
			return nil
		}
		return errors.New("no download at load")
	})
	view := f.settled(t, opID)
	if view.Account != (FeishuAccountState{State: "not-installed"}) || view.Result.Outcome != "failed" {
		t.Fatalf("%+v", view)
	}
	if warnings := f.host.Messages(cordis.LogWarn); !slices.Contains(warnings, "feishu: could not download lark-cli") {
		t.Fatal(warnings)
	}
	view = f.settled(t, f.start(OperationCheck))
	if view.Account != (FeishuAccountState{State: "signed-out", AppID: app}) {
		t.Fatalf("%+v", view)
	}
	if names := f.host.SkillNames(); len(names) != 1 {
		t.Fatal(names)
	}
}

func TestCancelsDownload(t *testing.T) {
	f := start(t)
	cli := &LarkCli{Executable: filepath.Join(t.TempDir(), "lark-cli"), logger: f.host.Ctx.Logger()}
	cli.installer = func(signal context.Context) error { <-signal.Done(); return context.Cause(signal) }
	if err := f.load(t, Config{}, cli); err != nil {
		t.Fatal(err)
	}
	cliaccounttest.Eventually(t, "downloading", func() bool {
		op := f.handle.Snapshot().Operation
		return op != nil && op.Phase == PhaseDownloading
	})
	op := f.handle.Snapshot().Operation
	if err := f.host.Accounts.Cancel(FEISHU_PACKAGE, op.ID); err != nil {
		t.Fatal(err)
	}
	view := f.handle.Snapshot()
	if view.Account != (FeishuAccountState{State: "not-installed"}) || view.Result.Outcome != "cancelled" {
		t.Fatalf("%+v", view)
	}
	if warnings := f.host.Messages(cordis.LogWarn); slices.Contains(warnings, "feishu: could not download lark-cli") {
		t.Fatal(warnings)
	}
}

// cli.spec.ts

func TestLarkCli(t *testing.T) {
	if ExecutableFileName("win32") != "lark-cli.exe" || ExecutableFileName("linux") != "lark-cli" {
		t.Fatal("names")
	}
	empty := t.TempDir()
	file := ExecutableFileName(nodeos.Platform())
	if _, err := NewLarkCli(empty, nil); err == nil || err.Error() != "feishu: "+filepath.Join(empty, file)+" is not executable; set binDir to a directory containing an executable "+file {
		t.Fatal(err)
	}
	bin := cliaccounttest.BinDir(t, PROGRAM)
	cli, err := NewLarkCli(bin, cordis.Root().Logger())
	if err != nil || !cli.Installed() {
		t.Fatal(err)
	}
	// A configured directory that lost its executable is never downloaded into.
	if err := os.Remove(cli.Executable); err != nil {
		t.Fatal(err)
	}
	if err := cli.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "is not executable") {
		t.Fatal(err)
	}
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	other := cliaccounttest.BinDir(t, PROGRAM)
	lookPath = func(string) (string, error) { return filepath.Join(other, file), nil }
	if cli, err := NewLarkCli("", nil); err != nil || cli.Executable != filepath.Join(other, file) || !cli.Installed() {
		t.Fatal(cli, err)
	}
}

func TestParseJSON(t *testing.T) {
	if value, err := ParseJSON([]string{"auth", "status"}, `{"ok":true}`); err != nil || !reflect.DeepEqual(value, map[string]any{"ok": true}) {
		t.Fatal(value, err)
	}
	if _, err := ParseJSON([]string{"auth", "status"}, "nope"); err == nil || !strings.HasPrefix(err.Error(), "lark-cli auth status returned invalid JSON") {
		t.Fatal(err)
	}
}

// skills.spec.ts

func entryFile(t *testing.T) string {
	data, err := packagedSkills.ReadFile("skills/feishu/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestEntrySkill(t *testing.T) {
	entries, _ := packagedSkills.ReadDir("skills")
	if len(entries) != 1 || entries[0].Name() != "feishu" {
		t.Fatal(entries)
	}
	data, _ := packagedSkills.ReadFile("skills/feishu/SKILL.md")
	text := string(data)
	body := text[strings.Index(text[4:], "\n---\n")+4+len("\n---\n"):]
	if n := len([]rune(skill.RenderSkillContent("feishu", "feishu", &skill.SkillResourceBase{Kind: "opaque", Description: resources}, body))); n >= 8192 {
		t.Fatal(n)
	}
	var indexed []string
	for _, match := range regexp.MustCompile("(?m)^- `([a-z-]+)`:").FindAllStringSubmatch(body, -1) {
		indexed = append(indexed, match[1])
	}
	slices.Sort(indexed)
	guides := []string{
		"lark-approval", "lark-apps", "lark-attendance", "lark-base", "lark-calendar", "lark-contact", "lark-doc", "lark-drive",
		"lark-event", "lark-im", "lark-mail", "lark-markdown", "lark-meeting", "lark-minutes", "lark-note", "lark-okr",
		"lark-openapi-explorer", "lark-shared", "lark-sheets", "lark-skill-maker", "lark-slides", "lark-task", "lark-vc",
		"lark-vc-agent", "lark-whiteboard", "lark-wiki", "lark-workflow-meeting-summary", "lark-workflow-standup-report",
	}
	if !reflect.DeepEqual(indexed, guides) {
		t.Fatal(indexed)
	}
	file := entryFile(t)
	provider, err := NewFeishuSkillProvider(file, func() bool { return true }, func() {})
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := provider.List(skill.SkillLookupOptions{})
	if len(listed.Candidates) != 1 || listed.Candidates[0].Locator != file || listed.Candidates[0].Source != "bundled" {
		t.Fatal(listed)
	}
	definition, _ := provider.Get(listed.Candidates[0], skill.SkillLookupOptions{})
	if definition.Content != strings.TrimSpace(body) {
		t.Fatal(definition.Content)
	}
}

func TestProviderRelistsOnce(t *testing.T) {
	var installed atomic.Bool
	var invalidated atomic.Int32
	provider, err := NewFeishuSkillProvider(entryFile(t), installed.Load, func() { invalidated.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	provider.Relist()
	if listed, _ := provider.List(skill.SkillLookupOptions{}); len(listed.Candidates) != 0 {
		t.Fatal(listed)
	}
	provider.Relist()
	if invalidated.Load() != 0 {
		t.Fatal("invalidated early")
	}
	installed.Store(true)
	provider.Relist()
	provider.Relist()
	if invalidated.Load() != 1 {
		t.Fatal(invalidated.Load())
	}
}

func TestProviderRefusesBadEntry(t *testing.T) {
	file := filepath.Join(t.TempDir(), "SKILL.md")
	_ = os.WriteFile(file, []byte("# No frontmatter\n"), 0o644)
	if _, err := NewFeishuSkillProvider(file, nil, nil); err == nil || !strings.Contains(err.Error(), "has no YAML frontmatter") {
		t.Fatal(err)
	}
	_ = os.WriteFile(file, []byte("---\nname: Not A Skill\n---\n\nbody\n"), 0o644)
	if _, err := NewFeishuSkillProvider(file, nil, nil); err == nil || !strings.Contains(err.Error(), "needs a skill name and a description") {
		t.Fatal(err)
	}
}

// presentation.spec.ts

var say = cliaccount.AccountText(dictionaries)

func zhOf(text any) string { return text.(map[string]any)["zh"].(string) }

func TestPresentation(t *testing.T) {
	op := uica.ConnectorOperationID("op")
	shown := PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "unconfigured"}}, say)
	if shown.Connect == nil || *shown.Connect != linkAppCommand || zhOf(shown.Detail) != dictionaries["zh"]["detail.no-app"] {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "unconfigured"}, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationLinkApp, Phase: PhaseConfiguring, Cancellable: true, AuthorizationURL: "https://open.feishu.cn/x"}}, say)
	if zhOf(shown.Detail) != dictionaries["zh"]["detail.configuring"] || len(shown.Buttons) != 2 {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "signed-out", AppID: app}, Operation: &uica.ConnectorOperation{ID: op, Kind: OperationSignIn, Phase: PhaseVerifying}}, say)
	if zhOf(shown.Status) != dictionaries["zh"]["step.connecting"] || shown.Detail != nil {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "signed-out", AppID: app}}, say)
	if *shown.Connect != signInCommand || len(shown.Notes) != 1 || !strings.Contains(zhOf(shown.Notes[0].Text), "cli_a") || shown.Notes[0].Button.Confirm == nil {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "connected", AppID: app, UserName: "张三"}}, say)
	if !strings.Contains(zhOf(shown.Detail), "张三") || shown.Buttons[0].Command != signOutCommand {
		t.Fatalf("%+v", shown)
	}
	if shown := PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "connected", AppID: app}}, say); zhOf(shown.Detail) != dictionaries["zh"]["detail.connected"] {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "unconfigured"}, Result: &uica.ConnectorOperationResult{ID: op, Kind: OperationLinkApp, Outcome: "failed"}}, say)
	if zhOf(shown.Failure.Text) != dictionaries["zh"]["failed.linkApp"] {
		t.Fatalf("%+v", shown)
	}
	for _, kind := range []string{OperationSignIn, OperationSignOut, OperationCheck} {
		shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "signed-out", AppID: app}, Result: &uica.ConnectorOperationResult{ID: op, Kind: kind, Outcome: "failed"}}, say)
		if zhOf(shown.Failure.Text) != dictionaries["zh"]["failed"] {
			t.Fatal(kind)
		}
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "unverified", AppID: app}}, say)
	if shown.Phase != "unavailable" || len(shown.Notes) != 1 {
		t.Fatalf("%+v", shown)
	}
	shown = PresentAccount(cliaccount.CliAccountView{Account: FeishuAccountState{State: "not-installed"}}, say)
	if zhOf(shown.Detail) != dictionaries["zh"]["detail.missing"] {
		t.Fatalf("%+v", shown)
	}
	if operations := Operations(say); len(operations) != 4 || operations[0].Notice != nil {
		t.Fatal(operations)
	}
	for language, dictionary := range dictionaries {
		if len(dictionary) != len(textKeys) {
			t.Fatal(language)
		}
	}
}

// HANDOFF.md §7 D7: a missing lark-cli is never downloaded. The install step
// reports DSH's own remedy text and the account stays not-installed.
func TestMissingCliReportsTheDSHRemedyWithoutDownloading(t *testing.T) {
	f := start(t)
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	cli, err := NewLarkCli("", f.host.Ctx.Logger())
	if err != nil {
		t.Fatal(err)
	}
	cli.Executable = filepath.Join(t.TempDir(), ExecutableFileName(nodeos.Platform()))
	if cli.Installed() {
		t.Fatal("the file exists")
	}
	if err := f.load(t, Config{}, cli); err != nil {
		t.Fatal(err)
	}
	// The load-time check fails almost immediately (the executable is
	// missing), so it may already have settled before this snapshot: accept
	// the running operation or its retained result, both of which carry the
	// operation identity the settled view is asserted on.
	var id uica.ConnectorOperationID
	cliaccounttest.WaitFor(t, func() error {
		view := f.handle.Snapshot()
		if op := view.Operation; op != nil && op.Kind == OperationCheck {
			id = op.ID
			return nil
		}
		if result := view.Result; result != nil && result.Kind == OperationCheck {
			id = result.ID
			return nil
		}
		return fmt.Errorf("no check with the install step at load: %+v", view)
	})
	view := f.settled(t, id)
	if view.Account != (FeishuAccountState{State: "not-installed"}) || view.Result.Outcome != "failed" {
		t.Fatalf("%+v", view)
	}
	want := "feishu: " + cli.Executable + " is not executable; set binDir to a directory containing an executable " + ExecutableFileName(nodeos.Platform())
	if err := cli.Install(context.Background()); err == nil || err.Error() != want {
		t.Fatalf("install error %v, want %q", err, want)
	}
	if warnings := f.host.Messages(cordis.LogWarn); !slices.Contains(warnings, "feishu: could not download lark-cli") {
		t.Fatal(warnings)
	}
	if names := f.host.SkillNames(); len(names) != 0 {
		t.Fatal(names)
	}
}
