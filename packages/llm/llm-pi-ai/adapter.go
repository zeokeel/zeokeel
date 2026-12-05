// Port of DSH packages/llm/llm-pi-ai/src/adapter.ts.

package llmpiai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const streamIdleTimeoutCode = "LLM_STREAM_IDLE_TIMEOUT"

// anthropicToolUpdatePlaceholder is ANTHROPIC_TOOL_UPDATE_PLACEHOLDER.
var anthropicToolUpdatePlaceholder = llm.ToolSchema{
	Name:        "DeferredToolPlaceholder",
	Description: "Reserved placeholder that keeps deferred tool loading active; never call this tool.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
}

// PiAiRequestHeaderContext is the immutable routing metadata the
// `llm-pi-ai/request-headers` waterfall receives.
type PiAiRequestHeaderContext struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	BaseURL   string `json:"baseURL"`
	SessionID string `json:"sessionId,omitempty"`
	Purpose   string `json:"purpose,omitempty"`
}

// profileSet is one resolved routes-in-effect snapshot; its pointer is its
// identity.
type profileSet struct {
	order   []string
	byRoute map[string]*resolvedProfile
	rows    map[string]string
}

func (s *profileSet) get(provider string) *resolvedProfile { return s.byRoute[provider] }

type piAiSnapshot struct {
	profiles *profileSet
	models   *piModels
}

// adapterOptions is PiAiAdapterOptions.
type adapterOptions struct {
	profiles           func() (*profileSet, error)
	resolveAPIKey      func(provider string, profile *resolvedProfile) (*string, error)
	credentials        piCredentialStore
	authContext        piAuthContext
	client             *http.Client
	prepareHeaders     func(request PiAiRequestHeaderContext, headers http.Header) (http.Header, error)
	resolveAttachments func() attachment.AttachmentStore
	resolveImageAccess func(store attachment.AttachmentStore, ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess
	onReplayDegrade    func(provider, model, reason string)
	onThinkingOmitted  func(provider, model string, count int)
}

// PiAiAdapter is the llm adapter over the pi-ai protocol subset.
type PiAiAdapter struct {
	config   adapterOptions
	mu       sync.Mutex
	snapshot *piAiSnapshot
}

var (
	_ llm.LlmAdapter           = (*PiAiAdapter)(nil)
	_ llm.ProviderInfoAdapter  = (*PiAiAdapter)(nil)
	_ llm.RetryPolicyAdapter   = (*PiAiAdapter)(nil)
	_ llm.ImageTargetAdapter   = (*PiAiAdapter)(nil)
	_ llm.ModelCatalogAdapter  = (*PiAiAdapter)(nil)
	_ llm.ModelResolverAdapter = (*PiAiAdapter)(nil)
	_ llm.CallPreparerAdapter  = (*PiAiAdapter)(nil)
)

func newPiAiAdapter(config adapterOptions) *PiAiAdapter { return &PiAiAdapter{config: config} }

func (a *PiAiAdapter) current() (*piAiSnapshot, error) {
	profiles, err := a.config.profiles()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.snapshot != nil && a.snapshot.profiles == profiles {
		return a.snapshot, nil
	}
	models := &piModels{providers: map[string]*piProvider{}, credentials: a.config.credentials, authContext: a.config.authContext, client: a.config.client}
	for _, provider := range profiles.order {
		if p := profiles.byRoute[provider].piProvider; p != nil {
			models.providers[p.ID] = p
		}
	}
	a.snapshot = &piAiSnapshot{profiles: profiles, models: models}
	return a.snapshot, nil
}

func (a *PiAiAdapter) profileOf(snapshot *piAiSnapshot, provider string) (*resolvedProfile, error) {
	profile := snapshot.profiles.get(provider)
	if profile == nil {
		return nil, llm.NewLlmError(fmt.Sprintf("pi-ai adapter does not own provider %q", provider), "NO_ADAPTER", nil)
	}
	return profile, nil
}

func (a *PiAiAdapter) modelOf(snapshot *piAiSnapshot, provider, model string) (*piModel, error) {
	profile, err := a.profileOf(snapshot, provider)
	if err != nil {
		return nil, err
	}
	if failure, ok := profile.modelErrors[model]; ok {
		return nil, llm.NewLlmError(failure, "INVALID_CONFIG", nil)
	}
	if profile.piProvider == nil && profile.catalogError != nil {
		return nil, llm.NewLlmError(*profile.catalogError, "INVALID_CONFIG", nil)
	}
	resolved := snapshot.models.getModel(provider, model)
	if resolved == nil {
		return nil, llm.NewLlmError(fmt.Sprintf("pi-ai provider %q has no configured model %q", provider, model), "UNKNOWN_MODEL", nil)
	}
	return resolved, nil
}

// ImageRequestTarget implements llm.ImageTargetAdapter. Resolution failures
// are returned (DSH throws synchronously from imageRequestTarget).
func (a *PiAiAdapter) ImageRequestTarget(provider, model string, image llm.ImageAttachmentRef) (llm.ImageRequestTarget, error) {
	snapshot, err := a.current()
	if err != nil {
		return llm.ImageRequestTarget{}, err
	}
	selected, err := a.modelOf(snapshot, provider, model)
	if err != nil {
		return llm.ImageRequestTarget{}, err
	}
	budget, err := resolveImageRequestBudget(selected, snapshot.profiles.get(provider))
	if err != nil {
		return llm.ImageRequestTarget{}, err
	}
	return requestImageTarget(image, budget), nil
}

// ProviderInfo implements llm.ProviderInfoAdapter.
func (a *PiAiAdapter) ProviderInfo(provider string) llm.LlmProviderInfo {
	if snapshot, err := a.current(); err == nil {
		if profile := snapshot.profiles.get(provider); profile != nil {
			return llm.LlmProviderInfo{ID: provider, Name: profile.displayName}
		}
	}
	return llm.LlmProviderInfo{ID: provider, Name: provider}
}

// ProviderRetryPolicy implements llm.RetryPolicyAdapter.
func (a *PiAiAdapter) ProviderRetryPolicy(provider string) *llm.ResolvedRetryPolicy {
	if snapshot, err := a.current(); err == nil {
		if profile := snapshot.profiles.get(provider); profile != nil {
			policy := profile.retryPolicy.Clone()
			return &policy
		}
	}
	return nil
}

// ListModels implements llm.ModelCatalogAdapter.
func (a *PiAiAdapter) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	snapshot, err := a.current()
	if err != nil {
		return nil, err
	}
	profile, err := a.profileOf(snapshot, provider)
	if err != nil {
		return nil, err
	}
	if _, err := a.config.resolveAPIKey(provider, profile); err != nil {
		var llmErr *llm.LlmError
		if errors.As(err, &llmErr) && llmErr.Failure.Code == "MISSING_CREDENTIAL" {
			return []llm.LlmModelInfo{}, nil
		}
		return nil, err
	}
	models := snapshot.models.getModels(provider)
	out := make([]llm.LlmModelInfo, 0, len(models))
	for _, model := range models {
		out = append(out, llm.LlmModelInfo{Provider: provider, ID: model.ID, Name: model.Name, InputModalities: append([]string(nil), model.Input...)})
	}
	return out, nil
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *PiAiAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	snapshot, err := a.current()
	if err != nil {
		return llm.LlmResolvedModelInfo{}, err
	}
	return a.modelInfo(snapshot, provider, model)
}

