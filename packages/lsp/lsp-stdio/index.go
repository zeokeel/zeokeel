// Port of DSH packages/lsp/lsp-stdio/src/index.ts.
//
// Generic stdio language-server backend for `ctx.lsp`. One plugin instance
// configures a named table of server commands and registers one isolated
// provider for each entry. Every provider lazily single-flights one server
// process per canonical workspace target, serves transient-open queries
// through it, and replaces a selected transport that fails before or during
// the next read-only query. Providers read sources through `ctx.fs` and
// launch servers through `ctx.subprocess`, so both local and remote
// implementations share one host. Disposal unregisters from `ctx.lsp` and
// tears down every live server.

package lspstdio

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name for loader diagnostics.
const Name = "lsp-stdio"

// Inject are the services required by this plugin.
var Inject = []string{fs.ServiceName, lsp.ServiceName, subprocess.ServiceName}

const (
	defaultMaxMessageBytes   = 16_000_000
	defaultMaxStderrBytes    = 1_000_000
	defaultMaxDocumentBytes  = 4_000_000
	defaultShutdownTimeoutMs = 5_000
	defaultKillGraceMs       = 2_000
)

// LspLocalServerConfig is one configured local language server and its host
// bounds, after schemastery has filled every default.
type LspLocalServerConfig struct {
	// Command is the executable to spawn (absolute, or resolved on PATH at load).
	Command string `json:"command"`
	// Args are passed to the executable (no shell).
	Args []string `json:"args"`
	// Env holds extra env vars merged on top of the scrubbed ambient env.
	Env map[string]string `json:"env"`
	// ExtensionToLanguage maps lowercase leading-dot extensions to LSP language ids.
	ExtensionToLanguage map[string]string `json:"extensionToLanguage"`
	// InitializationOptions are static `initialize` options forwarded to the server.
	InitializationOptions any `json:"initializationOptions"`
	// Configuration is the static answer to every `workspace/configuration` item.
	Configuration any `json:"configuration"`
	// MaxMessageBytes is the largest single framed message accepted from the server.
	MaxMessageBytes float64 `json:"maxMessageBytes"`
	// MaxStderrBytes is the largest stderr tail retained for diagnostics.
	MaxStderrBytes float64 `json:"maxStderrBytes"`
	// MaxDocumentBytes is the largest source file this host will open.
	MaxDocumentBytes float64 `json:"maxDocumentBytes"`
	// ShutdownTimeoutMs is the graceful shutdown/exit budget before escalation.
	ShutdownTimeoutMs float64 `json:"shutdownTimeoutMs"`
	// KillGraceMs is the request-cancel and SIGTERM→SIGKILL grace.
	KillGraceMs float64 `json:"killGraceMs"`
}

// Config is the plugin configuration: provider id → local server configuration.
type Config struct {
	// Servers is the non-empty table of stable provider ids to independent configurations.
	Servers map[string]LspLocalServerConfig `json:"servers"`
}

// LspLocalServerConfigSchema is DSH `LspLocalServerConfig`.
var LspLocalServerConfigSchema = schemastery.Object(
	schemastery.Field("command", schemastery.String().Required()),
	schemastery.Field("args", schemastery.Array(schemastery.StringType).Default([]any{})),
	schemastery.Field("env", schemastery.Dict(schemastery.StringType).Default(map[string]any{})),
	schemastery.Field("extensionToLanguage", schemastery.Dict(schemastery.StringType).Required()),
	schemastery.Field("initializationOptions", schemastery.Any().Default(nil)),
	schemastery.Field("configuration", schemastery.Any().Default(nil)),
	schemastery.Field("maxMessageBytes", schemastery.Number().Default(defaultMaxMessageBytes)),
	schemastery.Field("maxStderrBytes", schemastery.Number().Default(defaultMaxStderrBytes)),
	schemastery.Field("maxDocumentBytes", schemastery.Number().Default(defaultMaxDocumentBytes)),
	schemastery.Field("shutdownTimeoutMs", schemastery.Number().Max(timeout.MaxTimerDelayMs).Default(defaultShutdownTimeoutMs)),
	schemastery.Field("killGraceMs", schemastery.Number().Max(timeout.MaxTimerDelayMs).Default(defaultKillGraceMs)),
)

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("servers", schemastery.Dict(LspLocalServerConfigSchema).Required()),
)

