// Port of DSH packages/client/ui-plugin-manager/tests/registry-probe.host.spec.ts,
// plus an end-to-end call through the real Gateway.

package uipluginmanager

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
	officialRegistry  = "https://registry.npmjs.org/"
	npmmirrorRegistry = "https://registry.npmmirror.com/"
)

type closeBody struct {
	io.Reader
	closed *atomic.Int32
}

func (b closeBody) Close() error { b.closed.Add(1); return nil }

type reply struct {
	status int
	err    error
}

// fakeTransport answers each ping when the test releases it.
type fakeTransport struct {
	mu       sync.Mutex
	calls    atomic.Int32
	replies  map[string]chan reply
	aborted  map[string]bool
	closed   atomic.Int32
	redirect []bool
}

func newFake() *fakeTransport {
	return &fakeTransport{replies: map[string]chan reply{}, aborted: map[string]bool{}}
}

func (f *fakeTransport) channel(registry string) chan reply {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.replies[registry+"-/ping"]
	if !ok {
		ch = make(chan reply, 1)
		f.replies[registry+"-/ping"] = ch
	}
	return ch
}

func (f *fakeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	ch := f.channel(strings.TrimSuffix(request.URL.String(), "-/ping"))
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return &http.Response{StatusCode: r.status, Body: closeBody{strings.NewReader(""), &f.closed}, Header: http.Header{}, Request: request}, nil
	case <-request.Context().Done():
		f.mu.Lock()
		f.aborted[request.URL.String()] = true
		f.mu.Unlock()
		return nil, request.Context().Err()
	}
}

func (f *fakeTransport) wasAborted(registry string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.aborted[registry+"-/ping"]
}

func mount(t *testing.T, transport http.RoundTripper, config map[string]any) (*cordis.Fiber, *PluginRegistryProbe) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if config == nil {
		config = map[string]any{}
	}
	fiber, err := root.Plugin(&Plugin{Transport: transport}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	probe, err := cordis.Require(root, Key)
	if err != nil {
		t.Fatal(err)
	}
	return fiber, probe
}

type outcome struct {
	registry *string
	err      error
}

func async(probe *PluginRegistryProbe) chan outcome {
	ch := make(chan outcome, 1)
	go func() {
		registry, err := probe.Fastest()
		ch <- outcome{registry, err}
	}()
	return ch
}

func value(o outcome) string {
	if o.registry == nil {
		return "<nil>"
	}
	return *o.registry
}

func waitCalls(t *testing.T, f *fakeTransport, n int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.calls.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %d, want %d", f.calls.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSharesConcurrentProbesAndCaches(t *testing.T) {
	for _, winner := range []string{officialRegistry, npmmirrorRegistry} {
		t.Run(winner, func(t *testing.T) {
			f := newFake()
			_, probe := mount(t, f, map[string]any{"registryProbeCacheTtlMs": 50})
			first, shared := async(probe), async(probe)
			waitCalls(t, f, 2)
			f.channel(winner) <- reply{status: 200}
			if got := value(<-first); got != winner {
				t.Fatalf("first = %s", got)
			}
			if got := value(<-shared); got != winner {
				t.Fatalf("shared = %s", got)
			}
			other := officialRegistry
			if winner == officialRegistry {
				other = npmmirrorRegistry
			}
			if !f.wasAborted(other) || f.closed.Load() != 1 {
				t.Fatalf("other aborted = %v, bodies closed = %d", f.wasAborted(other), f.closed.Load())
			}
			if got := value(<-async(probe)); got != winner || f.calls.Load() != 2 {
				t.Fatalf("cached = %s calls %d", got, f.calls.Load())
			}
			time.Sleep(60 * time.Millisecond)
			refreshed := async(probe)
			waitCalls(t, f, 4)
			f.channel(other) <- reply{status: 204}
			if got := value(<-refreshed); got != other {
				t.Fatalf("refreshed = %s", got)
			}
		})
	}
}

func TestDisabledPerformsNoRequest(t *testing.T) {
	f := newFake()
	_, probe := mount(t, f, map[string]any{"registryProbeEnabled": false})
	if got := value(<-async(probe)); got != "<nil>" || f.calls.Load() != 0 {
		t.Fatal(got)
	}
}

func TestIgnoresFasterHTTPFailure(t *testing.T) {
	f := newFake()
	_, probe := mount(t, f, nil)
	result := async(probe)
	waitCalls(t, f, 2)
	f.channel(officialRegistry) <- reply{status: 503}
	f.channel(npmmirrorRegistry) <- reply{status: 204}
	if got := value(<-result); got != npmmirrorRegistry || f.closed.Load() != 2 {
		t.Fatalf("%s closed %d", got, f.closed.Load())
	}
}

func TestCachesUnavailable(t *testing.T) {
	f := newFake()
	_, probe := mount(t, f, nil)
	result := async(probe)
	waitCalls(t, f, 2)
	f.channel(officialRegistry) <- reply{err: errors.New("offline")}
	f.channel(npmmirrorRegistry) <- reply{status: 500}
	if got := value(<-result); got != "<nil>" {
		t.Fatal(got)
	}
	if got := value(<-async(probe)); got != "<nil>" || f.calls.Load() != 2 {
		t.Fatal(got)
	}
}

func TestSettlesOnTimeoutAndDispose(t *testing.T) {
	for _, cause := range []string{"timeout", "dispose"} {
		t.Run(cause, func(t *testing.T) {
			f := newFake()
			fiber, probe := mount(t, f, map[string]any{"registryProbeTimeoutMs": 50})
			result := async(probe)
			waitCalls(t, f, 2)
			if cause == "dispose" {
				if err := fiber.Dispose(); err != nil {
					t.Fatal(err)
				}
			}
			if got := value(<-result); got != "<nil>" {
				t.Fatal(got)
			}
			if !f.wasAborted(officialRegistry) || !f.wasAborted(npmmirrorRegistry) {
				t.Fatal("pending probes not aborted")
			}
			if cause == "dispose" {
				if _, err := probe.Fastest(); err == nil {
					t.Fatal("fastest after dispose")
				}
			}
		})
	}
}

func TestRejectsRedirects(t *testing.T) {
	f := newFake()
	_, probe := mount(t, f, nil)
	if err := probe.client.CheckRedirect(nil, nil); err == nil {
		t.Fatal("redirect accepted")
	}
}

func TestRejectsInvalidProbeLimits(t *testing.T) {
	for _, config := range []map[string]any{
		{"registryProbeTimeoutMs": 0}, {"registryProbeTimeoutMs": 2_147_483_648}, {"registryProbeCacheTtlMs": -1},
	} {
		if _, err := Config.Validate(config); err == nil {
			t.Fatalf("accepted %v", config)
		}
	}
	defaults, err := Config.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	m := defaults.(map[string]any)
	if m["registryProbeEnabled"] != true || m["registryProbeTimeoutMs"] != float64(1500) || m["registryProbeCacheTtlMs"] != float64(300000) {
		t.Fatal(m)
	}
}

func TestFastestThroughGateway(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{gateway.Plugin{}, nil},
		{&Plugin{}, map[string]any{"registryProbeEnabled": false}},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	service, err := cordis.Require(root, gateway.Key)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := connection.NewPeer(root, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Invoke(gateway.InvokeRemoteRequest{Namespace: ServiceName, Method: "fastest", Args: map[string]json.RawMessage{}, Peer: peer})
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(result); string(encoded) != "null" {
		t.Fatalf("result = %s", encoded)
	}
}