func capitalize(level string) string {
	if level == "" {
		return level
	}
	return strings.ToUpper(level[:1]) + level[1:]
}

func (a *PiAiAdapter) modelInfo(snapshot *piAiSnapshot, provider, model string) (llm.LlmResolvedModelInfo, error) {
	profile, err := a.profileOf(snapshot, provider)
	if err != nil {
		return llm.LlmResolvedModelInfo{}, err
	}
	resolved, err := a.modelOf(snapshot, provider, model)
	if err != nil {
		return llm.LlmResolvedModelInfo{}, err
	}
	info := llm.LlmResolvedModelInfo{
		LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: resolved.Name, InputModalities: append([]string(nil), resolved.Input...)},
		Context:      &llm.LlmModelContext{ContextWindow: resolved.ContextWindow},
	}
	if configured, ok := profile.configuredMaxTokens[model]; ok {
		info.DefaultMaxTokens = intPtr(configured)
	}
	if resolved.Reasoning {
		levels := getSupportedThinkingLevels(resolved)
		reasoning := &llm.LlmModelReasoningInfo{Efforts: make([]llm.LlmReasoningEffortInfo, len(levels))}
		for i, level := range levels {
			reasoning.Efforts[i] = llm.LlmReasoningEffortInfo{ID: llm.ReasoningEffortID(level), Name: capitalize(level)}
			if level == profile.reasoning {
				reasoning.DefaultEffort = llm.ReasoningEffortID(level)
			}
		}
		info.Reasoning = reasoning
	}
	info.SystemPromptUpdate, info.ToolUpdate = conversationUpdates(resolved)
	return info, nil
}

// PrepareCall implements llm.CallPreparerAdapter.
func (a *PiAiAdapter) PrepareCall(_ context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	snapshot, err := a.current()
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	info, err := a.modelInfo(snapshot, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: func(options *llm.GenerateOptions) llm.ChunkStream {
		return a.streamWithSnapshot(options, snapshot)
	}}, nil
}

// Stream implements llm.LlmAdapter.
func (a *PiAiAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		snapshot, err := a.current()
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		a.streamWithSnapshot(options, snapshot)(yield)
	}
}

