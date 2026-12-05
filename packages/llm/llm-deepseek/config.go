// Port of DSH packages/llm/llm-deepseek/src/config.ts.
//
// Plugin configuration and complete request-local resolution for DeepSeek.

package llmdeepseek

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"slices"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	z "github.com/zeokeel/zeokeel/third_party/cosmokit"
	schema "github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	maxSafeInteger = 1<<53 - 1
	// jsNumberMinValue is Number.MIN_VALUE.
	jsNumberMinValue = 5e-324
	maxTimerDelayMs  = float64(timeout.MaxTimerDelayMs)
)

var modelModalities = []llm.ModelModality{llm.ModalityText, llm.ModalityImage}

// CatalogModelFields are the schemas of the catalog-entry fields other than
// `id` and `inputModalities`, whose requiredness and defaults differ between a
// `models` entry and a provider's per-model overrides.
func CatalogModelFields() []schema.Prop {
	return []schema.Prop{
		schema.Field("name", schema.String()),
		schema.Field("description", schema.String()),
		schema.Field("contextWindow", schema.Number().Step(1).Min(1)),
		schema.Field("maxTokens", schema.Number().Step(1).Min(1)),
		schema.Field("imagePixelBudget", schema.Union(schema.Number().Step(1).Min(1), "low")),
		schema.Field("imageTargetBytes", schema.Number().Step(1).Min(1).Max(MaxImageBytes)),
		schema.Field("systemPromptUpdate", schema.Const("in-history")),
		schema.Field("toolUpdate", schema.Union("in-history", "addition-only")),
	}
}

func catalogModelSchema() *schema.Schema {
	props := []schema.Prop{schema.Field("id", schema.String().Required())}
	props = append(props, CatalogModelFields()...)
	props = append(props, schema.Field("inputModalities",
		schema.Array(schema.Union("text", "image")).Min(1).Default([]any{"text"})))
	return schema.Object(props...)
}

// DeepSeekConfigFields are the shared schema fields for Messages protocol
// options (DSH `deepSeekConfigFields`), in DSH key order.
func DeepSeekConfigFields() []schema.Prop {
	return []schema.Prop{
		schema.Field("baseURL", schema.String().Volatile()),
		schema.Field("thinking", schema.Union("enabled", "disabled").Volatile()),
		schema.Field("reasoningEffort", schema.Union("off", "low", "high", "max").Volatile()),
		schema.Field("maxTokens", schema.Number().Step(1).Min(1).Max(maxSafeInteger).Default(float64(DefaultMaxTokens)).Volatile()),
		schema.Field("defaultContextWindow", schema.Number().Step(1).Min(1).Default(float64(DefaultContextWindow)).Volatile()),
		schema.Field("models", schema.Array(catalogModelSchema()).Default(defaultModelsValue()).Volatile()),
		schema.Field("streamIdleTimeoutMs", schema.Number().Min(jsNumberMinValue).Max(maxTimerDelayMs).Default(float64(DefaultStreamIdleTimeoutMs)).Volatile()),
		schema.Field("maxRequestFilesBytes", schema.Number().Step(1).Min(1).Default(float64(DefaultMaxRequestFilesBytes)).Volatile()),
		schema.Field("maxInlineRequestImageBytes", schema.Number().Step(1).Min(1).Default(float64(DefaultMaxInlineRequestImageBytes)).Volatile()),
		schema.Field("maxImagesPerRequest", schema.Number().Step(1).Min(1).Default(float64(DefaultMaxImagesPerRequest)).Volatile()),
		schema.Field("imageOffloadByteQuantum", schema.Number().Step(1).Min(1).Default(float64(DefaultImageOffloadByteQuantum)).Volatile()),
		schema.Field("inlineImageOffloadByteQuantum", schema.Number().Step(1).Min(1).Default(float64(DefaultInlineImageOffloadByteQuantum)).Volatile()),
		schema.Field("imageOffloadCountQuantum", schema.Number().Step(1).Min(1).Default(float64(DefaultImageOffloadCountQuantum)).Volatile()),
		schema.Field("fileUploadConcurrency", schema.Number().Step(1).Min(1).Max(MaxFileUploadConcurrency).Default(float64(MaxFileUploadConcurrency)).Volatile()),
		schema.Field("fileUploadMaxRetries", schema.Number().Step(1).Min(0).Max(MaxFileUploadRetries).Default(float64(MaxFileUploadRetries)).Volatile()),
		schema.Field("fileUploadRetryDelayMs", schema.Number().Step(1).Min(1).Max(maxTimerDelayMs).Default(float64(DefaultFileUploadRetryDelayMs)).Volatile()),
		schema.Field("filesApiTimeoutMs", schema.Number().Min(jsNumberMinValue).Max(maxTimerDelayMs).Default(float64(DefaultFilesAPITimeoutMs)).Volatile()),
		schema.Field("fileExpiresAfterSeconds", schema.Number().Step(1).Min(3_600).Max(2_592_000).Default(float64(DefaultFileExpirySeconds)).Volatile()),
		schema.Field("fileRefreshMarginSeconds", schema.Number().Step(1).Min(0).Default(float64(DefaultFileRefreshMarginSeconds)).Volatile()),
		schema.Field("fileQuotaCleanupBatch", schema.Number().Step(1).Min(1).Max(1_000).Default(float64(DefaultFileQuotaCleanupBatch)).Volatile()),
		schema.Field("retryPolicy", llm.RetryPolicySchema().Volatile()),
	}
}

