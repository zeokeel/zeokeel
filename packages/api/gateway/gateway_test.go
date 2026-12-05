// Port of the applicable cases of DSH packages/api/gateway/tests/
// gateway.host.spec.ts, gateway-stream.host.spec.ts and
// gateway-access.host.spec.ts, driven through the Go registration API over
// real HTTP and the real WebSocket mux.

package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

type testAgent struct{ id, name string }

type echoArgs struct {
	Text  string `remote:"text"`
	Count *int   `remote:"count,optional"`
}

type agentArgs struct {
	Agent *testAgent `remote:"agent,lookup"`
}

type countArgs struct {
	N int `remote:"n"`
}

type noArgs struct{}

type binaryResult struct {
	Name string `json:"name"`
	Data Bytes  `json:"data"`
	List []any  `json:"list"`
}

// fixture records stream lifecycles observed by the Remote methods.
type fixture struct {
	foreverCancelled atomic.Int32
	foreverStarted   chan struct{}
	invocations      atomic.Int32
	lastPeer         atomic.Value
	// streamReturns counts stream methods that returned, so a disconnect test
	// can prove every producer settled instead of leaking on a frame result.
	streamReturns atomic.Int32
}

func init() {
	if err := DeclareLookup(LookupDefinition{Key: "agent", Parameter: "agent", Wire: "agentId"}); err != nil {
		panic(err)
	}
	if err := DeclareContext(ContextDefinition{Key: "workspace", Wire: "workspaceId"}); err != nil {
		panic(err)
	}
}

func (f *fixture) register(ctx cordis.Context) error {
	agents := map[string]*testAgent{"agent-1": {"agent-1", "Ada"}}
	if _, err := RegisterLookup(ctx, LookupProvider{Key: "agent", Resource: "agent", Resolve: func(_ context.Context, identity any) (any, error) {
		id, _ := wireString(identity)
		if id == "boom" {
			return nil, errors.New("lookup exploded")
		}
		if agent := agents[id]; agent != nil {
			return agent, nil
		}
		return nil, nil
	}}); err != nil {
		return err
	}
	workspaces := map[string]cordis.Context{"ws-1": ctx}
	if _, err := RegisterContext(ctx, ContextProvider{Key: "workspace", Resource: "workspace", Resolve: func(_ context.Context, identity any) (cordis.Context, bool, error) {
		id, _ := wireString(identity)
		scoped, ok := workspaces[id]
		return scoped, ok, nil
	}}); err != nil {
		return err
	}
	_, err := Register(ctx,
		Unary("test", "echo", func(inv *Invocation, args echoArgs) (map[string]any, error) {
			f.invocations.Add(1)
			f.lastPeer.Store(inv.Peer)
			out := map[string]any{"text": args.Text}
			if args.Count != nil {
				out["count"] = *args.Count
			}
			return out, nil
		}),
		Unary("test", "void", func(*Invocation, noArgs) (Void, error) { return Void{}, nil }),
		Unary("test", "fail", func(*Invocation, noArgs) (any, error) {
			return nil, NewRemoteError("test/failed", "fixture failure", map[string]any{"reason": "fixture"})
		}),
		Unary("test", "plain", func(*Invocation, noArgs) (any, error) { return nil, errors.New("plain failure") }),
		Unary("test", "bytes", func(*Invocation, noArgs) (binaryResult, error) {
			return binaryResult{Name: "blob", Data: Bytes("hello"), List: []any{Bytes{1, 2, 3}, 4}}, nil
		}),
		Unary("test", "agentName", func(_ *Invocation, args agentArgs) (string, error) { return args.Agent.name, nil }),
		Unary("test", "scoped", func(inv *Invocation, _ noArgs) (string, error) {
			return inv.Ctx.PluginName(), nil
		}, WithScope("workspace")),
		Stream("test", "count", func(_ *Invocation, args countArgs, yield func(int) error) error {
			defer f.streamReturns.Add(1)
			for i := range args.N {
				if err := yield(i); err != nil {
					return err
				}
			}
			return nil
		}),
		Stream("test", "nothing", func(*Invocation, noArgs, func(any) error) error { return nil }),
		Stream("test", "forever", func(inv *Invocation, _ noArgs, yield func(int) error) error {
			defer f.foreverCancelled.Add(1)
			defer f.streamReturns.Add(1)
			for i := 0; ; i++ {
				if i == 1 && f.foreverStarted != nil {
					close(f.foreverStarted)
				}
				if err := yield(i); err != nil {
					return err
				}
				select {
				case <-inv.Signal.Done():
					return context.Cause(inv.Signal)
				case <-time.After(10 * time.Millisecond):
				}
			}
		}),
		Stream("test", "failing", func(_ *Invocation, _ noArgs, yield func(string) error) error {
			defer f.streamReturns.Add(1)
			if err := yield("first"); err != nil {
				return err
			}
			return NewRemoteError("test/stream-failed", "stream fixture failure", nil)
		}),
		Stream("test", "upper", func(inv *Invocation, _ noArgs, yield func(string) error) error {
			uplink, err := inv.Uplink()
			if err != nil {
				return err
			}
			for {
				value, ok, err := uplink.Next()
				if err != nil {
					return err
				}
				if !ok {
					return yield("done")
				}
				if err := yield(strings.ToUpper(value.(string))); err != nil {
					return err
				}
			}
		}, WithUplink[string]()),
	)
	return err
}

