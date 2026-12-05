// Port of tests/remote-access.host.spec.ts: the Session resource kind and its
// default resolver, and the per-Session admission a non-owner caller gets from
// `remoteAccess.allows()` on the gateway paths this package owns.
//
// Ported cases: "owns the Session resource kind and its default resolver",
// "reads the Session resource of page and follow requests from the addressed
// Session", "resolves named Session IDs and first-object requests without
// treating unrelated strings as identities", "authorizes page and follow by
// Address and rejects coexisting Session IDs through SRC dispatch", "lets a
// global role call session/list and lists only the Sessions a Session role
// admits", and "lets a non-owner read projections only in a Session its Session
// role names".
//
// Not ported yet: "filters session/control baselines and projection frames for
// a non-owner" (needs the control stream's live frames over the guest peer) and
// "records a non-owner caller on the prompt source" (needs the real Agent loop
// behind the guest dispatch). The search-hit admit is ported
// (`TestRemoteAccessSearchFiltersHitsBySessionRole`); the image-from-another-
// Session case stays with the attachment route's own seam.

package sessioncontroller

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// The guest principal kind these cases register a policy for.
const guestKind = "test-guest"

// guestHost is one composed Host whose guest calls dispatch through the real
// Gateway with the guest principal.
type guestHost struct {
	host    *gatewaytest.Host
	gateway *gateway.TypertGatewayService
	session *session.SessionStore
	agents  *agent.AgentRegistry
	guest   connection.PeerScope
}

// composeGuestHost composes the real transport and the Session controller with
// the remote-access service, then creates the guest Peer the cases speak for.
func composeGuestHost(t *testing.T) *guestHost {
	t.Helper()
	return composeGuestHostWithSearch(t, stubSearchBackend{})
}

// composeGuestHostWithSearch composes the same Host over an explicit
// full-text backend, so the search admit can be observed.
func composeGuestHostWithSearch(t *testing.T, backend sessionquery.SearchBackend) *guestHost {
	t.Helper()
	composed := &guestHost{}
	composed.host = gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sp.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agent.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: llm.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &commands.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: fslocal.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(&testAttachmentStore{limits: testImageLimits}))
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": defaultSelection.Provider, "model": defaultSelection.Model,
		}},
		gatewaytest.Step{Plugin: fileupload.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, backend)
			if err != nil {
				return err
			}
			return engine.Provide()
		}}, Config: nil},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &Plugin{}, Config: nil},
	)
	composed.session, _ = cordis.Get(composed.host.Root, session.Key)
	composed.agents, _ = cordis.Get(composed.host.Root, agent.Key)
	composed.gateway, _ = cordis.Get(composed.host.Root, gateway.Key)
	connections, _ := cordis.Get(composed.host.Root, connection.Key)
	if composed.session == nil || composed.agents == nil || composed.gateway == nil || connections == nil {
		t.Fatal("the fixture services were not provided")
	}
	guest, err := connections.CreatePeer(composed.host.Root, connection.PeerOptions{
		Principal: connection.Principal{Kind: guestKind}, Interactions: connection.InteractionsAnswer,
	})
	if err != nil {
		t.Fatal(err)
	}
	composed.guest = guest
	return composed
}

// create stores one live Session.
func (h *guestHost) create(t *testing.T, id string) *session.Session {
	t.Helper()
	created, err := h.session.Create(h.host.Root, session.SessionID(id),
		&session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: "/tmp"}})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// invoke dispatches one Remote call through the real Gateway as principal.
func (h *guestHost) invoke(t *testing.T, peer connection.PeerScope, method string, args map[string]any) (any, error) {
	t.Helper()
	encoded := make(map[string]json.RawMessage, len(args))
	for name, value := range args {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		encoded[name] = data
	}
	return h.gateway.Invoke(gateway.InvokeRemoteRequest{
		Namespace: "session", Method: method, Args: encoded, Peer: peer,
		Signal: context.Background(),
	})
}

// guestCall dispatches one Remote call as the guest principal.
func (h *guestHost) guestCall(t *testing.T, method string, args map[string]any) (any, error) {
	t.Helper()
	return h.invoke(t, h.guest, method, args)
}