// Config is the Messages protocol Config schema (DSH `Config`).
var Config = schema.Object(DeepSeekConfigFields()...)

// PublicBaseURL is the public API default; the internal endpoint comes from
// $DEEPSEEK_BASE_URL.
const PublicBaseURL = "https://api.deepseek.com/anthropic"

// baseURLEnv names this provider's endpoint, honored only from trusted layers.
const baseURLEnv = "DEEPSEEK_BASE_URL"

// Options are the plain options accepted by the provider resolver: a
// JSON-shaped object keyed by DSH config keys. An absent or nil value is
// DSH `undefined`; `models` may hold raw entries or DeepSeekCatalogModel
// values.
type Options = map[string]any

// ResolvedDeepSeekOptions are the complete protocol settings captured for one
// request operation.
type ResolvedDeepSeekOptions = DeepSeekConnectionOptions

// PlainOptions reads the current value behind every reference of a validated
// Config.
func PlainOptions(config map[string]any) Options {
	out := make(Options, len(config))
	for key, value := range config {
		if ref, ok := value.(*z.Volatile); ok {
			out[key] = ref.Get()
		} else {
			out[key] = value
		}
	}
	return out
}

// IsBuiltInCatalog reports whether a resolved catalog is the built-in one,
// which is what a `models` setting nobody customized resolves to.
func IsBuiltInCatalog(models []DeepSeekCatalogModel) bool {
	builtIn, err := resolveModels(DefaultModels())
	if err != nil || len(builtIn) != len(models) {
		return false
	}
	for i := range builtIn {
		if !sameCatalogModel(builtIn[i], models[i]) {
			return false
		}
	}
	return true
}

func sameCatalogModel(a, b DeepSeekCatalogModel) bool {
	a.legacyImageDetail, a.legacyImageMaxBytes = false, false
	b.legacyImageDetail, b.legacyImageMaxBytes = false, false
	if len(a.InputModalities) == 0 && len(b.InputModalities) == 0 {
		a.InputModalities, b.InputModalities = nil, nil
	}
	return reflect.DeepEqual(a, b)
}

// catalogModelsOf reads a `models` option: raw entries or catalog models.
func catalogModelsOf(value any) ([]DeepSeekCatalogModel, error) {
	switch list := value.(type) {
	case []DeepSeekCatalogModel:
		return list, nil
	case []any:
		out := make([]DeepSeekCatalogModel, 0, len(list))
		for _, entry := range list {
			if model, ok := entry.(DeepSeekCatalogModel); ok {
				out = append(out, model)
				continue
			}
			model, err := CatalogModelFromValue(entry)
			if err != nil {
				return nil, err
			}
			out = append(out, model)
		}
		return out, nil
	}
	return nil, errors.New("llm-deepseek: models must be an array")
}

