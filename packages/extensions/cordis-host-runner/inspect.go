// Port of DSH
// packages/extensions/cordis-host-runner/src/inspect-registry.ts.
//
// The registry is not part of the dynamic runner (decision D5): DSH's runner
// merely constructs it and registers its first-party Host providers beside it.
// This port keeps DSH's service name, directory order, manifest validation,
// JSON-Schema input/output validation, every refusal code, and the whole
// cross-page Client path: `query` broadcasts `cordis/inspect-query`, the page's
// answer arrives through Remote `dynamicCordisRunner/resolveInspectQuery`, and
// the deadline is `clientInspectTimeoutMs`. What D5 does remove is the *content*
// of the Host directory, because the providers that read the runner's own
// catalogs are not ported — see inspect_providers.go.

package cordishostrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// InspectServiceName is the Cordis service name (`ctx.cordisInspect`).
const InspectServiceName = "cordisInspect"

// InspectKey resolves the inspect registry.
var InspectKey = cordis.NewServiceKey[*CordisInspectRegistry](InspectServiceName)

// Inspect event names (`@deepseek-ai/dsh-cordis-host-runner/src/types.ts`).
const (
	// EventInspectQuery asks every page for one live Client inspect result.
	EventInspectQuery = "cordis/inspect-query"
	// EventInspectQueryResolved notifies pages that a query left the
	// answerable state.
	EventInspectQueryResolved = "cordis/inspect-query-resolved"
)

// Inspect platforms.
const (
	InspectPlatformHost   = "host"
	InspectPlatformClient = "client"
)

// Every InspectError code DSH declares (`INSPECT_ERROR_CODES`).
const (
	InspectProviderNotFound  = "INSPECT_PROVIDER_NOT_FOUND"
	InspectMethodNotFound    = "INSPECT_METHOD_NOT_FOUND"
	InspectTargetNotFound    = "INSPECT_TARGET_NOT_FOUND"
	InspectInvalidInput      = "INSPECT_INVALID_INPUT"
	InspectInvalidOutput     = "INSPECT_INVALID_OUTPUT"
	InspectClientUnavailable = "INSPECT_CLIENT_UNAVAILABLE"
	InspectTimeout           = "INSPECT_TIMEOUT"
	InspectFailed            = "INSPECT_FAILED"
)

// InspectError is a typed Cordis inspect query failure.
type InspectError struct{ *dsherror.HarnessError }

// NewInspectError builds the failure for one code and cause.
func NewInspectError(message, code string, cause error) *InspectError {
	return &InspectError{dsherror.Named("InspectError", message, code, cause)}
}

// InspectProviderView is one provider directory entry.
type InspectProviderView struct {
	Platform    string                  `json:"platform"`
	ID          string                  `json:"id"`
	Description string                  `json:"description"`
	Methods     []InspectMethodManifest `json:"methods"`
}

// HostInspectQueryContext is the context supplied to a Host inspect query.
type HostInspectQueryContext struct {
	// Signal is the tool-call cancellation.
	Signal context.Context
	// Agent is the Agent whose scoped runtime is being inspected.
	Agent agent.Agent
}

// HostInspectProviderRegistration is one Host provider and its query handler.
type HostInspectProviderRegistration struct {
	// Manifest is the provider and explicit method directory.
	Manifest InspectProviderManifest
	// Query executes one declared method.
	Query func(method string, input json.RawMessage, queryContext HostInspectQueryContext) (any, error)
}

// CordisInspectRegistry is the Host registry of Cordis inspect providers and
// the mirror of the Client provider directory.
type CordisInspectRegistry struct {
	// ctx is the context the service was provided in (set by the row); bound
	// reports whether it did, because a zero Context is not comparable to nil.
	ctx   cordis.Context
	bound bool

	mu             sync.Mutex
	providers      map[string]HostInspectProviderRegistration
	order          []string
	clientManifest []InspectProviderManifest

	// clientQueryTimeoutMs is `clientInspectTimeoutMs`, the deadline a routed
	// Client query waits for a page's valid answer.
	clientQueryTimeoutMs int64
	// pending holds every dispatched Client query that no page has settled.
	pending map[string]*pendingClientQuery
	// nextRequest mints `inspect-<n>` correlation identities.
	nextRequest int
}

