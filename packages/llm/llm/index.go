// Port of DSH packages/llm/llm/src/index.ts.
//
// LLM service: adapter registry with a waterfall-interceptable streaming call
// API. Exports the `llm` service (LlmRuntime), the LlmAdapter contract for
// provider backends, LlmError, and BlockAssembler for chunk assembly.

package llm

import (
	"context"
	"fmt"
	"iter"
	"math"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ServiceName is the Cordis service name (`ctx.llm`).
const ServiceName = "llm"

// Key resolves the mounted LlmRuntime.
var Key = cordis.NewServiceKey[*LlmRuntime](ServiceName)

// attachmentsKey / fsKey are the structural faces of the optional services
// dsh-llm consults for file handle paths.
var (
	attachmentsKey = cordis.NewServiceKey[AttachmentHostPaths]("attachments")
	fsKey          = cordis.NewServiceKey[ProcessPathMapper]("fs")
)

// ChunkStream is the stream of one model call (DSH
// `AsyncIterable<StreamChunk>`). An adapter yields (chunk, nil), or one
// (zero, err) to fail; breaking out of the loop is DSH's iterator.return().
type ChunkStream = iter.Seq2[StreamChunk, error]

// ChunksOf adapts a fixed chunk list to a ChunkStream.
func ChunksOf(chunks ...StreamChunk) ChunkStream {
	return func(yield func(StreamChunk, error) bool) {
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// FailedStream is a stream that fails immediately with err.
func FailedStream(err error) ChunkStream {
	return func(yield func(StreamChunk, error) bool) { yield(StreamChunk{}, err) }
}

// LlmErrorOptions are the structured provider facts and cause accepted by
// NewLlmError.
type LlmErrorOptions struct {
	Status               *int
	ProviderRetryAfterMs *float64
	RequestID            ProviderRequestID
	OffloadImages        *int
	Cause                error
}

// LlmError is the typed error for LLM-related failures; its Code is shared
// taxonomy (e.g. AUTH, RATE_LIMIT, NO_ADAPTER).
type LlmError struct {
	*dsherror.HarnessError
	// Failure holds the serializable facts retained beside this error.
	Failure LlmFailure
}

// LlmFailure implements LlmFailureCarrier.
func (e *LlmError) LlmFailure() LlmFailure { return e.Failure }

// NewLlmError builds an LlmError. Like DSH's constructor it rejects an empty
// message/code or invalid facts — here by panicking, since those are
// programming errors at the raising site.
func NewLlmError(message, code string, options *LlmErrorOptions) *LlmError {
	if message == "" {
		panic("LlmError message must be a non-empty string")
	}
	if code == "" {
		panic("LlmError code must be a non-empty string")
	}
	if options == nil {
		options = &LlmErrorOptions{}
	}
	if options.Status != nil && (*options.Status < 100 || *options.Status > 599) {
		panic("LlmError status must be an integer from 100 through 599")
	}
	if options.ProviderRetryAfterMs != nil {
		delay := *options.ProviderRetryAfterMs
		if math.IsNaN(delay) || math.IsInf(delay, 0) || delay <= 0 {
			panic("LlmError providerRetryAfterMs must be a positive finite number")
		}
	}
	failure := cloneFailure(LlmFailure{
		Message: message, Code: code, Status: options.Status, ProviderRetryAfterMs: options.ProviderRetryAfterMs,
		RequestID: options.RequestID, OffloadImages: options.OffloadImages,
	})
	return &LlmError{HarnessError: dsherror.Named("LlmError", message, code, options.Cause), Failure: failure}
}

// LlmErrorFromFailure raises an observed failure again with its own code.
func LlmErrorFromFailure(failure LlmFailure, cause error) *LlmError {
	return NewLlmError(failure.Message, failure.Code, &LlmErrorOptions{
		Status: failure.Status, ProviderRetryAfterMs: failure.ProviderRetryAfterMs, RequestID: failure.RequestID,
		OffloadImages: failure.OffloadImages, Cause: cause,
	})
}

func llmError(message, code string) *LlmError { return NewLlmError(message, code, nil) }

// PreparedAdapterCall is one adapter-owned model-resolution generation bound
// to its eventual stream call.
type PreparedAdapterCall struct {
	// Model is exact model metadata from the same adapter generation.
	Model LlmResolvedModelInfo
	// Stream dispatches through that generation.
	Stream func(options *GenerateOptions) ChunkStream
}

// LlmAdapter is the provider-wire adapter contract: the one required method
// streams a call. Register implementations with RegisterAdapter. Every
// provider HTTP request must include AttributionHeaders. The optional
// interfaces below carry DSH's overridable base-class methods; the runtime
// applies DSH's defaults for the ones an adapter does not implement.
// Adapters are compared by identity, so use pointer types.
type LlmAdapter interface {
	// Stream streams one model call as raw chunks; it must honor
	// options.Signal.
	Stream(options *GenerateOptions) ChunkStream
}

// ProviderInfoAdapter describes one owned route (default {id, name: id}).
type ProviderInfoAdapter interface {
	ProviderInfo(provider string) LlmProviderInfo
}

// RetryPolicyAdapter returns the provider-owned retry policy (nil = normal
// defaults).
type RetryPolicyAdapter interface {
	ProviderRetryPolicy(provider string) *ResolvedRetryPolicy
}

// ImagePricingAdapter resolves request-image pricing without I/O (nil =
// none).
type ImagePricingAdapter interface {
	ImageRequestPricing(provider, model string) LlmImageRequestPricing
}

// ImageTargetAdapter resolves the image request projection (default: the
// normalized image unchanged). An error is DSH's synchronous throw.
type ImageTargetAdapter interface {
	ImageRequestTarget(provider, model string, image ImageAttachmentRef) (ImageRequestTarget, error)
}

// ModelCatalogAdapter lists advertised models (default: none).
type ModelCatalogAdapter interface {
	ListModels(provider string) ([]LlmModelInfo, error)
}

// ModelResolverAdapter resolves exact model metadata (default {provider, id:
// model, name: model}); signal cancels asynchronous lookup.
type ModelResolverAdapter interface {
	ResolveModel(signal context.Context, provider, model string) (LlmResolvedModelInfo, error)
}

// CallPreparerAdapter binds model metadata and dispatch to one adapter
// generation (default: ResolveModel + Stream).
type CallPreparerAdapter interface {
	PrepareCall(signal context.Context, provider, model string) (PreparedAdapterCall, error)
}

// AdapterProviderInfo is the adapter's providerInfo with DSH's default.
func AdapterProviderInfo(adapter LlmAdapter, provider string) LlmProviderInfo {
	if described, ok := adapter.(ProviderInfoAdapter); ok {
		return described.ProviderInfo(provider)
	}
	return LlmProviderInfo{ID: provider, Name: provider}
}

// AdapterImageRequestTarget is the adapter's imageRequestTarget with DSH's
// default; an error is the adapter's throw.
func AdapterImageRequestTarget(adapter LlmAdapter, provider, model string, image ImageAttachmentRef) (ImageRequestTarget, error) {
	if targeted, ok := adapter.(ImageTargetAdapter); ok {
		return targeted.ImageRequestTarget(provider, model, image)
	}
	return ImageRequestTarget{Width: image.Width, Height: image.Height, MaxImageBytes: image.Bytes, ImageTargetBytes: image.Bytes}, nil
}

// AdapterResolveModel is the adapter's resolveModel with DSH's default.
func AdapterResolveModel(adapter LlmAdapter, signal context.Context, provider, model string) (LlmResolvedModelInfo, error) {
	if resolver, ok := adapter.(ModelResolverAdapter); ok {
		return resolver.ResolveModel(signal, provider, model)
	}
	return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

// AdapterPrepareCall is the adapter's prepareCall with DSH's default.
func AdapterPrepareCall(adapter LlmAdapter, signal context.Context, provider, model string) (PreparedAdapterCall, error) {
	if preparer, ok := adapter.(CallPreparerAdapter); ok {
		return preparer.PrepareCall(signal, provider, model)
	}
	info, err := AdapterResolveModel(adapter, signal, provider, model)
	if err != nil {
		return PreparedAdapterCall{}, err
	}
	return PreparedAdapterCall{Model: info, Stream: adapter.Stream}, nil
}

func sameAdapter(a, b LlmAdapter) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if reflect.TypeOf(a) != reflect.TypeOf(b) || !reflect.TypeOf(a).Comparable() {
		return false
	}
	return a == b
}

// PreparedLlmCall is one model call whose config and adapter registration
// were resolved together.
type PreparedLlmCall struct {
	// Config is the detached config with adapter-owned defaults materialized.
	Config LlmCallConfig
	// RetryPolicy is captured with the adapter registration.
	RetryPolicy ResolvedRetryPolicy
	// Context is the resolved context metadata (nil = unknown).
	Context *LlmModelContext
	// InputModalities are the exact model modalities (nil = unknown).
	InputModalities []ModelModality
	// SystemPromptUpdate / ToolUpdate are the exact model update modes.
	SystemPromptUpdate string
	ToolUpdate         string
	// AdapterDefaults marks fields materialized by the captured adapter.
	AdapterDefaults LlmCallConfigAdapterDefaults

	runtime      *LlmRuntime
	registration *adapterRegistration
	modelInfo    LlmResolvedModelInfo
	adapterCall  PreparedAdapterCall
	dispatched   atomic.Bool
}

// Stream dispatches this call once through the captured registration. The
// request's call-config fields must match Config; reuse or mismatch fails
// with INVALID_PREPARED_CALL.
func (p *PreparedLlmCall) Stream(options *GenerateOptions) (ChunkStream, error) {
	if p.dispatched.Load() {
		return nil, llmError("a prepared LLM call can only be dispatched once", "INVALID_PREPARED_CALL")
	}
	if !CallConfigEquals(options.CallConfig(), p.Config) {
		return nil, llmError("prepared LLM call config changed before adapter dispatch", "INVALID_PREPARED_CALL")
	}
	if !p.dispatched.CompareAndSwap(false, true) {
		return nil, llmError("a prepared LLM call can only be dispatched once", "INVALID_PREPARED_CALL")
	}
	return p.runtime.streamWithRegistration(options, &preparedDispatch{
		registration: p.registration, config: p.Config.Clone(), modelInfo: p.modelInfo, dispatch: p.adapterCall.Stream,
	}), nil
}

// AdapterRegistrationHandle is what RegisterAdapter returns: the disposer
// plus an atomic route replacement for the same adapter instance.
type AdapterRegistrationHandle struct {
	dispose func()
	replace func(providers []string) error
}

// Dispose releases every route this registration currently holds.
func (h *AdapterRegistrationHandle) Dispose() { h.dispose() }

// Replace swaps this registration's routes for providers, validating the
// whole candidate set first; an empty set is legal. A released registration
// fails with REGISTRATION_DISPOSED.
func (h *AdapterRegistrationHandle) Replace(providers []string) error { return h.replace(providers) }

// DirectoryRegistrationHandle is a live configurable-provider registration.
type DirectoryRegistrationHandle struct {
	dispose func()
	replace func(entries []LlmConfigurableProvider) error
}

// Dispose withdraws every entry this registration currently holds.
func (h *DirectoryRegistrationHandle) Dispose() { h.dispose() }

// Replace swaps this registration's entries atomically.
func (h *DirectoryRegistrationHandle) Replace(entries []LlmConfigurableProvider) error {
	return h.replace(entries)
}

// ModelDiscovery interrogates one endpoint and must honor signal.
type ModelDiscovery func(signal context.Context, request LlmModelDiscoveryRequest) ([]LlmDiscoveredModel, error)

type adapterRegistration struct {
	adapter     LlmAdapter
	provider    LlmProviderInfo
	retryPolicy ResolvedRetryPolicy
}

type preparedDispatch struct {
	registration *adapterRegistration
	config       LlmCallConfig
	modelInfo    LlmResolvedModelInfo
	dispatch     func(options *GenerateOptions) ChunkStream
}

// LlmRuntime is the `llm` service: an adapter registry plus a streaming
// model-call API, interceptable via the `llm/stream` waterfall. Safe for
// concurrent use.
type LlmRuntime struct {
	ctx cordis.Context

	mu            sync.RWMutex
	adapterOrder  []string
	adapters      map[string]*adapterRegistration
	directoryKeys []string
	directory     map[string]LlmConfigurableProvider
	discoveries   map[string]ModelDiscovery
}

// NewLlmRuntime constructs the service owned by ctx.
func NewLlmRuntime(ctx cordis.Context) *LlmRuntime {
	return &LlmRuntime{
		ctx: ctx, adapters: map[string]*adapterRegistration{}, directory: map[string]LlmConfigurableProvider{},
		discoveries: map[string]ModelDiscovery{},
	}
}

// Name implements cordis.Service.
func (r *LlmRuntime) Name() string { return ServiceName }

// emitAdaptersUpdated notifies topology observers; the kernel contains each
// listener independently, so one broken listener cannot veto the commit.
func (r *LlmRuntime) emitAdaptersUpdated() { r.ctx.Emit(EventAdaptersUpdated) }

// ownedEffect runs body under ctx's fiber as one effect whose cleanup is
// release. A body error leaves nothing registered.
func ownedEffect(ctx cordis.Context, label string, body func() error, release func()) (func(), error) {
	var failure error
	disposer, err := ctx.EffectLabeled(label, func() cordis.Effect {
		if failure = body(); failure != nil {
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(release)}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer.Dispose, nil
}

// RegisterAdapter registers adapter for the given provider routes, owned by
// the caller's ctx (disposed with its fiber). It fails with
// DUPLICATE_ADAPTER if any provider already has an adapter (all-or-nothing)
// and INVALID_ADAPTER for an empty set, an empty name, or bad metadata.
func (r *LlmRuntime) RegisterAdapter(ctx cordis.Context, providers []string, adapter LlmAdapter) (*AdapterRegistrationHandle, error) {
	var (
		owned    []string
		released bool
		guard    sync.Mutex
	)
	commit := func(next []string) error {
		r.mu.Lock()
		registrations, err := r.prepareRoutes(next, adapter, owned)
		if err != nil {
			r.mu.Unlock()
			return err
		}
		r.commitRoutes(&owned, registrations)
		r.mu.Unlock()
		r.emitAdaptersUpdated()
		return nil
	}
	dispose, err := ownedEffect(ctx, "llm.registerAdapter()", func() error {
		if len(providers) == 0 {
			return llmError("an adapter must register at least one provider", "INVALID_ADAPTER")
		}
		guard.Lock()
		defer guard.Unlock()
		return commit(providers)
	}, func() {
		guard.Lock()
		released = true
		r.mu.Lock()
		for _, provider := range owned {
			r.deleteAdapter(provider)
		}
		owned = nil
		r.mu.Unlock()
		guard.Unlock()
		r.emitAdaptersUpdated()
	})
	if err != nil {
		return nil, err
	}
	return &AdapterRegistrationHandle{
		dispose: dispose,
		replace: func(next []string) error {
			guard.Lock()
			defer guard.Unlock()
			if released {
				return llmError("a disposed adapter registration cannot replace its routes", "REGISTRATION_DISPOSED")
			}
			return commit(next)
		},
	}, nil
}

// prepareRoutes validates one candidate route set (under r.mu).
func (r *LlmRuntime) prepareRoutes(providers []string, adapter LlmAdapter, owned []string) ([]*adapterRegistration, error) {
	unique := map[string]bool{}
	registrations := []*adapterRegistration{}
	for _, provider := range providers {
		if provider == "" {
			return nil, llmError("adapter provider names must be non-empty", "INVALID_ADAPTER")
		}
		_, taken := r.adapters[provider]
		if unique[provider] || (taken && !slices.Contains(owned, provider)) {
			return nil, llmError(fmt.Sprintf("an adapter for provider %q is already registered", provider), "DUPLICATE_ADAPTER")
		}
		info := AdapterProviderInfo(adapter, provider)
		if info.ID != provider || info.Name == "" {
			return nil, llmError(fmt.Sprintf("adapter metadata for provider %q must preserve its id and have a non-empty name", provider), "INVALID_ADAPTER")
		}
		unique[provider] = true
		var policy ResolvedRetryPolicy
		if owner, ok := adapter.(RetryPolicyAdapter); ok && owner.ProviderRetryPolicy(provider) != nil {
			policy = owner.ProviderRetryPolicy(provider).Clone()
		} else {
			var err error
			if policy, err = ResolveRetryPolicy(nil, fmt.Sprintf("llm: provider %q retryPolicy", provider)); err != nil {
				return nil, err
			}
		}
		registrations = append(registrations, &adapterRegistration{adapter: adapter, provider: info, retryPolicy: policy})
	}
	return registrations, nil
}

// commitRoutes swaps a registration's routes in one section (under r.mu).
func (r *LlmRuntime) commitRoutes(owned *[]string, registrations []*adapterRegistration) {
	for _, provider := range *owned {
		r.deleteAdapter(provider)
	}
	*owned = nil
	for _, registration := range registrations {
		id := registration.provider.ID
		r.adapters[id] = registration
		r.adapterOrder = append(r.adapterOrder, id)
		*owned = append(*owned, id)
	}
}

func (r *LlmRuntime) deleteAdapter(provider string) {
	if _, ok := r.adapters[provider]; !ok {
		return
	}
	delete(r.adapters, provider)
	r.adapterOrder = slices.DeleteFunc(r.adapterOrder, func(candidate string) bool { return candidate == provider })
}

// ListProviders describes provider routes with a registered adapter, in
// registration order (Remote `llm/listProviders`).
func (r *LlmRuntime) ListProviders() []LlmProviderInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]LlmProviderInfo, 0, len(r.adapterOrder))
	for _, provider := range r.adapterOrder {
		out = append(out, r.adapters[provider].provider)
	}
	return out
}

// RegisterConfigurableProviders declares provider routes an adapter plugin
// can activate through configuration, owned by the caller's ctx.
// All-or-nothing: an empty list (INVALID_DIRECTORY), an invalid entry, or a
// provider already declared (DUPLICATE_DIRECTORY) registers nothing.
func (r *LlmRuntime) RegisterConfigurableProviders(ctx cordis.Context, entries []LlmConfigurableProvider) (*DirectoryRegistrationHandle, error) {
	var (
		held     []string
		disposed bool
		guard    sync.Mutex
	)
	commit := func(candidates []LlmConfigurableProvider) error {
		r.mu.Lock()
		detached := make([]LlmConfigurableProvider, 0, len(candidates))
		seen := map[string]bool{}
		for _, entry := range candidates {
			if entry.Provider == "" || entry.DisplayName == "" || entry.SettingsNs == "" {
				r.mu.Unlock()
				return llmError("configurable providers need a non-empty provider, displayName, and settingsNs", "INVALID_DIRECTORY")
			}
			if slices.Contains(entry.SettingsPath, "") {
				r.mu.Unlock()
				return llmError(fmt.Sprintf("configurable provider %q has an empty settingsPath segment", entry.Provider), "INVALID_DIRECTORY")
			}
			_, taken := r.directory[entry.Provider]
			if (taken && !slices.Contains(held, entry.Provider)) || seen[entry.Provider] {
				r.mu.Unlock()
				return llmError(fmt.Sprintf("configurable provider %q is already declared", entry.Provider), "DUPLICATE_DIRECTORY")
			}
			seen[entry.Provider] = true
			detached = append(detached, detachDirectoryEntry(entry))
		}
		for _, provider := range held {
			r.deleteDirectory(provider)
		}
		held = nil
		for _, entry := range detached {
			r.directory[entry.Provider] = entry
			r.directoryKeys = append(r.directoryKeys, entry.Provider)
			held = append(held, entry.Provider)
		}
		r.mu.Unlock()
		r.emitAdaptersUpdated()
		return nil
	}
	dispose, err := ownedEffect(ctx, "llm.registerConfigurableProviders()", func() error {
		if len(entries) == 0 {
			return llmError("a configurable-provider registration must declare at least one provider", "INVALID_DIRECTORY")
		}
		guard.Lock()
		defer guard.Unlock()
		return commit(entries)
	}, func() {
		guard.Lock()
		disposed = true
		r.mu.Lock()
		for _, provider := range held {
			r.deleteDirectory(provider)
		}
		held = nil
		r.mu.Unlock()
		guard.Unlock()
		r.emitAdaptersUpdated()
	})
	if err != nil {
		return nil, err
	}
	return &DirectoryRegistrationHandle{
		dispose: dispose,
		replace: func(next []LlmConfigurableProvider) error {
			guard.Lock()
			defer guard.Unlock()
			if disposed {
				return llmError("this configurable-provider registration was disposed", "REGISTRATION_DISPOSED")
			}
			return commit(next)
		},
	}, nil
}

func (r *LlmRuntime) deleteDirectory(provider string) {
	if _, ok := r.directory[provider]; !ok {
		return
	}
	delete(r.directory, provider)
	r.directoryKeys = slices.DeleteFunc(r.directoryKeys, func(candidate string) bool { return candidate == provider })
}

// ListConfigurableProviders lists every declared configurable provider,
// registered or dormant, in declaration order (Remote
// `llm/listConfigurableProviders`).
func (r *LlmRuntime) ListConfigurableProviders() []LlmConfigurableProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]LlmConfigurableProvider, 0, len(r.directoryKeys))
	for _, provider := range r.directoryKeys {
		out = append(out, detachDirectoryEntry(r.directory[provider]))
	}
	return out
}

