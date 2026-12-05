// Port of DSH packages/mcp/mcp-account/tests/{fixture.ts,account.spec.ts,registry.spec.ts}.

package mcpaccount

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ca "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

const attemptID McpOAuthAttemptID = "attempt-1"
const operationID ca.ConnectorOperationID = "attempt-1"

var plain = packagemanifest.PlainText

func fixtureCopy() McpAccountCopy {
	var copy McpAccountCopy
	copy.Title, copy.Connect = plain("Acme account"), plain("Connect Acme")
	copy.Activation.Title, copy.Activation.Body = plain("Connect Acme?"), plain("The connector is on.")
	copy.Detail = McpAccountDetailCopy{
		Disconnected: plain("Connect to use Acme."), WaitingBrowser: plain("Confirm in the Acme page."), Authorizing: plain("Saving the Acme grant."),
		Connecting: plain("Connecting to Acme."), Connected: plain("Ask the agent to use Acme."), Rejected: plain("Acme rejected the grant."), Scope: plain("Acme needs a permission."),
	}
	copy.SignOut.Title, copy.SignOut.Body = plain("Sign out of Acme?"), plain("The saved grant is removed.")
	copy.Notice.Connected, copy.Notice.SignedOut = plain("Acme connected"), plain("Signed out of Acme")
	return copy
}

// fakeManager lists servers and records the page's operations.
type fakeManager struct {
	mu       sync.Mutex
	servers  []McpManagedServerView
	calls    []string
	failNext map[string]error
	status   []mcpmanager.StatusListener
}

func (m *fakeManager) List() []McpManagedServerView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]McpManagedServerView(nil), m.servers...)
}

func (m *fakeManager) record(call string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, call)
	err := m.failNext[strings.SplitN(call, " ", 2)[0]]
	delete(m.failNext, strings.SplitN(call, " ", 2)[0])
	return err
}

func (m *fakeManager) StartAuthorization(name string) (McpOAuthAttemptView, error) {
	if err := m.record("startAuthorization " + name); err != nil {
		return McpOAuthAttemptView{}, err
	}
	return McpOAuthAttemptView{ID: attemptID, Phase: PhaseStarting}, nil
}

func (m *fakeManager) CancelAuthorization(name string, id McpOAuthAttemptID) error {
	return m.record("cancelAuthorization " + name + " " + string(id))
}
func (m *fakeManager) SignOut(name string) error { return m.record("signOut " + name) }
func (m *fakeManager) Restart(name string) error { return m.record("restart " + name) }

// OnStatus is the manager's aggregated status surface: the subscriptions in
// subscription order, driven by publish (mcp-manager's OnStatus).
func (m *fakeManager) OnStatus(ctx cordis.Context, listener mcpmanager.StatusListener) (*cordis.Disposer, error) {
	m.mu.Lock()
	index := len(m.status)
	m.status = append(m.status, listener)
	m.mu.Unlock()
	return ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if index < len(m.status) {
				m.status[index] = nil
			}
		})}
	})
}

// publish drives every live subscription the way the manager's dispatch does:
// a returned error or a panic is one member failure, and no listener is
// skipped.
func (m *fakeManager) publish(name string, status McpManagedServerStatus) []error {
	m.mu.Lock()
	subs := append([]mcpmanager.StatusListener(nil), m.status...)
	m.mu.Unlock()
	var failures []error
	for _, listener := range subs {
		if listener == nil {
			continue
		}
		if err := invokeFakeListener(listener, name, status); err != nil {
			failures = append(failures, err)
		}
	}
	return failures
}

func invokeFakeListener(listener mcpmanager.StatusListener, name string, status McpManagedServerStatus) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return listener(name, status)
}

func (m *fakeManager) set(servers ...McpManagedServerView) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.servers = servers
}

func server(status McpManagedServerStatus, authorization *McpOAuthAttemptView) McpManagedServerView {
	return McpManagedServerView{Name: "acme", Configured: true, Status: status, Authorization: authorization}
}