// pendingClientQuery is one dispatched Client query awaiting a page answer.
type pendingClientQuery struct {
	request CordisInspectQueryRequest
	method  InspectMethodManifest
	// failure is the first refusal or invalid answer observed; it is the
	// deadline diagnostic when no page produces a valid result.
	failure    string
	hasFailure bool
	// settle hands the first resolution to the waiting caller; later answers
	// are ignored. It is called with the registry lock held.
	settle func(CordisInspectQueryResolution)
}

// Name implements the service's name.
func (*CordisInspectRegistry) Name() string { return InspectServiceName }

// NewCordisInspectRegistry constructs the registry.
func NewCordisInspectRegistry() *CordisInspectRegistry {
	return &CordisInspectRegistry{
		providers:            map[string]HostInspectProviderRegistration{},
		pending:              map[string]*pendingClientQuery{},
		clientQueryTimeoutMs: DefaultClientInspectTimeout,
	}
}

// Register registers one Host provider and returns its idempotent disposer.
func (r *CordisInspectRegistry) Register(registration HostInspectProviderRegistration) (func(), error) {
	manifest, err := validateInspectManifest(registration.Manifest)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if _, exists := r.providers[manifest.ID]; exists {
		r.mu.Unlock()
		return nil, fmt.Errorf("Host Cordis inspect provider %q is already registered", manifest.ID)
	}
	stored := registration
	stored.Manifest = manifest
	r.providers[manifest.ID] = stored
	r.order = append(r.order, manifest.ID)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if current, ok := r.providers[manifest.ID]; ok && current.Manifest.ID == stored.Manifest.ID {
			delete(r.providers, manifest.ID)
			for index, id := range r.order {
				if id == manifest.ID {
					r.order = append(r.order[:index:index], r.order[index+1:]...)
					break
				}
			}
		}
	}, nil
}

// SyncClientManifest replaces the mirrored Client provider directory.
func (r *CordisInspectRegistry) SyncClientManifest(providers []InspectProviderManifest) error {
	seen := map[string]bool{}
	validated := make([]InspectProviderManifest, 0, len(providers))
	for _, provider := range providers {
		manifest, err := validateInspectManifest(provider)
		if err != nil {
			return err
		}
		if seen[manifest.ID] {
			return fmt.Errorf("Client Cordis inspect manifest repeats provider %q", manifest.ID)
		}
		seen[manifest.ID] = true
		validated = append(validated, manifest)
	}
	r.mu.Lock()
	r.clientManifest = validated
	r.mu.Unlock()
	return nil
}

// List returns the complete known Host and Client provider directory: Host
// providers followed by the Client providers.
func (r *CordisInspectRegistry) List() []InspectProviderView {
	r.mu.Lock()
	defer r.mu.Unlock()
	views := make([]InspectProviderView, 0, len(r.order)+len(r.clientManifest))
	for _, id := range r.order {
		provider := r.providers[id]
		views = append(views, view(InspectPlatformHost, provider.Manifest))
	}
	for _, provider := range r.clientManifest {
		views = append(views, view(InspectPlatformClient, provider))
	}
	return views
}

// ClientManifest returns the mirrored Client provider directory.
func (r *CordisInspectRegistry) ClientManifest() []InspectProviderManifest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]InspectProviderManifest(nil), r.clientManifest...)
}