// RegisterModelDiscovery offers to interrogate provider endpoints for the
// settings namespace the caller's plugin owns; disposed with its fiber.
func (r *LlmRuntime) RegisterModelDiscovery(ctx cordis.Context, settingsNs string, discover ModelDiscovery) (func(), error) {
	return ownedEffect(ctx, "llm.registerModelDiscovery()", func() error {
		if settingsNs == "" {
			return llmError("model discovery needs a non-empty settings namespace", "INVALID_DISCOVERY")
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, taken := r.discoveries[settingsNs]; taken {
			return llmError(fmt.Sprintf("model discovery for %q is already registered", settingsNs), "DUPLICATE_DISCOVERY")
		}
		r.discoveries[settingsNs] = discover
		return nil
	}, func() {
		r.mu.Lock()
		delete(r.discoveries, settingsNs)
		r.mu.Unlock()
	})
}

// DiscoverModels interrogates one provider endpoint for the models it
// advertises, deduplicated in endpoint order. signal may be nil.
func (r *LlmRuntime) DiscoverModels(signal context.Context, settingsNs string, request LlmModelDiscoveryRequest) ([]LlmDiscoveredModel, error) {
	r.mu.RLock()
	discover, ok := r.discoveries[settingsNs]
	r.mu.RUnlock()
	if !ok {
		return nil, llmError(fmt.Sprintf("no model discovery is registered for %q", settingsNs), "NO_DISCOVERY")
	}
	if request.Provider == "" && request.BaseURL == "" {
		return nil, llmError("model discovery needs a provider route or a baseURL", "INVALID_DISCOVERY")
	}
	discovered, err := discover(signal, request)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	models := []LlmDiscoveredModel{}
	for _, model := range discovered {
		if model.ID == "" || seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		detached := model
		if model.InputModalities != nil {
			detached.InputModalities = append([]ModelModality{}, model.InputModalities...)
		}
		models = append(models, detached)
	}
	return models, nil
}

// ProviderRetryPolicy resolves the retry policy captured when one provider
// route was registered.
func (r *LlmRuntime) ProviderRetryPolicy(provider string) (ResolvedRetryPolicy, error) {
	registration, err := r.registration(provider)
	if err != nil {
		return ResolvedRetryPolicy{}, err
	}
	return registration.retryPolicy.Clone(), nil
}

// ImageRequestPricing resolves the owning adapter's request-image pricing;
// nil when the provider is unregistered or declares none.
func (r *LlmRuntime) ImageRequestPricing(provider, model string) LlmImageRequestPricing {
	r.mu.RLock()
	registration := r.adapters[provider]
	r.mu.RUnlock()
	if registration == nil {
		return nil
	}
	if pricing, ok := registration.adapter.(ImagePricingAdapter); ok {
		return pricing.ImageRequestPricing(provider, model)
	}
	return nil
}

// ImageRequestTarget resolves the image projection for an exact registered
// model route.
func (r *LlmRuntime) ImageRequestTarget(provider, model string, image ImageAttachmentRef) (ImageRequestTarget, error) {
	registration, err := r.registration(provider)
	if err != nil {
		return ImageRequestTarget{}, err
	}
	return AdapterImageRequestTarget(registration.adapter, provider, model, image)
}

// FileRequestText resolves the exact text one durable file occurrence
// contributes to every provider request in the current environment.
func (r *LlmRuntime) FileRequestText(ref FileAttachmentRef) string {
	path, ok := r.fileReadPath(ref)
	return FileHandleText(ref, path, ok)
}

// ListModels discovers models advertised by one registered provider,
// validated and detached, in adapter-preferred order.
func (r *LlmRuntime) ListModels(provider string) ([]LlmModelInfo, error) {
	registration, err := r.registration(provider)
	if err != nil {
		return nil, err
	}
	catalog, ok := registration.adapter.(ModelCatalogAdapter)
	if !ok {
		return []LlmModelInfo{}, nil
	}
	models, err := catalog.ListModels(provider)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]LlmModelInfo, 0, len(models))
	for _, model := range models {
		if model.Provider != provider || model.ID == "" || model.Name == "" || seen[model.ID] {
			return nil, llmError(fmt.Sprintf("adapter returned invalid or duplicate model metadata for provider %q", provider), "INVALID_CATALOG")
		}
		seen[model.ID] = true
		detached := model
		if model.InputModalities != nil {
			detached.InputModalities = append([]ModelModality{}, model.InputModalities...)
		}
		if model.Badge != nil {
			badge := *model.Badge
			if badge.Text.Locales != nil {
				badge.Text.Locales = slices.Clone(badge.Text.Locales)
			}
			detached.Badge = &badge
		}
		out = append(out, detached)
	}
	return out, nil
}

