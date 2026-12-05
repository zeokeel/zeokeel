// Port of DSH packages/client/connection/src/authentication.ts.
//
// Ordered credential verification, independent of Connection's transport and
// source policy.

package connection

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// AuthenticationServiceName is the Cordis service key of the verifier
// registry.
const AuthenticationServiceName = "connection.authentication"

// AuthenticationKey resolves `connection.authentication`.
var AuthenticationKey = cordis.NewServiceKey[*ConnectionAuthentication](AuthenticationServiceName)

type providerEntry struct{ provider AuthenticationProvider }

// ConnectionAuthentication is the credential verifier registry whose
// registrations belong to the calling plugin.
type ConnectionAuthentication struct {
	owner     cordis.Context
	mu        sync.Mutex
	providers []*providerEntry
	disposed  bool
}

// NewConnectionAuthentication creates the registry owned by ctx and provides
// it as `connection.authentication`.
func NewConnectionAuthentication(ctx cordis.Context) (*ConnectionAuthentication, error) {
	authentication := &ConnectionAuthentication{owner: ctx}
	if _, err := ctx.EffectLabeled("client-connection: authentication registry", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			authentication.mu.Lock()
			authentication.disposed = true
			authentication.providers = nil
			authentication.mu.Unlock()
		})}
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Provide(AuthenticationKey, authentication); err != nil {
		return nil, err
	}
	return authentication, nil
}

func (a *ConnectionAuthentication) ownerLive() bool {
	fiber := a.owner.Fiber()
	if fiber == nil {
		return false
	}
	_, live := fiber.UID()
	return live
}

// Register adds a credential verifier after the existing registrations. The
// returned func withdraws it; owner's scope also withdraws it on unload.
func (a *ConnectionAuthentication) Register(owner cordis.Context, provider AuthenticationProvider) (func(), error) {
	entry := &providerEntry{provider: provider}
	remove := func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for i, candidate := range a.providers {
			if candidate == entry {
				a.providers = append(a.providers[:i:i], a.providers[i+1:]...)
				return
			}
		}
	}
	var registerErr error
	disposer, err := owner.EffectLabeled("client-connection: authentication provider", func() cordis.Effect {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.disposed || !a.ownerLive() {
			registerErr = errors.New("connection: authentication registry is disposed")
			return nil
		}
		a.providers = append(a.providers, entry)
		return cordis.Effect{cordis.CleanupOf(remove)}
	})
	if err == nil {
		err = registerErr
	}
	if err != nil {
		if disposer != nil {
			disposer.Dispose()
		}
		return nil, err
	}
	return disposer.Dispose, nil
}

func (a *ConnectionAuthentication) has(entry *providerEntry) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, candidate := range a.providers {
		if candidate == entry {
			return true
		}
	}
	return false
}

func (a *ConnectionAuthentication) unavailable(request *ConnectionTrustRequest) bool {
	a.mu.Lock()
	disposed := a.disposed
	a.mu.Unlock()
	return disposed || !a.ownerLive() ||
		(request.Signal != nil && request.Signal.Err() != nil) ||
		(request.Socket != nil && request.Socket.Destroyed())
}

// Authenticate verifies credentials without applying an HTTP response or
// source policy: the first live Peer, 401 if no provider accepts, or 503 when
// verification failed without success.
func (a *ConnectionAuthentication) Authenticate(request *ConnectionTrustRequest) PeerAdmission {
	if a.unavailable(request) {
		return PeerAdmission{Rejection: http.StatusUnauthorized}
	}
	a.mu.Lock()
	providers := append([]*providerEntry(nil), a.providers...)
	a.mu.Unlock()
	failed := false
	for _, entry := range providers {
		if !a.has(entry) {
			continue
		}
		peer, failure := verify(entry.provider, request)
		if failure != nil {
			a.owner.Logger().Warn(fmt.Sprintf("Connection authentication provider failed %v", failure), nil)
			failed = true
		}
		// Verification may reenter and dispose the owner.
		if a.unavailable(request) {
			return PeerAdmission{Rejection: http.StatusUnauthorized}
		}
		if a.has(entry) && peer != nil && (peer.Signal() == nil || peer.Signal().Err() == nil) {
			return PeerAdmission{Peer: peer}
		}
	}
	if failed {
		return PeerAdmission{Rejection: http.StatusServiceUnavailable}
	}
	return PeerAdmission{Rejection: http.StatusUnauthorized}
}

func verify(provider AuthenticationProvider, request *ConnectionTrustRequest) (peer PeerScope, failure any) {
	defer func() {
		if recovered := recover(); recovered != nil {
			peer, failure = nil, recovered
		}
	}()
	return provider.Authenticate(request), nil
}
