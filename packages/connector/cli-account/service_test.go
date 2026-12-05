// Port of DSH packages/connector/cli-account/tests/service.spec.ts:
// `cliAccounts` registers a plugin's CLI and account in one call and
// withdraws both when that plugin unloads.

package cliaccount

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

const fixturePackage = "@acme/fixture"

var dictionaries = CliAccountDictionaries{
	"en": {"title": "Fixture account", "hint": "Shared with the terminal.", "connect": "Connect", "connected": "Connected", "disconnected": "Not connected", "failed": "Sign in from a terminal."},
	"zh": {"title": "演示账号", "hint": "与终端共用。", "connect": "连接", "connected": "已连接", "disconnected": "未连接", "failed": "请在终端登录。"},
}

var serviceCli = CliPathContext{Product: "Fixture", Program: program, Executable: executable}

func both(key string) LocalizedText {
	return map[string]any{"en": dictionaries["en"][key], "zh": dictionaries["zh"][key]}
}

func connectedDisplay() uica.ConnectorAccountDisplay {
	return uica.ConnectorAccountDisplay{Phase: "connected", Status: both("connected"), Buttons: []uica.ConnectorAccountButton{}, Notes: []uica.ConnectorAccountNote{}}
}

func disconnectedDisplay() uica.ConnectorAccountDisplay {
	return uica.ConnectorAccountDisplay{
		Phase: "disconnected", Status: both("disconnected"), Notes: []uica.ConnectorAccountNote{},
		Buttons: []uica.ConnectorAccountButton{{Label: both("connect"), Command: uica.ConnectorAccountCommand{Kind: "start", Operation: "connect"}, Variant: "primary"}},
	}
}

// fixtureRegistration checks by running `status`, whose stdout names the account state.
func fixtureRegistration() CliAccountRegistration {
	return CliAccountRegistration{
		Name: "fixture", PackageName: fixturePackage, Cli: serviceCli,
		Account: "unchecked", Check: "check", Cancellable: []string{"authorizing"}, AuthorizationHosts: []string{"example.com"},
		Perform: func(_ string, control CliOperationControl, signal context.Context) error {
			result, err := control.Run("status", []string{"status"}, signal, nil)
			if err != nil {
				return err
			}
			if *result.ExitCode != 0 {
				return errors.New("status failed")
			}
			if strings.TrimSpace(result.Stdout) == "in" {
				control.Publish("signed-in")
			} else {
				control.Publish("signed-out")
			}
			return nil
		},
		Dictionaries: dictionaries,
		Operations: func(text CliAccountText) []uica.ConnectorAccountOperation {
			return []uica.ConnectorAccountOperation{{Kind: "check"}, {Kind: "connect", Notice: text("connected", nil)}}
		},
		Copy: func(text CliAccountText) uica.ConnectorAccountCopy {
			return uica.ConnectorAccountCopy{Title: text("title", nil), Hint: text("hint", nil), Activation: uica.ConnectorAccountActivation{Title: text("title", nil), Body: text("hint", nil), Connect: text("connect", nil)}}
		},
		Present: func(view CliAccountView, text CliAccountText) uica.ConnectorAccountDisplay {
			if view.Account == "signed-in" {
				return connectedDisplay()
			}
			display := disconnectedDisplay()
			if view.Result != nil && view.Result.Outcome == "failed" {
				display.Failure = &uica.ConnectorAccountFailure{Text: text("failed", nil)}
			}
			return display
		},
	}
}

type host struct {
	t          *testing.T
	ctx        cordis.Context
	subprocess *scriptedSubprocess
	prompt     *systemprompt.SystemPrompt
	service    *CliAccounts
}