// IsModelInCatalog reports whether a registered provider advertises model;
// false when the provider is unregistered. A catalog failure is returned.
func (r *LlmRuntime) IsModelInCatalog(provider, model string) (bool, error) {
	r.mu.RLock()
	_, registered := r.adapters[provider]
	r.mu.RUnlock()
	if !registered {
		return false, nil
	}
	models, err := r.ListModels(provider)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(models, func(entry LlmModelInfo) bool { return entry.ID == model }), nil
}

// ResolveModelInfo resolves and validates exact-route metadata from the
// owning adapter. signal may be nil.
func (r *LlmRuntime) ResolveModelInfo(signal context.Context, provider, model string) (LlmResolvedModelInfo, error) {
	registration, err := r.registration(provider)
	if err != nil {
		return LlmResolvedModelInfo{}, err
	}
	return r.resolveModelInfoFor(signal, registration, model)
}

func (r *LlmRuntime) resolveModelInfoFor(signal context.Context, registration *adapterRegistration, model string) (LlmResolvedModelInfo, error) {
	resolved, err := AdapterResolveModel(registration.adapter, orBackground(signal), registration.provider.ID, model)
	if err != nil {
		return LlmResolvedModelInfo{}, err
	}
	return normalizeModelInfo(registration, model, resolved)
}