func composeFixture(t *testing.T, options composeOptions) (*gatewayHarness, *fixture) {
	f := &fixture{}
	options.register = f.register
	return composeGateway(t, options), f
}

func TestUnaryEnvelopeByteShape(t *testing.T) {
	h, f := composeFixture(t, composeOptions{})
	got := h.call(t, "owner", "test/echo", `{"text":"hi <&>","count":2}`)
	want := `{"type":"server-response","rpcId":"rpc-1","result":{"ok":true,"value":{"count":2,"text":"hi <&>"}}}`
	if got.status != 200 || got.body != want || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %q %q", got.status, got.header.Get("Content-Type"), got.body)
	}
	if f.invocations.Load() != 1 {
		t.Fatalf("invocations %d", f.invocations.Load())
	}
	// An optional JSON parameter may be omitted.
	if got := h.call(t, "owner", "test/echo", `{"text":"x"}`); !strings.Contains(got.body, `"value":{"text":"x"}`) {
		t.Fatalf("got %q", got.body)
	}
}

func TestVoidResultCarriesNoValue(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	got := h.call(t, "owner", "test/void", `{}`)
	if got.body != `{"type":"server-response","rpcId":"rpc-1","result":{"ok":true}}` {
		t.Fatalf("got %q", got.body)
	}
}

