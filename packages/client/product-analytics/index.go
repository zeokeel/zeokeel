// Port of DSH packages/client/product-analytics/src/index.ts.
//
// Desktop-only analytics RPC and live compaction collection. The service
// requires `deepseekAccount` and `productTelemetry`; it hands events to the
// exporter, which owns the endpoint (an empty endpoint exports nothing).
//
// Go seams (PARITY.md): `deepseekAccount`, `productTelemetry` and `settings`
// are read by service name through the narrow interfaces below.

package productanalytics

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	dsession "github.com/zeokeel/zeokeel/packages/core/session"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the `productAnalytics` service and Remote namespace.
const ServiceName = "productAnalytics"

// Key is the `productAnalytics` service key.
var Key = cordis.NewServiceKey[*ProductAnalytics](ServiceName)

// Injected service names (DSH `static inject`).
const (
	DeepseekAccountServiceName  = "deepseekAccount"
	ProductTelemetryServiceName = "productTelemetry"
)

// DeviceIdentityProvider is the slice of `deepseekAccount` the service reads.
// The identity is JSON-shaped (`deviceId`, `userId`); nil is `undefined`.
type DeviceIdentityProvider interface {
	GetDeviceIdentity(ctx context.Context) (map[string]any, error)
}

// ProductTelemetryEmitter is the slice of `productTelemetry` the service
// writes. The record is JSON-shaped: `eventName`, `attributes`, `timestamp`,
// `body` (DSH `ProductTelemetryRecord`).
type ProductTelemetryEmitter interface {
	Emit(record map[string]any) error
}

// Config is the application-owned collection policy schema; no user settings surface.
var Config = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean().Default(true).Volatile()),
	schemastery.Field("appVersion", schemastery.String()),
	schemastery.Field("environmentQueryTimeoutMillis", schemastery.Number().Step(1).Min(1).Max(2_147_483_647).Default(5000)),
	schemastery.Field("environmentQueryMaxOutputBytes", schemastery.Number().Step(1).Min(1).Max(2_147_483_647).Default(16384)),
)

// Options is the decoded Config.
type Options struct {
	// Enabled is the live application collection policy.
	Enabled *cosmokit.Volatile `json:"enabled"`
	// AppVersion is the running Desktop release, absent ("") when unavailable.
	AppVersion *string `json:"appVersion,omitempty"`
	// EnvironmentQueryTimeoutMillis is the maximum execution time per static environment query.
	EnvironmentQueryTimeoutMillis int `json:"environmentQueryTimeoutMillis"`
	// EnvironmentQueryMaxOutputBytes is the maximum captured bytes per environment query output stream.
	EnvironmentQueryMaxOutputBytes int `json:"environmentQueryMaxOutputBytes"`
}

// collector is the environment snapshot source (DSH `collectEnvironment`); tests replace it.
type collector func(options QueryOptions) EnvironmentAttributes

// Plugin is the Loader row `@deepseek-ai/dsh-client-product-analytics`.
type Plugin struct {
	collect collector
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string {
	return []string{DeepseekAccountServiceName, ProductTelemetryServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// ProductAnalytics is the authenticated event intake; disabled instances do
// not inspect identity or accept new events.
type ProductAnalytics struct {
	ctx     cordis.Context
	config  Options
	collect collector

	lifetime context.Context
	cancel   context.CancelFunc

	mu          sync.Mutex
	active      bool
	environment *environmentFuture
	listeners   map[chan struct{}]struct{}
}

// environmentFuture is the one shared environment query of an instance.
type environmentFuture struct {
	done  chan struct{}
	value EnvironmentAttributes
}

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	if options.Enabled == nil {
		return errors.New("productAnalytics: enabled is not a volatile Config field")
	}
	collect := p.collect
	if collect == nil {
		collect = CollectEnvironment
	}
	lifetime, cancel := context.WithCancel(context.Background())
	s := &ProductAnalytics{
		ctx: ctx, config: options, collect: collect, lifetime: lifetime, cancel: cancel,
		active: true, listeners: map[chan struct{}]struct{}{},
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(s.dispose)}
	}); err != nil {
		cancel()
		return err
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		s.notify()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	if _, err := dsession.OnEvent(ctx, s.onSessionEvent); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, s); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, analyticsMethods...)
	return err
}

type reportArgs struct {
	Event ProductEvent `remote:"event"`
}

func (s *ProductAnalytics) dispose() {
	s.mu.Lock()
	s.active = false
	environment := s.environment
	s.mu.Unlock()
	s.notify()
	s.cancel()
	if environment != nil {
		<-environment.done
	}
}

func (s *ProductAnalytics) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for listener := range s.listeners {
		select {
		case listener <- struct{}{}:
		default:
		}
	}
}

// Enabled reads the collection policy: whether this Host currently accepts Desktop analytics.
func (s *ProductAnalytics) Enabled() bool {
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	enabled, _ := s.config.Enabled.Get().(bool)
	return active && enabled
}