// normalizeModelInfo validates and detaches one adapter-returned result.
func normalizeModelInfo(registration *adapterRegistration, model string, resolved LlmResolvedModelInfo) (LlmResolvedModelInfo, error) {
	provider := registration.provider.ID
	if resolved.Provider != provider || resolved.ID != model || resolved.Name == "" {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned invalid exact model metadata for provider %q model %q", provider, model), "INVALID_MODEL_INFO")
	}
	if resolved.Context != nil && resolved.Context.ContextWindow <= 0 {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned invalid context metadata for provider %q model %q", provider, model), "INVALID_MODEL_CONTEXT")
	}
	if resolved.SystemPromptUpdate != "" && resolved.SystemPromptUpdate != SystemPromptUpdateInHistory {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned invalid system prompt update mode for provider %q model %q", provider, model), "INVALID_MODEL_INFO")
	}
	if resolved.ToolUpdate != "" && resolved.ToolUpdate != ToolUpdateInHistory && resolved.ToolUpdate != ToolUpdateAdditionOnly {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned invalid tool update mode for provider %q model %q", provider, model), "INVALID_MODEL_INFO")
	}
	if resolved.DefaultMaxTokens != nil && (*resolved.DefaultMaxTokens <= 0 || *resolved.DefaultMaxTokens > maxSafeInteger) {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned invalid default maxTokens for provider %q model %q", provider, model), "INVALID_MODEL_MAX_TOKENS")
	}
	info := LlmResolvedModelInfo{
		LlmModelInfo:       LlmModelInfo{Provider: provider, ID: model, Name: resolved.Name, Description: resolved.Description},
		SystemPromptUpdate: resolved.SystemPromptUpdate,
		ToolUpdate:         resolved.ToolUpdate,
	}
	if resolved.InputModalities != nil {
		info.InputModalities = append([]ModelModality{}, resolved.InputModalities...)
	}
	if resolved.Context != nil {
		info.Context = &LlmModelContext{ContextWindow: resolved.Context.ContextWindow}
	}
	if resolved.DefaultMaxTokens != nil {
		value := *resolved.DefaultMaxTokens
		info.DefaultMaxTokens = &value
	}
	reasoning := resolved.Reasoning
	if reasoning == nil {
		return info, nil
	}
	invalid := func() error {
		return llmError(fmt.Sprintf("adapter returned invalid or duplicate reasoning effort metadata for provider %q model %q", provider, model), "INVALID_MODEL_REASONING")
	}
	if len(reasoning.Efforts) == 0 {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned invalid reasoning metadata for provider %q model %q", provider, model), "INVALID_MODEL_REASONING")
	}
	seen := map[ReasoningEffortID]bool{}
	efforts := make([]LlmReasoningEffortInfo, 0, len(reasoning.Efforts))
	for _, effort := range reasoning.Efforts {
		if effort.ID == "" || effort.Name == "" || seen[effort.ID] {
			return LlmResolvedModelInfo{}, invalid()
		}
		seen[effort.ID] = true
		efforts = append(efforts, effort)
	}
	if reasoning.DefaultEffort != "" && !seen[reasoning.DefaultEffort] {
		return LlmResolvedModelInfo{}, llmError(fmt.Sprintf("adapter returned an unknown default reasoning effort for provider %q model %q", provider, model), "INVALID_MODEL_REASONING")
	}
	info.Reasoning = &LlmModelReasoningInfo{Efforts: efforts, DefaultEffort: reasoning.DefaultEffort}
	return info, nil
}

