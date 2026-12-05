// The static-descriptor layer (static.go): a declared endpoint is claimed only
// when the package has a mounted Loader row in this root — DSH's "the
// descriptor enters `typert.local` with the module graph" — and then answers
// `gateway/service-unavailable` while its Service is not active
// (packages/api/gateway/src/index.ts). A declared package with no row in the
// root is not claimed at all, so the transport answers its plain 404 like DSH.

package gateway

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// The two fixture packages: one has a Loader row in the test root, the other
// is linked into the binary but never mounted.
const (
	rowScopedPackage = "@zeokeel/test-static/row"
	unmountedPackage = "@zeokeel/test-static/absent"
)

// pendingRowPlugin is the row's implementation: it waits for a service that
// never arrives, so the row is mounted but its fiber stays Pending.
type pendingRowPlugin struct{}

func (pendingRowPlugin) Name() string                                { return rowScopedPackage }
func (pendingRowPlugin) Inject() []string                            { return []string{"absentRowService"} }
func (pendingRowPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// declaredProbeArgs is the probe's argument struct.
type declaredProbeArgs struct {
	// Text is the probe payload.
	Text string `remote:"text"`
}

// probeService is the receiver a live probe resolves.
type probeService struct{}

// Echo returns the probe payload.
func (*probeService) Echo(text string) string { return text }

// declareProbes publishes both fixture packages' surfaces at "package load".
func declareProbes() {
	Declare(rowScopedPackage, Unary("staticProbe", "ping", func(inv *Invocation, args declaredProbeArgs) (string, error) {
		return MustReceiver[*probeService](inv).Echo(args.Text), nil
	}, WithService("staticProbeService")))
	Declare(unmountedPackage, Unary("staticAbsent", "ping", func(inv *Invocation, args declaredProbeArgs) (string, error) {
		return MustReceiver[*probeService](inv).Echo(args.Text), nil
	}, WithService("staticProbeService")))
}

// composeRowScoped mounts a Loader whose only row is rowScopedPackage.
func composeRowScoped(t *testing.T) *gatewayHarness {
	t.Helper()
	return composeGateway(t, composeOptions{register: func(ctx cordis.Context) error {
		l, _, err := loader.Start(ctx, loader.Options{
			Lookup: func(name string) (registry.Factory, bool) {
				if name != rowScopedPackage {
					return nil, false
				}
				return func() cordis.Plugin { return pendingRowPlugin{} }, true
			},
		})
		if err != nil {
			return err
		}
		return l.Mount([]loader.EntryOptions{{"name": rowScopedPackage}})
	}})
}

// TestDeclaredPackageWithItsRowAndNoServiceAnswersServiceUnavailable is the
// DSH contract: the row is mounted (Pending), so the endpoint is known and the
// Gateway fails while resolving the receiver.
func TestDeclaredPackageWithItsRowAndNoServiceAnswersServiceUnavailable(t *testing.T) {
	declareProbes()
	h := composeRowScoped(t)
	got := h.call(t, "owner", "staticProbe/ping", `{"text":"hi"}`)
	want := `{"type":"server-response","rpcId":"rpc-1","result":{"ok":false,"error":{"code":"gateway/service-unavailable",` +
		`"message":"typert gateway: staticProbe/ping: active Service \"staticProbeService\" is unavailable",` +
		`"details":{"endpoint":"staticProbe/ping"}}}}`
	if got.status != 200 || got.body != want {
		t.Fatalf("got %d %s\nwant %s", got.status, got.body, want)
	}
}

// TestDeclaredPackageWithoutItsRowFallsThroughToConnection404 is the other
// half: a package the root never mounted is not claimed, so the transport's
// plain `not found` comes back — DSH answers 404 for a namespace whose package
// is not in the Host graph.
func TestDeclaredPackageWithoutItsRowFallsThroughToConnection404(t *testing.T) {
	declareProbes()
	h := composeRowScoped(t)
	got := h.call(t, "owner", "staticAbsent/ping", `{"text":"hi"}`)
	if got.status != 404 || got.body != "not found" || got.header.Get("Content-Type") != "text/plain;charset=UTF-8" {
		t.Fatalf("got %d %q %q", got.status, got.body, got.header.Get("Content-Type"))
	}
	// The Gateway reports the same endpoint as invocation-unavailable when
	// called directly, i.e. it is not part of the declared surface here.
	_, err := h.gateway.Invoke(InvokeRemoteRequest{
		Namespace: "staticAbsent", Method: "ping",
		Peer: h.auth.peer(h.root, mustConnection(t, h), "owner"),
	})
	if remote := RemoteErrorOf(err); remote == nil || remote.Code != CodeInvocationUnavailable {
		t.Fatalf("got %v", err)
	}
}

// TestDeclaredPackageDispatchesToItsLiveReceiver keeps the live half intact:
// with the service provided, the declared handler runs.
func TestDeclaredPackageDispatchesToItsLiveReceiver(t *testing.T) {
	declareProbes()
	h := composeRowScoped(t)
	key := cordis.NewServiceKey[*probeService]("staticProbeService")
	if _, err := h.root.Provide(key, &probeService{}); err != nil {
		t.Fatal(err)
	}
	got := h.call(t, "owner", "staticProbe/ping", `{"text":"hi"}`)
	if got.status != 200 || !strings.Contains(got.body, `"value":"hi"`) {
		t.Fatalf("got %d %s", got.status, got.body)
	}
}

// TestDeclareRejectsADuplicateEndpoint keeps declarations a compile-time
// assembly fact.
func TestDeclareRejectsADuplicateEndpoint(t *testing.T) {
	Declare(rowScopedPackage, Unary("staticProbe", "once", func(*Invocation, noArgs) (Void, error) {
		return Void{}, nil
	}, WithService("staticProbeService")))
	defer func() {
		if recover() == nil {
			t.Fatal("a second declaration of the same endpoint must panic")
		}
	}()
	Declare("gateway-static-test-other", Unary("staticProbe", "once", func(*Invocation, noArgs) (Void, error) {
		return Void{}, nil
	}, WithService("staticProbeService")))
}