func newHost(t *testing.T, page bool, commandTimeoutMs float64) *host {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	s := newSubprocess()
	if _, err := root.Provide(subprocess.Key, subprocess.Runtime(s)); err != nil {
		t.Fatal(err)
	}
	plugins := []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{{session.Plugin{}, nil}, {sp.Plugin{}, nil}, {&systemprompt.Plugin{}, map[string]any{"includeRuntimeContext": false}}}
	if page {
		plugins = append(plugins, struct {
			plugin cordis.Plugin
			config cordis.Value
		}{uica.Plugin{}, nil})
	}
	plugins = append(plugins, struct {
		plugin cordis.Plugin
		config cordis.Value
	}{Plugin{}, map[string]any{"commandTimeoutMs": commandTimeoutMs}})
	for _, p := range plugins {
		fiber, err := root.Plugin(p.plugin, p.config)
		if err != nil {
			t.Fatal(err)
		}
		if fiber.ErrorDetail() != nil {
			t.Fatal(fiber.ErrorDetail())
		}
	}
	prompt, _ := cordis.Require(root, systemprompt.Key)
	service, err := cordis.Require(root, Key)
	if err != nil {
		t.Fatal(err)
	}
	return &host{t: t, ctx: root, subprocess: s, prompt: prompt, service: service}
}

// app loads an app plugin whose entry registers one account.
func (h *host) app(registration CliAccountRegistration) (*cordis.Fiber, *CliAccountHandle) {
	h.t.Helper()
	var handle *CliAccountHandle
	fiber, err := h.ctx.Inject([]string{ServiceName}, func(inner cordis.Context) error {
		var err error
		handle, err = h.service.Register(inner, registration)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return fiber, handle
}

// follow follows the accounts as a Plugins page does, which checks each of them.
func (h *host) follow() func() []uica.ConnectorAccountEntry {
	accounts, err := cordis.Require(h.ctx, uica.Key)
	if err != nil {
		h.t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	h.t.Cleanup(cancel)
	var mu sync.Mutex
	var latest []uica.ConnectorAccountEntry
	go func() {
		_ = accounts.Watch(signal, func(view uica.ConnectorAccountsView) error {
			mu.Lock()
			latest = view.Accounts
			mu.Unlock()
			return nil
		})
	}()
	return func() []uica.ConnectorAccountEntry {
		mu.Lock()
		defer mu.Unlock()
		return latest
	}
}

func (h *host) requiredContext() []llm.ContextSnapshotSection {
	return rendered(h.t, h.prompt)
}

func cliContext() []llm.ContextSnapshotSection {
	return []llm.ContextSnapshotSection{{Name: "fixture:cli", Text: CliPathContextText(serviceCli, hostPlatform())}}
}

func expectEventually(t *testing.T, describe string, check func() bool) {
	t.Helper()
	waitFor(t, func() error {
		if !check() {
			return errors.New(describe)
		}
		return nil
	})
}

func TestConfigDefaultsAndBounds(t *testing.T) {
	options, err := ParseOptions(map[string]any{})
	if err != nil || options.CommandTimeoutMs != 30_000 {
		t.Fatal(options, err)
	}
	if options, err := ParseOptions(map[string]any{"commandTimeoutMs": 1}); err != nil || options.CommandTimeoutMs != 1 {
		t.Fatal(options, err)
	}
	for _, bad := range []float64{0, 1 << 31} {
		if _, err := ParseOptions(map[string]any{"commandTimeoutMs": bad}); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
}

func TestRegisterNamesCliInRequiredContext(t *testing.T) {
	h := newHost(t, true, 5000)
	h.app(fixtureRegistration())
	if got := h.requiredContext(); !reflect.DeepEqual(got, cliContext()) {
		t.Fatalf("%+v", got)
	}
}

func TestRegisterShowsAccountOnPluginsPage(t *testing.T) {
	h := newHost(t, true, 5000)
	statuses := make(chan *scriptedProcess, 1)
	h.subprocess.respond = func(p *scriptedProcess) { statuses <- p }
	_, handle := h.app(fixtureRegistration())
	page := h.follow()
	status := <-statuses
	checking := handle.Snapshot().Operation.ID
	copy := uica.ConnectorAccountCopy{Title: both("title"), Hint: both("hint"), Activation: uica.ConnectorAccountActivation{Title: both("title"), Body: both("hint"), Connect: both("connect")}}
	want := []uica.ConnectorAccountEntry{{Key: fixturePackage, PackageName: fixturePackage, Copy: copy, Display: disconnectedDisplay(), Operation: &uica.EntryOperation{ID: checking}}}
	expectEventually(t, "checking entry", func() bool { return reflect.DeepEqual(page(), want) })
	status.reply(cliReply{stdout: "in\n"})
	expectEventually(t, "connected", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, connectedDisplay()) })

	h.subprocess.setRespond(func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) })
	accounts, _ := cordis.Require(h.ctx, uica.Key)
	id, err := accounts.Start(fixturePackage, "connect")
	if err != nil {
		t.Fatal(err)
	}
	expectEventually(t, "notice", func() bool {
		p := page()
		return len(p) == 1 && reflect.DeepEqual(p[0].Result, &uica.EntryResult{ID: id, Notice: both("connected")})
	})
	var argv [][]string
	for _, p := range h.subprocess.all() {
		argv = append(argv, p.spec.Argv)
	}
	if !reflect.DeepEqual(argv, [][]string{{executable, "status"}, {executable, "status"}}) {
		t.Fatal(argv)
	}
}