func TestRemoteFailuresCrossTheWire(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	cases := []struct{ endpoint, args, want string }{
		{"test/fail", `{}`, `{"ok":false,"error":{"code":"test/failed","message":"fixture failure","details":{"reason":"fixture"}}}`},
		{"test/plain", `{}`, `{"ok":false,"error":{"code":"gateway/internal","message":"plain failure","details":{}}}`},
		{"test/echo", `{}`, `{"ok":false,"error":{"code":"gateway/arguments-invalid","message":"typert gateway: test/echo: args fields do not match the descriptor: missing \"text\"","details":{"endpoint":"test/echo"}}}`},
		{"test/echo", `{"text":"a","zz":1,"aa":2}`, `{"ok":false,"error":{"code":"gateway/arguments-invalid","message":"typert gateway: test/echo: args fields do not match the descriptor: unexpected \"zz\", \"aa\"","details":{"endpoint":"test/echo"}}}`},
		{"test/echo", `{"text":5}`, `{"ok":false,"error":{"code":"gateway/input-invalid","message":"typert gateway: test/echo: wire field \"text\" failed boundary validation","details":{"endpoint":"test/echo","field":"text"}}}`},
		{"test/echo", `{"text":"a","count":1e999}`, `{"ok":false,"error":{"code":"gateway/input-invalid","message":"typert gateway: test/echo: wire field \"count\" failed boundary validation","details":{"endpoint":"test/echo","field":"count"}}}`},
		{"test/agentName", `{"agentId":"agent-2"}`, `{"ok":false,"error":{"code":"gateway/lookup-not-found","message":"typert gateway: test/agentName: lookup provider \"agent\" did not resolve the requested identity","details":{"endpoint":"test/agentName","field":"agentId"}}}`},
		{"test/agentName", `{"agentId":"boom"}`, `{"ok":false,"error":{"code":"gateway/lookup-failed","message":"typert gateway: test/agentName: lookup provider \"agent\" failed","details":{"endpoint":"test/agentName","field":"agentId"}}}`},
		{"test/scoped", `{"workspaceId":"nope"}`, `{"ok":false,"error":{"code":"gateway/context-not-found","message":"typert gateway: test/scoped: Context provider \"workspace\" did not resolve the requested identity","details":{"endpoint":"test/scoped","field":"workspaceId"}}}`},
		{"test/count", `{"n":1}`, `{"ok":false,"error":{"code":"gateway/signature-invalid","message":"typert gateway: test/count: stream Remote methods must be opened through the stream carrier","details":{"endpoint":"test/count"}}}`},
	}
	for _, c := range cases {
		got := h.call(t, "owner", c.endpoint, c.args)
		want := `{"type":"server-response","rpcId":"rpc-1","result":` + c.want + `}`
		if got.status != 200 || got.body != want {
			t.Errorf("%s %s:\n got %d %s\nwant %s", c.endpoint, c.args, got.status, got.body, want)
		}
	}
	if got := h.call(t, "owner", "test/agentName", `{"agentId":"agent-1"}`); !strings.Contains(got.body, `"value":"Ada"`) {
		t.Fatalf("lookup got %q", got.body)
	}
	if got := h.call(t, "owner", "test/scoped", `{"workspaceId":"ws-1"}`); !strings.Contains(got.body, `"value":"gateway-test-remotes"`) {
		t.Fatalf("scoped got %q", got.body)
	}
}

func TestUnknownUnaryEndpointFallsThroughToConnection404(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	got := h.call(t, "owner", "test/missing", `{}`)
	if got.status != 404 || got.body != "not found" || got.header.Get("Content-Type") != "text/plain;charset=UTF-8" {
		t.Fatalf("got %d %q %q", got.status, got.header.Get("Content-Type"), got.body)
	}
	// The Gateway reports the same endpoint as invocation-unavailable when
	// called directly (and over the mux, see the stream tests).
	_, err := h.gateway.Invoke(InvokeRemoteRequest{Namespace: "test", Method: "missing", Args: nil, Peer: h.auth.peer(h.root, mustConnection(t, h), "owner")})
	remote := RemoteErrorOf(err)
	if remote == nil || remote.Code != CodeInvocationUnavailable || remote.Message != "typert gateway: test/missing: no active Remote method exports this endpoint" {
		t.Fatalf("got %v", err)
	}
}

