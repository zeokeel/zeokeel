// Port of DSH packages/client/connection/tests/authentication.host.spec.ts.

package connection

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func authSetup(t *testing.T) (cordis.Context, *HostConnectionService, *ConnectionAuthentication) {
	t.Helper()
	ctx := newRoot(t)
	authentication := ok[*ConnectionAuthentication](t)(NewConnectionAuthentication(ctx))
	connection := ok[*HostConnectionService](t)(NewHostConnectionService(ctx, nil))
	return ctx, connection, authentication
}

func localRequest() *ConnectionTrustRequest {
	return &ConnectionTrustRequest{Headers: http.Header{"Host": {"localhost"}}}
}

func ownerPeer(t *testing.T, ctx cordis.Context, connection *HostConnectionService) PeerScope {
	t.Helper()
	return ok[PeerScope](t)(connection.CreatePeer(ctx, PeerOptions{Principal: OwnerPrincipal()}))
}

func provider(f func() PeerScope) AuthenticationProvider {
	return AuthenticationProviderFunc(func(*ConnectionTrustRequest) PeerScope { return f() })
}

func register(t *testing.T, ctx cordis.Context, authentication *ConnectionAuthentication, p AuthenticationProvider) func() {
	t.Helper()
	return ok[func()](t)(authentication.Register(ctx, p))
}

func expectAdmission(t *testing.T, got PeerAdmission, peer PeerScope, rejection int) {
	t.Helper()
	if got.Peer != peer || got.Rejection != rejection {
		t.Fatalf("got %+v, want peer %v rejection %d", got, peer, rejection)
	}
}

func TestAuthRequiresWebServerForRPCChannel(t *testing.T) {
	ctx, connection, _ := authSetup(t)
	_, err := connection.HandleRPC(ctx, "/custom", func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
		return Success(JSONNull), nil
	})
	if err == nil || !strings.Contains(err.Error(), "RPC channels require a WebServer") {
		t.Fatalf("got %v", err)
	}
}

func TestAuthTakesFirstLivePeer(t *testing.T) {
	ctx, connection, authentication := authSetup(t)
	first, second := ownerPeer(t, ctx, connection), ownerPeer(t, ctx, connection)
	calls := 0
	register(t, ctx, authentication, provider(func() PeerScope { calls++; return nil }))
	register(t, ctx, authentication, provider(func() PeerScope { return first }))
	register(t, ctx, authentication, provider(func() PeerScope { panic("should not run") }))
	expectAdmission(t, authentication.Authenticate(localRequest()), first, 0)
	expectAdmission(t, authentication.Authenticate(localRequest()), first, 0)
	if calls != 2 || first == second {
		t.Fatalf("calls %d", calls)
	}
}

func TestAuthContinuesAfterFailureAndRemovesRegistration(t *testing.T) {
	ctx, connection, authentication := authSetup(t)
	peer := ownerPeer(t, ctx, connection)
	register(t, ctx, authentication, provider(func() PeerScope { panic(errors.New("unavailable")) }))
	remove := register(t, ctx, authentication, provider(func() PeerScope { return peer }))
	expectAdmission(t, authentication.Authenticate(localRequest()), peer, 0)
	remove()
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 503)
}

func TestAuthRejectsCancelledRequestAndSkipsDisposedPeers(t *testing.T) {
	ctx, connection, authentication := authSetup(t)
	peer := ownerPeer(t, ctx, connection)
	calls := 0
	register(t, ctx, authentication, provider(func() PeerScope { calls++; return peer }))
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	request := localRequest()
	request.Signal = cancelled
	expectAdmission(t, authentication.Authenticate(request), nil, 401)
	if calls != 0 {
		t.Fatalf("calls %d", calls)
	}
	_ = peer.Dispose()
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 401)
}

func TestAuthWithdrawsRegistrationsWithPluginScope(t *testing.T) {
	ctx, connection, authentication := authSetup(t)
	peer := ownerPeer(t, ctx, connection)
	fiber := plugin(t, ctx, funcPlugin{inject: []string{ServiceName, AuthenticationServiceName}, apply: func(scope cordis.Context) error {
		service, _ := scope.Get(AuthenticationKey)
		_, err := service.Register(scope, provider(func() PeerScope { return peer }))
		return err
	}}, nil)
	expectAdmission(t, authentication.Authenticate(localRequest()), peer, 0)
	_ = fiber.Dispose()
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 401)
	if peer.Signal().Err() != nil {
		t.Fatal("separately owned Peer was disposed")
	}
}

func TestAuthSkipsProviderWithdrawnByEarlierVerifier(t *testing.T) {
	ctx, connection, authentication := authSetup(t)
	peer := ownerPeer(t, ctx, connection)
	var remove func()
	register(t, ctx, authentication, provider(func() PeerScope { remove(); return nil }))
	var called atomic.Bool
	remove = register(t, ctx, authentication, provider(func() PeerScope { called.Store(true); return peer }))
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 401)
	if called.Load() {
		t.Fatal("withdrawn provider ran")
	}
}

type socketState struct{ destroyed bool }

func (s *socketState) Destroyed() bool { return s.destroyed }