func TestRegisterAddsFailedCommandToFailure(t *testing.T) {
	h := newHost(t, true, 5000)
	h.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{exitCode: code(3), stderr: "token=secret-token"}) }
	h.app(fixtureRegistration())
	page := h.follow()
	want := disconnectedDisplay()
	want.Failure = &uica.ConnectorAccountFailure{Text: both("failed"), Details: []string{"status", "exit 3"}}
	expectEventually(t, "failure", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, want) })
}

func TestRegisterLeavesFailureWithoutCommand(t *testing.T) {
	h := newHost(t, true, 5000)
	registration := fixtureRegistration()
	registration.Perform = func(string, CliOperationControl, context.Context) error { return errors.New("bad state") }
	h.app(registration)
	page := h.follow()
	want := disconnectedDisplay()
	want.Failure = &uica.ConnectorAccountFailure{Text: both("failed")}
	expectEventually(t, "failure", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, want) })
}

func TestRegisterAppliesServiceCommandDeadline(t *testing.T) {
	h := newHost(t, true, 20)
	h.subprocess.respond = func(*scriptedProcess) {}
	_, handle := h.app(fixtureRegistration())
	handle.Refresh()
	expectEventually(t, "timed out", func() bool {
		result := handle.Snapshot().Result
		return result != nil && result.Outcome == "failed" && reflect.DeepEqual(result.Failure, CliCommandFailure{Command: "status"})
	})
	if !h.subprocess.all()[0].isTerminated() {
		t.Fatal("not terminated")
	}
}

func TestHandleReadsReplacesRechecks(t *testing.T) {
	h := newHost(t, true, 5000)
	h.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{stdout: "out\n"}) }
	_, handle := h.app(fixtureRegistration())
	if !reflect.DeepEqual(handle.Snapshot(), CliAccountView{Account: "unchecked"}) {
		t.Fatalf("%+v", handle.Snapshot())
	}
	page := h.follow()
	expectEventually(t, "signed out", func() bool { return handle.Snapshot().Account == "signed-out" })
	handle.Publish("signed-in")
	if handle.Snapshot().Account != "signed-in" {
		t.Fatal("not published")
	}
	expectEventually(t, "connected", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, connectedDisplay()) })
	handle.Refresh()
	if op := handle.Snapshot().Operation; op == nil || op.Kind != "check" || op.Phase != "checking" {
		// The check may already have finished on its goroutine.
		if handle.Snapshot().Result == nil {
			t.Fatalf("%+v", handle.Snapshot())
		}
	}
	expectEventually(t, "disconnected", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, disconnectedDisplay()) })
}