// AggregateError is JS AggregateError: a message plus every failure.
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string { return e.Message }

// Unwrap exposes every failure to errors.Is / errors.As.
func (e *AggregateError) Unwrap() []error { return e.Errors }

// ErrorName reports the JS class name.
func (e *AggregateError) ErrorName() string { return "AggregateError" }

// throwTeardownFailures propagates teardown failures only after every sibling
// has settled.
func throwTeardownFailures(results []error, message string) error {
	failures := []error{}
	for _, err := range results {
		if err != nil {
			failures = append(failures, err)
		}
	}
	switch len(failures) {
	case 0:
		return nil
	case 1:
		return failures[0]
	}
	return &AggregateError{Message: message, Errors: failures}
}

// LspQueryTeardownError is a coded query failure whose instance teardown also
// failed. It keeps the query failure's name and code so tool results route on
// the query outcome; Cause aggregates both failures.
type LspQueryTeardownError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError (and through it the aggregate cause).
func (e *LspQueryTeardownError) Unwrap() error { return e.HarnessError }

// queryAndTeardownFailure combines a query failure with the teardown failure
// of its instance.
func queryAndTeardownFailure(query, teardown error) error {
	both := &AggregateError{Message: "LSP operation and teardown failed", Errors: []error{query, teardown}}
	if coded, ok := query.(dsherror.Coded); ok {
		name := "HarnessError"
		if named, ok := query.(interface{ ErrorName() string }); ok {
			name = named.ErrorName()
		}
		return &LspQueryTeardownError{dsherror.Named(name,
			fmt.Sprintf("%s; language server teardown also failed: %s", query.Error(), teardown.Error()),
			coded.ErrorCode(), both)}
	}
	return both
}

// Plugin is the Loader row `@deepseek-ai/dsh-lsp-stdio` (DSH namespace plugin `apply`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the configured stdio LSP providers. It resolves every
// executable at load before publishing any provider; each process launches
// lazily on its first matching query.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply is DSH `apply(ctx, config)` over a resolved configuration.
func Apply(ctx cordis.Context, config Config) error {
	if len(config.Servers) == 0 {
		return errors.New("lsp-stdio: servers must contain at least one server")
	}
	fileSystem, ok := cordis.Get(ctx, fs.Key)
	if !ok {
		return errors.New("lsp-stdio: fs service is unavailable")
	}
	registry, ok := cordis.Get(ctx, lsp.Key)
	if !ok {
		return errors.New("lsp-stdio: lsp service is unavailable")
	}
	runtime, ok := cordis.Get(ctx, subprocess.Key)
	if !ok {
		return errors.New("lsp-stdio: subprocess service is unavailable")
	}
	ids := make([]string, 0, len(config.Servers))
	for id := range config.Servers {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// Resolve every server-local setting before registration so a bad later
	// command or bound cannot publish an earlier provider.
	setup, abortSetup := context.WithCancelCause(context.Background())
	defer abortSetup(nil)
	providers := make([]*LocalLspProvider, len(ids))
	errs := make([]error, len(ids))
	var firstErr error
	var firstMu sync.Mutex
	var wg sync.WaitGroup
	for index, providerID := range ids {
		wg.Add(1)
		go func(index int, providerID string) {
			defer wg.Done()
			provider, err := func() (*LocalLspProvider, error) {
				if strings.TrimSpace(providerID) == "" {
					return nil, errors.New("lsp-stdio: server ids must be non-empty strings")
				}
				resolved := config.Servers[providerID]
				if err := validateServerConfig(providerID, resolved); err != nil {
					return nil, err
				}
				executable, err := runtime.ResolveExecutable(setup, resolved.Command, resolved.Env)
				if err != nil {
					return nil, err
				}
				if setup.Err() != nil {
					return nil, context.Cause(setup)
				}
				return newLocalLspProvider(providerID, fileSystem, resolved, executable, runtime.Spawn), nil
			}()
			if err != nil {
				errs[index] = err
				firstMu.Lock()
				if firstErr == nil {
					firstErr = err
					abortSetup(err)
				}
				firstMu.Unlock()
				return
			}
			providers[index] = provider
		}(index, providerID)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}

	disposers := []func(){}
	for _, provider := range providers {
		dispose, err := registry.RegisterProvider(ctx, provider)
		if err != nil {
			for k := len(disposers) - 1; k >= 0; k-- {
				disposers[k]()
			}
			return err
		}
		disposers = append(disposers, dispose)
	}
	_, err := ctx.EffectAsyncLabeled("lsp-stdio.registerProviders", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			// Remove every route before process teardown so no new query can
			// enter a draining provider.
			for k := len(disposers) - 1; k >= 0; k-- {
				disposers[k]()
			}
			results := make([]error, len(providers))
			var teardown sync.WaitGroup
			for index, provider := range providers {
				teardown.Add(1)
				go func(index int, provider *LocalLspProvider) {
					defer teardown.Done()
					results[index] = provider.DisposeAll()
				}(index, provider)
			}
			teardown.Wait()
			return throwTeardownFailures(results, "lsp-stdio provider teardown failed")
		}}
	})
	if err != nil {
		for k := len(disposers) - 1; k >= 0; k-- {
			disposers[k]()
		}
		return err
	}
	return nil
}