// Query executes one provider query on its owning platform.
func (r *CordisInspectRegistry) Query(
	platform, providerID, methodName string, input json.RawMessage, who agent.Agent, signal context.Context,
) (any, error) {
	if platform == InspectPlatformHost {
		r.mu.Lock()
		registration, ok := r.providers[providerID]
		r.mu.Unlock()
		if !ok {
			return nil, NewInspectError(`Host Cordis inspect provider "`+providerID+`" is not registered`, InspectProviderNotFound, nil)
		}
		method, err := findInspectMethod(registration.Manifest, methodName)
		if err != nil {
			return nil, err
		}
		if err := validateInspectInput("Host", providerID, method, input); err != nil {
			return nil, err
		}
		if cause := context.Cause(signal); cause != nil {
			return nil, cause
		}
		data, err := registration.Query(methodName, input, HostInspectQueryContext{Signal: signal, Agent: who})
		if err != nil {
			var harness *dsherror.HarnessError
			if asHarness(err, &harness) || isCancellation(err, signal) {
				return nil, err
			}
			return nil, NewInspectError(
				`Host Cordis inspect `+providerID+`.`+methodName+` failed: `+err.Error(), InspectFailed, err)
		}
		if cause := context.Cause(signal); cause != nil {
			return nil, cause
		}
		return validateInspectOutput("Host", providerID, method, data)
	}
	return r.queryClient(providerID, methodName, input, who, signal)
}

// queryClient routes one Client query to the connected pages (DSH
// `queryClient`): it fails fast without a live Client, broadcasts
// `cordis/inspect-query`, and waits for the first valid answer until the
// configured deadline. A refusal never settles the query; its first diagnostic
// is what the deadline reports.
func (r *CordisInspectRegistry) queryClient(
	providerID, methodName string, input json.RawMessage, who agent.Agent, signal context.Context,
) (any, error) {
	r.mu.Lock()
	providers := append([]InspectProviderManifest(nil), r.clientManifest...)
	r.mu.Unlock()
	var provider *InspectProviderManifest
	for index := range providers {
		if providers[index].ID == providerID {
			provider = &providers[index]
		}
	}
	if provider == nil {
		return nil, NewInspectError(`Client Cordis inspect provider "`+providerID+`" is not registered`, InspectProviderNotFound, nil)
	}
	method, err := findInspectMethod(*provider, methodName)
	if err != nil {
		return nil, err
	}
	if err := validateInspectInput("Client", providerID, method, input); err != nil {
		return nil, err
	}
	if cause := context.Cause(signal); cause != nil {
		return nil, cause
	}
	if gatewayService, ok := r.gateway(); ok && !gatewayService.HasLiveClient() {
		return nil, NewInspectError(
			"Client inspect query "+providerID+"."+methodName+" has no connected Harness page. Open or reconnect the Harness page, then retry.",
			InspectClientUnavailable, nil)
	}
	request := CordisInspectQueryRequest{
		RequestID: r.mintInspectRequestID(), AgentID: string(who.ID()), Provider: providerID, Method: methodName, Input: input,
	}
	result := make(chan CordisInspectQueryResolution, 1)
	r.mu.Lock()
	r.pending[request.RequestID] = &pendingClientQuery{
		request: request,
		method:  method,
		settle:  func(resolution CordisInspectQueryResolution) { result <- resolution },
	}
	r.mu.Unlock()
	deadlineMs := r.clientQueryTimeoutMs
	timer := time.AfterFunc(time.Duration(deadlineMs)*time.Millisecond, func() {
		r.expirePending(request.RequestID)
	})
	aborted := make(chan struct{})
	go func() {
		select {
		case <-signal.Done():
			r.settlePending(request.RequestID, CordisInspectQueryResolution{
				Reason:  InspectResolutionCancelled,
				Message: "Client inspect query " + providerID + "." + methodName + " was cancelled",
			})
		case <-aborted:
		}
	}()
	defer func() {
		timer.Stop()
		close(aborted)
		r.mu.Lock()
		delete(r.pending, request.RequestID)
		r.mu.Unlock()
	}()
	r.emitInspectQuery(request)
	resolution := <-result
	if !resolution.OK {
		if cause := context.Cause(signal); cause != nil {
			return nil, cause
		}
		// Locally settled failures: the response deadline, or registry
		// disposal and caller cancellation reported as cancellation.
		code := InspectTimeout
		if resolution.Reason == InspectResolutionCancelled {
			code = InspectClientUnavailable
		}
		return nil, NewInspectError(providerID+"."+methodName+": "+resolution.Message, code, nil)
	}
	var data any
	if err := json.Unmarshal(resolution.Data, &data); err != nil {
		return nil, NewInspectError("Client Cordis inspect "+providerID+"."+methodName+" returned a non-JSON value",
			InspectInvalidOutput, err)
	}
	return data, nil
}

