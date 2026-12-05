// Go-only (no DSH file): the pi-ai `Models` dispatch the adapter calls —
// models.js `streamSimple` (normalizeContext, applyAuth, lazyStream setup
// errors), auth/resolve.js provider auth resolution, createProvider's per-api
// dispatch, and the shared helpers the protocol clients use
// (utils/transcript.js, utils/text.js, api/transform-messages.js,
// api/simple-options.js, utils/estimate.js, utils/error-body.js,
// utils/identity.js). Behaviour follows pi-ai 1.7.0.

package llmpiai

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"math"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

// piAIVersion is the pi-ai release whose behaviour and catalog this port
// follows (see catalog.generated.json).
const piAIVersion = "1.7.0"

// piStreamOptions is pi-ai `SimpleStreamOptions` as DSH fills it.
type piStreamOptions struct {
	APIKey *string
	// Reasoning is the enabled thinking level ("" = off/absent).
	Reasoning       string
	ThinkingBudgets map[string]float64
	CacheRetention  string
	Transport       string
	TimeoutMs       *float64
	Temperature     *float64
	MaxTokens       *int
	SessionID       string
	Signal          context.Context
	// Headers are the request headers (lowercase names, Fetch semantics).
	Headers *headerList
	// Env is a resolved credential's env, then the caller's (pi-ai
	// requestOptions.env); provider-specific protocols read it before the
	// process environment.
	Env map[string]string
}

// headerList is an insertion-ordered header object whose names compare
// case-insensitively (pi-ai mergeHeaders / Fetch Headers). A name can also be
// marked removed: pi-ai's credential headers may be `null`, which deletes the
// header a protocol would otherwise set (Cloudflare AI Gateway's
// `Authorization: null` suppresses the SDK's own bearer header that way).
type headerList struct {
	names  []string
	values map[string]string
	// removed holds lowercase names a later layer deleted from this object.
	removed map[string]bool
}

func newHeaderList() *headerList {
	return &headerList{values: map[string]string{}, removed: map[string]bool{}}
}

func (h *headerList) set(name, value string) *headerList {
	lower := strings.ToLower(name)
	for i, existing := range h.names {
		if strings.ToLower(existing) == lower {
			h.names = append(h.names[:i:i], h.names[i+1:]...)
			delete(h.values, existing)
			break
		}
	}
	h.names = append(h.names, name)
	h.values[name] = value
	delete(h.removed, lower)
	return h
}

// remove is a `null` header value: the name is taken out of the object and
// stays out of every object it is merged into afterwards.
func (h *headerList) remove(name string) *headerList {
	lower := strings.ToLower(name)
	for i, existing := range h.names {
		if strings.ToLower(existing) == lower {
			h.names = append(h.names[:i:i], h.names[i+1:]...)
			delete(h.values, existing)
			break
		}
	}
	h.removed[lower] = true
	return h
}

func (h *headerList) isRemoved(name string) bool {
	if h == nil {
		return false
	}
	return h.removed[strings.ToLower(name)]
}

func (h *headerList) get(name string) (string, bool) {
	if h == nil {
		return "", false
	}
	lower := strings.ToLower(name)
	for _, existing := range h.names {
		if strings.ToLower(existing) == lower {
			return h.values[existing], true
		}
	}
	return "", false
}

func (h *headerList) merge(other *headerList) *headerList {
	if other == nil {
		return h
	}
	for _, name := range other.names {
		h.set(name, other.values[name])
	}
	for _, lower := range other.removedOrder() {
		h.remove(lower)
	}
	return h
}