// validateServerConfig validates one resolved server entry before any
// provider in the table is registered.
func validateServerConfig(providerID string, resolved LspLocalServerConfig) error {
	// Teardown budgets feed deadline(), whose <= 0 is the internal no-timeout sentinel.
	if err := assertTimer(providerID, "shutdownTimeoutMs", resolved.ShutdownTimeoutMs); err != nil {
		return err
	}
	if err := assertTimer(providerID, "killGraceMs", resolved.KillGraceMs); err != nil {
		return err
	}
	// Byte caps must be positive.
	if err := assertPositiveInteger(providerID, "maxStderrBytes", resolved.MaxStderrBytes); err != nil {
		return err
	}
	if err := assertPositiveInteger(providerID, "maxMessageBytes", resolved.MaxMessageBytes); err != nil {
		return err
	}
	return assertPositiveInteger(providerID, "maxDocumentBytes", resolved.MaxDocumentBytes)
}

func isInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value)
}

// assertTimer rejects a timer value Node would clamp instead of scheduling as configured.
func assertTimer(providerID, name string, value float64) error {
	if !isInteger(value) || value < 1 || value > timeout.MaxTimerDelayMs {
		return fmt.Errorf("lsp-stdio: servers.%s.%s must be a positive integer no greater than %d", providerID, name, int64(timeout.MaxTimerDelayMs))
	}
	return nil
}

// assertPositiveInteger rejects a nonpositive or non-integer config value at load.
func assertPositiveInteger(providerID, name string, value float64) error {
	if !isInteger(value) || value < 1 {
		return fmt.Errorf("lsp-stdio: servers.%s.%s must be a positive integer", providerID, name)
	}
	return nil
}

// LocalLspProvider is a pooled generic provider: one server process per
// canonical workspace, created on demand.
type LocalLspProvider struct {
	id                  lsp.LspProviderId
	extensionToLanguage map[string]string
	fs                  fs.FileSystem
	config              LspLocalServerConfig
	executable          string
	spawner             ConnectionSpawner

	mu sync.Mutex
	// instances holds one live instance per stable canonical workspace identity.
	instances map[fs.FsTargetKey]*LspInstance
	// queues is one complete source-read→open→query→close serialization tail per workspace.
	queues map[fs.FsTargetKey]chan struct{}
	// workspaceLookups are canonicalizations that have not entered a queue yet.
	workspaceLookups map[chan struct{}]struct{}
	lifetime         context.Context
	endLifetime      context.CancelCauseFunc
	disposed         bool
}

var _ lsp.LspProvider = (*LocalLspProvider)(nil)

func newLocalLspProvider(providerID string, fileSystem fs.FileSystem, config LspLocalServerConfig, executable string, spawn func(subprocess.SpawnSpec) (subprocess.Handle, error)) *LocalLspProvider {
	lifetime, end := context.WithCancelCause(context.Background())
	return &LocalLspProvider{
		id:                  lsp.NewLspProviderId(providerID),
		extensionToLanguage: config.ExtensionToLanguage,
		fs:                  fileSystem,
		config:              config,
		executable:          executable,
		spawner:             spawn,
		instances:           map[fs.FsTargetKey]*LspInstance{},
		queues:              map[fs.FsTargetKey]chan struct{}{},
		workspaceLookups:    map[chan struct{}]struct{}{},
		lifetime:            lifetime,
		endLifetime:         end,
	}
}

