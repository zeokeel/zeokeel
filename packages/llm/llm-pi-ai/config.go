// Port of DSH packages/llm/llm-pi-ai/src/config.ts.

package llmpiai

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/packages/util/values"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Profile defaults (config.ts DEFAULT_*).
const (
	defaultStreamIdleTimeoutMs       = 300_000
	defaultMaxRequestImageBytes      = 20 * 1024 * 1024
	defaultMaxRequestImages          = 50
	defaultImageOffloadCountQuantum  = 10
	defaultRequestImageBudgetCount   = 20
	defaultRequestImagePixelBudget   = 2048 * 2048
	defaultRequestImageMaxBytes      = 1024 * 1024
	defaultContextWindow             = 1_000_000
	defaultMaxTokens                 = 128_000
	maxSafeInteger                   = 9007199254740991
	minPositiveNumber                = 5e-324
	defaultInputModality             = "text"
	providerDictSettingsKey          = "providers"
	providerRowField                 = "provider"
	unsupportedImageTargetBytesError = "llm-pi-ai: imageTargetBytes is not configurable; pi uses the effective per-image cap as the target"
)

func unionOf(values []string) *z.Schema {
	list := make([]any, len(values))
	for i, v := range values {
		list[i] = v
	}
	return z.Union(list...)
}

func chatTemplateKwargSchema() *z.Schema {
	return z.Union(
		z.String(), z.Number(), z.Boolean(), z.Const(nil),
		z.Object(
			z.Field("$var", unionOf(chatTemplateVars).Required()),
			z.Field("omitWhenOff", z.Boolean()),
		),
	)
}

func compatProfileSchema() *z.Schema {
	return z.Object(
		z.Field("supportsStore", z.Boolean()),
		z.Field("supportsDeveloperRole", z.Boolean()),
		z.Field("supportsReasoningEffort", z.Boolean()),
		z.Field("supportsUsageInStreaming", z.Boolean()),
		z.Field("supportsFinishReason", z.Boolean()),
		z.Field("maxTokensField", unionOf(maxTokensFields)),
		z.Field("requiresToolResultName", z.Boolean()),
		z.Field("requiresAssistantAfterToolResult", z.Boolean()),
		z.Field("requiresThinkingAsText", z.Boolean()),
		z.Field("requiresReasoningContentOnAssistantMessages", z.Boolean()),
		z.Field("thinkingFormat", unionOf(supportedThinkingFormats)),
		z.Field("chatTemplateKwargs", z.Dict(chatTemplateKwargSchema())),
		z.Field("chatTemplateArgs", z.Dict(chatTemplateKwargSchema())),
		z.Field("supportsThinkingTokenBudget", z.Boolean()),
		z.Field("thinkingTokenBudgetField", unionOf(thinkingTokenBudgetFields)),
		z.Field("vllmPriority", z.Number().Step(1)),
		z.Field("supportsMaxOutputTokens", z.Boolean()),
		z.Field("supportsStrictMode", z.Boolean()),
		z.Field("cacheControlFormat", unionOf(cacheControlFormats)),
		z.Field("supportsLongCacheRetention", z.Boolean()),
		z.Field("supportsEagerToolInputStreaming", z.Boolean()),
		z.Field("supportsCacheControlOnTools", z.Boolean()),
		z.Field("supportsTemperature", z.Boolean()),
		z.Field("forceAdaptiveThinking", z.Boolean()),
		z.Field("allowEmptySignature", z.Boolean()),
		z.Field("supportsStrictTools", z.Boolean()),
	)
}

func modelFieldProps() []z.Prop {
	reasoningEfforts := z.Dict(z.Union(z.String(), z.Const(nil)), unionOf(thinkingLevels))
	return []z.Prop{
		z.Field("name", z.String()),
		z.Field("contextWindow", z.Number().Step(1).Min(1)),
		z.Field("maxTokens", z.Number().Step(1).Min(1)),
		z.Field("input", z.Array(unionOf(modalities))),
		z.Field("reasoningEfforts", z.Union(z.Const(false), reasoningEfforts)),
		z.Field("compat", compatProfileSchema()),
	}
}

