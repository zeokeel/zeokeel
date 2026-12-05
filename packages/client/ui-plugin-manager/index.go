// Port of DSH packages/client/ui-plugin-manager/src/index.ts.
//
// Host registry-response probing for the plugin installation dialog.

package uipluginmanager

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.pluginRegistryProbe`), also the
// Remote namespace.
const ServiceName = "pluginRegistryProbe"

// Key resolves the service.
var Key = cordis.NewServiceKey[*PluginRegistryProbe](ServiceName)

// Config is the registry-probe deadline and process-local cache policy.
var Config = schemastery.Object(
	schemastery.Field("registryProbeEnabled", schemastery.Boolean().Default(true)),
	schemastery.Field("registryProbeTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(1500)),
	schemastery.Field("registryProbeCacheTtlMs", schemastery.Natural().Default(300000)),
)

// Options is the decoded Config.
type Options struct {
	// RegistryProbeEnabled is whether the dialog can compare the public npm registries.
	RegistryProbeEnabled bool `json:"registryProbeEnabled"`
	// RegistryProbeTimeoutMs is the deadline for the parallel HTTPS probes, including response cleanup.
	RegistryProbeTimeoutMs float64 `json:"registryProbeTimeoutMs"`
	// RegistryProbeCacheTtlMs is the lifetime of a winning registry or unavailable result.
	RegistryProbeCacheTtlMs float64 `json:"registryProbeCacheTtlMs"`
}

// probeEndpoints are the raced ping endpoints, in DSH order.
var probeEndpoints = []string{"https://registry.npmjs.org/-/ping", "https://registry.npmmirror.com/-/ping"}

// Plugin is the Loader row: it provides the service and its Remote method.
type Plugin struct {
	// Transport overrides the HTTP transport (nil: http.DefaultTransport,
	// which the http-proxy package routes through the Host's proxy policy).
	Transport http.RoundTripper
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "PluginRegistryProbe" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	probe, err := New(ctx, options, p.Transport)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, probe); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, pluginRegistryProbeMethods...)
	return err
}

type cachedResult struct {
	registry  *string
	expiresAt time.Time
}

type pendingProbe struct {
	done     chan struct{}
	registry *string
}

// PluginRegistryProbe compares public registry responses on the Host; the
// Client owns the initial selection.
type PluginRegistryProbe struct {
	config Options
	client *http.Client

	lifetime context.Context
	abort    context.CancelCauseFunc

	mu      sync.Mutex
	pending *pendingProbe
	cached  *cachedResult
}

// ErrAborted is the reason of a call after the service unloaded (DSH
// `signal.throwIfAborted()` AbortError).
var ErrAborted = errors.New("This operation was aborted")

// New creates the probe owned by ctx; unloading aborts the lifetime and waits
// for a pending probe.
func New(ctx cordis.Context, config Options, transport http.RoundTripper) (*PluginRegistryProbe, error) {
	lifetime, abort := context.WithCancelCause(context.Background())
	p := &PluginRegistryProbe{
		config: config, lifetime: lifetime, abort: abort,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			// fetch `redirect: 'error'`.
			return errors.New("unexpected redirect")
		}},
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			p.abort(ErrAborted)
			p.mu.Lock()
			pending := p.pending
			p.mu.Unlock()
			if pending != nil {
				<-pending.done
			}
		}}
	}); err != nil {
		abort(ErrAborted)
		return nil, err
	}
	return p, nil
}

// Fastest races npm and npmmirror HTTPS ping responses. Concurrent readers
// share a probe; a winner cancels and awaits the other request. It returns
// the first registry with a successful response, or nil when disabled or
// neither responds successfully; results are cached. It fails once the
// service has been unloaded.
func (p *PluginRegistryProbe) Fastest() (*string, error) {
	if context.Cause(p.lifetime) != nil {
		return nil, context.Cause(p.lifetime)
	}
	if !p.config.RegistryProbeEnabled {
		return nil, nil
	}
	p.mu.Lock()
	if p.cached != nil && p.cached.expiresAt.After(time.Now()) {
		registry := p.cached.registry
		p.mu.Unlock()
		return registry, nil
	}
	pending := p.pending
	if pending == nil {
		pending = &pendingProbe{done: make(chan struct{})}
		p.pending = pending
		go func() {
			registry := p.probe()
			p.mu.Lock()
			pending.registry = registry
			if p.pending == pending {
				p.pending = nil
			}
			p.mu.Unlock()
			close(pending.done)
		}()
	}
	p.mu.Unlock()
	<-pending.done
	return pending.registry, nil
}

type probeResponse struct {
	registry string
	response *http.Response
	err      error
}

func (p *PluginRegistryProbe) probe() *string {
	signal, finish := context.WithTimeout(p.lifetime, time.Duration(p.config.RegistryProbeTimeoutMs*float64(time.Millisecond)))
	defer finish()
	results := make(chan probeResponse, len(probeEndpoints))
	for _, endpoint := range probeEndpoints {
		go func() {
			u, _ := url.Parse(endpoint)
			registry := u.ResolveReference(&url.URL{Path: "/"}).String()
			request, err := http.NewRequestWithContext(signal, http.MethodGet, endpoint, nil)
			if err != nil {
				results <- probeResponse{registry: registry, err: err}
				return
			}
			response, err := p.client.Do(request)
			results <- probeResponse{registry: registry, response: response, err: err}
		}()
	}
	var registry *string
	responses := make([]probeResponse, 0, len(probeEndpoints))
	for range probeEndpoints {
		result := <-results
		responses = append(responses, result)
		if registry != nil {
			continue
		}
		if result.err == nil && result.response.StatusCode >= 200 && result.response.StatusCode < 300 {
			winner := result.registry
			registry = &winner
			// finished.abort(): cancel the other request.
			finish()
		}
		// A non-2xx response or a failed request loses the race (DSH:
		// "Registry ping returned HTTP <status>").
	}
	// Release every response body.
	for _, result := range responses {
		if result.response != nil {
			_ = result.response.Body.Close()
		}
	}
	if context.Cause(p.lifetime) == nil {
		p.mu.Lock()
		p.cached = &cachedResult{registry: registry, expiresAt: time.Now().Add(time.Duration(p.config.RegistryProbeCacheTtlMs * float64(time.Millisecond)))}
		p.mu.Unlock()
	}
	return registry
}

// pluginRegistryProbeOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func pluginRegistryProbeOf(inv *gateway.Invocation) *PluginRegistryProbe {
	return gateway.MustReceiver[*PluginRegistryProbe](inv)
}

// pluginRegistryProbeMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var pluginRegistryProbeMethods = []gateway.Method{
	gateway.Unary(ServiceName, "fastest", func(inv *gateway.Invocation, _ struct{}) (*string, error) {
		return pluginRegistryProbeOf(inv).Fastest()
	}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, pluginRegistryProbeMethods...) }