func positiveSafeInteger(value float64) bool {
	return isSafeInteger(value) && value > 0
}

// resolveModels resolves, validates, and detaches the advisory model catalog.
func resolveModels(models []DeepSeekCatalogModel) ([]DeepSeekCatalogModel, error) {
	seen := map[string]bool{}
	out := make([]DeepSeekCatalogModel, 0, len(models))
	for _, model := range models {
		if model.legacyImageDetail {
			return nil, errors.New("llm-deepseek: catalog model imageDetail is no longer supported; use imagePixelBudget")
		}
		if model.ID == "" {
			return nil, errors.New("llm-deepseek: catalog model ids must be non-empty")
		}
		if model.Name != nil && *model.Name == "" {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q has an empty name", model.ID)
		}
		if model.ContextWindow != nil && (*model.ContextWindow != math.Trunc(*model.ContextWindow) || math.IsInf(*model.ContextWindow, 0) || *model.ContextWindow <= 0) {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q contextWindow must be a positive integer", model.ID)
		}
		if model.MaxTokens != nil && (*model.MaxTokens != math.Trunc(*model.MaxTokens) || math.IsInf(*model.MaxTokens, 0) || *model.MaxTokens <= 0) {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q maxTokens must be a positive integer", model.ID)
		}
		inputModalities := model.InputModalities
		if inputModalities == nil {
			inputModalities = []llm.ModelModality{llm.ModalityText}
		}
		if len(inputModalities) == 0 {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q inputModalities must not be empty", model.ID)
		}
		for _, modality := range inputModalities {
			if !slices.Contains(modelModalities, modality) {
				return nil, fmt.Errorf("llm-deepseek: catalog model %q inputModalities must contain only \"text\" and \"image\"", model.ID)
			}
		}
		unique := map[string]bool{}
		for _, modality := range inputModalities {
			unique[modality] = true
		}
		if len(unique) != len(inputModalities) {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q inputModalities must not contain duplicates", model.ID)
		}
		hasImage := slices.Contains(inputModalities, llm.ModalityImage)
		if model.legacyImageMaxBytes {
			return nil, errors.New("llm-deepseek: replace model imageMaxBytes with imageTargetBytes for the encoded-byte target")
		}
		if !hasImage && (model.ImagePixelBudget != nil || model.ImageTargetBytes != nil) {
			return nil, fmt.Errorf("llm-deepseek: text-only catalog model %q cannot declare image request limits", model.ID)
		}
		if model.ImagePixelBudget != nil && !model.ImagePixelBudget.Low && !positiveSafeInteger(model.ImagePixelBudget.Pixels) {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q imagePixelBudget must be \"low\" or a positive safe integer", model.ID)
		}
		if model.ImageTargetBytes != nil && (!positiveSafeInteger(*model.ImageTargetBytes) || *model.ImageTargetBytes > MaxImageBytes) {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q imageTargetBytes must be a positive safe integer no greater than 32 MiB", model.ID)
		}
		if model.SystemPromptUpdate != "" && model.SystemPromptUpdate != llm.SystemPromptUpdateInHistory {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q systemPromptUpdate must be \"in-history\" when present", model.ID)
		}
		if model.ToolUpdate != "" && model.ToolUpdate != llm.ToolUpdateInHistory && model.ToolUpdate != llm.ToolUpdateAdditionOnly {
			return nil, fmt.Errorf("llm-deepseek: catalog model %q toolUpdate must be \"in-history\" or \"addition-only\" when present", model.ID)
		}
		if seen[model.ID] {
			return nil, fmt.Errorf("llm-deepseek: duplicate catalog model %q", model.ID)
		}
		seen[model.ID] = true
		resolved := DeepSeekCatalogModel{
			ID: model.ID, SystemPromptUpdate: model.SystemPromptUpdate, ToolUpdate: model.ToolUpdate,
			InputModalities: append([]llm.ModelModality{}, inputModalities...),
		}
		if model.Name != nil {
			resolved.Name = ptr(*model.Name)
		}
		if model.Description != nil {
			resolved.Description = ptr(*model.Description)
		}
		if model.ContextWindow != nil {
			resolved.ContextWindow = ptr(*model.ContextWindow)
		}
		if model.MaxTokens != nil {
			resolved.MaxTokens = ptr(*model.MaxTokens)
		}
		if hasImage {
			if model.ImagePixelBudget != nil {
				resolved.ImagePixelBudget = ptr(*model.ImagePixelBudget)
			}
			resolved.ImageTargetBytes = ptr(ResolveRequestImageTargetBytes(model))
		}
		out = append(out, resolved)
	}
	return out, nil
}

