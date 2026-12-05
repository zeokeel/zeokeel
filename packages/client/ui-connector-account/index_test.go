// Port of DSH packages/client/ui-connector-account/tests/registry.host.spec.ts,
// plus the Remote methods through the real Gateway.

package uiconnectoraccount

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
)

const (
	op   ConnectorOperationID = "op-1"
	next ConnectorOperationID = "op-2"
)

var copyFixture = ConnectorAccountCopy{
	Title:      map[string]any{"en": "Fixture account", "zh": "演示账号"},
	Hint:       "Shared with the terminal.",
	Activation: ConnectorAccountActivation{Title: "Connect Fixture", Body: "The plugin is on.", Connect: "Connect"},
}

type fakeSource struct {
	mu        sync.Mutex
	view      ConnectorAccountView
	listeners map[int]func()
	nextID    int
	refreshes atomic.Int32
	started   []string
	startImpl func(kind string) (ConnectorOperationID, error)
	cancelled []ConnectorOperationID
}

func newSource() *fakeSource {
	return &fakeSource{view: ConnectorAccountView{Account: "out"}, listeners: map[int]func(){}}
}

func (s *fakeSource) Snapshot() ConnectorAccountView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view
}

func (s *fakeSource) Observe(listener func()) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	s.listeners[id] = listener
	return func() { s.mu.Lock(); delete(s.listeners, id); s.mu.Unlock() }
}

func (s *fakeSource) Refresh() { s.refreshes.Add(1) }

func (s *fakeSource) Start(kind string) (ConnectorOperationID, error) {
	s.mu.Lock()
	s.started = append(s.started, kind)
	impl := s.startImpl
	s.startImpl = nil
	s.mu.Unlock()
	if impl != nil {
		return impl(kind)
	}
	return op, nil
}

func (s *fakeSource) Cancel(id ConnectorOperationID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelled = append(s.cancelled, id)
	return nil
}

func (s *fakeSource) publish(view ConnectorAccountView) {
	s.mu.Lock()
	s.view = view
	listeners := []func(){}
	for _, l := range s.listeners {
		listeners = append(listeners, l)
	}
	s.mu.Unlock()
	for _, l := range listeners {
		l()
	}
}

func (s *fakeSource) listenerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.listeners)
}

func display(view ConnectorAccountView) ConnectorAccountDisplay {
	if view.Account == "in" {
		return ConnectorAccountDisplay{Phase: PhaseConnected, Status: "Connected", Badge: "Connected", Buttons: []ConnectorAccountButton{}, Notes: []ConnectorAccountNote{}}
	}
	return ConnectorAccountDisplay{Phase: PhaseDisconnected, Status: "Not connected", Buttons: []ConnectorAccountButton{{
		Label: "Connect", Command: ConnectorAccountCommand{Kind: "start", Operation: "connect"}, Variant: "primary",
	}}, Notes: []ConnectorAccountNote{}}
}

var notice = map[string]any{"en": "Fixture connected", "zh": "演示已连接"}

func registration(key string, source *fakeSource, packageName string) ConnectorAccountRegistration {
	return ConnectorAccountRegistration{
		Key: key, PackageName: packageName, Source: source, Copy: copyFixture, Present: display,
		Operations: []ConnectorAccountOperation{{Kind: "check"}, {Kind: "connect", Notice: notice}},
	}
}

func mount(t *testing.T) (*cordis.Fiber, *ConnectorAccounts) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := cordis.Require(root, Key)
	if err != nil {
		t.Fatal(err)
	}
	return fiber, accounts
}

type stream struct {
	views  chan ConnectorAccountsView
	done   chan struct{}
	cancel context.CancelFunc
}

func watch(c *ConnectorAccounts) *stream {
	signal, cancel := context.WithCancel(context.Background())
	s := &stream{views: make(chan ConnectorAccountsView), done: make(chan struct{}), cancel: cancel}
	go func() {
		defer close(s.done)
		_ = c.Watch(signal, func(view ConnectorAccountsView) error {
			select {
			case s.views <- view:
				return nil
			case <-signal.Done():
				return signal.Err()
			}
		})
	}()
	return s
}

func (s *stream) until(t *testing.T, predicate func(ConnectorAccountsView) bool) ConnectorAccountsView {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case view := <-s.views:
			if predicate(view) {
				return view
			}
		case <-s.done:
			t.Fatal("stream ended")
		case <-timeout:
			t.Fatal("timeout")
		}
	}
}

