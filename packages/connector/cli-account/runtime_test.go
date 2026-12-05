// Port of DSH packages/connector/cli-account/tests/runtime.spec.ts.

package cliaccount

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
)

type logSink struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (s *logSink) Export(record cordis.LogRecord) {
	s.mu.Lock()
	s.records = append(s.records, record)
	s.mu.Unlock()
}

func (s *logSink) errors() []cordis.LogRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []cordis.LogRecord
	for _, record := range s.records {
		if record.Level == cordis.LogError {
			out = append(out, record)
		}
	}
	return out
}

type runtimeFixture struct {
	t          *testing.T
	subprocess *scriptedSubprocess
	account    *CliAccountRuntime
	logs       *logSink
	mu         sync.Mutex
	script     func(kind string, control CliOperationControl, signal context.Context) error
}

func (f *runtimeFixture) setScript(script func(kind string, control CliOperationControl, signal context.Context) error) {
	f.mu.Lock()
	f.script = script
	f.mu.Unlock()
}

func newRuntimeFixture(t *testing.T) *runtimeFixture {
	root := cordis.Root()
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	f := &runtimeFixture{t: t, subprocess: newSubprocess(), logs: logs}
	f.script = func(string, CliOperationControl, context.Context) error { return nil }
	f.account = NewCliAccountRuntime(CliAccountRuntimeOptions{
		Name:               "fixture",
		Executor:           newExecutor(f.subprocess, 5000),
		Logger:             root.Logger(),
		Account:            "unchecked",
		Check:              "check",
		Cancellable:        []string{"authorizing"},
		AuthorizationHosts: []string{"example.com"},
		Perform: func(kind string, control CliOperationControl, signal context.Context) error {
			f.mu.Lock()
			script := f.script
			f.mu.Unlock()
			return script(kind, control, signal)
		},
	})
	t.Cleanup(func() {
		f.account.Dispose()
		_ = root.DisposeAll()
	})
	return f
}

func (f *runtimeFixture) settled(id uica.ConnectorOperationID) CliAccountView {
	f.t.Helper()
	waitFor(f.t, func() error {
		if result := f.account.Snapshot().Result; result == nil || result.ID != id {
			return errors.New("not settled")
		}
		return nil
	})
	return f.account.Snapshot()
}

// checkScript checks by running `status`, whose stdout names the account state.
func checkScript(_ string, control CliOperationControl, signal context.Context) error {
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
}

func eqView(t *testing.T, got, want CliAccountView) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (op %+v, result %+v), want %+v", got, got.Operation, got.Result, want)
	}
}

func TestRuntimeChecksPublishesAndReports(t *testing.T) {
	f := newRuntimeFixture(t)
	release := make(chan struct{})
	f.setScript(func(kind string, control CliOperationControl, signal context.Context) error {
		<-release
		return checkScript(kind, control, signal)
	})
	f.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) }
	id, err := f.account.Start("check")
	if err != nil {
		t.Fatal(err)
	}
	eqView(t, f.account.Snapshot(), CliAccountView{Account: "unchecked", Operation: &uica.ConnectorOperation{ID: id, Kind: "check", Phase: "checking"}})
	close(release)
	eqView(t, f.settled(id), CliAccountView{Account: "signed-in", Result: &uica.ConnectorOperationResult{ID: id, Kind: "check", Outcome: "succeeded"}})
}

func TestRuntimePublishNotifiesObservers(t *testing.T) {
	f := newRuntimeFixture(t)
	var changes []CliAccountView
	f.account.Observe(func() { changes = append(changes, f.account.Snapshot()) })
	f.account.Publish("signed-out")
	if !reflect.DeepEqual(changes, []CliAccountView{{Account: "signed-out"}}) {
		t.Fatalf("%+v", changes)
	}
}

func TestRuntimeObserverUntilDisposer(t *testing.T) {
	f := newRuntimeFixture(t)
	f.setScript(checkScript)
	f.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) }
	var mu sync.Mutex
	var changes []CliAccountView
	stop := f.account.Observe(func() { mu.Lock(); changes = append(changes, f.account.Snapshot()); mu.Unlock() })
	id, _ := f.account.Start("check")
	f.settled(id)
	mu.Lock()
	seen := len(changes)
	first := changes[0]
	mu.Unlock()
	if first.Operation == nil || first.Operation.ID != id {
		t.Fatalf("%+v", first)
	}
	stop()
	next, _ := f.account.Start("check")
	f.settled(next)
	mu.Lock()
	defer mu.Unlock()
	if len(changes) != seen {
		t.Fatal("observer called after its disposer ran")
	}
}