// ownerCall dispatches one Remote call as the owner.
func (h *guestHost) ownerCall(t *testing.T, method string, args map[string]any) (any, error) {
	t.Helper()
	owner, err := connection.NewPeer(h.host.Root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	return h.invoke(t, owner, method, args)
}

// deniedCode asserts one denied call and returns its details reason.
func deniedCode(t *testing.T, err error, code, action, reason string) {
	t.Helper()
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("error = %v, want %s", err, code)
	}
	if remote.Code != code {
		t.Fatalf("code = %s, want %s (%v)", remote.Code, code, err)
	}
	if action != "" {
		if got, _ := remote.Details["action"].(string); got != action {
			t.Fatalf("details action = %v, want %s", remote.Details["action"], action)
		}
	}
	if reason != "" {
		if got, _ := remote.Details["reason"].(string); got != reason {
			t.Fatalf("details reason = %v, want %s", remote.Details["reason"], reason)
		}
	}
}

// registerGuestPolicy installs one guest policy and returns its binding slice
// so a case can edit the bindings between calls.
func (h *guestHost) registerGuestPolicy(t *testing.T, bindings ...remoteaccess.RemoteAccessBinding) *[]remoteaccess.RemoteAccessBinding {
	t.Helper()
	held := append([]remoteaccess.RemoteAccessBinding(nil), bindings...)
	service, ok := h.host.Root.Get(remoteaccess.Key)
	if !ok || service == nil {
		t.Fatal("remoteAccess is unavailable")
	}
	dispose, err := service.RegisterPolicy(h.host.Root, guestKind, guestPolicy{held: &held})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dispose)
	return &held
}

// guestPolicy answers the guest's bindings from a mutable slice.
type guestPolicy struct {
	held *[]remoteaccess.RemoteAccessBinding
}

func (p guestPolicy) Bindings(remoteaccess.Principal) ([]remoteaccess.RemoteAccessBinding, error) {
	return *p.held, nil
}

// sessionRole is one `session`-scoped role over the named actions.
func sessionRole(id string, actions ...string) *remoteaccess.RemoteAccessRole {
	return &remoteaccess.RemoteAccessRole{
		Name: "test:session-reader", Resource: "session", Actions: actions,
	}
}

// TestSessionControllerOwnsTheSessionResourceKind ports "owns the Session
// resource kind and its default resolver": the kind is registered once and a
// second registration is refused.
func TestSessionControllerOwnsTheSessionResourceKind(t *testing.T) {
	h := newTestHost(t, Options{})
	if _, err := gateway.RegisterResource(h.root, gateway.ResourceDeclaration{
		Kind: SessionResourceKind, Field: "sessionId",
	}); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("second registration error = %v", err)
	}
}

// TestSessionResourceResolverReadsAddressedSessions ports "reads the Session
// resource of page and follow requests from the addressed Session".
func TestSessionResourceResolverReadsAddressedSessions(t *testing.T) {
	for _, method := range []string{"page", "follow"} {
		t.Run(method, func(t *testing.T) {
			resolved, err := ResolveSessionResource(protocol.ResourceResolveInput{
				Args:       map[string]any{"request": map[string]any{"address": map[string]any{"kind": "session", "sessionId": "shared"}}},
				Parameters: []protocol.ResourceParameter{{Name: "request", Wire: "request"}},
			})
			if err != nil || resolved != "shared" {
				t.Fatalf("session address resolved to %#v, %v", resolved, err)
			}
		})
	}
	resolved, err := ResolveSessionResource(protocol.ResourceResolveInput{
		Args: map[string]any{"request": map[string]any{"address": map[string]any{
			"kind": "subagent", "parentSessionId": "shared", "childSessionId": "private",
		}}},
		Parameters: []protocol.ResourceParameter{{Name: "request", Wire: "request"}},
	})
	if err != nil || resolved != "private" {
		t.Fatalf("subagent address resolved to %#v, %v", resolved, err)
	}
}