func TestRegisterWithoutPageRegistryThenShows(t *testing.T) {
	h := newHost(t, false, 5000)
	_, handle := h.app(fixtureRegistration())
	if got := h.requiredContext(); !reflect.DeepEqual(got, cliContext()) {
		t.Fatalf("%+v", got)
	}
	if !reflect.DeepEqual(handle.Snapshot(), CliAccountView{Account: "unchecked"}) {
		t.Fatalf("%+v", handle.Snapshot())
	}
	if _, err := h.ctx.Plugin(uica.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	page := h.follow()
	expectEventually(t, "listed", func() bool { p := page(); return len(p) == 1 && p[0].Key == fixturePackage })
}

func TestRegisterRefusesSecondRegistrationUnderOneName(t *testing.T) {
	h := newHost(t, true, 5000)
	h.app(fixtureRegistration())
	page := h.follow()
	expectEventually(t, "listed", func() bool { return len(page()) == 1 })
	second := fixtureRegistration()
	second.PackageName = "@acme/other"
	if _, err := h.service.Register(h.ctx, second); err == nil || !strings.Contains(err.Error(), `prompt context "fixture:cli" is already registered`) {
		t.Fatal(err)
	}
	if got := h.requiredContext(); !reflect.DeepEqual(got, cliContext()) {
		t.Fatalf("%+v", got)
	}
	if p := page(); len(p) != 1 || p[0].Key != fixturePackage {
		t.Fatalf("%+v", p)
	}
}

func TestWithdrawsOnUnloadInOrder(t *testing.T) {
	h := newHost(t, true, 5000)
	h.subprocess.respond = func(p *scriptedProcess) { p.setHold(true, false) }
	fiber, handle := h.app(fixtureRegistration())
	page := h.follow()
	expectEventually(t, "spawned", func() bool { return len(h.subprocess.all()) == 1 })

	var unloaded atomic.Bool
	unloading := make(chan error, 1)
	go func() { err := fiber.Dispose(); unloaded.Store(true); unloading <- err }()
	expectEventually(t, "terminated", func() bool { return h.subprocess.all()[0].isTerminated() })
	expectEventually(t, "off the page", func() bool { return len(page()) == 0 })
	if unloaded.Load() {
		t.Fatal("unloaded before the process exited")
	}
	if got := h.requiredContext(); !reflect.DeepEqual(got, cliContext()) {
		t.Fatalf("context withdrawn too early: %+v", got)
	}
	h.subprocess.all()[0].release()
	if err := <-unloading; err != nil {
		t.Fatal(err)
	}
	if got := h.requiredContext(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if outcome := handle.Snapshot().Result.Outcome; outcome != "cancelled" {
		t.Fatal(outcome)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}

	// The Service outlives the plugin, so a reloaded plugin registers the same name again.
	h.subprocess.setRespond(func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) })
	h.app(fixtureRegistration())
	if got := h.requiredContext(); !reflect.DeepEqual(got, cliContext()) {
		t.Fatalf("%+v", got)
	}
	expectEventually(t, "connected", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, connectedDisplay()) })
}

func TestWithdrawsOnlyUnloadingPlugin(t *testing.T) {
	h := newHost(t, true, 5000)
	fiber, _ := h.app(fixtureRegistration())
	other := fixtureRegistration()
	other.Name, other.PackageName = "other", "@acme/other"
	h.app(other)
	page := h.follow()
	expectEventually(t, "two accounts", func() bool { return len(page()) == 2 })
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := h.requiredContext(); len(got) != 1 || got[0].Name != "other:cli" {
		t.Fatalf("%+v", got)
	}
	expectEventually(t, "other only", func() bool { p := page(); return len(p) == 1 && p[0].Key == "@acme/other" })
}

