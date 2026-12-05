// Port of DSH packages/api/remote-access/tests/remote-access.host.spec.ts
// (selected cases) plus `remoteAccess/follow` end to end through the Gateway.

package remoteaccess

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

var guest = Principal{Kind: "guest"}

var (
	reader = &RemoteAccessRole{Name: "reader", Resource: "session", Actions: []string{"session/read", "event:session/changed"}}
	writer = &RemoteAccessRole{Name: "writer", Resource: "session", Actions: []string{"session/write"}}
	s1     = RemoteAccessResource{Kind: "session", ID: "s1"}
	s2     = RemoteAccessResource{Kind: "session", ID: "s2"}
)

type policyFunc struct {
	bindings func(Principal) ([]RemoteAccessBinding, error)
	explain  func(RemoteAccessRequest) (string, error)
}

func (p policyFunc) Bindings(principal Principal) ([]RemoteAccessBinding, error) {
	return p.bindings(principal)
}

type explainingPolicy struct{ policyFunc }

func (p explainingPolicy) Explain(request RemoteAccessRequest) (string, error) {
	return p.explain(request)
}

func fixed(bindings ...RemoteAccessBinding) policyFunc {
	return policyFunc{bindings: func(Principal) ([]RemoteAccessBinding, error) { return bindings, nil }}
}

func mount(t *testing.T) (cordis.Context, *RemoteAccessService) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	service, ok := root.Get(Key)
	if !ok {
		t.Fatal("remoteAccess not provided")
	}
	return root, service
}

func request(action string, resources ...RemoteAccessResource) RemoteAccessRequest {
	return RemoteAccessRequest{Principal: guest, Action: action, Resources: resources}
}