// ResolveClientQuery accepts the first valid Client answer for a pending query
// (DSH `resolveClientQuery`, Remote `dynamicCordisRunner/resolveInspectQuery`).
// A refusal or an answer outside its output schema keeps the query pending and
// returns `{accepted:false}`; only a valid success settles it.
func (r *CordisInspectRegistry) ResolveClientQuery(
	sessionID, requestID string, resolution CordisInspectQueryResolution,
) CordisInspectResolveAck {
	r.mu.Lock()
	pending, ok := r.pending[requestID]
	if !ok || pending.request.AgentID != sessionID {
		r.mu.Unlock()
		// Another Agent's answer is neither accepted nor retained.
		return CordisInspectResolveAck{}
	}
	provider, method := pending.request.Provider, pending.method
	r.mu.Unlock()
	if !resolution.OK {
		r.retainFailure(requestID, resolution.Reason+": "+resolution.Message)
		return CordisInspectResolveAck{}
	}
	var data any
	if err := json.Unmarshal(resolution.Data, &data); err != nil {
		r.retainFailure(requestID, "Client Cordis inspect "+provider+"."+method.Name+" returned a non-JSON value")
		return CordisInspectResolveAck{}
	}
	validated, err := validateInspectOutput("Client", provider, method, data)
	if err != nil {
		r.retainFailure(requestID, err.Error())
		return CordisInspectResolveAck{}
	}
	encoded, err := json.Marshal(validated)
	if err != nil {
		r.retainFailure(requestID, err.Error())
		return CordisInspectResolveAck{}
	}
	if !r.settlePending(requestID, CordisInspectQueryResolution{OK: true, Data: encoded}) {
		return CordisInspectResolveAck{}
	}
	return CordisInspectResolveAck{Accepted: true}
}

// mintInspectRequestID returns the next `inspect-<n>` correlation identity.
func (r *CordisInspectRegistry) mintInspectRequestID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextRequest++
	return "inspect-" + itoa(r.nextRequest)
}

// settlePending hands the first resolution to the waiting caller and announces
// that the query left the answerable state (DSH `settle`).
func (r *CordisInspectRegistry) settlePending(requestID string, resolution CordisInspectQueryResolution) bool {
	r.mu.Lock()
	pending, ok := r.pending[requestID]
	if !ok {
		r.mu.Unlock()
		return false
	}
	delete(r.pending, requestID)
	settle := pending.settle
	r.mu.Unlock()
	settle(resolution)
	r.announceInspectResolved(requestID)
	return true
}

// retainFailure keeps the first refusal or invalid answer of a still-pending
// query; a later valid answer from another page still settles it.
func (r *CordisInspectRegistry) retainFailure(requestID, failure string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pending, ok := r.pending[requestID]
	if !ok || pending.hasFailure {
		return
	}
	pending.failure = failure
	pending.hasFailure = true
}