func cloneModelInfo(info LlmResolvedModelInfo) LlmResolvedModelInfo {
	if info.InputModalities != nil {
		info.InputModalities = append([]ModelModality{}, info.InputModalities...)
	}
	if info.Context != nil {
		context := *info.Context
		info.Context = &context
	}
	if info.DefaultMaxTokens != nil {
		value := *info.DefaultMaxTokens
		info.DefaultMaxTokens = &value
	}
	if info.Reasoning != nil {
		reasoning := LlmModelReasoningInfo{Efforts: slices.Clone(info.Reasoning.Efforts), DefaultEffort: info.Reasoning.DefaultEffort}
		info.Reasoning = &reasoning
	}
	if info.Badge != nil {
		badge := *info.Badge
		info.Badge = &badge
	}
	return info
}

// ResolveCallConfig validates a conversation call config against its exact
// model capability and materializes adapter-configured defaults.
func (r *LlmRuntime) ResolveCallConfig(signal context.Context, config LlmCallConfig) (LlmCallConfig, error) {
	registration, err := r.registration(config.Provider)
	if err != nil {
		return LlmCallConfig{}, err
	}
	info, err := r.resolveModelInfoFor(signal, registration, config.Model)
	if err != nil {
		return LlmCallConfig{}, err
	}
	resolved, _, err := resolveCallWithInfo(config, info)
	return resolved, err
}