func TestWithdrawnEndpointFailsDefinitionUnavailable(t *testing.T) {
	h := composeGateway(t, composeOptions{})
	fiber, err := h.root.Plugin(funcPlugin{"withdrawn", func(ctx cordis.Context) error {
		_, err := Register(ctx, Unary("gone", "soon", func(*Invocation, noArgs) (string, error) { return "here", nil }))
		return err
	}}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatal(err, fiber.Error())
	}
	if got := h.call(t, "owner", "gone/soon", `{}`); !strings.Contains(got.body, `"value":"here"`) {
		t.Fatalf("got %q", got.body)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	got := h.call(t, "owner", "gone/soon", `{}`)
	want := `{"type":"server-response","rpcId":"rpc-1","result":{"ok":false,"error":{"code":"gateway/definition-unavailable","message":"typert gateway: gone/soon: its strict definition was withdrawn and SRC fallback is forbidden","details":{"endpoint":"gone/soon"}}}}`
	if got.body != want {
		t.Fatalf("got %q", got.body)
	}
}

func TestBinaryResultTravelsAsMultipart(t *testing.T) {
	h, _ := composeFixture(t, composeOptions{})
	got := h.call(t, "owner", "test/bytes", `{}`)
	mediaType, params, err := mime.ParseMediaType(got.header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || !strings.HasPrefix(params["boundary"], "----formdata-undici-0") {
		t.Fatalf("content type %q", got.header.Get("Content-Type"))
	}
	reader := multipart.NewReader(strings.NewReader(got.body), params["boundary"])
	var parts []string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(part)
		parts = append(parts, fmt.Sprintf("%s|%s|%s|%q", part.FormName(), part.FileName(), part.Header.Get("Content-Type"), data))
	}
	want := []string{
		`bytes-0|blob|application/octet-stream|"hello"`,
		`bytes-1|blob|application/octet-stream|"\x01\x02\x03"`,
		`metadata|||"{\"type\":\"server-response\",\"rpcId\":\"rpc-1\",\"result\":{\"ok\":true,\"value\":{\"name\":\"blob\",\"data\":null,\"list\":[null,4]}},\"attachments\":[{\"path\":[\"data\"],\"codec\":\"bytes\",\"part\":\"bytes-0\"},{\"path\":[\"list\",0],\"codec\":\"bytes\",\"part\":\"bytes-1\"}]}"`,
	}
	if strings.Join(parts, "\n") != strings.Join(want, "\n") {
		t.Fatalf("parts:\n%s\nwant:\n%s", strings.Join(parts, "\n"), strings.Join(want, "\n"))
	}
}

func TestNonOwnerAccess(t *testing.T) {
	t.Run("denied without a policy", func(t *testing.T) {
		h, f := composeFixture(t, composeOptions{})
		got := h.call(t, "guest", "test/echo", `{"text":"x"}`)
		want := `{"type":"server-response","rpcId":"rpc-1","result":{"ok":false,"error":{"code":"remote-access/denied","message":"remote access: test/echo: access denied (no-allow)","details":{"action":"test/echo","reason":"no-allow"}}}}`
		if got.body != want || f.invocations.Load() != 0 {
			t.Fatalf("got %q (%d invocations)", got.body, f.invocations.Load())
		}
	})
	t.Run("policy sees lookup resources before resolution", func(t *testing.T) {
		var mu sync.Mutex
		var seen []AccessRequest
		policy := accessFunc(func(request AccessRequest) AccessDecision {
			mu.Lock()
			seen = append(seen, request)
			mu.Unlock()
			if request.Action == "test/agentName" {
				return AccessDecision{Kind: "allow"}
			}
			return AccessDecision{Kind: "deny", Reason: "fixture-policy"}
		})
		h, _ := composeFixture(t, composeOptions{access: policy})
		if got := h.call(t, "guest", "test/agentName", `{"agentId":"agent-1"}`); !strings.Contains(got.body, `"value":"Ada"`) {
			t.Fatalf("got %q", got.body)
		}
		if got := h.call(t, "guest", "test/echo", `{"text":"x"}`); !strings.Contains(got.body, `access denied (fixture-policy)`) {
			t.Fatalf("got %q", got.body)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != 2 || fmt.Sprint(seen[0].Resources) != "[{agent agent-1}]" || fmt.Sprint(seen[1].Resources) != "[{global }]" || seen[0].Principal.Kind != "guest" {
			t.Fatalf("seen %+v", seen)
		}
	})
}

type accessFunc func(AccessRequest) AccessDecision

func (f accessFunc) Decide(request AccessRequest) AccessDecision { return f(request) }

func TestRegisterRejectsDuplicatesAndInvalidDeclarations(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	method := Unary("dup", "m", func(*Invocation, noArgs) (Void, error) { return Void{}, nil })
	if _, err := Register(root, method); err != nil {
		t.Fatal(err)
	}
	if _, err := Register(root, method); err == nil || err.Error() != `typert: local endpoint "dup/m" is already registered` {
		t.Fatalf("got %v", err)
	}
	type badLookup struct {
		X any `remote:"x,lookup=unknown"`
	}
	if _, err := Register(root, Unary("dup", "bad", func(*Invocation, badLookup) (Void, error) { return Void{}, nil })); err == nil {
		t.Fatal("undeclared lookup accepted")
	}
	if err := DeclareLookup(LookupDefinition{Key: "agent", Parameter: "agent", Wire: "agentKey"}); err == nil {
		t.Fatal("changed lookup wire accepted")
	}
}

func mustConnection(t *testing.T, h *gatewayHarness) *connection.HostConnectionService {
	t.Helper()
	service, err := h.root.Require(connection.Key)
	if err != nil {
		t.Fatal(err)
	}
	return service
}