// ID implements lsp.LspProvider.
func (p *LocalLspProvider) ID() lsp.LspProviderId { return p.id }

// ExtensionToLanguage implements lsp.LspProvider.
func (p *LocalLspProvider) ExtensionToLanguage() map[string]string { return p.extensionToLanguage }

func disposedError() error {
	return lsp.NewLspError("lsp-stdio provider is disposed", "LSP_DISPOSED", nil)
}

// assertActive rejects work that cannot publish or use a provider-owned instance.
func (p *LocalLspProvider) assertActive(signal context.Context) error {
	p.mu.Lock()
	disposed := p.disposed
	p.mu.Unlock()
	if disposed {
		return disposedError()
	}
	return throwIfAborted(signal)
}

// Query implements lsp.LspProvider.
func (p *LocalLspProvider) Query(signal context.Context, request lsp.LspProviderQuery) (lsp.LspQueryResult, error) {
	// Honor an already-aborted signal before provider I/O so a canceled request never starts a server.
	if err := p.assertActive(signal); err != nil {
		return lsp.LspQueryResult{}, err
	}
	// Fuse caller cancellation with provider disposal for every filesystem and protocol await.
	querySignal, stop := anySignal(signal, p.lifetime)
	defer stop()
	lookup := make(chan struct{})
	p.mu.Lock()
	p.workspaceLookups[lookup] = struct{}{}
	p.mu.Unlock()
	workspace, err := CanonicalizeWorkspace(querySignal, p.fs, request.WorkspaceRoot)
	p.mu.Lock()
	delete(p.workspaceLookups, lookup)
	p.mu.Unlock()
	close(lookup)
	if err != nil {
		return lsp.LspQueryResult{}, err
	}
	if err := p.assertActive(querySignal); err != nil {
		return lsp.LspQueryResult{}, err
	}
	workspaceKey := workspace.Target.TargetKey
	return p.enqueue(workspaceKey, querySignal, func() (lsp.LspQueryResult, error) {
		if err := p.assertActive(querySignal); err != nil {
			return lsp.LspQueryResult{}, err
		}
		// Read inside the workspace queue but before spawning: a queued query
		// sees current bytes when its turn starts, while an invalid source
		// still cannot leave an idle process pooled.
		source, err := ReadHostSource(querySignal, p.fs, request.FilePath, workspace, int(p.config.MaxDocumentBytes))
		if err != nil {
			return lsp.LspQueryResult{}, err
		}
		// Disposal may have snapshotted the instance map while host I/O was
		// pending. Re-check before a get-or-create so every spawned process
		// remains owned by teardown.
		if err := p.assertActive(querySignal); err != nil {
			return lsp.LspQueryResult{}, err
		}
		instance, err := p.instanceFor(workspaceKey, workspace)
		if err != nil {
			return lsp.LspQueryResult{}, err
		}
		canRetryTransport := true
		for {
			result, queryErr := instance.Query(querySignal, request, source)
			var teardownErr error
			tornDown := false
			if instance.Dead() {
				teardownErr = instance.Dispose()
				tornDown = true
				// A dead instance is never reusable, even when its final quiescence observation fails.
				p.evictIfCurrent(workspaceKey, instance)
			}
			if tornDown && teardownErr != nil {
				if queryErr != nil {
					return lsp.LspQueryResult{}, queryAndTeardownFailure(queryErr, teardownErr)
				}
				return lsp.LspQueryResult{}, teardownErr
			}
			if queryErr == nil {
				return result, nil
			}
			// A selected child can have died while idle or fail during the next
			// write. Queries are read-only, so replace that transport once and
			// retry transparently after clean disposal.
			if !canRetryTransport || !instance.IsTransportFailure(queryErr) {
				return lsp.LspQueryResult{}, queryErr
			}
			canRetryTransport = false
			if err := p.assertActive(querySignal); err != nil {
				return lsp.LspQueryResult{}, err
			}
			if instance, err = p.instanceFor(workspaceKey, workspace); err != nil {
				return lsp.LspQueryResult{}, err
			}
		}
	})
}