// profileProps is the PiAiProviderProfile schema, in DSH field order.
func profileProps() []z.Prop {
	modelProfile := z.Object(append([]z.Prop{z.Field("id", z.String().Required())}, modelFieldProps()...)...)
	modelOverride := z.Object(modelFieldProps()...)
	return []z.Prop{
		z.Field("apiKeyEnv", z.String().Role("credential-ref")),
		z.Field("displayName", z.String()),
		z.Field("api", unionOf(supportedProtocols())),
		z.Field("baseURL", z.String()),
		z.Field("models", z.Array(modelProfile)),
		z.Field("modelOverrides", z.Dict(modelOverride)),
		z.Field("compat", compatProfileSchema()),
		z.Field("defaultContextWindow", z.Number().Step(1).Min(1).Default(float64(defaultContextWindow))),
		z.Field("defaultMaxTokens", z.Number().Step(1).Min(1).Default(float64(defaultMaxTokens))),
		z.Field("defaultInput", z.Array(unionOf(modalities)).Default([]any{defaultInputModality})),
		z.Field("headers", z.Dict(z.String())),
		z.Field("reasoning", unionOf(thinkingLevels)),
		z.Field("thinkingBudgets", z.Object(
			z.Field("minimal", z.Number()), z.Field("low", z.Number()),
			z.Field("medium", z.Number()), z.Field("high", z.Number()),
		)),
		z.Field("cacheRetention", z.Union("none", "short", "long")),
		z.Field("transport", z.Union("sse", "websocket", "websocket-cached", "auto")),
		z.Field("timeoutMs", z.Natural()),
		z.Field("websocketConnectTimeoutMs", z.Natural()),
		z.Field("streamIdleTimeoutMs", z.Number().Min(minPositiveNumber).Max(timeout.MaxTimerDelayMs).Default(float64(defaultStreamIdleTimeoutMs))),
		z.Field("maxRequestImageBytes", z.Number().Step(1).Min(1).Default(float64(defaultMaxRequestImageBytes))),
		z.Field("maxRequestImages", z.Number().Step(1).Min(1).Default(float64(defaultMaxRequestImages))),
		z.Field("imageOffloadCountQuantum", z.Number().Step(1).Min(1)),
		z.Field("requestImageBudgetCount", z.Number().Step(1).Min(1).Max(maxSafeInteger).Default(float64(defaultRequestImageBudgetCount))),
		z.Field("requestImagePixelBudget", z.Number().Step(1).Min(1).Default(float64(defaultRequestImagePixelBudget))),
		z.Field("requestImageMaxDimension", z.Number().Step(1).Min(1).Max(maxSafeInteger)),
		z.Field("requestImageMaxBytes", z.Number().Step(1).Min(1).Max(maxSafeInteger)),
		z.Field("retryPolicy", llm.RetryPolicySchema()),
	}
}

// Config is the adapter row's schema: `providers` is a volatile dict of
// provider profiles keyed by route.
var Config = z.Object(
	z.Field(providerDictSettingsKey, z.Dict(z.Object(profileProps()...)).Default(map[string]any{}).Volatile()),
)

// ProviderConfig is the provider-row schema: `provider` plus every profile
// field as a volatile value.
var ProviderConfig = func() *z.Schema {
	props := []z.Prop{z.Field(providerRowField, z.String().Required())}
	for _, prop := range profileProps() {
		props = append(props, z.Field(prop.Key, prop.Schema.Volatile()))
	}
	return z.Object(props...)
}()

// profileFieldNames lists the profile fields in schema order.
func profileFieldNames() []string {
	props := profileProps()
	out := make([]string, len(props))
	for i, prop := range props {
		out[i] = prop.Key
	}
	return out
}

// rowProfile is config.ts rowProfile over a decoded provider-row config.
func rowProfile(config map[string]any) map[string]any {
	fields := map[string]bool{}
	for _, name := range profileFieldNames() {
		fields[name] = true
	}
	out := map[string]any{}
	for field, value := range config {
		if field == providerRowField {
			continue
		}
		current := value
		if fields[field] {
			if v, ok := value.(*cosmokit.Volatile); ok {
				current = v.Get()
			}
		}
		if current == nil {
			continue
		}
		out[field] = current
	}
	return out
}