// expirePending settles one query at its deadline with the diagnostic the
// pages produced, if any (DSH's response deadline).
func (r *CordisInspectRegistry) expirePending(requestID string) {
	r.mu.Lock()
	pending, ok := r.pending[requestID]
	detail := "Open or reconnect the Harness page, then retry."
	if ok && pending.hasFailure {
		detail = "Client failure: " + pending.failure
	}
	deadline := r.clientQueryTimeoutMs
	provider, method := "", ""
	if ok {
		provider, method = pending.request.Provider, pending.request.Method
	}
	r.mu.Unlock()
	if !ok {
		return
	}
	r.settlePending(requestID, CordisInspectQueryResolution{
		Reason: InspectResolutionProviderError,
		Message: "Client inspect query " + provider + "." + method + " timed out after " +
			itoa64(deadline) + "ms. " + detail,
	})
}

// settleAllPending settles every pending query on registry disposal.
func (r *CordisInspectRegistry) settleAllPending(message string) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.pending))
	for id := range r.pending {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		r.settlePending(id, CordisInspectQueryResolution{Reason: InspectResolutionCancelled, Message: message})
	}
}

// emitInspectQuery broadcasts one query to every connected page.
func (r *CordisInspectRegistry) emitInspectQuery(request CordisInspectQueryRequest) {
	if !r.bound {
		return
	}
	r.ctx.Emit(EventInspectQuery, request)
}

// announceInspectResolved tells every page that a query is no longer
// answerable.
func (r *CordisInspectRegistry) announceInspectResolved(requestID string) {
	if !r.bound {
		return
	}
	r.ctx.Emit(EventInspectQueryResolved, CordisInspectQueryResolved{RequestID: requestID})
}

// gateway is the optional `typertGateway` service.
func (r *CordisInspectRegistry) gateway() (gatewayService *gateway.TypertGatewayService, ok bool) {
	value, ok := cordis.Get(r.ctx, gateway.Key)
	if !ok || value == nil {
		return nil, false
	}
	return value, true
}

// bind installs the owning context and the Client query deadline, and arms the
// disposal effect that settles every pending query (DSH's constructor effect).
func (r *CordisInspectRegistry) bind(ctx cordis.Context, clientQueryTimeoutMs int64) error {
	r.ctx = ctx
	r.bound = true
	if clientQueryTimeoutMs > 0 {
		r.clientQueryTimeoutMs = clientQueryTimeoutMs
	}
	_, err := ctx.EffectLabeled("cordis-inspect: pending queries", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			r.settleAllPending(`Client inspect registry was disposed`)
		})}
	})
	return err
}

// view copies one manifest into a directory entry.
func view(platform string, manifest InspectProviderManifest) InspectProviderView {
	methods := make([]InspectMethodManifest, len(manifest.Methods))
	copy(methods, manifest.Methods)
	return InspectProviderView{Platform: platform, ID: manifest.ID, Description: manifest.Description, Methods: methods}
}

// validateInspectManifest validates one provider manifest.
func validateInspectManifest(manifest InspectProviderManifest) (InspectProviderManifest, error) {
	if strings.TrimSpace(manifest.ID) == "" {
		return manifest, fmt.Errorf("Cordis inspect provider id must not be empty")
	}
	if strings.TrimSpace(manifest.Description) == "" {
		return manifest, fmt.Errorf("Cordis inspect provider %q needs a description", manifest.ID)
	}
	names := map[string]bool{}
	methods := make([]InspectMethodManifest, 0, len(manifest.Methods))
	for _, method := range manifest.Methods {
		if strings.TrimSpace(method.Name) == "" {
			return manifest, fmt.Errorf("Cordis inspect provider %q has an empty method name", manifest.ID)
		}
		if names[method.Name] {
			return manifest, fmt.Errorf("Cordis inspect provider %q repeats method %q", manifest.ID, method.Name)
		}
		if strings.TrimSpace(method.Description) == "" {
			return manifest, fmt.Errorf("Cordis inspect method %s.%s needs a description", manifest.ID, method.Name)
		}
		if _, err := tools.AssertSupportedJsonSchema(jsonValueOrNull(method.InputSchema)); err != nil {
			return manifest, err
		}
		if _, err := tools.AssertSupportedJsonSchema(jsonValueOrNull(method.OutputSchema)); err != nil {
			return manifest, err
		}
		names[method.Name] = true
		methods = append(methods, method)
	}
	manifest.Methods = methods
	return manifest, nil
}