func requestHeaderDiagnostic(err error) string {
	var typeErr *HeaderTypeError
	if errors.As(err, &typeErr) {
		return "TypeError during header preparation; check the contributing plugin's header names, values, and configuration"
	}
	return err.Error()
}

// HeaderTypeError is a request-header listener's invalid header (DSH's
// TypeError from Headers); its detail is never shown.
type HeaderTypeError struct{ Detail string }

func (e *HeaderTypeError) Error() string { return e.Detail }

// requestHeaders is adapter.ts requestHeaders: profile headers, the waterfall,
// then Harness attribution; names come out lowercased in Headers order.
func requestHeaders(configured map[string]string, options *llm.GenerateOptions, baseURL string, prepare func(PiAiRequestHeaderContext, http.Header) (http.Header, error)) (*headerList, error) {
	fail := func(err error) (*headerList, error) {
		return nil, llm.NewLlmError(fmt.Sprintf("pi-ai request header preparation failed for provider %q: %s", options.Provider, requestHeaderDiagnostic(err)), "REQUEST_HEADERS", &llm.LlmErrorOptions{Cause: err})
	}
	initial := http.Header{}
	for _, name := range sortedKeys(configured) {
		initial.Set(name, configured[name])
	}
	headers := initial
	if prepare != nil {
		request := PiAiRequestHeaderContext{Provider: options.Provider, Model: options.Model, BaseURL: baseURL, SessionID: options.SessionID, Purpose: options.Purpose}
		next, err := prepare(request, initial)
		if err != nil {
			return fail(err)
		}
		if next != nil {
			headers = next
		}
	}
	attribution, err := llm.AttributionHeaders(nil)
	if err != nil {
		return fail(err)
	}
	for name, value := range attribution {
		headers.Set(name, value)
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		if !validHeader(name, strings.Join(headers.Values(name), ", ")) {
			return fail(&HeaderTypeError{Detail: "invalid header " + name})
		}
		names = append(names, strings.ToLower(name))
	}
	sort.Strings(names)
	out := newHeaderList()
	for _, name := range names {
		out.set(name, strings.Join(headers.Values(name), ", "))
	}
	return out, nil
}

type pulled struct {
	chunk llm.StreamChunk
	err   error
	done  bool
}

func (a *PiAiAdapter) streamWithSnapshot(options *llm.GenerateOptions, snapshot *piAiSnapshot) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if options.Stop != nil {
			yield(llm.StreamChunk{}, llm.NewLlmError("llm-pi-ai does not support GenerateOptions.stop", "UNSUPPORTED_OPTION", nil))
			return
		}
		profile, err := a.profileOf(snapshot, options.Provider)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		model, err := a.modelOf(snapshot, options.Provider, options.Model)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		systemPromptUpdate, toolUpdate := conversationUpdates(model)
		request := options
		if model.API == "anthropic-messages" && toolUpdate == llm.ToolUpdateInHistory && allDeferred(options.Tools) && hasToolChange(options.Messages) {
			next := *options
			next.Tools = append([]llm.ToolSchema{anthropicToolUpdatePlaceholder}, options.Tools...)
			request = &next
		}
		effort := string(options.ReasoningEffort)
		if effort == "" {
			effort = profile.reasoning
		}
		reasoning := ""
		if effort != "" {
			supported := false
			for _, level := range getSupportedThinkingLevels(model) {
				if level == effort {
					supported = true
				}
			}
			if !supported {
				yield(llm.StreamChunk{}, llm.NewLlmError(fmt.Sprintf("pi-ai provider %q model %q does not support reasoning effort %q", model.Provider, model.ID, effort), "UNSUPPORTED_REASONING_EFFORT", nil))
				return
			}
			reasoning = effort
		}
		apiKey, err := a.config.resolveAPIKey(options.Provider, profile)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		upstream := options.Signal
		if upstream == nil {
			upstream = context.Background()
		}
		consumer, stopConsumer := context.WithCancelCause(upstream)
		defer stopConsumer(errors.New("pi-ai stream consumer stopped"))
		watchdog, err := timeout.NewIdleWatchdog(consumer, profile.streamIdleTimeoutMs, streamIdleTimeoutCode)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		defer watchdog.Dispose()
		wrap := func(err error) error {
			if timeout.TimeoutOf(watchdog.Signal, streamIdleTimeoutCode) != nil {
				return llm.NewLlmError(fmt.Sprintf("pi-ai stream idle timeout after %sms", jsNumber(profile.streamIdleTimeoutMs)), "TIMEOUT", &llm.LlmErrorOptions{Cause: err})
			}
			if options.Signal != nil && options.Signal.Err() != nil {
				return llm.NewLlmError("pi-ai request aborted by caller", "ABORTED", &llm.LlmErrorOptions{Cause: err})
			}
			return err
		}
		events, digest, err := a.prepareEvents(request, options, snapshot, profile, model, reasoning, apiKey, systemPromptUpdate, watchdog.Signal)
		if err != nil {
			yield(llm.StreamChunk{}, wrap(err))
			return
		}
		items := make(chan pulled)
		quit := make(chan struct{})
		defer close(quit)
		go func() {
			defer close(items)
			for chunk, err := range toStreamChunks(events, model.ContextWindow, options.Signal, model.ID, digest) {
				select {
				case items <- pulled{chunk: chunk, err: err}:
				case <-quit:
					return
				}
				if err != nil {
					return
				}
			}
		}()
		for {
			item, err := watchdog.Next[pulled](func() (pulled, error) {
				select {
				case item, ok := <-items:
					if !ok {
						return pulled{done: true}, nil
					}
					return item, nil
				case <-quit:
					return pulled{done: true}, nil
				}
			})
			if err != nil {
				yield(llm.StreamChunk{}, wrap(err))
				return
			}
			if item.done {
				return
			}
			if item.err != nil {
				yield(llm.StreamChunk{}, wrap(item.err))
				return
			}
			if !yield(item.chunk, nil) {
				return
			}
		}
	}
}