// removedOrder lists the removed names (sorted: removals carry no order).
func (h *headerList) removedOrder() []string {
	if len(h.removed) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.removed))
	for name := range h.removed {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (h *headerList) mergeMap(m map[string]string) *headerList {
	for _, name := range sortedKeys(m) {
		h.set(name, m[name])
	}
	return h
}

func (h *headerList) apply(header http.Header) {
	if h == nil {
		return
	}
	for _, name := range h.names {
		header.Set(name, h.values[name])
	}
	for name := range h.removed {
		header.Del(name)
	}
}

// piCredential is pi-ai `Credential` as the Go build reads it.
type piCredential struct {
	// Type is api_key or oauth.
	Type string
	Key  string
	Env  map[string]string
	// Grant is the stored OAuth grant (pi-ai's own credential JSON): fields
	// access/refresh/expires plus the provider's extras.
	Grant *jsObject
}

// piCredentialStore is pi-ai `CredentialStore` (auth.ts credentialStoreFrom).
type piCredentialStore interface {
	read(providerID string) (*piCredential, error)
	// modify is the serialized write path (login and refresh go through it).
	modify(providerID string, mutate func(*piCredential) (*piCredential, error)) (*piCredential, error)
}

// piAuthContext is pi-ai `AuthContext` (auth.ts authContextFrom).
type piAuthContext interface {
	env(name string) (string, bool)
}

// piAuthResult is pi-ai `AuthResolution.auth`.
type piAuthResult struct {
	APIKey  string
	Headers *headerList
	// BaseURL replaces the model's endpoint for this credential (GitHub
	// Copilot's per-account proxy).
	BaseURL string
	// Env is the credential's env (pi-ai AuthResolution.env).
	Env map[string]string
}

// piAPIKeyAuth is pi-ai `ApiKeyAuth`.
type piAPIKeyAuth struct {
	Name  string
	Login bool
	// resolve returns nil when the provider is not configured.
	resolve func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error)
}

// piProviderAuth is pi-ai `Provider.auth`.
type piProviderAuth struct {
	APIKey *piAPIKeyAuth
	// OAuth runs the provider's subscription sign-in and derives request auth
	// from the stored grant.
	OAuth *piOAuthAuth
}

// piProvider is pi-ai `Provider` reduced to dispatch facts.
type piProvider struct {
	ID      string
	Name    string
	BaseURL string
	Auth    piProviderAuth
	Models  []*piModel
	// Single is the one protocol a declared route speaks ("" = the catalog
	// provider's own per-api map).
	Single string
	// Catalog is the installed provider a reused route dispatches through.
	Catalog *catalogProviderData
}

// envAPIKeyAuth is pi-ai auth/helpers.js envApiKeyAuth.
func envAPIKeyAuth(name string, envVars []string) *piAPIKeyAuth {
	return &piAPIKeyAuth{Name: name, Login: true, resolve: func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error) {
		if credential != nil && credential.Key != "" {
			return &piAuthResult{APIKey: credential.Key}, nil
		}
		for _, envVar := range envVars {
			if value, ok := ctx.env(envVar); ok && value != "" {
				return &piAuthResult{APIKey: value}, nil
			}
		}
		return nil, nil
	}}
}

// anthropicAPIKeyAuth is pi-ai providers/anthropic.js anthropicApiKeyAuth
// without workload identity federation.
func anthropicAPIKeyAuth() *piAPIKeyAuth {
	return &piAPIKeyAuth{Name: "Anthropic API key", Login: true, resolve: func(ctx piAuthContext, credential *piCredential) (*piAuthResult, error) {
		if credential != nil && credential.Key != "" {
			return &piAuthResult{APIKey: credential.Key}, nil
		}
		if token, ok := ctx.env("ANTHROPIC_AUTH_TOKEN"); ok && token != "" {
			return &piAuthResult{Headers: newHeaderList().set("Authorization", "Bearer "+token)}, nil
		}
		for _, envVar := range []string{"ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
			if value, ok := ctx.env(envVar); ok && value != "" {
				return &piAuthResult{APIKey: value}, nil
			}
		}
		return nil, nil
	}}
}

// harnessAPIKeyAuth is provider.ts harnessApiKeyAuth.
func harnessAPIKeyAuth(name string) *piAPIKeyAuth {
	return &piAPIKeyAuth{Name: name, resolve: func(_ piAuthContext, credential *piCredential) (*piAuthResult, error) {
		if credential == nil || credential.Key == "" {
			return &piAuthResult{}, nil
		}
		return &piAuthResult{APIKey: credential.Key}, nil
	}}
}

// piModels is the pi-ai `Models` collection one adapter snapshot owns.
type piModels struct {
	providers   map[string]*piProvider
	credentials piCredentialStore
	authContext piAuthContext
	client      *http.Client
}

func (m *piModels) getModel(provider, model string) *piModel {
	p := m.providers[provider]
	if p == nil {
		return nil
	}
	for _, candidate := range p.Models {
		if candidate.ID == model {
			return candidate
		}
	}
	return nil
}