// itoa renders a small non-negative integer the way a JS template literal
// would.
func itoa(value int) string { return strconv.Itoa(value) }

// itoa64 renders a millisecond budget in decimal.
func itoa64(value int64) string { return strconv.FormatInt(value, 10) }

// jsonValueOrNull decodes one schema document for the shared validator.
func jsonValueOrNull(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	return value
}

// findInspectMethod resolves one declared method.
func findInspectMethod(manifest InspectProviderManifest, name string) (InspectMethodManifest, error) {
	for _, method := range manifest.Methods {
		if method.Name == name {
			return method, nil
		}
	}
	return InspectMethodManifest{}, NewInspectError(
		`Cordis inspect provider "`+manifest.ID+`" has no method "`+name+`"`, InspectMethodNotFound, nil)
}

// validateInspectInput validates one query input against the method schema.
func validateInspectInput(platform, provider string, method InspectMethodManifest, input json.RawMessage) error {
	schema, err := tools.AssertSupportedJsonSchema(jsonValueOrNull(method.InputSchema))
	if err != nil {
		return NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" rejected input: "+err.Error(), InspectInvalidInput, err)
	}
	value := any(map[string]any{})
	if len(input) > 0 {
		if err := json.Unmarshal(input, &value); err != nil {
			return NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" rejected input: "+err.Error(), InspectInvalidInput, err)
		}
	}
	if value == nil {
		value = map[string]any{}
	}
	if violations := tools.ValidateJsonSchemaValue(schema, value, "input"); len(violations) > 0 {
		sort.Strings(violations)
		return NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" rejected input: "+
			strings.Join(violations, "; "), InspectInvalidInput, nil)
	}
	return nil
}

// validateInspectOutput validates one provider answer against its output
// schema, after proving it is lossless JSON.
func validateInspectOutput(platform, provider string, method InspectMethodManifest, data any) (any, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" returned a non-JSON value",
			InspectInvalidOutput, err)
	}
	var snapshot any
	if err := json.Unmarshal(encoded, &snapshot); err != nil {
		return nil, NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" returned a non-JSON value",
			InspectInvalidOutput, err)
	}
	schema, err := tools.AssertSupportedJsonSchema(jsonValueOrNull(method.OutputSchema))
	if err != nil {
		return nil, NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" returned invalid output: "+err.Error(),
			InspectInvalidOutput, err)
	}
	if violations := tools.ValidateJsonSchemaValue(schema, snapshot, "output"); len(violations) > 0 {
		sort.Strings(violations)
		return nil, NewInspectError(platform+" Cordis inspect "+provider+"."+method.Name+" returned invalid output: "+
			strings.Join(violations, "; "), InspectInvalidOutput, nil)
	}
	return snapshot, nil
}

// asHarness reports whether err carries a HarnessError anywhere in its chain.
// A provider may throw a typed InspectError (whose HarnessError is embedded
// rather than wrapped), and DSH keeps that error's own code.
func asHarness(err error, target **dsherror.HarnessError) bool {
	var inspect *InspectError
	if errors.As(err, &inspect) {
		*target = inspect.HarnessError
		return true
	}
	for current := err; current != nil; {
		if value, ok := current.(*dsherror.HarnessError); ok {
			*target = value
			return true
		}
		type unwrapper interface{ Unwrap() error }
		next, ok := current.(unwrapper)
		if !ok {
			return false
		}
		current = next.Unwrap()
	}
	return false
}

// isCancellation reports whether a failure is the caller's cancellation rather
// than a failure of its own.
func isCancellation(err error, signal context.Context) bool {
	cause := context.Cause(signal)
	if cause == nil {
		return false
	}
	return err == cause || context.Cause(signal) == err
}