// resolveCallWithInfo validates request controls against one bound exact
// model result.
func resolveCallWithInfo(config LlmCallConfig, info LlmResolvedModelInfo) (LlmCallConfig, *LlmModelContext, error) {
	resolved := config.Clone()
	if resolved.MaxTokens == nil && info.DefaultMaxTokens != nil {
		value := *info.DefaultMaxTokens
		resolved.MaxTokens = &value
	}
	requested := resolved.ReasoningEffort
	if info.Reasoning == nil {
		if requested != "" {
			return LlmCallConfig{}, nil, llmError(fmt.Sprintf("provider %q model %q does not support reasoning effort %q", config.Provider, config.Model, requested), "UNSUPPORTED_REASONING_EFFORT")
		}
	} else {
		effective := requested
		if effective == "" {
			effective = info.Reasoning.DefaultEffort
		}
		if effective != "" {
			if !slices.ContainsFunc(info.Reasoning.Efforts, func(effort LlmReasoningEffortInfo) bool { return effort.ID == effective }) {
				return LlmCallConfig{}, nil, llmError(fmt.Sprintf("provider %q model %q does not support reasoning effort %q", config.Provider, config.Model, effective), "UNSUPPORTED_REASONING_EFFORT")
			}
			resolved.ReasoningEffort = effective
		}
	}
	var modelContext *LlmModelContext
	if info.Context != nil {
		modelContext = &LlmModelContext{ContextWindow: info.Context.ContextWindow}
	}
	return resolved, modelContext, nil
}