func (m *piModels) getModels(provider string) []*piModel {
	if p := m.providers[provider]; p != nil {
		return p.Models
	}
	return nil
}

// piError is an Error with pi-ai's message and optional cause.
type piError struct {
	message string
	cause   error
}

func (e *piError) Error() string { return e.message }
func (e *piError) Unwrap() error { return e.cause }

// modelsError is pi-ai ModelsError (message carries the cause detail).
func modelsError(message string, cause error) error {
	if cause == nil {
		return &piError{message: message}
	}
	detail := strings.TrimSpace(cause.Error())
	if detail == "" || strings.Contains(message, detail) {
		return &piError{message: message, cause: cause}
	}
	return &piError{message: message + ": " + detail, cause: cause}
}

// emptyAssistant is the zero-usage output every protocol starts from.
func emptyAssistant(model *piModel, stopReason string) *piMessage {
	return &piMessage{
		Role: roleAssistant, API: model.API, Provider: model.Provider, Model: model.ID,
		StopReason: stopReason, Timestamp: time.Now().UnixMilli(),
	}
}

// setupError is lazy.js createSetupErrorMessage as an error event stream.
func setupError(model *piModel, err error, signal context.Context) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		reason := "error"
		if signal != nil && signal.Err() != nil {
			reason = "aborted"
		}
		message := emptyAssistant(model, reason)
		message.ErrorMessage = strPtr(err.Error())
		yield(piEvent{Type: "error", Message: message})
	}
}

// streamSimple is Models.streamSimple: normalize, resolve auth, dispatch.
func (m *piModels) streamSimple(model *piModel, context *piContext, options piStreamOptions) iter.Seq[piEvent] {
	transcript := normalizeContext(context)
	provider := m.providers[model.Provider]
	if provider == nil {
		return setupError(model, modelsError("Unknown provider: "+model.Provider, nil), options.Signal)
	}
	requestModel, requestOptions, err := m.applyAuth(provider, model, options)
	if err != nil {
		return setupError(model, err, options.Signal)
	}
	// Cloudflare's provider wrapper materializes its endpoint placeholders from
	// the resolved provider env before dispatch (cloudflare-stream.js).
	if provider.Catalog != nil && isCloudflareProvider(provider.Catalog.ID) {
		requestModel = resolveCloudflareModel(requestModel, requestOptions.Env)
	}
	api := provider.Single
	if api == "" {
		api = requestModel.API
		if provider.Catalog != nil && !provider.Catalog.serves(api) {
			api = ""
		}
	}
	implementation := piProtocols[api]
	if implementation == nil || api != requestModel.API {
		return setupError(model, modelsError(fmt.Sprintf("Provider %s has no API implementation for %q", provider.ID, requestModel.API), nil), options.Signal)
	}
	return implementation(m.client, requestModel, transcript, requestOptions)
}

// applyAuth is Models.applyAuth (getAuth + per-field request overrides).
func (m *piModels) applyAuth(provider *piProvider, model *piModel, options piStreamOptions) (*piModel, piStreamOptions, error) {
	if options.Signal != nil && options.Signal.Err() != nil {
		return nil, options, context.Cause(options.Signal)
	}
	auth, err := m.resolveProviderAuth(provider, options.APIKey)
	if err != nil {
		return nil, options, err
	}
	if auth == nil {
		return nil, options, modelsError("Provider is not configured: "+model.Provider, nil)
	}
	if model.Headers != nil {
		merged := newHeaderList().merge(auth.Headers).mergeMap(model.Headers)
		auth.Headers = merged
	}
	next := options
	if next.APIKey == nil && auth.APIKey != "" {
		next.APIKey = strPtr(auth.APIKey)
	}
	if auth.BaseURL != "" {
		// pi-ai's applyAuth replaces the endpoint with the credential's
		// (GitHub Copilot's account proxy).
		clone := model.clone()
		clone.BaseURL = auth.BaseURL
		model = clone
	}
	headers := newHeaderList()
	if options.SessionID != "" && isOpenCode(model) {
		headers.set("x-opencode-session", options.SessionID)
	}
	headers.merge(auth.Headers).merge(options.Headers)
	next.Headers = headers
	if len(auth.Env) > 0 {
		merged := map[string]string{}
		for name, value := range auth.Env {
			merged[name] = value
		}
		for name, value := range options.Env {
			merged[name] = value
		}
		next.Env = merged
	}
	return model, next, nil
}