var missing = McpManagedServerStatus{State: "waiting-authorization", Reason: "missing"}

func shown(account *McpManagedServerView) ca.ConnectorAccountDisplay {
	view := ca.ConnectorAccountView{}
	if account != nil {
		view.Account = account
	}
	return Present(view, fixtureCopy())
}

func ptr[T any](value T) *T { return &value }

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// localized reads one language of a LocalizedText (plain text for any).
func localized(value any, language string) string {
	text, ok := value.(packagemanifest.LocalizedText)
	if !ok {
		return ""
	}
	if text.IsPlain() {
		return text.Text
	}
	got, _ := text.Get(language)
	return got
}

func bench(t *testing.T, servers ...McpManagedServerView) (cordis.Context, *fakeManager, *ServerAccount) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	manager := &fakeManager{servers: servers, failNext: map[string]error{}}
	if _, err := root.Provide(McpManagerKey, McpManager(manager)); err != nil {
		t.Fatal(err)
	}
	return root, manager, NewServerAccount(root, "acme")
}

func TestShowsCheckingThenEachStatus(t *testing.T) {
	checking := shown(nil)
	if checking.Phase != ca.PhaseChecking || len(checking.Buttons) != 0 || checking.Badge != nil {
		t.Fatalf("%+v", checking)
	}
	if got := shown(ptr(server(McpManagedServerStatus{State: "connecting"}, nil))); got.Phase != ca.PhaseConnecting || localized(got.Detail, "en") != "Connecting to Acme." || len(got.Buttons) != 0 {
		t.Fatalf("%+v", got)
	}
	if got := shown(ptr(server(McpManagedServerStatus{State: "reconnecting"}, nil))); got.Phase != ca.PhaseConnecting {
		t.Fatalf("%+v", got)
	}
	connected := shown(ptr(server(McpManagedServerStatus{State: "connected"}, nil)))
	if connected.Phase != ca.PhaseConnected || localized(connected.Badge, "zh") != "已连接" || localized(connected.Detail, "en") != "Ask the agent to use Acme." {
		t.Fatalf("%+v", connected)
	}
	buttons := connected.Buttons
	if len(buttons) != 2 || localized(buttons[0].Label, "en") != "Authorize again" || localized(buttons[0].Label, "zh") != "重新授权" ||
		buttons[0].Command != (ca.ConnectorAccountCommand{Kind: "start", Operation: "connect"}) || buttons[0].Variant != "" ||
		localized(buttons[1].Label, "zh") != "退出登录" || buttons[1].Command != (ca.ConnectorAccountCommand{Kind: "start", Operation: "sign-out"}) ||
		localized(buttons[1].Confirm.Title, "en") != "Sign out of Acme?" || localized(buttons[1].Confirm.Label, "en") != "Sign out" {
		t.Fatalf("%s", jsonOf(t, buttons))
	}
}

func TestDisconnectedAndReconnect(t *testing.T) {
	got := shown(ptr(server(missing, nil)))
	if jsonOf(t, got) != `{"phase":"disconnected","status":`+jsonOf(t, text("status.disconnected"))+`,"badge":`+jsonOf(t, text("badge.disconnected"))+
		`,"buttons":[{"label":"Connect Acme","command":{"kind":"start","operation":"connect"},"variant":"primary"}],"connect":{"kind":"start","operation":"connect"},"detail":"Connect to use Acme.","notes":[]}` {
		t.Fatalf("%s", jsonOf(t, got))
	}
	reconnect := func(reason string) ca.ConnectorAccountDisplay {
		return shown(ptr(server(McpManagedServerStatus{State: "waiting-authorization", Reason: reason}, nil)))
	}
	if got := reconnect("rejected"); got.Phase != ca.PhaseDisconnected || localized(got.Status, "zh") != "需要重新连接" || localized(got.Detail, "en") != "Acme rejected the grant." {
		t.Fatalf("%+v", got)
	}
	if localized(reconnect("scope").Detail, "en") != "Acme needs a permission." || localized(reconnect("expired").Detail, "zh") != "授权已过期，请重新连接。" ||
		localized(reconnect("binding").Detail, "en") != "The authorization no longer matches the current settings. Connect again." {
		t.Fatal("details")
	}
	expired := reconnect("expired")
	if *expired.Connect != (ca.ConnectorAccountCommand{Kind: "start", Operation: "connect"}) || localized(expired.Buttons[0].Label, "en") != "Connect again" {
		t.Fatalf("%+v", expired)
	}
}