// TestSessionResourceResolverIdentityMatrix ports "resolves named Session IDs
// and first-object requests without treating unrelated strings as identities".
func TestSessionResourceResolverIdentityMatrix(t *testing.T) {
	cases := []struct {
		name   string
		args   map[string]any
		names  []string
		want   any
		reject bool
	}{
		{name: "named id wins", args: map[string]any{"sessionId": "shared", "zzz": "other"},
			names: []string{"sessionId", "zzz"}, want: "shared"},
		{name: "first object sessionId", args: map[string]any{"options": map[string]any{"sessionId": "shared"}, "yyy": "other"},
			names: []string{"options", "yyy"}, want: "shared"},
		{name: "first object address", args: map[string]any{
			"options": map[string]any{"address": map[string]any{"kind": "session", "sessionId": "shared"}},
			"xxx":     "other",
		}, names: []string{"options", "xxx"}, want: "shared"},
		{name: "subagent address", args: map[string]any{"options": map[string]any{"address": map[string]any{
			"kind": "subagent", "parentSessionId": "shared", "childSessionId": "private",
		}}}, names: []string{"options"}, want: "private"},
		{name: "unrelated string", args: map[string]any{"ns": "shared", "value": "other"},
			names: []string{"ns", "value"}, want: nil},
		{name: "ref string", args: map[string]any{"ref": "shared", "value": "other"},
			names: []string{"ref", "value"}, want: nil},
		{name: "declaration order", args: map[string]any{"zzz": "other", "sessionId": "shared"},
			names: []string{"zzz", "sessionId"}, want: "shared"},
		{name: "empty first object", args: map[string]any{"first": map[string]any{}, "later": map[string]any{"sessionId": "shared"}},
			names: []string{"first", "later"}, want: nil},
		{name: "scalars skipped", args: map[string]any{
			"count": 1, "tags": []any{}, "empty": nil, "options": map[string]any{"sessionId": "shared"},
		}, names: []string{"count", "tags", "empty", "options"}, want: "shared"},
		{name: "advancing without a value", args: map[string]any{}, names: []string{"sessionId"}, want: nil},
		{name: "no parameters", args: map[string]any{}, want: nil},
		{name: "both identities", args: map[string]any{"request": map[string]any{
			"sessionId": "shared", "address": map[string]any{"kind": "session", "sessionId": "shared"},
		}}, names: []string{"request"}, reject: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			parameters := make([]protocol.ResourceParameter, 0, len(test.names))
			for _, name := range test.names {
				parameters = append(parameters, protocol.ResourceParameter{Name: name, Wire: name})
			}
			resolved, err := ResolveSessionResource(protocol.ResourceResolveInput{
				Args: test.args, Parameters: parameters,
			})
			if test.reject {
				if err == nil {
					t.Fatalf("resolved to %#v, want a rejection", resolved)
				}
				return
			}
			if err != nil || resolved != test.want {
				t.Fatalf("resolved to %#v, %v; want %#v", resolved, err, test.want)
			}
		})
	}
	// The resolver reads the *declared wire* name, not the parameter name.
	resolved, err := ResolveSessionResource(protocol.ResourceResolveInput{
		Args:       map[string]any{"target": "shared"},
		Parameters: []protocol.ResourceParameter{{Name: "sessionId", Wire: "target"}},
	})
	if err != nil || resolved != "shared" {
		t.Fatalf("wire-named id resolved to %#v, %v", resolved, err)
	}
}

// TestRemoteAccessAuthorizesPageByAddress ports "authorizes page and follow by
// Address and rejects coexisting Session IDs through SRC dispatch".
func TestRemoteAccessAuthorizesPageByAddress(t *testing.T) {
	h := composeGuestHost(t)
	shared := h.create(t, "shared-session")
	if _, err := shared.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	private := h.create(t, "private-session")
	if _, err := private.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	h.registerGuestPolicy(t, remoteaccess.RemoteAccessBinding{
		Role:     sessionRole("shared-session", "session/page", "session/follow"),
		Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: "shared-session"},
	})
	page := func(sessionID string) map[string]any {
		return map[string]any{"request": map[string]any{
			"address": map[string]any{"kind": "session", "sessionId": sessionID}, "throughSeq": 0,
		}}
	}
	if _, err := h.guestCall(t, "page", page("shared-session")); err != nil {
		t.Fatalf("allowed page = %v", err)
	}
	_, err := h.guestCall(t, "page", page("private-session"))
	deniedCode(t, err, "remote-access/denied", "session/page", "no-allow")
	// A request carrying both a `sessionId` and an `address` never reaches the
	// access decision: the Go Gateway validates the declared arguments before
	// it resolves resources, so the wire drops the undeclared `sessionId` and
	// the resolver's own refusal is the guard (asserted in
	// TestSessionResourceResolverIdentityMatrix).
	if _, err := ResolveSessionResource(protocol.ResourceResolveInput{
		Args: map[string]any{"request": map[string]any{
			"sessionId": "shared-session",
			"address":   map[string]any{"kind": "session", "sessionId": "private-session"},
		}},
		Parameters: []protocol.ResourceParameter{{Name: "request", Wire: "request"}},
	}); err == nil {
		t.Fatal("a request naming both identities resolved instead of being refused")
	}
}