// resolveProviderAuth is auth/resolve.js resolveProviderAuthWithSignal.
func (m *piModels) resolveProviderAuth(provider *piProvider, apiKey *string) (*piAuthResult, error) {
	resolve := func(credential *piCredential) (*piAuthResult, error) {
		result, err := provider.Auth.APIKey.resolve(m.authContext, credential)
		if err != nil {
			return nil, modelsError("API key auth failed for provider "+provider.ID, err)
		}
		return result, nil
	}
	if apiKey != nil && provider.Auth.APIKey != nil {
		return resolve(&piCredential{Type: "api_key", Key: *apiKey})
	}
	var stored *piCredential
	if m.credentials != nil {
		read, err := m.credentials.read(provider.ID)
		if err != nil {
			return nil, modelsError("Credential store read failed for "+provider.ID, err)
		}
		stored = read
	}
	if stored != nil {
		if stored.Type == "oauth" && provider.Auth.OAuth != nil {
			return m.resolveStoredOAuth(provider, stored)
		}
		if stored.Type == "api_key" && provider.Auth.APIKey != nil {
			return resolve(stored)
		}
		return nil, nil
	}
	if provider.Auth.APIKey == nil {
		return nil, nil
	}
	return resolve(nil)
}

// resolveStoredOAuth is resolveStoredOAuth: a grant with less than five
// minutes left is refreshed under the store lock (so concurrent requests and
// processes refresh a rotated token once), then `toAuth` derives the request
// auth from whatever grant ends up stored.
func (m *piModels) resolveStoredOAuth(provider *piProvider, stored *piCredential) (*piAuthResult, error) {
	oauth := provider.Auth.OAuth
	expiresSoon := func(credential *piCredential) bool {
		return float64(time.Now().UnixMilli()+oauthExpiringSkew.Milliseconds()) >= credentialGrantExpires(credential)
	}
	credential := stored
	if expiresSoon(credential) {
		refreshed, err := m.refreshStoredOAuth(provider, oauth, expiresSoon)
		if err != nil {
			return nil, modelsError("OAuth refresh failed for "+provider.ID, err)
		}
		if refreshed == nil {
			return nil, nil
		}
		credential = refreshed
	}
	grant := credential.Grant
	if grant == nil {
		return nil, modelsError("OAuth auth derivation failed for "+provider.ID, errors.New("the stored grant is empty"))
	}
	auth, err := oauth.ToAuth(grant)
	if err != nil {
		return nil, modelsError("OAuth auth derivation failed for "+provider.ID, err)
	}
	if auth == nil {
		return nil, nil
	}
	return auth, nil
}

// refreshStoredOAuth is refreshStoredOAuthCredential: the refresh runs inside
// the store's modify, and the result is persisted before the lock is released.
func (m *piModels) refreshStoredOAuth(provider *piProvider, oauth *piOAuthAuth, needsRefresh func(*piCredential) bool) (*piCredential, error) {
	if m.credentials == nil {
		return nil, nil
	}
	var signal context.Context
	post, err := m.credentials.modify(provider.ID, func(current *piCredential) (*piCredential, error) {
		if current == nil || current.Type != "oauth" {
			return nil, nil
		}
		if !needsRefresh(current) {
			return nil, nil
		}
		grant := current.Grant
		refreshed, err := oauth.Refresh(grant, signal)
		if err != nil {
			return nil, err
		}
		if refreshed == nil {
			return nil, nil
		}
		return &piCredential{Type: "oauth", Grant: refreshed}, nil
	})
	if err != nil {
		return nil, err
	}
	if post == nil || post.Type != "oauth" {
		return nil, nil
	}
	return post, nil
}

// credentialGrantExpires is the grant's `expires` (0 when absent).
func credentialGrantExpires(credential *piCredential) float64 {
	if credential == nil || credential.Grant == nil {
		return 0
	}
	return oauthGrantExpires(credential.Grant)
}