func TestRunningAuthorizationAndFailure(t *testing.T) {
	waiting := shown(ptr(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseWaitingBrowser, AuthorizationURL: "https://acme.example/authorize"})))
	if waiting.Phase != ca.PhaseConnecting || localized(waiting.Status, "zh") != "等待你在浏览器中确认" || localized(waiting.Detail, "en") != "Confirm in the Acme page." {
		t.Fatalf("%+v", waiting)
	}
	if len(waiting.Buttons) != 2 || waiting.Buttons[0].Command.Kind != "open" || waiting.Buttons[1].Command.Kind != "cancel" {
		t.Fatalf("%+v", waiting.Buttons)
	}
	for _, phase := range []string{PhaseStarting, PhaseExchanging, PhaseCommitting} {
		got := shown(ptr(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: phase})))
		if got.Phase != ca.PhaseConnecting || localized(got.Detail, "en") != "Saving the Acme grant." || len(got.Buttons) != 1 || got.Buttons[0].Command.Kind != "cancel" {
			t.Fatalf("%s: %+v", phase, got)
		}
	}
	if failure := shown(ptr(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseFailed}))).Failure; failure == nil || localized(failure.Text, "zh") != "授权未完成，请重试" {
		t.Fatalf("%+v", failure)
	}
	if failure := shown(ptr(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseCancelled}))).Failure; failure != nil {
		t.Fatal("cancelled failure")
	}
}

func TestRetryOnlyWhereRestartRecovers(t *testing.T) {
	retry := func(status McpManagedServerStatus) bool {
		got := shown(ptr(server(status, nil)))
		if got.Phase != ca.PhaseUnavailable {
			t.Fatalf("%+v", got)
		}
		return len(got.Buttons) == 1 && got.Buttons[0].Command == ca.ConnectorAccountCommand{Kind: "start", Operation: "retry"} && localized(got.Buttons[0].Label, "en") == "Retry"
	}
	if localized(shown(ptr(server(McpManagedServerStatus{State: "closed"}, nil))).Detail, "zh") != "已保留现有授权，可以稍后重试。" {
		t.Fatal("closed detail")
	}
	for _, status := range []McpManagedServerStatus{{State: "closed"}, {State: "failed", Reason: "gave-up"}, {State: "failed", Reason: "load"}} {
		if !retry(status) {
			t.Fatalf("%+v not retryable", status)
		}
	}
	for _, status := range []McpManagedServerStatus{{State: "waiting-credentials"}, {State: "disabled"}, {State: "failed", Reason: "unclosed-generation"}, {State: "failed", Reason: "cleanup"}} {
		if retry(status) || len(shown(ptr(server(status, nil))).Buttons) != 0 {
			t.Fatalf("%+v retryable", status)
		}
	}
	if shown(ptr(server(McpManagedServerStatus{State: "disabled"}, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseFailed}))).Failure == nil {
		t.Fatal("failure missing")
	}
}

func TestSectionCopy(t *testing.T) {
	copy := SectionCopy(fixtureCopy())
	if localized(copy.Title, "en") != "Acme account" || localized(copy.Hint, "zh") != "授权需要在运行 DSH 的这台电脑上的浏览器中完成。" ||
		localized(copy.Activation.Connect, "en") != "Connect Acme" || localized(copy.Activation.Body, "en") != "The connector is on." {
		t.Fatalf("%+v", copy)
	}
	languages := []string{}
	for _, locale := range copy.Hint.(packagemanifest.LocalizedText).Locales {
		languages = append(languages, locale.Language)
	}
	if !reflect.DeepEqual(languages, []string{"en", "zh", "ja", "es", "fr", "de", "ru", "pt"}) {
		t.Fatalf("%v", languages)
	}
	for _, language := range languages {
		if len(dictionaries[language]) != 24 {
			t.Fatalf("%s has %d keys", language, len(dictionaries[language]))
		}
	}
}