func TestRuntimeLogsObserverPanicAndContinues(t *testing.T) {
	f := newRuntimeFixture(t)
	f.setScript(checkScript)
	f.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{stdout: "in\n"}) }
	f.account.Observe(func() { panic("observer failed") })
	var mu sync.Mutex
	var changes []CliAccountView
	f.account.Observe(func() { mu.Lock(); changes = append(changes, f.account.Snapshot()); mu.Unlock() })
	id, _ := f.account.Start("check")
	view := f.settled(id)
	eqView(t, view, CliAccountView{Account: "signed-in", Result: &uica.ConnectorOperationResult{ID: id, Kind: "check", Outcome: "succeeded"}})
	waitFor(t, func() error {
		mu.Lock()
		defer mu.Unlock()
		if !reflect.DeepEqual(changes[len(changes)-1], view) {
			return errors.New("last change differs")
		}
		if n := len(f.logs.errors()); n != len(changes) {
			return fmt.Errorf("%d errors for %d changes", n, len(changes))
		}
		return nil
	})
	if got := f.logs.errors()[0].Message; got != "fixture: account observer failed" {
		t.Fatal(got)
	}
}

func TestRuntimeOffersOnlyTrustedLinks(t *testing.T) {
	f := newRuntimeFixture(t)
	logins := make(chan *scriptedProcess, 1)
	f.subprocess.respond = func(p *scriptedProcess) {
		if p.spec.Argv[1] == "status" {
			p.reply(cliReply{stdout: "in"})
		} else {
			logins <- p
		}
	}
	var mu sync.Mutex
	var offers []bool
	f.setScript(func(kind string, control CliOperationControl, signal context.Context) error {
		if kind == "check" {
			return checkScript(kind, control, signal)
		}
		if err := control.Stage("authorizing"); err != nil {
			return err
		}
		result, err := control.Run("login", []string{"login"}, signal, &CliRunOptions{AwaitsUser: true, OnLine: func(_, line string) error {
			accepted := control.Offer(line)
			mu.Lock()
			offers = append(offers, accepted)
			mu.Unlock()
			return nil
		}})
		if err != nil {
			return err
		}
		if *result.ExitCode != 0 {
			return errors.New("login failed")
		}
		if err := control.Stage("checking"); err != nil {
			return err
		}
		return checkScript(kind, control, signal)
	})
	id, _ := f.account.Start("connect")
	login := <-logins
	for _, link := range []string{"not a url", "http://example.com/a", "https://evil.test/a", "https://user@example.com/a", "https://:pw@example.com/a"} {
		login.write("stdout", link+"\n")
	}
	login.write("stdout", "https://auth.example.com/device?code=1\n")
	waitFor(t, func() error {
		if op := f.account.Snapshot().Operation; op == nil || op.AuthorizationURL != "https://auth.example.com/device?code=1" {
			return errors.New("no link")
		}
		return nil
	})
	if op := f.account.Snapshot().Operation; op.Phase != "authorizing" || !op.Cancellable {
		t.Fatalf("%+v", op)
	}
	login.write("stdout", "https://example.com/second\n")
	waitFor(t, func() error {
		if op := f.account.Snapshot().Operation; op == nil || op.AuthorizationURL != "https://example.com/second" {
			return errors.New("no second link")
		}
		return nil
	})
	login.reply(cliReply{})
	eqView(t, f.settled(id), CliAccountView{Account: "signed-in", Result: &uica.ConnectorOperationResult{ID: id, Kind: "connect", Outcome: "succeeded"}})
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(offers, []bool{false, false, false, false, false, true, true}) {
		t.Fatal(offers)
	}
}