func orBackground(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}

func aborted(signal context.Context) error {
	if signal == nil || signal.Err() == nil {
		return nil
	}
	return context.Cause(signal)
}

// PrepareCall resolves one call under its current adapter registration. The
// returned one-shot handle keeps that registration across header logging and
// dispatch. configure (may be nil) selects concrete controls using captured
// model metadata; defaults and validation apply to its result. signal may be
// nil.
func (r *LlmRuntime) PrepareCall(signal context.Context, config LlmCallConfig, configure ConfigureCall) (*PreparedLlmCall, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	registration, err := r.registration(config.Provider)
	if err != nil {
		return nil, err
	}
	adapterCall, err := AdapterPrepareCall(registration.adapter, orBackground(signal), config.Provider, config.Model)
	if err != nil {
		return nil, err
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	modelInfo, err := normalizeModelInfo(registration, config.Model, adapterCall.Model)
	if err != nil {
		return nil, err
	}
	proposed := config.Clone()
	if configure != nil {
		controls, err := configure(config.LlmCallControls.Clone(), cloneModelInfo(modelInfo))
		if err != nil {
			return nil, err
		}
		proposed = LlmCallConfig{Provider: config.Provider, Model: config.Model, LlmCallControls: controls.Clone()}
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	resolved, modelContext, err := resolveCallWithInfo(proposed, modelInfo)
	if err != nil {
		return nil, err
	}
	prepared := &PreparedLlmCall{
		Config:      resolved,
		RetryPolicy: registration.retryPolicy.Clone(),
		Context:     modelContext,
		AdapterDefaults: LlmCallConfigAdapterDefaults{
			ReasoningEffort: proposed.ReasoningEffort == "" && resolved.ReasoningEffort != "",
			MaxTokens:       proposed.MaxTokens == nil && resolved.MaxTokens != nil,
		},
		SystemPromptUpdate: modelInfo.SystemPromptUpdate,
		ToolUpdate:         modelInfo.ToolUpdate,
		runtime:            r,
		registration:       registration,
		modelInfo:          modelInfo,
		adapterCall:        adapterCall,
	}
	if modelInfo.InputModalities != nil {
		prepared.InputModalities = append([]ModelModality{}, modelInfo.InputModalities...)
	}
	return prepared, nil
}

func (r *LlmRuntime) registration(provider string) (*adapterRegistration, error) {
	r.mu.RLock()
	registration := r.adapters[provider]
	r.mu.RUnlock()
	if registration == nil {
		return nil, llmError(fmt.Sprintf("no adapter registered for provider %q", provider), "NO_ADAPTER")
	}
	return registration, nil
}

// forAdapter removes replay state whose historical route is owned by another
// adapter.
func (r *LlmRuntime) forAdapter(options *GenerateOptions, adapter LlmAdapter) *GenerateOptions {
	var messages []Message
	for index, message := range options.Messages {
		if message.Role == RoleAssistant && message.Source.ReplayState != nil {
			r.mu.RLock()
			owner := r.adapters[message.Source.Provider]
			r.mu.RUnlock()
			if owner == nil || !sameAdapter(owner.adapter, adapter) {
				if messages == nil {
					messages = slices.Clone(options.Messages)
				}
				stripped := message
				stripped.Source = MessageSource{Kind: SourceModel, Provider: message.Source.Provider, Model: message.Source.Model}
				messages[index] = stripped
			}
		}
	}
	if messages == nil {
		return options
	}
	filtered := *options
	filtered.Messages = messages
	return &filtered
}

// fileReadPath resolves the current execution-world read path of one
// durable file reference through the mounted attachment and fs providers.
func (r *LlmRuntime) fileReadPath(ref FileAttachmentRef) (path string, ok bool) {
	attachments, mounted := r.ctx.Get(attachmentsKey)
	if !mounted || attachments == nil {
		return "", false
	}
	hostPath, found, err := func() (hostPath string, found bool, err error) {
		defer func() {
			if recover() != nil {
				hostPath, found, err = "", false, fmt.Errorf("malformed reference")
			}
		}()
		return attachments.FileHostPath(ref)
	}()
	// A malformed durable reference degrades this occurrence to the no-path
	// handle instead of failing every later request over the same log.
	if err != nil || !found {
		return "", false
	}
	fs, mounted := r.ctx.Get(fsKey)
	if !mounted || fs == nil {
		return "", false
	}
	return fs.ProcessPathFromHostPath(hostPath)
}

// adapterFailureChunk converts one adapter failure into the terminal outcome.
func adapterFailureChunk(value any, signal context.Context) StreamChunk {
	failure := NormalizeLlmFailure(value)
	kind := FinishError
	if (signal != nil && signal.Err() != nil) || failure.Code == "ABORTED" {
		kind = FinishAborted
	}
	return FinishChunk(FinishReason{Kind: kind, Failure: &failure}, nil)
}

// resolveDispatch is the synchronous part of the final adapter boundary:
// selection, exact-model resolution, projection, and dispatch.
func (r *LlmRuntime) resolveDispatch(options *GenerateOptions, prepared *preparedDispatch) (stream ChunkStream, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicError(recovered)
		}
	}()
	var registration *adapterRegistration
	var modelInfo LlmResolvedModelInfo
	var resolvedConfig LlmCallConfig
	var dispatch func(*GenerateOptions) ChunkStream
	if prepared == nil {
		if registration, err = r.registration(options.Provider); err != nil {
			return nil, err
		}
		adapterCall, err := AdapterPrepareCall(registration.adapter, options.signal(), options.Provider, options.Model)
		if err != nil {
			return nil, err
		}
		if modelInfo, err = normalizeModelInfo(registration, options.Model, adapterCall.Model); err != nil {
			return nil, err
		}
		if resolvedConfig, _, err = resolveCallWithInfo(options.CallConfig(), modelInfo); err != nil {
			return nil, err
		}
		dispatch = adapterCall.Stream
	} else {
		registration, modelInfo, resolvedConfig, dispatch = prepared.registration, prepared.modelInfo, prepared.config, prepared.dispatch
		if !CallConfigEquals(options.CallConfig(), resolvedConfig) {
			return nil, llmError("prepared LLM call config changed before adapter dispatch", "INVALID_PREPARED_CALL")
		}
	}
	resolved := options
	if !CallConfigEquals(options.CallConfig(), resolvedConfig) {
		resolved = options.withCallConfig(resolvedConfig)
	}
	// Files are never dispatched natively: every route receives handle text.
	messages, changed := resolved.Messages, false
	if slices.ContainsFunc(messages, func(message Message) bool { return ContentHasFile(message.Content) }) {
		messages, changed = ProjectFilesToText(messages, r.fileReadPath), true
	}
	if modelInfo.InputModalities != nil && !slices.Contains(modelInfo.InputModalities, ModalityImage) &&
		slices.ContainsFunc(messages, func(message Message) bool { return ContentHasImage(message.Content) }) {
		messages, changed = ProjectImagesForTextModel(messages), true
	}
	// Tool changes are logged on every route; the route's declared mode selects what it receives.
	projectedTools := ProjectToolUpdates(messages, resolved.Tools, modelInfo.ToolUpdate, resolved.ToolHistory)
	projected := resolved
	if changed || projectedTools.MessagesChanged || projectedTools.ToolsChanged {
		copied := *resolved
		copied.Messages = projectedTools.Messages
		if projectedTools.Tools != nil {
			copied.Tools = projectedTools.Tools
		}
		projected = &copied
	}
	stream = dispatch(r.forAdapter(projected, registration.adapter))
	if stream == nil {
		return nil, llmError("adapter returned no stream", "UNKNOWN")
	}
	return stream, nil
}