func TestPublishesRunningAuthorizationAsOperationAndFinishedAsResult(t *testing.T) {
	_, manager, account := bench(t)
	if snapshot := account.Snapshot(); snapshot.Account != nil || snapshot.Operation != nil || snapshot.Result != nil {
		t.Fatalf("%+v", snapshot)
	}
	manager.set(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseWaitingBrowser, AuthorizationURL: "https://acme.example/authorize"}))
	if operation := account.Snapshot().Operation; *operation != (ca.ConnectorOperation{ID: operationID, Kind: "connect", Phase: PhaseWaitingBrowser, Cancellable: true, AuthorizationURL: "https://acme.example/authorize"}) {
		t.Fatalf("%+v", operation)
	}
	manager.set(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseExchanging}))
	if operation := account.Snapshot().Operation; *operation != (ca.ConnectorOperation{ID: operationID, Kind: "connect", Phase: PhaseExchanging, Cancellable: true}) {
		t.Fatalf("%+v", operation)
	}
	for phase, outcome := range map[string]string{PhaseAuthorized: "succeeded", PhaseCancelled: "cancelled", PhaseFailed: "failed"} {
		manager.set(server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: phase}))
		snapshot := account.Snapshot()
		if snapshot.Operation != nil || *snapshot.Result != (ca.ConnectorOperationResult{ID: operationID, Kind: "connect", Outcome: outcome}) {
			t.Fatalf("%s: %+v", phase, snapshot)
		}
	}
}

func TestStartsAuthorizationThroughManager(t *testing.T) {
	_, manager, account := bench(t, server(missing, nil))
	if id, err := account.Start(KindConnect); err != nil || id != operationID {
		t.Fatalf("%v %v", id, err)
	}
	manager.failNext["startAuthorization"] = errors.New("mcp-manager: OAuth is not configured for this server")
	if _, err := account.Start(KindConnect); err == nil || !strings.Contains(err.Error(), "OAuth is not configured") {
		t.Fatalf("%v", err)
	}
	if err := account.Cancel(operationID); err != nil {
		t.Fatal(err)
	}
	account.Refresh()
	if !reflect.DeepEqual(manager.calls, []string{"startAuthorization acme", "startAuthorization acme", "cancelAuthorization acme attempt-1"}) {
		t.Fatalf("%v", manager.calls)
	}
}

func TestFinishedSignOutOrRestartIsItsOwnResult(t *testing.T) {
	_, manager, account := bench(t, server(missing, &McpOAuthAttemptView{ID: attemptID, Phase: PhaseAuthorized}))
	changed := 0
	stop := account.Observe(func() { changed++ })
	signedOut, err := account.Start(KindSignOut)
	if err != nil || changed != 1 || *account.Snapshot().Result != (ca.ConnectorOperationResult{ID: signedOut, Kind: "sign-out", Outcome: "succeeded"}) {
		t.Fatalf("%v %d %+v", err, changed, account.Snapshot())
	}
	restarted, _ := account.Start(KindRetry)
	if *account.Snapshot().Result != (ca.ConnectorOperationResult{ID: restarted, Kind: "retry", Outcome: "succeeded"}) {
		t.Fatal("restart result")
	}
	manager.set(server(missing, nil))
	if *account.Snapshot().Result != (ca.ConnectorOperationResult{ID: restarted, Kind: "retry", Outcome: "succeeded"}) {
		t.Fatal("result lost")
	}
	_, _ = account.Start(KindConnect)
	if account.Snapshot().Result != nil {
		t.Fatal("result kept after connect")
	}
	manager.failNext["signOut"] = errors.New("mcp-manager: server configuration changed before sign-out")
	if _, err := account.Start(KindSignOut); err == nil || !strings.Contains(err.Error(), "configuration changed") || account.Snapshot().Result != nil {
		t.Fatalf("%v", err)
	}
	stop()
	_, _ = account.Start(KindRetry)
	if changed != 2 {
		t.Fatalf("changed %d", changed)
	}
}