// enqueue serializes one complete query lifecycle for a canonical workspace.
func (p *LocalLspProvider) enqueue(workspace fs.FsTargetKey, signal context.Context, run func() (lsp.LspQueryResult, error)) (lsp.LspQueryResult, error) {
	p.mu.Lock()
	previous, ok := p.queues[workspace]
	if !ok {
		previous = make(chan struct{})
		close(previous)
	}
	// The tail follows the actual prior work even when this caller aborts its
	// wait; it never fails, so later callers serialize without inheriting an
	// earlier query's outcome.
	finished := make(chan struct{})
	tail := make(chan struct{})
	p.queues[workspace] = tail
	p.mu.Unlock()
	go func() {
		<-previous
		<-finished
		close(tail)
		p.mu.Lock()
		if p.queues[workspace] == tail {
			delete(p.queues, workspace)
		}
		p.mu.Unlock()
	}()
	defer close(finished)
	if err := waitChan(previous, signal); err != nil {
		return lsp.LspQueryResult{}, err
	}
	return run()
}

// instanceFor returns or publishes the one instance for a canonical workspace.
func (p *LocalLspProvider) instanceFor(workspaceKey fs.FsTargetKey, workspace HostWorkspace) (*LspInstance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disposed {
		return nil, disposedError()
	}
	if existing, ok := p.instances[workspaceKey]; ok {
		return existing, nil
	}
	created := p.createInstance(workspace)
	p.instances[workspaceKey] = created
	return created, nil
}

// evictIfCurrent drops the slot iff it still contains this instance.
func (p *LocalLspProvider) evictIfCurrent(workspace fs.FsTargetKey, instance *LspInstance) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.instances[workspace] == instance {
		delete(p.instances, workspace)
	}
}

func (p *LocalLspProvider) createInstance(workspace HostWorkspace) *LspInstance {
	return NewLspInstance(InstanceSpec{
		ConnectionSpec: ConnectionSpec{
			Command:         p.executable,
			Args:            p.config.Args,
			Cwd:             workspace.CanonicalPath,
			Env:             p.config.Env,
			Configuration:   p.config.Configuration,
			MaxMessageBytes: int(p.config.MaxMessageBytes),
			MaxStderrBytes:  int(p.config.MaxStderrBytes),
			KillGraceMs:     int(p.config.KillGraceMs),
		},
		WorkspaceURI:          workspace.FileURL,
		InitializationOptions: p.config.InitializationOptions,
		ShutdownTimeoutMs:     int(p.config.ShutdownTimeoutMs),
	}, p.spawner, nil)
}

// DisposeAll disposes every live instance and blocks further queries.
func (p *LocalLspProvider) DisposeAll() error {
	p.mu.Lock()
	p.disposed = true
	live := make([]*LspInstance, 0, len(p.instances))
	for _, instance := range p.instances {
		live = append(live, instance)
	}
	draining := make([]chan struct{}, 0, len(p.queues))
	for _, tail := range p.queues {
		draining = append(draining, tail)
	}
	resolving := make([]chan struct{}, 0, len(p.workspaceLookups))
	for lookup := range p.workspaceLookups {
		resolving = append(resolving, lookup)
	}
	p.instances = map[fs.FsTargetKey]*LspInstance{}
	p.mu.Unlock()
	p.endLifetime(disposedError())
	results := make([]error, len(live))
	var wg sync.WaitGroup
	for index, instance := range live {
		wg.Add(1)
		go func(index int, instance *LspInstance) {
			defer wg.Done()
			results[index] = instance.Dispose()
		}(index, instance)
	}
	wg.Wait()
	for _, tail := range draining {
		<-tail
	}
	for _, lookup := range resolving {
		<-lookup
	}
	p.mu.Lock()
	p.queues = map[fs.FsTargetKey]chan struct{}{}
	p.workspaceLookups = map[chan struct{}]struct{}{}
	p.mu.Unlock()
	return throwTeardownFailures(results, "lsp-stdio instance teardown failed")
}