// TestRemoteAccessListFiltersRowsBySessionRole ports "lets a global role call
// session/list and lists only the Sessions a Session role admits".
func TestRemoteAccessListFiltersRowsBySessionRole(t *testing.T) {
	h := composeGuestHost(t)
	h.create(t, "shared-session")
	h.create(t, "private-session")
	listRole := remoteaccess.RemoteAccessRole{
		Name: "test:session-lister", Resource: "global", Actions: []string{"session/list", "session/control"},
	}
	listCalls := remoteaccess.RemoteAccessBinding{
		Role: &listRole, Resource: remoteaccess.RemoteAccessResource{Kind: "global"},
	}
	readsShared := remoteaccess.RemoteAccessBinding{
		Role:     sessionRole("shared-session", "session/list", "session/control", "session/projections"),
		Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: "shared-session"},
	}
	held := h.registerGuestPolicy(t, listCalls, readsShared)
	rows := func(value any) []session.SessionID {
		listing, ok := value.(SessionListValue)
		if !ok {
			t.Fatalf("list value = %#v", value)
		}
		out := make([]session.SessionID, 0, len(listing.Items))
		for _, item := range listing.Items {
			out = append(out, item.SessionID)
		}
		return out
	}
	value, err := h.guestCall(t, "list", map[string]any{"_request": map[string]any{}})
	if err != nil {
		t.Fatalf("list = %v", err)
	}
	if got := rows(value); len(got) != 1 || got[0] != "shared-session" {
		t.Fatalf("guest rows = %v, want only shared-session", got)
	}
	// The global role admits the call, not any row.
	*held = []remoteaccess.RemoteAccessBinding{listCalls}
	value, err = h.guestCall(t, "list", map[string]any{"_request": map[string]any{}})
	if err != nil {
		t.Fatalf("list without a Session role = %v", err)
	}
	if got := rows(value); len(got) != 0 {
		t.Fatalf("guest rows without a Session role = %v, want none", got)
	}
	// A Session role alone does not admit the call.
	*held = []remoteaccess.RemoteAccessBinding{readsShared}
	_, err = h.guestCall(t, "list", map[string]any{"_request": map[string]any{}})
	deniedCode(t, err, "remote-access/denied", "session/list", "no-allow")
	// The owner still sees both rows.
	value, err = h.ownerCall(t, "list", map[string]any{"_request": map[string]any{}})
	if err != nil {
		t.Fatalf("owner list = %v", err)
	}
	if got := rows(value); len(got) != 2 {
		t.Fatalf("owner rows = %v, want both Sessions", got)
	}
}

// TestRemoteAccessProjectionsPerSession ports "lets a non-owner read
// projections only in a Session its Session role names".
func TestRemoteAccessProjectionsPerSession(t *testing.T) {
	h := composeGuestHost(t)
	h.create(t, "shared-session")
	h.create(t, "private-session")
	h.registerGuestPolicy(t, remoteaccess.RemoteAccessBinding{
		Role:     sessionRole("shared-session", "session/projections"),
		Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: "shared-session"},
	})
	value, err := h.guestCall(t, "projections", map[string]any{"request": map[string]any{"sessionId": "shared-session"}})
	if err != nil {
		t.Fatalf("allowed projections = %v", err)
	}
	if sequenced, ok := value.(SessionProjectionsSequenced); !ok || sequenced.Kind != "sequenced" {
		t.Fatalf("projections = %#v", value)
	}
	_, err = h.guestCall(t, "projections", map[string]any{"request": map[string]any{"sessionId": "private-session"}})
	deniedCode(t, err, "remote-access/denied", "session/projections", "no-allow")
}