// WatchPolicy streams the effective policy initially and after live
// configuration edits, until cancellation or service disposal.
func (s *ProductAnalytics) WatchPolicy(signal context.Context, yield func(bool) error) error {
	changed := make(chan struct{}, 1)
	s.mu.Lock()
	s.listeners[changed] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.listeners, changed)
		s.mu.Unlock()
	}()
	for {
		s.mu.Lock()
		active := s.active
		s.mu.Unlock()
		if !active || signal.Err() != nil {
			return nil
		}
		if err := yield(s.Enabled()); err != nil {
			return err
		}
		select {
		case <-changed:
		case <-signal.Done():
		}
	}
}

// Report submits selected Desktop fields with cached static environment and
// fresh identity. The first intake waits for bounded environment queries;
// concurrent intakes share them. Missing identity is omitted; failed
// environment fields carry fixed reasons. It returns after local submission.
func (s *ProductAnalytics) Report(event ProductEvent) {
	if !s.Enabled() {
		return
	}
	s.mu.Lock()
	if s.environment == nil {
		future := &environmentFuture{done: make(chan struct{})}
		s.environment = future
		options := QueryOptions{
			TimeoutMillis: s.config.EnvironmentQueryTimeoutMillis, MaxOutputBytes: s.config.EnvironmentQueryMaxOutputBytes,
			Signal: s.lifetime,
		}
		go func() {
			defer close(future.done)
			future.value = s.collect(options)
		}()
	}
	environment := s.environment
	s.mu.Unlock()

	identity := make(chan map[string]any, 1)
	go func() { identity <- s.deviceIdentity() }()
	<-environment.done
	id := <-identity
	if !s.Enabled() {
		return
	}
	attributes := map[string]any{}
	for key, value := range event.Attributes {
		attributes[key] = value
	}
	for _, field := range environment.value.metadata() {
		attributes[field[0].(string)] = field[1]
	}
	if missing := environment.value.missingList(); missing != "" {
		attributes["missing_fields"] = missing
	}
	if deviceID, ok := id["deviceId"].(string); ok {
		attributes["device_id"] = deviceID
	}
	if userID, ok := id["userId"].(string); ok {
		attributes["user_id"] = userID
	}
	if s.config.AppVersion != nil {
		attributes["app_version"] = *s.config.AppVersion
	}
	record := map[string]any{
		"eventName": event.EventName, "attributes": attributes, "timestamp": event.Timestamp, "body": event.EventName,
	}
	if err := s.emit(record); err != nil {
		s.ctx.Logger().Warn("Product analytics submission failed", map[string]any{"error": err.Error()})
	}
}

func (s *ProductAnalytics) deviceIdentity() (identity map[string]any) {
	defer func() {
		if recover() != nil {
			identity = nil
		}
	}()
	service, ok := s.ctx.GetNamed(DeepseekAccountServiceName)
	if !ok {
		return nil
	}
	provider, ok := service.(DeviceIdentityProvider)
	if !ok {
		return nil
	}
	identity, err := provider.GetDeviceIdentity(s.lifetime)
	if err != nil {
		return nil
	}
	return identity
}

func (s *ProductAnalytics) emit(record map[string]any) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%v", p)
		}
	}()
	service, ok := s.ctx.GetNamed(ProductTelemetryServiceName)
	if !ok {
		return errors.New("productTelemetry is not available")
	}
	emitter, ok := service.(ProductTelemetryEmitter)
	if !ok {
		return errors.New("productTelemetry does not implement Emit")
	}
	return emitter.Emit(record)
}

// onSessionEvent collects live manual and automatic compaction
// (`compaction/start`; a null turn is manual).
func (s *ProductAnalytics) onSessionEvent(target *dsession.Session, event dsession.SessionEvent) {
	if target == nil || event.Type != "compaction/start" {
		return
	}
	// `event.data.turn === null` marks a manual compaction; the payload is the
	// lossless JSON value the store committed, so decode it generically.
	var data map[string]any
	_ = event.DecodeData(&data)
	trigger := "auto"
	if turn, present := data["turn"]; !present || turn == nil {
		trigger = "manual"
	}
	sessionID := string(target.ID())
	report := ProductEvent{
		EventName: "context_compression", Timestamp: float64(nowMillis()),
		Attributes: map[string]any{"session_id": sessionID, "trigger_type": trigger},
	}
	go s.Report(report)
}

// analyticsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func analyticsOf(inv *gateway.Invocation) *ProductAnalytics {
	return gateway.MustReceiver[*ProductAnalytics](inv)
}

// analyticsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var analyticsMethods = []gateway.Method{
	gateway.Unary(ServiceName, "enabled", func(inv *gateway.Invocation, _ struct{}) (bool, error) {
		return analyticsOf(inv).Enabled(), nil
	}, gateway.WithService(ServiceName)),
	gateway.Unary(ServiceName, "report", func(inv *gateway.Invocation, args reportArgs) (gateway.Void, error) {
		analyticsOf(inv).Report(args.Event)
		return gateway.Void{}, nil
	}, gateway.WithService(ServiceName)),
	gateway.Stream(ServiceName, "watchPolicy", func(inv *gateway.Invocation, _ struct{}, yield func(bool) error) error {
		return analyticsOf(inv).WatchPolicy(inv.Signal, yield)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, analyticsMethods...) }