// consumerPanic marks a panic raised inside the consumer's loop body,
// which must propagate unchanged.
type consumerPanic struct{ value any }

// adapterStream is the final adapter boundary. Adapter selection, dispatch,
// iterator construction, and iteration failures (returned errors and panics)
// become one terminal failure chunk; consumer and middleware failures remain
// raised.
func (r *LlmRuntime) adapterStream(options *GenerateOptions, prepared *preparedDispatch) ChunkStream {
	return func(yield func(StreamChunk, error) bool) {
		stream, err := r.resolveDispatch(options, prepared)
		if err != nil {
			yield(adapterFailureChunk(err, options.Signal), nil)
			return
		}
		var failure any
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					if inner, ok := recovered.(consumerPanic); ok {
						panic(inner.value)
					}
					failure = panicError(recovered)
				}
			}()
			for chunk, err := range stream {
				if err != nil {
					failure = err
					return
				}
				if !callConsumer(yield, chunk) {
					return
				}
			}
		}()
		if failure != nil {
			yield(adapterFailureChunk(failure, options.Signal), nil)
		}
	}
}

// callConsumer runs the consumer's loop body, tagging its panics so the
// adapter-boundary recovery re-raises them.
func callConsumer(yield func(StreamChunk, error) bool, chunk StreamChunk) (more bool) {
	completed := false
	defer func() {
		if !completed {
			if recovered := recover(); recovered != nil {
				panic(consumerPanic{recovered})
			}
		}
	}()
	more = yield(chunk, nil)
	completed = true
	return more
}

// PanicError wraps a recovered non-error panic value.
type PanicError struct{ Value any }

func (e *PanicError) Error() string { return fmt.Sprint(e.Value) }

func panicError(value any) error {
	if err, ok := value.(error); ok {
		return err
	}
	return &PanicError{Value: value}
}

// Stream streams one model call as raw chunks through the `llm/stream`
// waterfall. Replay state is retained only when the same adapter instance
// owns its historical provider and the target provider. Adapter failures
// become terminal `error` or `aborted` finish chunks; middleware and consumer
// failures remain raised.
func (r *LlmRuntime) Stream(options *GenerateOptions) ChunkStream {
	return r.streamWithRegistration(options, nil)
}

func (r *LlmRuntime) streamWithRegistration(options *GenerateOptions, prepared *preparedDispatch) ChunkStream {
	value := r.ctx.Waterfall(EventStream, []cordis.Value{options}, func([]cordis.Value) cordis.Value {
		return r.adapterStream(options, prepared)
	})
	switch stream := value.(type) {
	case ChunkStream:
		return stream
	case func(func(StreamChunk, error) bool):
		return stream
	case nil:
		return FailedStream(fmt.Errorf("llm/stream listener returned no stream"))
	}
	return FailedStream(fmt.Errorf("llm/stream listener returned %T, not a ChunkStream", value))
}

// detachDirectoryEntry copies an entry, including its slices.
func detachDirectoryEntry(entry LlmConfigurableProvider) LlmConfigurableProvider {
	entry.SettingsPath = append([]string{}, entry.SettingsPath...)
	if entry.BaseURLEnv != nil {
		entry.BaseURLEnv = append([]string{}, entry.BaseURLEnv...)
	}
	if entry.Declared != nil {
		declared := *entry.Declared
		entry.Declared = &declared
	}
	if entry.NativeAuth != nil {
		auth := LlmNativeAuth{Env: append([]string{}, entry.NativeAuth.Env...), OAuth: entry.NativeAuth.OAuth}
		entry.NativeAuth = &auth
	}
	return entry
}