// resolvedProfile is ResolvedPiAiProviderProfile.
type resolvedProfile struct {
	provider                  string
	displayName               string
	apiKeyEnv                 *credentials.CredentialRef
	headers                   map[string]string
	reasoning                 string
	thinkingBudgets           map[string]float64
	cacheRetention            string
	transport                 string
	timeoutMs                 *float64
	websocketConnectTimeoutMs *float64
	streamIdleTimeoutMs       float64
	maxRequestImageBytes      int
	maxRequestImages          int
	imageOffloadCountQuantum  int
	requestImageBudgetCount   int
	requestImagePixelBudget   int
	requestImageMaxDimension  *int
	maxImageBytes             *int
	retryPolicy               llm.ResolvedRetryPolicy
	piProvider                *piProvider
	catalogError              *string
	modelErrors               map[string]string
	configuredMaxTokens       map[string]int
}

// numberOf reads a JSON number.
func numberOf(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	return cosmokit.ToNumber(value)
}

func optionalNumber(source map[string]any, key string) *float64 {
	if n, ok := numberOf(source[key]); ok {
		return &n
	}
	return nil
}

func optionalString(source map[string]any, key string) *string {
	if s, ok := source[key].(string); ok {
		return &s
	}
	return nil
}

func stringList(value any) []string {
	list, _ := value.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	if strs, ok := value.([]string); ok {
		return append(out, strs...)
	}
	return out
}

func isSafeInteger(v float64) bool {
	return v == math.Trunc(v) && math.Abs(v) <= maxSafeInteger && !math.IsInf(v, 0)
}

// parseModelProfile reads one models / modelOverrides entry.
func parseModelProfile(raw any) modelProfile {
	source, _ := raw.(map[string]any)
	entry := modelProfile{Name: optionalString(source, "name"), ContextWindow: optionalNumber(source, "contextWindow"), MaxTokens: optionalNumber(source, "maxTokens")}
	if id, ok := source["id"]; ok {
		entry.HasID = true
		entry.ID, _ = id.(string)
	}
	if input, ok := source["input"]; ok && input != nil {
		entry.Input = stringList(input)
	}
	if efforts, ok := source["reasoningEfforts"]; ok {
		switch v := efforts.(type) {
		case bool:
			if !v {
				entry.ReasoningEfforts = &reasoningEffortsSpec{disabled: true}
			}
		case nil:
			entry.ReasoningEfforts = &reasoningEffortsSpec{null: true}
		case map[string]any:
			entry.ReasoningEfforts = &reasoningEffortsSpec{levels: v}
		}
	}
	if compat, ok := source["compat"].(map[string]any); ok {
		entry.Compat = compat
	}
	return entry
}

// validHeader reports whether (name, value) is accepted by Fetch's Headers.
func validHeader(name, value string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r > 0x7e || r <= 0x20 || strings.ContainsRune("\"(),/:;<=>?@[\\]{}", r) {
			return false
		}
	}
	trimmed := strings.Trim(value, " \t\r\n")
	for _, r := range trimmed {
		if r == 0 || r == '\r' || r == '\n' || r > 0xff {
			return false
		}
	}
	return true
}

// AssertServiceable is config.ts assertServiceable: it resolves the profiles
// of providers that changed against previous, strictly.
func AssertServiceable(providers, previous map[string]any) error {
	changed := map[string]any{}
	for provider, profile := range providers {
		if !values.DeepEqualJson(profile, previous[provider]) {
			changed[provider] = profile
		}
	}
	_, _, err := resolveProfiles(changed, true)
	return err
}

