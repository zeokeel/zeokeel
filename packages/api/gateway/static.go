// Go-only layer standing in for the static half of DSH's Typert reflection:
// the generated strict descriptors of a package's `./typert` artifact.
//
// In DSH those descriptors are values, not registrations tied to an
// activation: `typert-loader` registers a package's descriptors into
// `ctx.typert.local` as soon as the Loader entry mounts, so a Service whose
// activation is still pending (a missing inject, e.g. a broken workspace root
// keeping `session-controller` pending) is nevertheless a *known endpoint* —
// the Gateway then fails while resolving the receiver and answers
// `gateway/service-unavailable` (packages/api/gateway/src/index.ts, the
// `active Service "…" is unavailable` throw).
//
// Go has no module-level descriptor artifact, so each feature package declares
// its Remote surface once, at package load, with Declare. That table is the
// descriptor half; the receiver half stays dynamic — Receiver/MustReceiver
// resolve it from the invocation's Context at call time — so declaring a method
// never requires its service to be live.
//
// See PARITY.md ("static descriptors").

package gateway

import (
	"fmt"
	"sync"
)

// inventoryEntry is one declared endpoint: its normalized descriptor metadata
// plus the package that declared it.
type inventoryEntry struct {
	pkg    string
	method *Method
}

var (
	inventoryMu    sync.RWMutex
	inventoryTable = map[string]inventoryEntry{}
)

// Declare publishes one package's Remote descriptors at package load (DSH:
// the `./typert` manifest entering the descriptor table with the module
// graph). Declaring an endpoint twice is a compile-time assembly error and
// panics, except when the same package re-declares one identical method.
//
// The methods carry their callable handlers already; those handlers resolve
// their receiver from the Invocation (see MustReceiver), so a declared endpoint
// is dispatchable (or fails `gateway/service-unavailable`) whether or not its
// owning service is live.
func Declare(pkg string, methods ...Method) {
	inventoryMu.Lock()
	defer inventoryMu.Unlock()
	for _, method := range methods {
		normalized, err := normalizeMethod(method)
		if err != nil {
			panic("gateway: " + pkg + ": " + err.Error())
		}
		endpoint := normalized.Endpoint()
		if normalized.Service == "" {
			panic(fmt.Sprintf("gateway: %s declares %q without an owning Service", pkg, endpoint))
		}
		if existing, duplicate := inventoryTable[endpoint]; duplicate {
			if existing.pkg == pkg && sameDescriptor(existing.method, normalized) {
				continue
			}
			panic(fmt.Sprintf("gateway: %s declares %q, already declared by %s", pkg, endpoint, existing.pkg))
		}
		inventoryTable[endpoint] = inventoryEntry{pkg: pkg, method: normalized}
	}
}

// declaredMethod returns the statically declared method of endpoint and the
// package that declared it.
func declaredMethod(endpoint string) (*Method, string, bool) {
	inventoryMu.RLock()
	defer inventoryMu.RUnlock()
	entry, ok := inventoryTable[endpoint]
	if !ok {
		return nil, "", false
	}
	return entry.method, entry.pkg, true
}

// sameDescriptor reports whether two normalized methods describe the same wire
// shape. Re-declaration by the same package is only tolerated when it adds
// nothing.
func sameDescriptor(a, b *Method) bool {
	if a == b {
		return true
	}
	if a.Service != b.Service || a.Namespace != b.Namespace || a.Method != b.Method ||
		a.Mode != b.Mode || a.Scope != b.Scope || a.Cancellation != b.Cancellation {
		return false
	}
	if len(a.Params) != len(b.Params) {
		return false
	}
	for i := range a.Params {
		if a.Params[i].Name != b.Params[i].Name || a.Params[i].Wire != b.Params[i].Wire ||
			a.Params[i].Lookup != b.Params[i].Lookup || a.Params[i].Optional != b.Params[i].Optional {
			return false
		}
	}
	return true
}

// Receiver resolves the invocation's owning Cordis service as S. The Gateway
// already refused the call when the service is absent (`gateway/
// service-unavailable`), so a failure here is a descriptor/handler mismatch
// and is reported as such rather than as a missing service.
func Receiver[S any](invocation *Invocation) (S, error) {
	var zero S
	if invocation == nil {
		return zero, fmt.Errorf("typert gateway: no invocation")
	}
	service := invocation.Service
	if service == "" {
		return zero, fmt.Errorf("typert gateway: %s: the descriptor names no Service", invocation.Endpoint())
	}
	value, ok := invocation.Ctx.GetNamed(service)
	if !ok || value == nil {
		return zero, newGatewayError(CodeServiceUnavailable, invocation.Endpoint(),
			fmt.Sprintf("active Service %s is unavailable", jsonQuote(service)), nil, "")
	}
	receiver, ok := value.(S)
	if !ok {
		return zero, newGatewayError(CodeProviderMismatch, invocation.Endpoint(),
			fmt.Sprintf("active Service %s resolved %T, not the declared receiver", jsonQuote(service), value), nil, "")
	}
	return receiver, nil
}

// MustReceiver is Receiver for handlers that cannot fail: the Gateway refused
// the call before invoking a handler whose Service is absent, so a missing or
// mistyped receiver here is a descriptor/handler mismatch. A panic is turned
// into an error by both carriers (invokePrepared, startMethodStream).
func MustReceiver[S any](invocation *Invocation) S {
	receiver, err := Receiver[S](invocation)
	if err != nil {
		panic(err)
	}
	return receiver
}