func (s *stream) ended(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end")
	}
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPublishesAccounts(t *testing.T) {
	_, c := mount(t)
	account := newSource()
	withdraw, err := c.Register(registration("@acme/fixture", account, "@acme/fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if account.refreshes.Load() != 0 {
		t.Fatal("refreshed without a subscriber")
	}
	s := watch(c)
	first := s.until(t, func(ConnectorAccountsView) bool { return true })
	if account.refreshes.Load() != 1 {
		t.Fatal("subscriber did not check")
	}
	want := `{"accounts":[{"key":"@acme/fixture","packageName":"@acme/fixture","copy":{"title":{"en":"Fixture account","zh":"演示账号"},"hint":"Shared with the terminal.","activation":{"title":"Connect Fixture","body":"The plugin is on.","connect":"Connect"}},"display":{"phase":"disconnected","status":"Not connected","buttons":[{"label":"Connect","command":{"kind":"start","operation":"connect"},"variant":"primary"}],"notes":[]}}]}`
	if got := jsonOf(first); got != want {
		t.Fatalf("first:\n%s", got)
	}

	account.publish(ConnectorAccountView{Account: "out", Operation: &ConnectorOperation{ID: op, Kind: "connect", Phase: "authorizing", Cancellable: true, AuthorizationURL: "https://example.com/a"}})
	waiting := s.until(t, func(v ConnectorAccountsView) bool { return v.Accounts[0].Operation != nil })
	if got := jsonOf(waiting.Accounts[0].Operation); got != `{"id":"op-1","authorizationUrl":"https://example.com/a"}` {
		t.Fatal(got)
	}
	account.publish(ConnectorAccountView{Account: "out", Operation: &ConnectorOperation{ID: op, Kind: "connect", Phase: "authorizing"}})
	checking := s.until(t, func(v ConnectorAccountsView) bool {
		return v.Accounts[0].Operation != nil && v.Accounts[0].Operation.AuthorizationURL == ""
	})
	if got := jsonOf(checking.Accounts[0].Operation); got != `{"id":"op-1"}` {
		t.Fatal(got)
	}
	account.publish(ConnectorAccountView{Account: "in", Result: &ConnectorOperationResult{ID: op, Kind: "connect", Outcome: "succeeded"}})
	connected := s.until(t, func(v ConnectorAccountsView) bool { return v.Accounts[0].Result != nil })
	if connected.Accounts[0].Display.Phase != PhaseConnected || !reflect.DeepEqual(connected.Accounts[0].Result.Notice, notice) {
		t.Fatal(jsonOf(connected))
	}
	account.publish(ConnectorAccountView{Account: "out", Result: &ConnectorOperationResult{ID: op, Kind: "connect", Outcome: "failed"}})
	if got := s.until(t, func(v ConnectorAccountsView) bool { return v.Accounts[0].Display.Phase == PhaseDisconnected }); jsonOf(got.Accounts[0].Result) != `{"id":"op-1"}` {
		t.Fatal(jsonOf(got))
	}
	account.publish(ConnectorAccountView{Account: "in", Result: &ConnectorOperationResult{ID: op, Kind: "check", Outcome: "succeeded"}})
	if got := s.until(t, func(v ConnectorAccountsView) bool { return v.Accounts[0].Display.Phase == PhaseConnected }); jsonOf(got.Accounts[0].Result) != `{"id":"op-1"}` {
		t.Fatal(jsonOf(got))
	}

	withdraw()
	if got := s.until(t, func(v ConnectorAccountsView) bool { return len(v.Accounts) == 0 }); jsonOf(got) != `{"accounts":[]}` {
		t.Fatal(jsonOf(got))
	}
	withdraw()
	if account.listenerCount() != 0 {
		t.Fatal("listener kept")
	}
	s.cancel()
	s.ended(t)
}

func TestAccountWithoutPackage(t *testing.T) {
	_, c := mount(t)
	if _, err := c.Register(registration("mcp:custom", newSource(), "")); err != nil {
		t.Fatal(err)
	}
	s := watch(c)
	defer s.cancel()
	entry := s.until(t, func(ConnectorAccountsView) bool { return true }).Accounts[0]
	if strings.Contains(jsonOf(entry), "packageName") || entry.Key != "mcp:custom" {
		t.Fatal(jsonOf(entry))
	}
}

func TestChecksAccountsRegisteredWhileFollowing(t *testing.T) {
	_, c := mount(t)
	_, _ = c.Register(registration("@acme/idle", newSource(), "@acme/idle"))
	s := watch(c)
	s.until(t, func(v ConnectorAccountsView) bool { return len(v.Accounts) == 1 })
	late := newSource()
	_, _ = c.Register(registration("@acme/late", late, "@acme/late"))
	if late.refreshes.Load() != 1 {
		t.Fatal("late account not checked")
	}
	both := s.until(t, func(v ConnectorAccountsView) bool { return len(v.Accounts) == 2 })
	if both.Accounts[0].Key != "@acme/idle" || both.Accounts[1].Key != "@acme/late" {
		t.Fatal(jsonOf(both))
	}
	s.cancel()
	s.ended(t)
	after := newSource()
	_, _ = c.Register(registration("@acme/after", after, "@acme/after"))
	if after.refreshes.Load() != 0 {
		t.Fatal("checked without subscribers")
	}
}

func TestStartAndCancel(t *testing.T) {
	_, c := mount(t)
	account := newSource()
	_, _ = c.Register(registration("@acme/fixture", account, "@acme/fixture"))
	if id, err := c.Start("@acme/fixture", "connect"); err != nil || id != op || account.started[0] != "connect" {
		t.Fatal(id, err)
	}
	account.startImpl = func(string) (ConnectorOperationID, error) { return next, nil }
	if id, _ := c.Start("@acme/fixture", "connect"); id != next {
		t.Fatal(id)
	}
	if _, err := c.Start("@acme/fixture", "sign-out"); err == nil || !strings.Contains(err.Error(), "@acme/fixture has no page operation sign-out") {
		t.Fatal(err)
	}
	if _, err := c.Start("@acme/other", "connect"); err == nil || !strings.Contains(err.Error(), "@acme/other is not registered") {
		t.Fatal(err)
	}
	if err := c.Cancel("@acme/fixture", op); err != nil || account.cancelled[0] != op {
		t.Fatal(err)
	}
	if err := c.Cancel("@acme/other", op); err == nil || !strings.Contains(err.Error(), "@acme/other is not registered") {
		t.Fatal(err)
	}
}

func TestRefusesSecondAccount(t *testing.T) {
	_, c := mount(t)
	_, _ = c.Register(registration("@acme/fixture", newSource(), "@acme/fixture"))
	if _, err := c.Register(registration("@acme/fixture", newSource(), "@acme/fixture")); err == nil || !strings.Contains(err.Error(), "@acme/fixture is already registered") {
		t.Fatal(err)
	}
	if _, err := c.Register(registration("mcp:fixture", newSource(), "@acme/fixture")); err == nil || !strings.Contains(err.Error(), "@acme/fixture already has an account") {
		t.Fatal(err)
	}
	if _, err := c.Register(registration("mcp:custom", newSource(), "")); err != nil {
		t.Fatal(err)
	}
}

func TestStreamsEndOnUnload(t *testing.T) {
	fiber, c := mount(t)
	s := watch(c)
	s.until(t, func(ConnectorAccountsView) bool { return true })
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	s.ended(t)
}

func TestRemoteMethodsThroughGateway(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{gateway.Plugin{}, Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := cordis.Require(root, Key)
	account := newSource()
	_, _ = c.Register(registration("@acme/fixture", account, "@acme/fixture"))
	service, _ := cordis.Require(root, gateway.Key)
	peer, err := connection.NewPeer(root, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Invoke(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "start", Peer: peer,
		Args: map[string]json.RawMessage{"key": json.RawMessage(`"@acme/fixture"`), "operation": json.RawMessage(`"connect"`)}})
	if err != nil || jsonOf(result) != `"op-1"` {
		t.Fatal(result, err)
	}
	if _, err := service.Invoke(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "cancel", Peer: peer,
		Args: map[string]json.RawMessage{"key": json.RawMessage(`"@acme/fixture"`), "id": json.RawMessage(`"op-1"`)}}); err != nil {
		t.Fatal(err)
	}
	_, err = service.Invoke(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "start", Peer: peer,
		Args: map[string]json.RawMessage{"key": json.RawMessage(`"@acme/x"`), "operation": json.RawMessage(`"connect"`)}})
	if err == nil {
		t.Fatal("unknown account accepted")
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote, err := service.Stream(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "watch", Peer: peer, Signal: signal, Args: map[string]json.RawMessage{}})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	item, ok, err := remote.Next(signal)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got := jsonOf(item); !strings.HasPrefix(got, `{"accounts":[{"key":"@acme/fixture"`) {
		t.Fatal(got)
	}
}