// normalizeContext is utils/transcript.js normalizeContext: the system
// prompt and tools become a leading system message.
func normalizeContext(context *piContext) []*piMessage {
	hasPrompt := context.SystemPrompt != nil && *context.SystemPrompt != ""
	hasTools := len(context.Tools) > 0
	if !hasPrompt && !hasTools {
		return context.Messages
	}
	initial := &piMessage{Role: roleSystem}
	if context.SystemPrompt != nil {
		initial.SystemText = *context.SystemPrompt
	}
	if hasTools {
		initial.ToolsAdded = context.Tools
	}
	return append([]*piMessage{initial}, context.Messages...)
}

// getCurrentTools is utils/transcript.js getCurrentTools.
func getCurrentTools(messages []*piMessage) []piTool {
	var names []string
	tools := map[string]piTool{}
	for _, message := range messages {
		if message.Role != roleSystem {
			continue
		}
		for _, name := range message.ToolsRemoved {
			if _, ok := tools[name]; ok {
				delete(tools, name)
				names = removeString(names, name)
			}
		}
		for _, tool := range message.ToolsAdded {
			if _, ok := tools[tool.Name]; !ok {
				names = append(names, tool.Name)
			}
			tools[tool.Name] = tool
		}
	}
	out := make([]piTool, 0, len(names))
	for _, name := range names {
		out = append(out, tools[name])
	}
	return out
}