func TestRegistrations(t *testing.T) {
	root, service := mount(t)
	dispose, err := service.RegisterPolicy(root, "guest", fixed(RemoteAccessBinding{Role: reader, Resource: s1}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.RegisterPolicy(root, "guest", fixed()); err == nil || err.Error() != `remote access: principal kind "guest" already has a policy` {
		t.Fatalf("%v", err)
	}
	if got := service.Decide(request("session/read", s1)); got != allow {
		t.Fatal(got)
	}
	dispose()
	if got := service.Decide(request("session/read", s1)); got != noAllow {
		t.Fatal(got)
	}
	// The gateway sees the same entry through its interface key.
	if policy, ok := root.Get(gateway.RemoteAccessKey); !ok || policy == nil {
		t.Fatal("gateway key")
	}
}

func TestDecide(t *testing.T) {
	root, service := mount(t)
	owner := RemoteAccessRequest{Principal: protocol.OwnerPrincipal(), Action: "x/y"}
	if service.Decide(owner) != allow || service.Decide(request("x/y", s1)) != noAllow {
		t.Fatal("owner / no policy")
	}
	if service.Decide(request("remoteAccess/follow")) != allow {
		t.Fatal("follow")
	}
	refusing := func(ConditionRequest) (RemoteAccessDecision, error) {
		return RemoteAccessDecision{Kind: "deny", Reason: "read-only"}, nil
	}
	_, _ = service.RegisterPolicy(root, "guest", explainingPolicy{policyFunc{
		bindings: func(Principal) ([]RemoteAccessBinding, error) {
			return []RemoteAccessBinding{
				{Role: reader, Resource: s1},
				{Role: writer, Resource: s1, Condition: refusing},
				{Role: reader, Resource: s2},
			}, nil
		},
		explain: func(r RemoteAccessRequest) (string, error) {
			if r.Action == "session/delete" {
				return "explained", nil
			}
			return "", nil
		},
	}})
	cases := []struct {
		request RemoteAccessRequest
		want    RemoteAccessDecision
	}{
		{request("session/read", s1), allow},
		{request("session/read", s1, s2), allow},
		{request("session/write", s1), RemoteAccessDecision{Kind: "deny", Reason: "read-only"}},
		{request("session/write", s2), noAllow},
		{request("session/delete", s1), RemoteAccessDecision{Kind: "deny", Reason: "explained"}},
		{request("session/read", s1, RemoteAccessResource{Kind: "session", ID: "s3"}), noAllow},
	}
	for _, c := range cases {
		if got := service.Decide(c.request); got != c.want {
			t.Errorf("%v: got %v want %v", c.request, got, c.want)
		}
	}
}

func TestPolicyFailure(t *testing.T) {
	root, service := mount(t)
	_, _ = service.RegisterPolicy(root, "guest", policyFunc{bindings: func(Principal) ([]RemoteAccessBinding, error) {
		return nil, errors.New("boom")
	}})
	if got := service.Decide(request("session/read", s1)); got != policyFailed {
		t.Fatal(got)
	}
	if got := service.SnapshotFor(guest); mustJSON(t, got) != `{"type":"baseline","owner":false,"grants":[]}` {
		t.Fatal(mustJSON(t, got))
	}
	root2, panicking := mount(t)
	_, _ = panicking.RegisterPolicy(root2, "guest", fixed(RemoteAccessBinding{Role: reader, Resource: s1, Condition: func(ConditionRequest) (RemoteAccessDecision, error) {
		panic("condition")
	}}))
	if got := panicking.Decide(request("session/read", s1)); got != policyFailed {
		t.Fatal(got)
	}
}

type peer struct{ principal Principal }

func (p peer) ID() protocol.PeerID     { return "p" }
func (p peer) Ctx() cordis.Context     { return cordis.Context{} }
func (p peer) Principal() Principal    { return p.principal }
func (p peer) Signal() context.Context { return context.Background() }
func (p peer) Interactions() string    { return "none" }
func (p peer) Dispose() error          { return nil }

func TestAllowsAndSnapshots(t *testing.T) {
	root, service := mount(t)
	_, _ = service.RegisterPolicy(root, "guest", fixed(
		RemoteAccessBinding{Role: reader, Resource: s1},
		RemoteAccessBinding{Role: writer, Resource: s1},
		RemoteAccessBinding{Role: writer, Resource: s2, Condition: func(ConditionRequest) (RemoteAccessDecision, error) {
			return RemoteAccessDecision{Kind: "deny", Reason: "no"}, nil
		}},
	))
	invocation := &gateway.Invocation{Request: gateway.InvocationRequest{Namespace: "session", Method: "read"}, Peer: peer{guest}}
	if !service.Allows(invocation, s1) || service.Allows(invocation, s2) || !service.Allows(nil, s2) {
		t.Fatal("allows")
	}
	if got := mustJSON(t, service.SnapshotFor(protocol.OwnerPrincipal())); got != `{"type":"baseline","owner":true}` {
		t.Fatal(got)
	}
	want := `{"type":"baseline","owner":false,"grants":[{"resource":{"kind":"session","id":"s1"},"actions":["session/read","session/write"]}]}`
	if got := mustJSON(t, service.SnapshotFor(guest)); got != want {
		t.Fatal(got)
	}
	table := &webserver.IndexInjectionTable{}
	root.Emit(webserver.EventIndexInject, table, webserver.PeerScope(peer{guest}))
	if len(table.Rows) != 0 {
		// webServer is not mounted: the listener is injected only with it.
		t.Fatalf("rows without webServer: %v", table.Rows)
	}
}

func TestFollowNonOwner(t *testing.T) {
	root, service := mount(t)
	var roles atomic.Value
	roles.Store([]RemoteAccessBinding{{Role: reader, Resource: s1}})
	current := func() []RemoteAccessBinding { return roles.Load().([]RemoteAccessBinding) }
	_, _ = service.RegisterPolicy(root, "guest", policyFunc{bindings: func(Principal) ([]RemoteAccessBinding, error) { return current(), nil }})
	signal, cancel := context.WithCancel(context.Background())
	frames := make(chan string, 16)
	done := make(chan error, 1)
	invocation := &gateway.Invocation{Peer: peer{guest}, Signal: signal}
	go func() {
		done <- service.Follow(invocation, func(frame RemoteAccessFrame) error {
			data, _ := json.Marshal(frame)
			frames <- string(data)
			return nil
		})
	}()
	next := func() string {
		select {
		case frame := <-frames:
			return frame
		case <-time.After(5 * time.Second):
			t.Fatal("no frame")
			return ""
		}
	}
	if got := next(); got != `{"type":"baseline","owner":false,"grants":[{"resource":{"kind":"session","id":"s1"},"actions":["session/read"]}]}` {
		t.Fatal(got)
	}
	roles.Store([]RemoteAccessBinding{{Role: writer, Resource: s2}})
	service.Invalidate(&guest)
	if got := next(); got != `{"type":"upsert","grant":{"resource":{"kind":"session","id":"s2"},"actions":["session/write"]}}` {
		t.Fatal(got)
	}
	if got := next(); got != `{"type":"remove","resource":{"kind":"session","id":"s1"}}` {
		t.Fatal(got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestE2EFollowOwnerBaseline(t *testing.T) {
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: Plugin{}})
	mux := h.Dial(t)
	// Reference trace (testdata/dsh/boot-empty-home.ndjson seq 18/22).
	mux.Open("f6995a67-e715-4d8f-aaed-7590912588db", "remoteAccess/follow", `{}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"f6995a67-e715-4d8f-aaed-7590912588db","value":{"type":"baseline","owner":true}}` {
		t.Fatal(got)
	}
	// The index carries the same baseline for the owner page.
	server, _ := h.Root.Get(webserver.Key)
	rows := server.CollectIndexInjections(nil)
	found := false
	for _, row := range rows {
		if row.Name == RemoteAccessSnapshotKey && mustJSON(t, row.Value) == `{"type":"baseline","owner":true}` {
			found = true
		}
	}
	if !found {
		t.Fatalf("index rows %v", rows)
	}
	// The baseline is the last injected row, which is where DSH's row falls
	// (its listener runs after the boot rows; this port orders it explicitly).
	if last := rows[len(rows)-1]; last.Name != RemoteAccessSnapshotKey {
		t.Fatalf("baseline row is not last: %v", rows)
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