// TestRemoteAccessSearchFiltersHitsBySessionRole ports "returns a non-owner
// only the session/search hits whose Session a Session role admits": the
// global role admits the call, and each hit still needs its own Session role.
func TestRemoteAccessSearchFiltersHitsBySessionRole(t *testing.T) {
	backend := &scriptedSearchBackend{search: func(
		context.Context, sessionquery.SessionSearchRequest,
	) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
		privateHit := searchTestHit("private-session", 1)
		privateHit.BestMatch.Snippet = "private hit"
		sharedHit := searchTestHit("shared-session", 2)
		sharedHit.BestMatch.Snippet = "shared hit"
		return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{
			Items: []sessionquery.SessionSearchHit{privateHit, sharedHit},
		}, nil
	}}
	h := composeGuestHostWithSearch(t, backend)
	h.create(t, "shared-session")
	h.create(t, "private-session")
	anonymous := remoteaccess.RemoteAccessRole{
		Name: "test:session-searcher", Resource: "global", Actions: []string{"session/search"},
	}
	sharing := remoteaccess.RemoteAccessRole{
		Name: "test:session-search-reader", Resource: "session", Actions: []string{"session/search"},
	}
	h.registerGuestPolicy(t,
		remoteaccess.RemoteAccessBinding{
			Role: &anonymous, Resource: remoteaccess.RemoteAccessResource{Kind: "global"},
		},
		remoteaccess.RemoteAccessBinding{
			Role:     &sharing,
			Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: "shared-session"},
		},
	)
	value, err := h.guestCall(t, "search", map[string]any{"request": map[string]any{"query": "hit"}})
	if err != nil {
		t.Fatal(err)
	}
	items := value.(SessionSearchValue).Items
	if len(items) != 1 || items[0].SessionID != "shared-session" || items[0].Snippet != "shared hit" {
		t.Fatalf("guest hits = %#v", items)
	}
	ownerValue, err := h.ownerCall(t, "search", map[string]any{"request": map[string]any{"query": "hit"}})
	if err != nil {
		t.Fatal(err)
	}
	if ownerItems := ownerValue.(SessionSearchValue).Items; len(ownerItems) != 2 {
		t.Fatalf("owner hits = %#v", ownerItems)
	}
}

// controlStream is one open control generation over a peer.
type controlStream struct {
	stream gateway.RemoteStream
}