func removeString(list []string, value string) []string {
	for i, v := range list {
		if v == value {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}

// collapseSystemMessages is utils/transcript.js collapseSystemMessages.
func collapseSystemMessages(messages []*piMessage) []*piMessage {
	var content []string
	seen := false
	for _, message := range messages {
		if message.Role != roleSystem {
			continue
		}
		seen = true
		if message.SystemText != "" {
			content = append(content, message.SystemText)
		}
	}
	tools := getCurrentTools(messages)
	out := make([]*piMessage, 0, len(messages)+1)
	if seen || len(tools) > 0 {
		out = append(out, &piMessage{Role: roleSystem, SystemText: strings.Join(content, "\n\n"), ToolsAdded: tools})
	}
	for _, message := range messages {
		if message.Role != roleSystem {
			out = append(out, message)
		}
	}
	return out
}

// resolveTranscript is utils/transcript.js resolveTranscript.
func resolveTranscript(messages []*piMessage, supportsMidConvoSystemMessages bool) []*piMessage {
	if supportsMidConvoSystemMessages {
		return messages
	}
	return collapseSystemMessages(messages)
}

// transcriptTools is utils/transcript.js resolveTranscriptTools.
type transcriptTools struct {
	requestTools []piTool
	folded       int
}

func resolveTranscriptTools(messages []*piMessage, support string) transcriptTools {
	var system []*piMessage
	for _, message := range messages {
		if message.Role == roleSystem {
			system = append(system, message)
		}
	}
	switch support {
	case "none":
		return transcriptTools{requestTools: getCurrentTools(system), folded: len(system)}
	case "changes":
		return transcriptTools{}
	}
	initial := 0
	if len(messages) > 0 && messages[0].Role == roleSystem {
		initial = 1
	}
	declared := map[string]bool{}
	last := -1
	for i, message := range system {
		if len(message.ToolsRemoved) > 0 {
			last = i
		}
		for _, tool := range message.ToolsAdded {
			if declared[tool.Name] {
				last = i
			}
			declared[tool.Name] = true
		}
	}
	folded := max(initial, last+1)
	return transcriptTools{requestTools: getCurrentTools(system[:folded]), folded: folded}
}

// contentText is utils/text.js contentText over text blocks.
func contentText(content []piContent, separator string) string {
	var parts []string
	for _, block := range content {
		if block.Type == piText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, separator)
}

// transformMessages is api/transform-messages.js transformMessages.
func transformMessages(messages []*piMessage, model *piModel, normalizeToolCallID func(id string, model *piModel, source *piMessage) string) []*piMessage {
	idMap := map[string]string{}
	imageAware := messages
	if !model.hasInput("image") {
		imageAware = make([]*piMessage, len(messages))
		for i, message := range messages {
			switch {
			case message.Role == roleUser && message.UserText == nil:
				next := *message
				next.Content = replaceImagesWithPlaceholder(message.Content, "(image omitted: model does not support images)")
				imageAware[i] = &next
			case message.Role == roleToolResult:
				next := *message
				next.Content = replaceImagesWithPlaceholder(message.Content, "(tool image omitted: model does not support images)")
				imageAware[i] = &next
			default:
				imageAware[i] = message
			}
		}
	}
	transformed := make([]*piMessage, len(imageAware))
	for i, message := range imageAware {
		switch message.Role {
		case roleToolResult:
			if id, ok := idMap[message.ToolCallID]; ok && id != message.ToolCallID {
				next := *message
				next.ToolCallID = id
				transformed[i] = &next
				continue
			}
			transformed[i] = message
		case roleAssistant:
			same := message.Provider == model.Provider && message.API == model.API && message.Model == model.ID
			var content []piContent
			for _, block := range message.Content {
				switch block.Type {
				case piThinking:
					if !same {
						continue
					}
					if (block.Redacted != nil && *block.Redacted) || (block.ThinkingSignature != nil && *block.ThinkingSignature != "") {
						content = append(content, block)
						continue
					}
					if strings.TrimSpace(block.Thinking) == "" {
						continue
					}
					content = append(content, block)
				case piText:
					if same {
						content = append(content, block)
					} else {
						content = append(content, piContent{Type: piText, Text: block.Text})
					}
				case piToolCall:
					call := block
					if !same && call.ThoughtSignature != nil {
						call.ThoughtSignature = nil
					}
					if !same && normalizeToolCallID != nil {
						if id := normalizeToolCallID(block.ID, model, message); id != block.ID {
							idMap[block.ID] = id
							call.ID = id
						}
					}
					content = append(content, call)
				default:
					content = append(content, block)
				}
			}
			next := *message
			next.Content = content
			transformed[i] = &next
		default:
			transformed[i] = message
		}
	}
	var result []*piMessage
	var pending []piContent
	existing := map[string]bool{}
	var held []*piMessage
	closePending := func() {
		if len(pending) > 0 {
			for _, call := range pending {
				if !existing[call.ID] {
					result = append(result, &piMessage{
						Role: roleToolResult, ToolCallID: call.ID, ToolName: call.Name,
						Content: []piContent{{Type: piText, Text: "No result provided"}}, IsError: true,
						Timestamp: time.Now().UnixMilli(),
					})
				}
			}
			pending = nil
			existing = map[string]bool{}
		}
		result = append(result, held...)
		held = nil
	}
	for _, message := range transformed {
		switch message.Role {
		case roleAssistant:
			closePending()
			if message.StopReason == "error" || message.StopReason == "aborted" {
				continue
			}
			var calls []piContent
			for _, block := range message.Content {
				if block.Type == piToolCall {
					calls = append(calls, block)
				}
			}
			if len(calls) > 0 {
				pending = calls
				existing = map[string]bool{}
			}
			result = append(result, message)
		case roleToolResult:
			existing[message.ToolCallID] = true
			result = append(result, message)
		case roleSystem:
			if len(pending) > 0 {
				held = append(held, message)
			} else {
				result = append(result, message)
			}
		case roleUser:
			closePending()
			result = append(result, message)
		default:
			result = append(result, message)
		}
	}
	closePending()
	return result
}

func replaceImagesWithPlaceholder(content []piContent, placeholder string) []piContent {
	var result []piContent
	previousWasPlaceholder := false
	for _, block := range content {
		if block.Type == piImage {
			if !previousWasPlaceholder {
				result = append(result, piContent{Type: piText, Text: placeholder})
			}
			previousWasPlaceholder = true
			continue
		}
		result = append(result, block)
		previousWasPlaceholder = block.Type == piText && block.Text == placeholder
	}
	return result
}

// Thinking budgets (api/simple-options.js).
var defaultThinkingBudgets = map[string]float64{"minimal": 1024, "low": 2048, "medium": 8192, "high": 16384}

const minAnswerTokens = 1024

func clampReasoning(level string) string {
	if level == "xhigh" || level == "max" {
		return "high"
	}
	return level
}

func thinkingBudgetForLevel(level string, custom map[string]float64) float64 {
	level = clampReasoning(level)
	if v, ok := custom[level]; ok {
		return v
	}
	return defaultThinkingBudgets[level]
}

func clampThinkingBudgetToAnswerRoom(budget, ceiling float64) float64 {
	return math.Min(budget, math.Max(0, ceiling-minAnswerTokens))
}

// adjustMaxTokensForThinking is api/simple-options.js adjustMaxTokensForThinking.
func adjustMaxTokensForThinking(base *int, modelMax int, level string, custom map[string]float64) (int, float64) {
	budget := thinkingBudgetForLevel(level, custom)
	maxTokens := float64(modelMax)
	if base != nil {
		maxTokens = math.Min(float64(*base)+budget, float64(modelMax))
	}
	if maxTokens <= budget {
		budget = clampThinkingBudgetToAnswerRoom(budget, maxTokens)
	}
	return int(maxTokens), budget
}

// clampMaxTokensToContext is api/simple-options.js clampMaxTokensToContext.
func clampMaxTokensToContext(model *piModel, messages []*piMessage, maxTokens int) int {
	if model.ContextWindow <= 0 {
		return max(1, maxTokens)
	}
	input := estimateContextTokens(messages)
	margin := max(4096, int(math.Ceil(float64(input)*0.15)))
	room := model.ContextWindow - input - margin
	if room < 32768 {
		room = min(32768, model.ContextWindow-input-4096)
	}
	return min(maxTokens, max(1, room))
}

// buildBaseMaxTokens is the maxTokens field of buildBaseOptions.
func buildBaseMaxTokens(model *piModel, messages []*piMessage, options piStreamOptions) int {
	maxTokens := model.MaxTokens
	if options.MaxTokens != nil {
		maxTokens = *options.MaxTokens
	}
	return clampMaxTokensToContext(model, messages, maxTokens)
}

// clampThinkingLevel is models.js clampThinkingLevel.
func clampThinkingLevel(model *piModel, level string) string {
	available := getSupportedThinkingLevels(model)
	for _, l := range available {
		if l == level {
			return level
		}
	}
	requested := -1
	for i, l := range thinkingLevels {
		if l == level {
			requested = i
		}
	}
	if requested == -1 {
		if len(available) > 0 {
			return available[0]
		}
		return "off"
	}
	contains := func(level string) bool {
		for _, l := range available {
			if l == level {
				return true
			}
		}
		return false
	}
	for i := requested; i < len(thinkingLevels); i++ {
		if contains(thinkingLevels[i]) {
			return thinkingLevels[i]
		}
	}
	for i := requested - 1; i >= 0; i-- {
		if contains(thinkingLevels[i]) {
			return thinkingLevels[i]
		}
	}
	if len(available) > 0 {
		return available[0]
	}
	return "off"
}

// estimateContextTokens is utils/estimate.js estimateContextTokens.
func estimateContextTokens(messages []*piMessage) int {
	lastUsage := -1
	latest := math.Inf(-1)
	for i, message := range messages {
		if message.Role == roleAssistant {
			if float64(message.Timestamp) >= latest && message.StopReason != "aborted" && message.StopReason != "error" && contextTokens(message.Usage) > 0 {
				lastUsage = i
			}
		}
		latest = math.Max(latest, float64(message.Timestamp))
	}
	if lastUsage >= 0 {
		tokens := contextTokens(messages[lastUsage].Usage)
		for _, message := range messages[lastUsage+1:] {
			tokens += estimateMessageTokens(message)
		}
		return tokens
	}
	tokens := 0
	for _, message := range messages {
		tokens += estimateMessageTokens(message)
	}
	return tokens
}

func contextTokens(u piUsage) int {
	if u.TotalTokens != 0 {
		return u.TotalTokens
	}
	return u.Input + u.Output + u.CacheRead + u.CacheWrite
}

func ceilDiv35(chars int) int { return int(math.Ceil(float64(chars) / 3.5)) }

func estimateMessageTokens(message *piMessage) int {
	switch message.Role {
	case roleSystem:
		tokens := ceilDiv35(jsLen(message.SystemText))
		if len(message.ToolsAdded) > 0 {
			tools := make([]any, len(message.ToolsAdded))
			for i, t := range message.ToolsAdded {
				tools[i] = t.toJS()
			}
			tokens += ceilDiv35(jsLen(jsStringify(tools)))
		}
		if len(message.ToolsRemoved) > 0 {
			removed := make([]any, len(message.ToolsRemoved))
			for i, name := range message.ToolsRemoved {
				removed[i] = newJSObject().set("name", name)
			}
			tokens += ceilDiv35(jsLen(jsStringify(removed)))
		}
		return tokens
	case roleUser, roleToolResult:
		if message.UserText != nil {
			return ceilDiv35(jsLen(*message.UserText))
		}
		chars := 0
		for _, block := range message.Content {
			if block.Type == piText {
				chars += jsLen(block.Text)
			} else {
				chars += 4800
			}
		}
		return ceilDiv35(chars)
	}
	chars := 0
	for _, block := range message.Content {
		switch block.Type {
		case piText:
			chars += jsLen(block.Text)
		case piThinking:
			chars += jsLen(block.Thinking)
		default:
			args := block.Arguments
			if args == nil {
				args = newJSObject()
			}
			chars += jsLen(block.Name) + jsLen(jsStringify(args))
		}
	}
	return ceilDiv35(chars)
}

// providerError is the facts utils/error-body.js normalizeProviderError
// extracts from a vendor SDK error.
type providerError struct {
	status  *int
	body    string
	hasBody bool
	message string
	cause   error
}

func (e *providerError) Error() string { return e.message }
func (e *providerError) Unwrap() error { return e.cause }

const maxProviderErrorBodyChars = 4000

func truncateErrorText(text string, maxChars int) string {
	n := jsLen(text)
	if n <= maxChars {
		return text
	}
	return fmt.Sprintf("%s... [truncated %d chars]", jsSlice(text, maxChars), n-maxChars)
}

// formatProviderError is normalizeProviderError + formatProviderError.
func formatProviderError(err error, prefix string) string {
	var pe *providerError
	if !errors.As(err, &pe) {
		return withCauseDetail(err)
	}
	body := ""
	hasBody := false
	if pe.hasBody {
		if trimmed := strings.TrimSpace(pe.body); trimmed != "" {
			body = truncateErrorText(trimmed, maxProviderErrorBodyChars)
			hasBody = true
		}
	}
	message := pe.message
	if pe.status == nil && !hasBody {
		message = withCauseDetail(pe)
	}
	carries := !hasBody || strings.Contains(pe.message, body)
	if carries || pe.status == nil || !hasBody {
		if prefix != "" && pe.status != nil {
			return fmt.Sprintf("%s (%d): %s", prefix, *pe.status, message)
		}
		return message
	}
	if prefix != "" {
		return fmt.Sprintf("%s (%d): %s", prefix, *pe.status, body)
	}
	return fmt.Sprintf("%d: %s", *pe.status, body)
}

// withCauseDetail is utils/error-body.js withCauseDetail.
func withCauseDetail(err error) string {
	message := err.Error()
	var deepest error
	current := errors.Unwrap(err)
	for depth := 0; depth < 5 && current != nil; depth++ {
		deepest = current
		current = errors.Unwrap(current)
	}
	if deepest == nil {
		return message
	}
	detail := strings.TrimSpace(deepest.Error())
	if detail == "" || strings.Contains(message, detail) {
		return message
	}
	if message == "" {
		return detail
	}
	return message + ": " + detail
}

// userAgent is utils/identity.js formatUserAgent("detailed") for Go.
func userAgent() string {
	return fmt.Sprintf("pi/%s (%s; go/%s; %s)", piAIVersion, runtime.GOOS, strings.TrimPrefix(runtime.Version(), "go"), runtime.GOARCH)
}

// isOpenCode is utils/identity.js isOpenCode.
func isOpenCode(model *piModel) bool {
	return model.Provider == "opencode" || model.Provider == "opencode-go" || hostIs(model.BaseURL, "opencode.ai")
}

func hostIs(baseURL, host string) bool {
	u, err := parseURL(baseURL)
	return err == nil && u.Hostname() == host
}

// envValue is utils/provider-env.js getProviderEnvValue (process env).
func envValue(name string) string { return os.Getenv(name) }

// resolveCacheRetention is the per-protocol cache retention default.
func resolveCacheRetention(retention string) string {
	if retention != "" {
		return retention
	}
	if envValue("PI_CACHE_RETENTION") == "long" {
		return "long"
	}
	return "short"
}

// aborted reports whether the request signal fired.
func aborted(signal context.Context) bool { return signal != nil && signal.Err() != nil }