func TestObservesOwnServerStatusOnly(t *testing.T) {
	_, manager, account := bench(t)
	changed := 0
	stop := account.Observe(func() { changed++ })
	manager.publish("other", McpManagedServerStatus{State: "disabled"})
	if changed != 0 {
		t.Fatal("other server observed")
	}
	manager.publish("acme", McpManagedServerStatus{State: "disabled"})
	if changed != 1 {
		t.Fatal("own server missed")
	}
	stop()
	manager.publish("acme", McpManagedServerStatus{State: "disabled"})
	if changed != 1 {
		t.Fatal("observed after stop")
	}
}

// TestObservedListenerFailureIsAggregated pins the subscription surface: the
// page callback is one of the manager's status listeners, so its failure is a
// member of the dispatch's aggregate (DSH: `ctx.on` + `ctx.parallel`) and every
// other listener of the same transition still runs.
func TestObservedListenerFailureIsAggregated(t *testing.T) {
	_, manager, account := bench(t)
	changed := 0
	stopFailing := account.Observe(func() { panic("page boom") })
	stopHealthy := account.Observe(func() { changed++ })
	defer stopFailing()
	defer stopHealthy()
	failures := manager.publish("acme", McpManagedServerStatus{State: "disabled"})
	if changed != 1 {
		t.Fatalf("healthy listener ran %d times", changed)
	}
	if len(failures) != 1 || failures[0].Error() != "page boom" {
		t.Fatalf("failures = %v", failures)
	}
}

// registry.spec.ts

func bootRegistry(t *testing.T) (cordis.Context, *fakeManager, *ca.ConnectorAccounts, *cordis.Fiber) {
	t.Helper()
	root, manager, _ := bench(t, McpManagedServerView{Name: "acme", Configured: true, Status: missing})
	accounts, err := ca.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(ca.Key, accounts); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("%v", err)
	}
	return root, manager, accounts, fiber
}

func first(t *testing.T, accounts *ca.ConnectorAccounts) ca.ConnectorAccountsView {
	t.Helper()
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	var view ca.ConnectorAccountsView
	stop := errors.New("stop")
	if err := accounts.Watch(signal, func(next ca.ConnectorAccountsView) error { view = next; return stop }); err != nil && err != stop {
		t.Fatal(err)
	}
	return view
}

func service(t *testing.T, root cordis.Context) *McpAccounts {
	t.Helper()
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("mcpAccounts not live")
	}
	return service
}

