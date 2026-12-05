// Typed listener helpers for the `webserver/*` Events that DSH declares in
// packages/host/webserver/src/index.ts (`declare module '@deepseek-ai/cordis'`).
// Go has no declaration merging, so these wrappers fix the argument layouts;
// raw ctx.On/OnWaterfall with the Event* names works as well.

package webserver

import (
	"net/http"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// RequestMiddleware handles an HTTP request before named-route and fallback
// dispatch: it owns the response or calls next to delegate.
type RequestMiddleware func(w http.ResponseWriter, r *http.Request, next func() error) error

// UpgradeMiddleware handles an admitted upgrade before its registered
// protocol handler; peer is nil for anonymous admission. It handles the socket
// itself or calls next to delegate.
type UpgradeMiddleware func(r *http.Request, socket *UpgradeSocket, peer PeerScope, next func() error) error

// AuthorizeListener admits a matched request synchronously. Returning a nil
// admission and nil error leaves the decision to later listeners; an error
// fails the request.
type AuthorizeListener func(request *WebAuthRequest, policy WebAuthPolicy) (*WebAdmission, error)

// IndexInjectListener pushes its current rows for the page peer speaks for.
type IndexInjectListener func(table *IndexInjectionTable, peer PeerScope)

// EntryURLListener appends complete entry URLs for an advertised base URL.
type EntryURLListener func(baseURL string, entries *[]WebEntryURL)

func nextFunc(next *cordis.WaterfallNext) func() error {
	return func() error {
		err, _ := next.Next().(error)
		return err
	}
}

func peerArg(value cordis.Value) PeerScope {
	peer, _ := value.(PeerScope)
	return peer
}

// OnRequest registers a `webserver/request` middleware owned by ctx.
func OnRequest(ctx cordis.Context, middleware RequestMiddleware) (*cordis.Disposer, error) {
	return ctx.OnWaterfall(EventRequest, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		r, _ := args[0].(*http.Request)
		w, _ := args[1].(http.ResponseWriter)
		return errorValue(middleware(w, r, nextFunc(next)))
	})
}

// OnUpgrade registers a `webserver/upgrade` middleware owned by ctx.
func OnUpgrade(ctx cordis.Context, middleware UpgradeMiddleware) (*cordis.Disposer, error) {
	return ctx.OnWaterfall(EventUpgrade, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		r, _ := args[0].(*http.Request)
		socket, _ := args[1].(*UpgradeSocket)
		return errorValue(middleware(r, socket, peerArg(args[2]), nextFunc(next)))
	})
}

// OnAuthorize registers a `webserver/authorize` listener owned by ctx.
func OnAuthorize(ctx cordis.Context, listener AuthorizeListener) (*cordis.Disposer, error) {
	return ctx.On(EventAuthorize, func(args []cordis.Value) cordis.EventResult {
		request, _ := args[0].(*WebAuthRequest)
		policy, _ := args[1].(WebAuthPolicy)
		admission, err := listener(request, policy)
		if err != nil {
			return cordis.Bail(err)
		}
		if admission != nil {
			return cordis.Bail(*admission)
		}
		return cordis.Continue()
	})
}

// OnIndexInject registers a `webserver/index-inject` listener owned by ctx.
func OnIndexInject(ctx cordis.Context, listener IndexInjectListener) (*cordis.Disposer, error) {
	return ctx.On(EventIndexInject, func(args []cordis.Value) cordis.EventResult {
		if table, ok := args[0].(*IndexInjectionTable); ok {
			listener(table, peerArg(args[1]))
		}
		return cordis.Continue()
	})
}

// OnEntryURL registers a `webserver/entry-url` listener owned by ctx.
func OnEntryURL(ctx cordis.Context, listener EntryURLListener) (*cordis.Disposer, error) {
	return ctx.On(EventEntryURL, func(args []cordis.Value) cordis.EventResult {
		baseURL, _ := args[0].(string)
		if entries, ok := args[1].(*[]WebEntryURL); ok {
			listener(baseURL, entries)
		}
		return cordis.Continue()
	})
}