// optionNumber reads one numeric option: (value, present). A present
// non-number reads as NaN so the bound checks reject it as DSH's do.
func optionNumber(config Options, key string) (float64, bool) {
	raw, present := config[key]
	if !present || raw == nil {
		return 0, false
	}
	if number, ok := toFloat(raw); ok {
		return number, true
	}
	return math.NaN(), true
}

func optionString(config Options, key string) (string, bool) {
	raw, present := config[key]
	if !present || raw == nil {
		return "", false
	}
	text, _ := raw.(string)
	return text, true
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func numberOr(config Options, key string, fallback float64) float64 {
	if value, present := optionNumber(config, key); present {
		return value
	}
	return fallback
}

// ResolveAdapterOptions is the one explicit resolve step from raw config to
// validated protocol settings. Programmatic construction may bypass
// Schemastery normalization, so every default and bound is re-judged here.
// environment is this run's environment layers, or nil outside the product
// CLI; every layer may supply an endpoint.
func ResolveAdapterOptions(config Options, environment launchenvironment.LaunchEnvironmentSnapshot) (*ResolvedDeepSeekOptions, error) {
	// Settings updates can reach this resolver without schema validation.
	if _, present := config["protocol"]; present {
		return nil, errors.New("llm-deepseek: protocol is not configurable; remove it and use a Messages-compatible baseURL")
	}
	thinking, _ := optionString(config, "thinking")
	reasoningEffort, hasEffort := optionString(config, "reasoningEffort")
	if thinking == "disabled" && hasEffort && reasoningEffort != "off" {
		return nil, errors.New("llm-deepseek: only reasoningEffort \"off\" can be configured when thinking is disabled")
	}
	if value, present := optionNumber(config, "defaultContextWindow"); present && (!finite(value) || value != math.Trunc(value) || value <= 0) {
		return nil, errors.New("llm-deepseek: defaultContextWindow must be a positive integer")
	}
	if value, present := optionNumber(config, "maxTokens"); present && !positiveSafeInteger(value) {
		return nil, errors.New("llm-deepseek: maxTokens must be a positive safe integer")
	}
	streamIdleTimeoutMs := numberOr(config, "streamIdleTimeoutMs", DefaultStreamIdleTimeoutMs)
	if !finite(streamIdleTimeoutMs) || streamIdleTimeoutMs <= 0 || streamIdleTimeoutMs > maxTimerDelayMs {
		return nil, fmt.Errorf("llm-deepseek: streamIdleTimeoutMs must be a positive finite number no greater than %d", timeout.MaxTimerDelayMs)
	}
	maxRequestFilesBytes := numberOr(config, "maxRequestFilesBytes", DefaultMaxRequestFilesBytes)
	if !positiveSafeInteger(maxRequestFilesBytes) {
		return nil, errors.New("llm-deepseek: maxRequestFilesBytes must be a positive safe integer")
	}
	maxInlineRequestImageBytes := numberOr(config, "maxInlineRequestImageBytes", DefaultMaxInlineRequestImageBytes)
	if !positiveSafeInteger(maxInlineRequestImageBytes) {
		return nil, errors.New("llm-deepseek: maxInlineRequestImageBytes must be a positive safe integer")
	}
	maxImagesPerRequest := numberOr(config, "maxImagesPerRequest", DefaultMaxImagesPerRequest)
	if !positiveSafeInteger(maxImagesPerRequest) {
		return nil, errors.New("llm-deepseek: maxImagesPerRequest must be a positive safe integer")
	}
	imageOffloadByteQuantum := numberOr(config, "imageOffloadByteQuantum", DefaultImageOffloadByteQuantum)
	if !positiveSafeInteger(imageOffloadByteQuantum) {
		return nil, errors.New("llm-deepseek: imageOffloadByteQuantum must be a positive safe integer")
	}
	if imageOffloadByteQuantum > maxRequestFilesBytes {
		return nil, errors.New("llm-deepseek: imageOffloadByteQuantum must not exceed maxRequestFilesBytes")
	}
	inlineImageOffloadByteQuantum := numberOr(config, "inlineImageOffloadByteQuantum", DefaultInlineImageOffloadByteQuantum)
	if !positiveSafeInteger(inlineImageOffloadByteQuantum) {
		return nil, errors.New("llm-deepseek: inlineImageOffloadByteQuantum must be a positive safe integer")
	}
	if inlineImageOffloadByteQuantum > maxInlineRequestImageBytes {
		return nil, errors.New("llm-deepseek: inlineImageOffloadByteQuantum must not exceed maxInlineRequestImageBytes")
	}
	imageOffloadCountQuantum := numberOr(config, "imageOffloadCountQuantum", DefaultImageOffloadCountQuantum)
	if !positiveSafeInteger(imageOffloadCountQuantum) {
		return nil, errors.New("llm-deepseek: imageOffloadCountQuantum must be a positive safe integer")
	}
	if imageOffloadCountQuantum > maxImagesPerRequest {
		return nil, errors.New("llm-deepseek: imageOffloadCountQuantum must not exceed maxImagesPerRequest")
	}
	isInteger := func(value float64) bool { return finite(value) && value == math.Trunc(value) }
	fileUploadConcurrency := numberOr(config, "fileUploadConcurrency", MaxFileUploadConcurrency)
	if !isInteger(fileUploadConcurrency) || fileUploadConcurrency < 1 || fileUploadConcurrency > MaxFileUploadConcurrency {
		return nil, fmt.Errorf("llm-deepseek: fileUploadConcurrency must be an integer from 1 through %d", MaxFileUploadConcurrency)
	}
	fileUploadMaxRetries := numberOr(config, "fileUploadMaxRetries", MaxFileUploadRetries)
	if !isInteger(fileUploadMaxRetries) || fileUploadMaxRetries < 0 || fileUploadMaxRetries > MaxFileUploadRetries {
		return nil, fmt.Errorf("llm-deepseek: fileUploadMaxRetries must be an integer from 0 through %d", MaxFileUploadRetries)
	}
	fileUploadRetryDelayMs := numberOr(config, "fileUploadRetryDelayMs", DefaultFileUploadRetryDelayMs)
	if !isInteger(fileUploadRetryDelayMs) || fileUploadRetryDelayMs < 1 || fileUploadRetryDelayMs > maxTimerDelayMs {
		return nil, fmt.Errorf("llm-deepseek: fileUploadRetryDelayMs must be an integer from 1 through %d", timeout.MaxTimerDelayMs)
	}
	filesAPITimeoutMs := numberOr(config, "filesApiTimeoutMs", DefaultFilesAPITimeoutMs)
	if !finite(filesAPITimeoutMs) || filesAPITimeoutMs <= 0 || filesAPITimeoutMs > maxTimerDelayMs {
		return nil, fmt.Errorf("llm-deepseek: filesApiTimeoutMs must be a positive finite number no greater than %d", timeout.MaxTimerDelayMs)
	}
	fileExpiresAfterSeconds := numberOr(config, "fileExpiresAfterSeconds", DefaultFileExpirySeconds)
	if !isSafeInteger(fileExpiresAfterSeconds) || fileExpiresAfterSeconds < 3_600 || fileExpiresAfterSeconds > 2_592_000 {
		return nil, errors.New("llm-deepseek: fileExpiresAfterSeconds must be an integer from 3600 through 2592000")
	}
	fileRefreshMarginSeconds := numberOr(config, "fileRefreshMarginSeconds", DefaultFileRefreshMarginSeconds)
	if !isSafeInteger(fileRefreshMarginSeconds) || fileRefreshMarginSeconds < 0 || fileRefreshMarginSeconds >= fileExpiresAfterSeconds {
		return nil, errors.New("llm-deepseek: fileRefreshMarginSeconds must be a non-negative integer below fileExpiresAfterSeconds")
	}
	fileQuotaCleanupBatch := numberOr(config, "fileQuotaCleanupBatch", DefaultFileQuotaCleanupBatch)
	if !isSafeInteger(fileQuotaCleanupBatch) || fileQuotaCleanupBatch < 1 || fileQuotaCleanupBatch > 1_000 {
		return nil, errors.New("llm-deepseek: fileQuotaCleanupBatch must be an integer from 1 through 1000")
	}
	baseURL, hasBaseURL := optionString(config, "baseURL")
	if !hasBaseURL && environment != nil {
		if entry, ok := environment.Get(baseURLEnv); ok {
			baseURL, hasBaseURL = entry.Value, true
		}
	}
	if !hasBaseURL {
		baseURL = PublicBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Opaque != "" {
		return nil, errors.New("Invalid URL")
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("llm-deepseek: Messages baseURL must be an HTTP(S) root without credentials, query, or fragment")
	}
	var input []DeepSeekCatalogModel
	if raw, present := config["models"]; present && raw != nil {
		if input, err = catalogModelsOf(raw); err != nil {
			return nil, err
		}
	} else {
		input = DefaultModels()
	}
	models, err := resolveModels(input)
	if err != nil {
		return nil, err
	}
	var retryConfig map[string]any
	if raw, present := config["retryPolicy"]; present && raw != nil {
		var ok bool
		if retryConfig, ok = raw.(map[string]any); !ok {
			return nil, errors.New("llm-deepseek: retryPolicy.mode must be \"normal\" or \"always\"")
		}
	}
	retryPolicy, err := llm.ResolveRetryPolicy(retryConfig, "llm-deepseek: retryPolicy")
	if err != nil {
		return nil, err
	}
	return &ResolvedDeepSeekOptions{
		BaseURL:                       baseURL,
		Defaults:                      RequestDefaults{Thinking: thinking, ReasoningEffort: reasoningEffort},
		MaxTokens:                     numberOr(config, "maxTokens", DefaultMaxTokens),
		DefaultContextWindow:          numberOr(config, "defaultContextWindow", DefaultContextWindow),
		Models:                        models,
		StreamIdleTimeoutMs:           streamIdleTimeoutMs,
		MaxRequestFilesBytes:          maxRequestFilesBytes,
		MaxInlineRequestImageBytes:    maxInlineRequestImageBytes,
		MaxImagesPerRequest:           maxImagesPerRequest,
		ImageOffloadByteQuantum:       imageOffloadByteQuantum,
		InlineImageOffloadByteQuantum: inlineImageOffloadByteQuantum,
		ImageOffloadCountQuantum:      imageOffloadCountQuantum,
		FilesAPITimeoutMs:             filesAPITimeoutMs,
		FilePolicy: DeepSeekFilePolicy{
			UploadConcurrency:    int(fileUploadConcurrency),
			UploadTimeoutMs:      filesAPITimeoutMs,
			ExpiresAfterSeconds:  fileExpiresAfterSeconds,
			RefreshMarginSeconds: fileRefreshMarginSeconds,
			QuotaCleanupBatch:    int(fileQuotaCleanupBatch),
			UploadMaxRetries:     int(fileUploadMaxRetries),
			UploadRetryDelayMs:   fileUploadRetryDelayMs,
		},
		RetryPolicy: retryPolicy,
	}, nil
}