func TestRegistersEachServerAndRoutesOperations(t *testing.T) {
	root, manager, accounts, _ := bootRegistry(t)
	withdraw, err := service(t, root).Register(McpAccountRegistration{Server: "acme", PackageName: "@acme/connector", Copy: fixtureCopy()})
	if err != nil {
		t.Fatal(err)
	}
	entry := first(t, accounts).Accounts[0]
	if entry.Key != "mcp:acme" || entry.PackageName != "@acme/connector" || localized(entry.Copy.Title, "en") != "Acme account" ||
		localized(entry.Copy.Activation.Connect, "en") != "Connect Acme" || entry.Display.Phase != ca.PhaseDisconnected ||
		*entry.Display.Connect != (ca.ConnectorAccountCommand{Kind: "start", Operation: "connect"}) {
		t.Fatalf("%s", jsonOf(t, entry))
	}
	if id, err := accounts.Start("mcp:acme", "connect"); err != nil || id != operationID {
		t.Fatalf("%v %v", id, err)
	}
	_, _ = accounts.Start("mcp:acme", "sign-out")
	_, _ = accounts.Start("mcp:acme", "retry")
	if !reflect.DeepEqual(manager.calls, []string{"startAuthorization acme", "signOut acme", "restart acme"}) {
		t.Fatalf("%v", manager.calls)
	}
	withdraw()
	if got := first(t, accounts).Accounts; len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestRegistersServerWithoutBundlePackage(t *testing.T) {
	root, _, accounts, _ := bootRegistry(t)
	if _, err := service(t, root).Register(McpAccountRegistration{Server: "acme", Copy: fixtureCopy()}); err != nil {
		t.Fatal(err)
	}
	entry := first(t, accounts).Accounts[0]
	if entry.Key != "mcp:acme" || entry.Display.Phase != ca.PhaseDisconnected || strings.Contains(jsonOf(t, entry), "packageName") {
		t.Fatalf("%s", jsonOf(t, entry))
	}
}

func TestReportsConnectorNotices(t *testing.T) {
	root, manager, accounts, _ := bootRegistry(t)
	if _, err := service(t, root).Register(McpAccountRegistration{Server: "acme", PackageName: "@acme/connector", Copy: fixtureCopy()}); err != nil {
		t.Fatal(err)
	}
	signedOut, _ := accounts.Start("mcp:acme", "sign-out")
	if got := jsonOf(t, first(t, accounts).Accounts[0].Result); got != `{"id":"`+string(signedOut)+`","notice":"Signed out of Acme"}` {
		t.Fatalf("%s", got)
	}
	restarted, _ := accounts.Start("mcp:acme", "retry")
	if got := jsonOf(t, first(t, accounts).Accounts[0].Result); got != `{"id":"`+string(restarted)+`"}` {
		t.Fatalf("%s", got)
	}
	manager.set(McpManagedServerView{Name: "acme", Configured: true, Status: missing, Authorization: &McpOAuthAttemptView{ID: attemptID, Phase: PhaseAuthorized}})
	_, _ = accounts.Start("mcp:acme", "connect")
	if got := jsonOf(t, first(t, accounts).Accounts[0].Result); got != `{"id":"attempt-1","notice":"Acme connected"}` {
		t.Fatalf("%s", got)
	}
}

func TestRefusesSecondAccountForServerOrPackage(t *testing.T) {
	root, _, _, _ := bootRegistry(t)
	accounts := service(t, root)
	if _, err := accounts.Register(McpAccountRegistration{Server: "acme", PackageName: "@acme/connector", Copy: fixtureCopy()}); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Register(McpAccountRegistration{Server: "acme", PackageName: "@acme/other", Copy: fixtureCopy()}); err == nil || !strings.Contains(err.Error(), "mcp:acme is already registered") {
		t.Fatalf("%v", err)
	}
	if _, err := accounts.Register(McpAccountRegistration{Server: "other", PackageName: "@acme/connector", Copy: fixtureCopy()}); err == nil || !strings.Contains(err.Error(), "@acme/connector already has an account") {
		t.Fatalf("%v", err)
	}
}

func TestStaysDormantWithoutTheManager(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("mcpAccounts live without mcpManager/connectorAccounts")
	}
}

type connectorPlugin struct{}

func (connectorPlugin) Name() string     { return "acme-connector" }
func (connectorPlugin) Inject() []string { return []string{ServiceName} }
func (connectorPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	accounts, _ := cordis.Get(ctx, Key)
	var failure error
	_, err := ctx.EffectLabeled("acme: account", func() cordis.Effect {
		withdraw, err := accounts.Register(McpAccountRegistration{Server: "acme", PackageName: "@acme/connector", Copy: fixtureCopy()})
		if failure = err; err != nil {
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(withdraw)}
	})
	if err != nil {
		return err
	}
	return failure
}

func TestWithdrawsAccountWhenServiceUnloads(t *testing.T) {
	root, _, accounts, fiber := bootRegistry(t)
	if _, err := root.Plugin(connectorPlugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := first(t, accounts).Accounts; len(got) != 1 || got[0].Key != "mcp:acme" {
		t.Fatalf("%+v", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("service still live")
	}
	if got := first(t, accounts).Accounts; len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}