// resolveProfiles is config.ts resolveProfiles; strict=false is 'deferred'.
// Profiles resolve in sorted route order (Go maps carry no key order).
func resolveProfiles(providers any, strict bool) (map[string]*resolvedProfile, []string, error) {
	if _, isArray := providers.([]any); isArray {
		return nil, nil, errors.New("llm-pi-ai: providers is now a dict keyed by provider route, not an array of profiles")
	}
	dict, _ := providers.(map[string]any)
	resolved := map[string]*resolvedProfile{}
	order := sortedKeys(dict)
	for _, provider := range order {
		source, _ := dict[provider].(map[string]any)
		if source == nil {
			source = map[string]any{}
		}
		if _, ok := source["provider"]; ok {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q sets \"provider\", which moved to the providers dict key", provider)
		}
		_, retries := source["maxRetries"]
		_, delay := source["maxRetryDelayMs"]
		if retries || delay {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q sets maxRetries or maxRetryDelayMs, which were removed;"+
				" compose agent recovery with dsh-llm-retry", provider)
		}
		if _, ok := source["imageTargetBytes"]; ok {
			return nil, nil, errors.New(unsupportedImageTargetBytesError)
		}
		if _, ok := source["maxImageBytes"]; ok {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q must use requestImageMaxBytes to set the per-image cap; maxImageBytes is internal", provider)
		}
		if provider == "" {
			return nil, nil, errors.New("llm-pi-ai: provider names must be non-empty")
		}
		baseURL := optionalString(source, "baseURL")
		if baseURL != nil && *baseURL == "" {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q has an empty baseURL", provider)
		}
		displayNameField := optionalString(source, "displayName")
		if displayNameField != nil && *displayNameField == "" {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q has an empty displayName", provider)
		}
		var headers map[string]string
		if raw, ok := source["headers"].(map[string]any); ok {
			headers = map[string]string{}
			for _, name := range sortedKeys(raw) {
				value, _ := raw[name].(string)
				if !validHeader(name, value) {
					return nil, nil, fmt.Errorf("llm-pi-ai: provider %q header %q is not valid for Fetch;"+
						" use a valid HTTP field name and a single-line value representable as bytes", provider, name)
				}
				headers[name] = value
			}
		}
		numberOr := func(key string, def float64) float64 {
			if n := optionalNumber(source, key); n != nil {
				return *n
			}
			return def
		}
		streamIdle := numberOr("streamIdleTimeoutMs", defaultStreamIdleTimeoutMs)
		if math.IsNaN(streamIdle) || math.IsInf(streamIdle, 0) || streamIdle <= 0 || streamIdle > timeout.MaxTimerDelayMs {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q streamIdleTimeoutMs must be a positive finite number no greater than %d", provider, int64(timeout.MaxTimerDelayMs))
		}
		maxRequestImageBytes := numberOr("maxRequestImageBytes", defaultMaxRequestImageBytes)
		if !isSafeInteger(maxRequestImageBytes) || maxRequestImageBytes <= 0 {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q maxRequestImageBytes must be a positive integer", provider)
		}
		budgetCount := numberOr("requestImageBudgetCount", defaultRequestImageBudgetCount)
		if !isSafeInteger(budgetCount) || budgetCount <= 0 {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q requestImageBudgetCount must be a positive safe integer", provider)
		}
		if budgetCount > math.Floor(maxRequestImageBytes/4) {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q maxRequestImageBytes must allow four base64 bytes per requestImageBudgetCount", provider)
		}
		maxRequestImages := numberOr("maxRequestImages", defaultMaxRequestImages)
		if !isSafeInteger(maxRequestImages) || maxRequestImages <= 0 {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q maxRequestImages must be a positive safe integer", provider)
		}
		quantum := numberOr("imageOffloadCountQuantum", math.Min(defaultImageOffloadCountQuantum, maxRequestImages))
		if !isSafeInteger(quantum) || quantum <= 0 || quantum > maxRequestImages {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q imageOffloadCountQuantum must be a positive safe integer no greater than maxRequestImages", provider)
		}
		pixelBudget := numberOr("requestImagePixelBudget", defaultRequestImagePixelBudget)
		if !isSafeInteger(pixelBudget) || pixelBudget <= 0 {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q requestImagePixelBudget must be a positive safe integer", provider)
		}
		for _, field := range []string{"requestImageMaxDimension", "requestImageMaxBytes"} {
			if v := optionalNumber(source, field); v != nil && (!isSafeInteger(*v) || *v <= 0) {
				return nil, nil, fmt.Errorf("llm-pi-ai: provider %q %s must be a positive safe integer", provider, field)
			}
		}
		defaultInput := []string{defaultInputModality}
		if raw, ok := source["defaultInput"]; ok && raw != nil {
			defaultInput = stringList(raw)
		}
		if len(defaultInput) == 0 {
			return nil, nil, fmt.Errorf("llm-pi-ai: provider %q defaultInput must name at least one modality", provider)
		}
		displayName := provider
		if displayNameField != nil {
			displayName = *displayNameField
		}
		request := routeCatalogRequest{
			provider: provider, api: optionalString(source, "api"), baseURL: baseURL,
			defaultInput:         defaultInput,
			defaultContextWindow: numberOr("defaultContextWindow", defaultContextWindow),
			defaultMaxTokens:     numberOr("defaultMaxTokens", defaultMaxTokens),
		}
		if models, ok := source["models"].([]any); ok {
			request.hasModels = true
			for _, raw := range models {
				request.models = append(request.models, parseModelProfile(raw))
			}
		}
		if overrides, ok := source["modelOverrides"].(map[string]any); ok {
			request.modelOverrides = map[string]modelProfile{}
			for id, raw := range overrides {
				request.modelOverrides[id] = parseModelProfile(raw)
			}
		}
		if compat, ok := source["compat"].(map[string]any); ok {
			request.compat = compat
		}
		_, namesCredential := source["apiKeyEnv"].(string)
		var catalog *routeCatalog
		var provided *piProvider
		var catalogError *string
		catalog, err := resolveRouteModels(request, strict)
		if err == nil {
			catalogError = catalog.firstError()
			provided, err = buildProvider(providerSpec{
				provider: provider, displayName: displayName, api: request.api, baseURL: baseURL,
				models: catalog.models, namesCredential: namesCredential,
			})
		}
		if err != nil {
			var catalogErr *PiAiCatalogError
			if strict || !errors.As(err, &catalogErr) {
				return nil, nil, err
			}
			if catalogError == nil {
				catalogError = &catalogErr.Message
			}
		}
		profile := &resolvedProfile{
			provider: provider, displayName: displayName, headers: headers,
			streamIdleTimeoutMs: streamIdle, maxRequestImageBytes: int(maxRequestImageBytes),
			maxRequestImages: int(maxRequestImages), imageOffloadCountQuantum: int(quantum),
			requestImagePixelBudget: int(pixelBudget), requestImageBudgetCount: int(budgetCount),
			timeoutMs: optionalNumber(source, "timeoutMs"), websocketConnectTimeoutMs: optionalNumber(source, "websocketConnectTimeoutMs"),
			piProvider: provided, catalogError: catalogError,
			modelErrors: map[string]string{}, configuredMaxTokens: map[string]int{},
		}
		if catalog != nil {
			profile.modelErrors, profile.configuredMaxTokens = catalog.modelErrors, catalog.configuredMaxTokens
		}
		if v := optionalNumber(source, "requestImageMaxBytes"); v != nil {
			profile.maxImageBytes = intPtr(int(*v))
		}
		if v := optionalNumber(source, "requestImageMaxDimension"); v != nil {
			profile.requestImageMaxDimension = intPtr(int(*v))
		}
		if ref, ok := source["apiKeyEnv"].(string); ok {
			checked, err := credentials.NewCredentialRef(ref)
			if err != nil {
				return nil, nil, err
			}
			profile.apiKeyEnv = &checked
		}
		if s := optionalString(source, "reasoning"); s != nil {
			profile.reasoning = *s
		}
		if s := optionalString(source, "cacheRetention"); s != nil {
			profile.cacheRetention = *s
		}
		if s := optionalString(source, "transport"); s != nil {
			profile.transport = *s
		}
		if budgets, ok := source["thinkingBudgets"].(map[string]any); ok {
			profile.thinkingBudgets = map[string]float64{}
			for key, value := range budgets {
				if n, ok := numberOf(value); ok {
					profile.thinkingBudgets[key] = n
				}
			}
		}
		retryConfig, _ := source["retryPolicy"].(map[string]any)
		policy, err := llm.ResolveRetryPolicy(retryConfig, fmt.Sprintf("llm-pi-ai: provider %q retryPolicy", provider))
		if err != nil {
			return nil, nil, err
		}
		profile.retryPolicy = policy
		resolved[provider] = profile
	}
	sort.Strings(order)
	return resolved, order, nil
}