func allDeferred(tools []llm.ToolSchema) bool {
	for _, tool := range tools {
		if !tool.DeferLoading {
			return false
		}
	}
	return true
}

func hasToolChange(messages []llm.Message) bool {
	for _, message := range messages {
		if message.Role != llm.RoleDeveloper {
			continue
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockToolAddition || block.Type == llm.BlockToolRemoval {
				return true
			}
		}
	}
	return false
}

// prepareEvents converts the request and starts the pi-ai stream.
func (a *PiAiAdapter) prepareEvents(request, options *llm.GenerateOptions, snapshot *piAiSnapshot, profile *resolvedProfile, model *piModel, reasoning string, apiKey *string, systemPromptUpdate string, signal context.Context) (iter.Seq[piEvent], string, error) {
	containsImage := false
	for _, message := range options.Messages {
		if llm.ContentHasImage(message.Content) {
			containsImage = true
		}
	}
	if containsImage && !model.hasInput("image") {
		return nil, "", llm.NewLlmError(fmt.Sprintf("pi-ai model %q does not support image input", model.ID), "UNSUPPORTED_CONTENT", nil)
	}
	var store attachment.AttachmentStore
	if containsImage && a.config.resolveAttachments != nil {
		store = a.config.resolveAttachments()
	}
	if containsImage && store == nil {
		return nil, "", llm.NewLlmError("pi-ai image input requires the durable attachment service", "UNSUPPORTED_CONTENT", nil)
	}
	onReplayDegrade := func(reason string) {
		if a.config.onReplayDegrade != nil {
			a.config.onReplayDegrade(options.Provider, options.Model, reason)
		}
	}
	digests := prefixDigests{}
	var images *piImageRequestContext
	if store != nil {
		budget, err := resolveImageRequestBudget(model, profile)
		if err != nil {
			return nil, "", err
		}
		images = &piImageRequestContext{
			attachments: store,
			resolveImageAccess: func(ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
				if a.config.resolveImageAccess == nil {
					return nil
				}
				return a.config.resolveImageAccess(store, ref)
			},
			maxRequestImageBytes: intPtr(profile.maxRequestImageBytes), maxRequestImages: intPtr(profile.maxRequestImages),
			imageOffloadCountQuantum: intPtr(profile.imageOffloadCountQuantum), requestImagePolicy: &budget,
		}
	}
	converted, err := toPiContext(signal, request, images, onReplayDegrade, systemPromptUpdate == llm.SystemPromptUpdateInHistory, digests)
	if err != nil {
		return nil, "", err
	}
	manualThinking := model.Reasoning && reasoning != "" && reasoning != "off" && !model.compatTrue("forceAdaptiveThinking")
	bound, digest := bindThinkingToPrefix(converted, model.API, digests, manualThinking, func(count int) {
		if a.config.onThinkingOmitted != nil {
			a.config.onThinkingOmitted(options.Provider, options.Model, count)
		}
	})
	headers, err := requestHeaders(profile.headers, options, model.BaseURL, a.config.prepareHeaders)
	if err != nil {
		return nil, "", err
	}
	streamOptions := piStreamOptions{
		APIKey: apiKey, ThinkingBudgets: profile.thinkingBudgets, CacheRetention: profile.cacheRetention,
		Transport: profile.transport, TimeoutMs: profile.timeoutMs, Temperature: options.Temperature,
		MaxTokens: options.MaxTokens, SessionID: options.SessionID, Signal: signal, Headers: headers,
	}
	if reasoning != "off" {
		streamOptions.Reasoning = reasoning
	}
	return snapshot.models.streamSimple(model, bound, streamOptions), digest, nil
}