func TestWithdrawsThroughHandleOnce(t *testing.T) {
	h := newHost(t, true, 5000)
	fiber, handle := h.app(fixtureRegistration())
	page := h.follow()
	expectEventually(t, "listed", func() bool { return len(page()) == 1 })
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := h.requiredContext(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	expectEventually(t, "off the page", func() bool { return len(page()) == 0 })
	handle.Refresh()
	if handle.Snapshot().Operation != nil {
		t.Fatal("refresh after withdrawal")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// preparing is a registration with a prepare step that a test ends.
type preparingStep struct {
	registration CliAccountRegistration
	runs         atomic.Int32
	finish, fail func()
	signals      chan context.Context
}

func preparing() *preparingStep {
	step := &preparingStep{signals: make(chan context.Context, 4)}
	outcome := make(chan error, 1)
	var ready atomic.Bool
	step.finish = func() { outcome <- nil }
	step.fail = func() { outcome <- errors.New("download failed") }
	registration := fixtureRegistration()
	registration.Cancellable = []string{"downloading", "authorizing"}
	registration.Prepare = &CliAccountPreparation{
		Phase: "downloading", Unprepared: "not-installed", Ready: ready.Load,
		Run: func(signal context.Context) error {
			step.runs.Add(1)
			step.signals <- signal
			select {
			case err := <-outcome:
				if err != nil {
					return err
				}
				ready.Store(true)
				return nil
			case <-signal.Done():
				return context.Cause(signal)
			}
		},
	}
	step.registration = registration
	return step
}

func TestPrepareRunsStepBeforeCheck(t *testing.T) {
	h := newHost(t, true, 5000)
	statuses := make(chan *scriptedProcess, 1)
	h.subprocess.respond = func(p *scriptedProcess) { statuses <- p }
	step := preparing()
	_, handle := h.app(step.registration)
	handle.Refresh()
	expectEventually(t, "downloading", func() bool {
		op := handle.Snapshot().Operation
		return op != nil && op.Kind == "check" && op.Phase == "downloading" && op.Cancellable
	})
	if len(h.subprocess.all()) != 0 {
		t.Fatal("spawned while preparing")
	}
	step.finish()
	status := <-statuses
	if op := handle.Snapshot().Operation; op == nil || op.Phase != "checking" || op.Cancellable {
		t.Fatalf("%+v", op)
	}
	status.reply(cliReply{stdout: "in\n"})
	expectEventually(t, "signed in", func() bool { return handle.Snapshot().Account == "signed-in" })
	h.subprocess.setRespond(func(p *scriptedProcess) { p.reply(cliReply{stdout: "out\n"}) })
	handle.Refresh()
	expectEventually(t, "signed out", func() bool { return handle.Snapshot().Account == "signed-out" })
	if step.runs.Load() != 1 {
		t.Fatal(step.runs.Load())
	}
}

func TestPrepareKeepsPathOutOfContextWhileMissing(t *testing.T) {
	h := newHost(t, true, 5000)
	h.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) }
	step := preparing()
	_, handle := h.app(step.registration)
	if got := h.requiredContext(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	handle.Refresh()
	step.finish()
	expectEventually(t, "signed in", func() bool { return handle.Snapshot().Account == "signed-in" })
	if got := h.requiredContext(); !reflect.DeepEqual(got, cliContext()) {
		t.Fatalf("%+v", got)
	}
}

func TestPrepareFailureReportsUnprepared(t *testing.T) {
	h := newHost(t, true, 5000)
	step := preparing()
	_, handle := h.app(step.registration)
	page := h.follow()
	<-step.signals
	id := handle.Snapshot().Operation.ID
	step.fail()
	want := CliAccountView{Account: "not-installed", Result: &uica.ConnectorOperationResult{ID: id, Kind: "check", Outcome: "failed"}}
	expectEventually(t, "failed", func() bool { return reflect.DeepEqual(handle.Snapshot(), want) })
	display := disconnectedDisplay()
	display.Failure = &uica.ConnectorAccountFailure{Text: both("failed")}
	expectEventually(t, "page failure", func() bool { p := page(); return len(p) == 1 && reflect.DeepEqual(p[0].Display, display) })
	if len(h.subprocess.all()) != 0 {
		t.Fatal("spawned")
	}
}

func TestPrepareCancelledByPage(t *testing.T) {
	h := newHost(t, true, 5000)
	step := preparing()
	_, handle := h.app(step.registration)
	accounts, _ := cordis.Require(h.ctx, uica.Key)
	id, err := accounts.Start(fixturePackage, "check")
	if err != nil {
		t.Fatal(err)
	}
	signal := <-step.signals
	expectEventually(t, "downloading", func() bool { op := handle.Snapshot().Operation; return op != nil && op.Phase == "downloading" })
	if err := accounts.Cancel(fixturePackage, id); err != nil {
		t.Fatal(err)
	}
	if signal.Err() == nil {
		t.Fatal("step not cancelled")
	}
	want := CliAccountView{Account: "not-installed", Result: &uica.ConnectorOperationResult{ID: id, Kind: "check", Outcome: "cancelled"}}
	if !reflect.DeepEqual(handle.Snapshot(), want) {
		t.Fatalf("%+v", handle.Snapshot())
	}
	if len(h.subprocess.all()) != 0 {
		t.Fatal("spawned")
	}
}

func TestPrepareLaterCheckReportsFirstAccount(t *testing.T) {
	for _, runs := range []int32{2, 1} {
		t.Run(fmt.Sprint(runs), func(t *testing.T) {
			h := newHost(t, true, 5000)
			h.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{exitCode: code(3)}) }
			var ready atomic.Bool
			var calls atomic.Int32
			registration := fixtureRegistration()
			registration.Prepare = &CliAccountPreparation{
				Phase: "downloading", Unprepared: "not-installed", Ready: ready.Load,
				Run: func(context.Context) error {
					if calls.Add(1) == 1 {
						return errors.New("download failed")
					}
					ready.Store(true)
					return nil
				},
			}
			_, handle := h.app(registration)
			accounts, _ := cordis.Require(h.ctx, uica.Key)
			first, err := accounts.Start(fixturePackage, "check")
			if err != nil {
				t.Fatal(err)
			}
			want := CliAccountView{Account: "not-installed", Result: &uica.ConnectorOperationResult{ID: first, Kind: "check", Outcome: "failed"}}
			expectEventually(t, "first failed", func() bool { return reflect.DeepEqual(handle.Snapshot(), want) })
			if runs == 1 {
				ready.Store(true)
			}
			id, err := accounts.Start(fixturePackage, "check")
			if err != nil {
				t.Fatal(err)
			}
			expectEventually(t, "second failed", func() bool {
				result := handle.Snapshot().Result
				return result != nil && result.ID == id && result.Outcome == "failed" && reflect.DeepEqual(result.Failure, CliCommandFailure{Command: "status", ExitCode: code(3)})
			})
			if handle.Snapshot().Account != "unchecked" {
				t.Fatal(handle.Snapshot().Account)
			}
			if calls.Load() != runs {
				t.Fatal(calls.Load())
			}
		})
	}
}

func TestPrepareOtherOperationsSkipStep(t *testing.T) {
	h := newHost(t, true, 5000)
	h.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) }
	step := preparing()
	_, handle := h.app(step.registration)
	accounts, _ := cordis.Require(h.ctx, uica.Key)
	id, err := accounts.Start(fixturePackage, "connect")
	if err != nil {
		t.Fatal(err)
	}
	want := CliAccountView{Account: "signed-in", Result: &uica.ConnectorOperationResult{ID: id, Kind: "connect", Outcome: "succeeded"}}
	expectEventually(t, "connected", func() bool { return reflect.DeepEqual(handle.Snapshot(), want) })
	if step.runs.Load() != 0 {
		t.Fatal("step ran")
	}
}