func TestRuntimeCancelsOnlyNamedOperationInCancellablePhase(t *testing.T) {
	f := newRuntimeFixture(t)
	f.subprocess.respond = func(p *scriptedProcess) { p.write("stdout", "https://example.com/device\n") }
	late := make(chan bool, 1)
	f.setScript(func(_ string, control CliOperationControl, signal context.Context) error {
		if err := control.Stage("authorizing"); err != nil {
			return err
		}
		defer func() { late <- control.Offer("https://example.com/late") }()
		_, err := control.Run("login", []string{"login"}, signal, &CliRunOptions{AwaitsUser: true, OnLine: func(_, line string) error { control.Offer(line); return nil }})
		return err
	})
	id, _ := f.account.Start("connect")
	waitFor(t, func() error {
		if op := f.account.Snapshot().Operation; op == nil || op.AuthorizationURL != "https://example.com/device" {
			return errors.New("no link")
		}
		return nil
	})
	_ = f.account.Cancel("other")
	if f.account.Snapshot().Operation.Phase != "authorizing" {
		t.Fatal("cancelled another operation")
	}
	if err := f.account.Cancel(id); err != nil {
		t.Fatal(err)
	}
	eqView(t, f.account.Snapshot(), CliAccountView{Account: "unchecked", Result: &uica.ConnectorOperationResult{ID: id, Kind: "connect", Outcome: "cancelled"}})
	if <-late {
		t.Fatal("late link accepted")
	}
	if !f.subprocess.all()[0].isTerminated() {
		t.Fatal("not terminated")
	}
	if errs := f.logs.errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestRuntimeIgnoresCancellationOutsideDeclaredPhases(t *testing.T) {
	f := newRuntimeFixture(t)
	statuses := make(chan *scriptedProcess, 1)
	f.subprocess.respond = func(p *scriptedProcess) { statuses <- p }
	f.setScript(checkScript)
	id, _ := f.account.Start("check")
	status := <-statuses
	_ = f.account.Cancel(id)
	if f.account.Snapshot().Operation.Phase != "checking" {
		t.Fatal("cancelled")
	}
	status.reply(cliReply{stdout: "out"})
	if outcome := f.settled(id).Result.Outcome; outcome != "succeeded" {
		t.Fatal(outcome)
	}
}

func TestRuntimeOneOperationAtATime(t *testing.T) {
	f := newRuntimeFixture(t)
	statuses := make(chan *scriptedProcess, 1)
	f.subprocess.respond = func(p *scriptedProcess) { statuses <- p }
	f.setScript(checkScript)
	id, _ := f.account.Start("check")
	if _, err := f.account.Start("connect"); err == nil || err.Error() != "fixture: another account operation is in progress" {
		t.Fatal(err)
	}
	f.account.Refresh()
	status := <-statuses
	status.reply(cliReply{stdout: "out"})
	f.settled(id)
	if len(f.subprocess.all()) != 1 {
		t.Fatal("refresh started a second operation")
	}
	f.subprocess.setRespond(func(p *scriptedProcess) { p.reply(cliReply{stdout: "in"}) })
	f.account.Refresh()
	// Refresh starts the check on its own goroutine and the scripted reply is
	// immediate, so the operation may already have settled by the time the
	// snapshot runs. Accept the running operation or its retained result
	// (whose id differs from the first check); both prove Refresh started one.
	waitFor(t, func() error {
		view := f.account.Snapshot()
		if op := view.Operation; op != nil && op.Kind == "check" {
			return nil
		}
		if result := view.Result; result != nil && result.Kind == "check" && result.ID != id {
			return nil
		}
		return fmt.Errorf("refresh started no check: %+v", view)
	})
	waitFor(t, func() error {
		if f.account.Snapshot().Account != "signed-in" {
			return errors.New("not signed in")
		}
		return nil
	})
}

func TestRuntimeReportsFailureByLastCommandOnly(t *testing.T) {
	f := newRuntimeFixture(t)
	f.subprocess.respond = func(p *scriptedProcess) { p.reply(cliReply{exitCode: code(7), stderr: "E42 token=secret-token"}) }
	f.setScript(func(_ string, control CliOperationControl, signal context.Context) error {
		if err := control.Stage("authorizing"); err != nil {
			return err
		}
		if _, err := control.Run("login", []string{"login"}, signal, nil); err != nil {
			return err
		}
		return errors.New("login printed secret-token")
	})
	id, _ := f.account.Start("connect")
	eqView(t, f.settled(id), CliAccountView{Account: "unchecked", Result: &uica.ConnectorOperationResult{
		ID: id, Kind: "connect", Outcome: "failed", Failure: CliCommandFailure{Command: "login", ExitCode: code(7)},
	}})
	errs := f.logs.errors()
	want := map[string]cordis.Value{"id": string(id), "kind": "connect", "phase": "authorizing", "command": "login", "exitCode": 7}
	if len(errs) != 1 || errs[0].Message != "fixture: account operation failed" || fmt.Sprint(errs[0].Fields) != fmt.Sprint(want) {
		t.Fatalf("%+v", errs)
	}
	if strings.Contains(fmt.Sprint(errs), "secret-token") {
		t.Fatal("logged a secret")
	}
}

func TestRuntimeReportsAttemptedCommandWithoutExit(t *testing.T) {
	f := newRuntimeFixture(t)
	f.subprocess.lookup = func(context.Context) (string, error) { return "", errors.New("lookup failed with secret-token") }
	f.setScript(checkScript)
	id, _ := f.account.Start("check")
	result := f.settled(id).Result
	if !reflect.DeepEqual(*result, uica.ConnectorOperationResult{ID: id, Kind: "check", Outcome: "failed", Failure: CliCommandFailure{Command: "status"}}) {
		t.Fatalf("%+v", result)
	}
	if strings.Contains(fmt.Sprint(f.logs.errors()), "secret-token") {
		t.Fatal("logged a secret")
	}
}

func TestRuntimeFailsWithoutFailureWhenNoCommandRan(t *testing.T) {
	f := newRuntimeFixture(t)
	f.setScript(func(string, CliOperationControl, context.Context) error { return errors.New("bad state") })
	id, _ := f.account.Start("check")
	if result := f.settled(id).Result; !reflect.DeepEqual(*result, uica.ConnectorOperationResult{ID: id, Kind: "check", Outcome: "failed"}) {
		t.Fatalf("%+v", result)
	}
	errs := f.logs.errors()
	if len(errs) != 1 || fmt.Sprint(errs[0].Fields) != fmt.Sprint(map[string]cordis.Value{"id": string(id), "kind": "check", "phase": "checking"}) {
		t.Fatalf("%+v", errs)
	}
}

func TestRuntimeStopsWorkOnDisposal(t *testing.T) {
	f := newRuntimeFixture(t)
	f.subprocess.respond = func(*scriptedProcess) {}
	f.setScript(func(_ string, control CliOperationControl, signal context.Context) error {
		if err := control.Stage("authorizing"); err != nil {
			return err
		}
		_, err := control.Run("login", []string{"login"}, signal, &CliRunOptions{AwaitsUser: true})
		return err
	})
	id, _ := f.account.Start("connect")
	waitFor(t, func() error {
		if len(f.subprocess.all()) != 1 {
			return errors.New("no process")
		}
		return nil
	})
	f.account.Dispose()
	if result := f.account.Snapshot().Result; !reflect.DeepEqual(*result, uica.ConnectorOperationResult{ID: id, Kind: "connect", Outcome: "cancelled"}) {
		t.Fatalf("%+v", result)
	}
	if _, err := f.account.Start("check"); err == nil || err.Error() != "fixture: plugin disposed" {
		t.Fatal(err)
	}
	f.account.Refresh()
	if f.account.Snapshot().Operation != nil {
		t.Fatal("refresh after disposal")
	}
	f.account.Dispose()
}

func TestFailureDetails(t *testing.T) {
	if got := FailureDetails(CliCommandFailure{Command: "login", ExitCode: code(3)}); !reflect.DeepEqual(got, []string{"login", "exit 3"}) {
		t.Fatal(got)
	}
	if got := FailureDetails(CliCommandFailure{Command: "status"}); !reflect.DeepEqual(got, []string{"status"}) {
		t.Fatal(got)
	}
}

func TestTrustedLinkHref(t *testing.T) {
	for in, want := range map[string]string{
		"https://Example.COM":           "https://example.com/",
		"https://example.com:443/a?b=1": "https://example.com/a?b=1",
		"https://@example.com/x":        "https://example.com/x",
	} {
		if got, ok := trustedLink(in, []string{"example.com"}); !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
}

// TestTrustedLinkIDNAHosts is DSH's `new URL(value)`: the hostname getter is
// UTS #46 ToASCII (`xn--…`), and that normalized hostname is what the trust
// check compares with the configured punycode hosts. A host the plugin wrote
// in punycode therefore matches a link printed in Unicode, and the offered
// href is the URL's serialization (punycode), not the raw input.
func TestTrustedLinkIDNAHosts(t *testing.T) {
	accepts := []struct {
		in    string
		hosts []string
		href  string
	}{
		{"https://bücher.example.com/device?code=1", []string{"example.com"}, "https://xn--bcher-kva.example.com/device?code=1"},
		{"https://xn--bcher-kva.example.com/device", []string{"xn--bcher-kva.example.com"}, "https://xn--bcher-kva.example.com/device"},
		// The configured host itself is an IDN in punycode; the link is the Unicode form.
		{"https://例え.テスト/login", []string{"xn--r8jz45g.xn--zckzah"}, "https://xn--r8jz45g.xn--zckzah/login"},
		// UTS #46 maps compatibility characters before comparing.
		{"https://ｅｘａｍｐｌｅ.com/x", []string{"example.com"}, "https://example.com/x"},
		{"https://BÜCHER.example.com/x", []string{"example.com"}, "https://xn--bcher-kva.example.com/x"},
	}
	for _, c := range accepts {
		got, ok := trustedLink(c.in, c.hosts)
		if !ok || got != c.href {
			t.Errorf("%q: %q %v, want %q", c.in, got, ok, c.href)
		}
	}
	for _, in := range []string{
		"https://bücher.evil/a",             // the IDN label is not a configured host
		"https://例え.test/login",             // same, other TLD
		"https://user@bücher.example.com/a", // still carries credentials
	} {
		if got, ok := trustedLink(in, []string{"example.com"}); ok {
			t.Errorf("%q: accepted as %q", in, got)
		}
	}
}