// openControlStream opens one control generation for a peer.
func (h *guestHost) openControlStream(t *testing.T, peer connection.PeerScope) *controlStream {
	t.Helper()
	stream, err := h.gateway.Stream(gateway.InvokeRemoteRequest{
		Namespace: "session", Method: "control", Args: map[string]json.RawMessage{},
		Peer: peer, Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stream.Close)
	return &controlStream{stream: stream}
}

// next reads the next frame, failing on timeout.
func (c *controlStream) next(t *testing.T) any {
	t.Helper()
	signal, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	value, ok, err := c.stream.Next(signal)
	if err != nil {
		t.Fatalf("control next: %v", err)
	}
	if !ok {
		t.Fatal("the control stream ended")
	}
	return value
}

// TestRemoteAccessControlFiltersBySessionRole ports "filters session/control
// baselines and projection frames for a non-owner": the guest's baseline holds
// only Sessions its Session role names, and the private Session's projection
// frames never reach it while the owner sees them first.
func TestRemoteAccessControlFiltersBySessionRole(t *testing.T) {
	h := composeGuestHost(t)
	shared := h.create(t, "shared-session")
	private := h.create(t, "private-session")
	lister := remoteaccess.RemoteAccessRole{
		Name: "test:session-lister", Resource: "global", Actions: []string{"session/list", "session/control"},
	}
	h.registerGuestPolicy(t,
		remoteaccess.RemoteAccessBinding{
			Role: &lister, Resource: remoteaccess.RemoteAccessResource{Kind: "global"},
		},
		remoteaccess.RemoteAccessBinding{
			Role:     sessionRole("shared-session", "session/list", "session/control"),
			Resource: remoteaccess.RemoteAccessResource{Kind: "session", ID: "shared-session"},
		},
	)
	owner, err := connection.NewPeer(h.host.Root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	guest := h.openControlStream(t, h.guest)
	ownerStream := h.openControlStream(t, owner)
	baselineSessions := func(stream *controlStream) []string {
		t.Helper()
		frame, ok := stream.next(t).(SessionControlBaselineFrame)
		if !ok {
			t.Fatal("the control stream opened without a baseline")
		}
		keys := frame.Value.Projections.Keys()
		out := make([]string, 0, len(keys))
		for _, key := range keys {
			out = append(out, string(key))
		}
		return out
	}
	if got := baselineSessions(guest); len(got) != 1 || got[0] != "shared-session" {
		t.Fatalf("guest baseline = %v, want only shared-session", got)
	}
	if got := baselineSessions(ownerStream); len(got) != 2 ||
		got[0] != "shared-session" || got[1] != "private-session" {
		t.Fatalf("owner baseline = %v, want both Sessions in store order", got)
	}

	// The owner sees the private Session's frame first; the guest's first
	// projected frame is the shared one.
	if _, err := private.Append(session.EventUserMessage, map[string]any{
		"id": "private-1", "role": "user",
		"content": []any{map[string]any{"type": "text", "text": "private work"}},
		"source":  map[string]any{"kind": "user"},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, err := shared.Append(session.EventUserMessage, map[string]any{
		"id": "shared-1", "role": "user",
		"content": []any{map[string]any{"type": "text", "text": "shared work"}},
		"source":  map[string]any{"kind": "user"},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	projected := func(stream *controlStream) string {
		t.Helper()
		for {
			frame, ok := stream.next(t).(SessionControlProjectionFrame)
			if !ok {
				continue
			}
			for _, change := range frame.Changes {
				if change.Key == ProjectionKeySessionListMetadata {
					return string(frame.SessionID)
				}
			}
		}
	}
	if got := projected(ownerStream); got != "private-session" {
		t.Fatalf("owner's first projected frame = %q, want private-session", got)
	}
	if got := projected(guest); got != "shared-session" {
		t.Fatalf("guest's first projected frame = %q, want shared-session", got)
	}
}

// TestRemoteAccessPromptRecordsTheCallerPrincipal ports "records a non-owner
// caller on the prompt source and leaves owner sources unchanged": the durable
// Inbox splice carries the guest principal, while an owner prompt records no
// principal at all.
func TestRemoteAccessPromptRecordsTheCallerPrincipal(t *testing.T) {
	h := newLoopHost(t, testImageLimits, nil)
	created, err := h.loop.Create("shared-session", nil, &session.SessionHeaderMeta{Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	guestPeer, err := connection.NewPeer(h.root, connection.PeerOptions{
		Principal: connection.Principal{Kind: guestKind}, Interactions: connection.InteractionsAnswer,
	})
	if err != nil {
		t.Fatal(err)
	}
	ownerPeer, err := connection.NewPeer(h.root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	prompt := func(peer connection.PeerScope, requestID string) SessionPromptValue {
		t.Helper()
		value, err := h.controller.Prompt(&gateway.Invocation{Peer: peer, Signal: context.Background()},
			SessionPromptRequest{
				SessionID: "shared-session", RequestID: SessionRequestID(requestID), Mode: "queue",
				Content: []PromptContentPart{{Type: "text", Text: "from " + requestID}},
			})
		if err != nil {
			t.Fatalf("prompt %q = %v", requestID, err)
		}
		return value
	}
	if value := prompt(guestPeer, "guest-1"); !value.Accepted {
		t.Fatalf("guest prompt = %+v", value)
	}
	if value := prompt(ownerPeer, "owner-1"); !value.Accepted {
		t.Fatalf("owner prompt = %+v", value)
	}

	seen := map[string]bool{}
	sources := make([]string, 0, 2)
	for _, event := range created.Session().SnapshotEvents(0, -1) {
		if event.Type != "agent/inbox/spliced" {
			continue
		}
		var data struct {
			Inserted []struct {
				Source json.RawMessage `json:"source"`
			} `json:"inserted"`
		}
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(encoded, &data); err != nil {
			t.Fatal(err)
		}
		for _, item := range data.Inserted {
			if seen[string(item.Source)] {
				continue
			}
			seen[string(item.Source)] = true
			sources = append(sources, string(item.Source))
		}
	}
	if len(sources) != 2 {
		t.Fatalf("sources = %v", sources)
	}
	if !strings.Contains(sources[0], `"rpcId":"guest-1"`) ||
		!strings.Contains(sources[0], `"principal":{"kind":"test-guest"}`) {
		t.Fatalf("guest source = %s", sources[0])
	}
	if !strings.Contains(sources[1], `"rpcId":"owner-1"`) || strings.Contains(sources[1], "principal") {
		t.Fatalf("owner source = %s", sources[1])
	}
}