func TestAuthRejectsRequestEndingInsideVerification(t *testing.T) {
	for _, ended := range []string{"request", "socket"} {
		t.Run(ended, func(t *testing.T) {
			ctx, connection, authentication := authSetup(t)
			peer := ownerPeer(t, ctx, connection)
			signal, cancel := context.WithCancel(context.Background())
			socket := &socketState{}
			register(t, ctx, authentication, provider(func() PeerScope {
				if ended == "request" {
					cancel()
				} else {
					socket.destroyed = true
				}
				return peer
			}))
			request := localRequest()
			request.Signal, request.Socket = signal, socket
			expectAdmission(t, authentication.Authenticate(request), nil, 401)
			if peer.Signal().Err() != nil {
				t.Fatal("Peer disposed")
			}
		})
	}
}

func TestAuthRejectsNewWorkAfterOwnerUnloads(t *testing.T) {
	ctx := newRoot(t)
	fiber := plugin(t, ctx, funcPlugin{apply: func(owner cordis.Context) error {
		if _, err := NewConnectionAuthentication(owner); err != nil {
			return err
		}
		_, err := NewHostConnectionService(owner, nil)
		return err
	}}, nil)
	connection, _ := ctx.Get(Key)
	authentication, _ := ctx.Get(AuthenticationKey)
	peer := ownerPeer(t, ctx, connection)
	register(t, ctx, authentication, provider(func() PeerScope { return peer }))
	_ = fiber.Dispose()
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 401)
	expectAdmission(t, connection.Admit(localRequest()), nil, 401)
	if _, err := connection.CreatePeer(ctx, PeerOptions{Principal: OwnerPrincipal()}); err == nil || !strings.Contains(err.Error(), "cannot create a Peer after disposal") {
		t.Fatalf("CreatePeer: %v", err)
	}
	if _, err := authentication.Register(ctx, provider(func() PeerScope { return peer })); err == nil || !strings.Contains(err.Error(), "authentication registry is disposed") {
		t.Fatalf("Register: %v", err)
	}
}

func TestAuthIgnoresProviderWithdrawnDuringOwnVerification(t *testing.T) {
	ctx, connection, authentication := authSetup(t)
	peer := ownerPeer(t, ctx, connection)
	var remove func()
	remove = register(t, ctx, authentication, provider(func() PeerScope { remove(); return peer }))
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 401)
}

func TestAuthWithoutConnectionTransport(t *testing.T) {
	ctx := newRoot(t)
	authentication := ok[*ConnectionAuthentication](t)(NewConnectionAuthentication(ctx))
	peer := ok[*Peer](t)(NewPeer(ctx, PeerOptions{Principal: OwnerPrincipal()}))
	register(t, ctx, authentication, provider(func() PeerScope { return peer }))
	if _, found := ctx.GetNamed("connectionAuthentication"); found {
		t.Fatal("camel-case alias provided")
	}
	if _, found := ctx.GetNamed(ServiceName); found {
		t.Fatal("connection provided")
	}
	if _, found := ctx.GetNamed(AuthenticationServiceName); !found {
		t.Fatal("connection.authentication missing")
	}
	expectAdmission(t, authentication.Authenticate(&ConnectionTrustRequest{Headers: http.Header{}}), peer, 0)
}

func TestAuthRefusesAdmissionWhenOwnerDisposedInsideVerification(t *testing.T) {
	ctx := newRoot(t)
	fiber := plugin(t, ctx, funcPlugin{apply: func(owner cordis.Context) error {
		_, err := NewConnectionAuthentication(owner)
		return err
	}}, nil)
	authentication, _ := ctx.Get(AuthenticationKey)
	peer := ok[*Peer](t)(NewPeer(ctx, PeerOptions{Principal: OwnerPrincipal()}))
	register(t, ctx, authentication, provider(func() PeerScope {
		_ = fiber.Dispose()
		return peer
	}))
	expectAdmission(t, authentication.Authenticate(localRequest()), nil, 401)
	if peer.Signal().Err() != nil {
		t.Fatal("Peer disposed")
	}
}

func TestAuthWithdrawsDependentConnectionFirst(t *testing.T) {
	ctx := newRoot(t)
	service := plugin(t, ctx, funcPlugin{name: "authentication", apply: func(owner cordis.Context) error {
		_, err := NewConnectionAuthentication(owner)
		return err
	}}, nil)
	plugin(t, ctx, funcPlugin{name: "consumer", inject: []string{AuthenticationServiceName}, apply: func(owner cordis.Context) error {
		_, err := NewHostConnectionService(owner, nil)
		return err
	}}, nil)
	connection, found := ctx.Get(Key)
	if !found {
		t.Fatal("connection missing")
	}
	peer := ok[*Peer](t)(NewPeer(ctx, PeerOptions{Principal: OwnerPrincipal()}))
	authentication, _ := ctx.Get(AuthenticationKey)
	register(t, ctx, authentication, provider(func() PeerScope { return peer }))
	expectAdmission(t, connection.Admit(localRequest()), peer, 0)
	_ = service.Dispose()
	if _, found := ctx.GetNamed(ServiceName); found {
		t.Fatal("connection still provided")
	}
	expectAdmission(t, connection.Admit(localRequest()), nil, 401)
}
