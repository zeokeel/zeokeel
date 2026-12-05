// Port of DSH packages/compaction/compaction-basic/src/config.ts.
//
// Load-time validation and routed-model policy resolution.

package compactionbasic

import (
	"fmt"
	"math"
	"sort"
)

// Defaults for every routed model.
const (
	DefaultThresholdRatio = 0.8
	DefaultRetainRatio    = 0.16
	DefaultHeadroomTokens = 65536
)

// TargetPressureConfigError is a target-specific pressure configuration
// failure eligible for warning suppression.
type TargetPressureConfigError struct {
	TargetKey string
	Message   string
}

// Error implements error.
func (e *TargetPressureConfigError) Error() string { return e.Message }

// policyConfigKeys are the fields shared by defaults and exact-target
// overrides.
var policyConfigKeys = []string{
	"thresholdRatio", "headroomTokens", "retainRatio", "retainTokens",
	"summarizationProvider", "summarizationModel", "maxTokens",
	"compactionRetries", "maxOverflowRetries",
}

func hasString(list []string, want string) bool {
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}

// ResolveConfig resolves and validates service defaults plus exact-target
// partial overrides.
func ResolveConfig(config BasicCompactionConfig, keys []string) (ResolvedConfig, error) {
	allowed := append(append([]string{}, policyConfigKeys...), "modelPolicies", "auto")
	if err := validateKeys(keys, allowed, "BasicCompactionConfig"); err != nil {
		return ResolvedConfig{}, err
	}
	if err := validatePolicy(config.CompactionPolicyConfig, "BasicCompactionConfig"); err != nil {
		return ResolvedConfig{}, err
	}
	headroomTokens := DefaultHeadroomTokens
	if config.HeadroomTokens != nil {
		headroomTokens = *config.HeadroomTokens
	}
	maxTokens := headroomTokens
	if config.MaxTokens != nil {
		maxTokens = *config.MaxTokens
	}
	if err := assertPositiveInteger("BasicCompactionConfig.maxTokens (explicit or from headroomTokens)", maxTokens); err != nil {
		return ResolvedConfig{}, err
	}
	thresholdRatio := DefaultThresholdRatio
	if config.ThresholdRatio != nil {
		thresholdRatio = *config.ThresholdRatio
	}
	retention := resolveRetention(config.CompactionPolicyConfig, ResolvedRetention{RetainRatio: ptr(DefaultRetainRatio)})
	if err := validateRatioRetention(thresholdRatio, retention, "BasicCompactionConfig"); err != nil {
		return ResolvedConfig{}, err
	}
	modelPolicies, err := resolveModelPolicies(config.ModelPolicies)
	if err != nil {
		return ResolvedConfig{}, err
	}
	for index := range modelPolicies {
		policy := &modelPolicies[index]
		if policy.MaxTokens == nil && config.MaxTokens == nil && policy.HeadroomTokens != nil {
			value := *policy.HeadroomTokens
			policy.MaxTokens = &value
		}
		effective := maxTokens
		if policy.MaxTokens != nil {
			effective = *policy.MaxTokens
		}
		if err := assertPositiveInteger(
			fmt.Sprintf("BasicCompactionConfig: modelPolicies[%d].maxTokens (explicit or from headroomTokens)", index), effective); err != nil {
			return ResolvedConfig{}, err
		}
		policyThreshold := thresholdRatio
		if policy.ThresholdRatio != nil {
			policyThreshold = *policy.ThresholdRatio
		}
		if err := validateRatioRetention(policyThreshold, resolveRetention(policy.CompactionPolicyConfig, retention),
			fmt.Sprintf("BasicCompactionConfig: modelPolicies[%d]", index)); err != nil {
			return ResolvedConfig{}, err
		}
	}
	resolved := ResolvedConfig{
		ResolvedPolicyFields: ResolvedPolicyFields{
			ThresholdRatio:     thresholdRatio,
			HeadroomTokens:     headroomTokens,
			MaxTokens:          maxTokens,
			CompactionRetries:  1,
			MaxOverflowRetries: 1,
		},
		ResolvedRetention: retention,
		ModelPolicies:     modelPolicies,
		Auto:              true,
	}
	if config.SummarizationProvider != nil {
		resolved.SummarizationProvider = *config.SummarizationProvider
	}
	if config.SummarizationModel != nil {
		resolved.SummarizationModel = *config.SummarizationModel
	}
	if config.CompactionRetries != nil {
		resolved.CompactionRetries = *config.CompactionRetries
	}
	if config.MaxOverflowRetries != nil {
		resolved.MaxOverflowRetries = *config.MaxOverflowRetries
	}
	if config.Auto != nil {
		resolved.Auto = *config.Auto
	}
	return resolved, nil
}

// ResolveTargetPolicy merges the exact provider/model override over the
// validated default policy.
func ResolveTargetPolicy(config ResolvedConfig, target LlmCallTarget) ResolvedTargetPolicy {
	override := findModelPolicy(config.ModelPolicies, target)
	inherited := ResolvedRetention{RetainRatio: config.RetainRatio}
	if config.RetainTokens != nil {
		inherited = ResolvedRetention{RetainTokens: config.RetainTokens}
	}
	resolved := ResolvedTargetPolicy{
		ResolvedPolicyFields: ResolvedPolicyFields{
			ThresholdRatio:        config.ThresholdRatio,
			HeadroomTokens:        config.HeadroomTokens,
			SummarizationProvider: config.SummarizationProvider,
			SummarizationModel:    config.SummarizationModel,
			MaxTokens:             config.MaxTokens,
			CompactionRetries:     config.CompactionRetries,
			MaxOverflowRetries:    config.MaxOverflowRetries,
		},
		ResolvedRetention: resolveRetentionField(override, inherited),
		Target:            target,
	}
	if override != nil {
		if override.ThresholdRatio != nil {
			resolved.ThresholdRatio = *override.ThresholdRatio
		}
		if override.HeadroomTokens != nil {
			resolved.HeadroomTokens = *override.HeadroomTokens
		}
		if override.SummarizationProvider != nil {
			resolved.SummarizationProvider = *override.SummarizationProvider
		}
		if override.SummarizationModel != nil {
			resolved.SummarizationModel = *override.SummarizationModel
		}
		if override.MaxTokens != nil {
			resolved.MaxTokens = *override.MaxTokens
		}
		if override.CompactionRetries != nil {
			resolved.CompactionRetries = *override.CompactionRetries
		}
		if override.MaxOverflowRetries != nil {
			resolved.MaxOverflowRetries = *override.MaxOverflowRetries
		}
	}
	return resolved
}

// findModelPolicy returns the exact override for target, when present.
func findModelPolicy(policies []ModelCompactPolicyConfig, target LlmCallTarget) *ModelCompactPolicyConfig {
	for index := range policies {
		policy := &policies[index]
		if policy.Provider == target.Provider && policy.Model == target.Model {
			return policy
		}
	}
	return nil
}

// ResolveCompactSpec scales one routed policy into concrete token budgets.
func ResolveCompactSpec(policy ResolvedTargetPolicy, contextWindow, reservedCompletionTokens int) (ResolvedCompactSpec, error) {
	targetKey := policy.Target.Provider + "/" + policy.Target.Model
	if contextWindow <= 0 {
		return ResolvedCompactSpec{}, &TargetPressureConfigError{TargetKey: targetKey,
			Message: fmt.Sprintf("BasicCompactionConfig: contextWindow (%d) must be a positive integer", contextWindow)}
	}
	if reservedCompletionTokens < 0 {
		return ResolvedCompactSpec{}, &TargetPressureConfigError{TargetKey: targetKey,
			Message: fmt.Sprintf(`BasicCompactionConfig: reservedCompletionTokens (%d) must be a non-negative integer`,
				reservedCompletionTokens)}
	}
	messageBudget := contextWindow - reservedCompletionTokens
	if messageBudget <= 0 {
		return ResolvedCompactSpec{}, &TargetPressureConfigError{TargetKey: targetKey,
			Message: fmt.Sprintf("compaction-basic: %s reserves %d completion tokens of its %d-token context window, "+
				"leaving no message budget; configure the adapter model's contextWindow above the effective request maxTokens",
				targetKey, reservedCompletionTokens, contextWindow)}
	}
	pressureBudget := messageBudget - policy.HeadroomTokens
	if pressureBudget <= 0 {
		return ResolvedCompactSpec{}, &TargetPressureConfigError{TargetKey: targetKey,
			Message: fmt.Sprintf("compaction-basic: %s reserves %d completion tokens and %d headroom tokens of its "+
				"%d-token context window, leaving no pressure budget; reduce the effective request maxTokens or "+
				"compaction headroomTokens, or configure a larger adapter model contextWindow",
				targetKey, reservedCompletionTokens, policy.HeadroomTokens, contextWindow)}
	}
	threshold := math.Floor(math.Min(float64(contextWindow)*policy.ThresholdRatio, float64(pressureBudget)))
	retainTokens := 0
	if policy.RetainTokens != nil {
		retainTokens = *policy.RetainTokens
	} else {
		retainTokens = int(math.Floor(float64(messageBudget) * *policy.RetainRatio))
	}
	if retainTokens >= int(threshold) {
		return ResolvedCompactSpec{}, &TargetPressureConfigError{TargetKey: targetKey,
			Message: fmt.Sprintf("BasicCompactionConfig: %s/%s retainTokens (%d) must be less than threshold tokens %d",
				policy.Target.Provider, policy.Target.Model, retainTokens, int(threshold))}
	}
	return ResolvedCompactSpec{
		Target:                policy.Target,
		ContextWindow:         contextWindow,
		ThresholdRatio:        policy.ThresholdRatio,
		ThresholdTokens:       int(threshold),
		RetainTokens:          retainTokens,
		SummarizationProvider: policy.SummarizationProvider,
		SummarizationModel:    policy.SummarizationModel,
		MaxTokens:             policy.MaxTokens,
		CompactionRetries:     policy.CompactionRetries,
		MaxOverflowRetries:    policy.MaxOverflowRetries,
	}, nil
}

// resolveRetention chooses an explicit retention form or the fallback.
func resolveRetention(config CompactionPolicyConfig, fallback ResolvedRetention) ResolvedRetention {
	if config.RetainTokens != nil {
		return ResolvedRetention{RetainTokens: config.RetainTokens}
	}
	if config.RetainRatio != nil {
		return ResolvedRetention{RetainRatio: config.RetainRatio}
	}
	return fallback
}

// resolveRetentionField is resolveRetention over an optional override: nil
// keeps the inherited retention.
func resolveRetentionField(override *ModelCompactPolicyConfig, fallback ResolvedRetention) ResolvedRetention {
	if override == nil {
		return fallback
	}
	if override.RetainTokens != nil {
		return ResolvedRetention{RetainTokens: override.RetainTokens}
	}
	if override.RetainRatio != nil {
		return ResolvedRetention{RetainRatio: override.RetainRatio}
	}
	return fallback
}

// validateRatioRetention rejects a capacity-independent retention conflict.
func validateRatioRetention(thresholdRatio float64, retention ResolvedRetention, name string) error {
	if retention.RetainRatio != nil && *retention.RetainRatio >= thresholdRatio {
		return fmt.Errorf("%s: retainRatio (%v) must be less than the resolved thresholdRatio (%v)",
			name, *retention.RetainRatio, thresholdRatio)
	}
	return nil
}

// resolveModelPolicies detaches and rejects duplicate exact-target policies.
func resolveModelPolicies(configured []ModelCompactPolicyConfig) ([]ModelCompactPolicyConfig, error) {
	out := make([]ModelCompactPolicyConfig, 0, len(configured))
	seen := map[string]bool{}
	for index, source := range configured {
		name := fmt.Sprintf("BasicCompactionConfig: modelPolicies[%d]", index)
		if source.Provider == "" || source.Model == "" {
			return nil, fmt.Errorf("%s.provider and %s.model must be non-empty strings", name, name)
		}
		key := source.Provider + "\x00" + source.Model
		if seen[key] {
			return nil, fmt.Errorf("BasicCompactionConfig: duplicate model policy for %s/%s", source.Provider, source.Model)
		}
		seen[key] = true
		out = append(out, source)
	}
	return out, nil
}

// ValidatePolicy validates the fields common to defaults and overrides. It is
// exported so the plugin can reject misconfiguration before defaults hide it.
func ValidatePolicy(config CompactionPolicyConfig, name string) error {
	return validatePolicy(config, name)
}

func validatePolicy(config CompactionPolicyConfig, name string) error {
	if config.ThresholdRatio != nil {
		if err := assertRatio(name+".thresholdRatio", *config.ThresholdRatio); err != nil {
			return err
		}
	}
	if config.HeadroomTokens != nil {
		if *config.HeadroomTokens < 0 {
			return fmt.Errorf("%s.headroomTokens (%d) must be a non-negative integer", name, *config.HeadroomTokens)
		}
	}
	if config.RetainRatio != nil {
		if err := assertRatio(name+".retainRatio", *config.RetainRatio); err != nil {
			return err
		}
	}
	if config.RetainTokens != nil && *config.RetainTokens < 0 {
		return fmt.Errorf("%s.retainTokens (%d) must be a non-negative integer", name, *config.RetainTokens)
	}
	if config.RetainRatio != nil && config.RetainTokens != nil {
		return fmt.Errorf("%s: retainRatio and retainTokens are mutually exclusive", name)
	}
	if config.MaxTokens != nil {
		if err := assertPositiveInteger(name+".maxTokens", *config.MaxTokens); err != nil {
			return err
		}
	}
	if config.CompactionRetries != nil && *config.CompactionRetries < 0 {
		return fmt.Errorf("%s.compactionRetries (%d) must be a non-negative integer", name, *config.CompactionRetries)
	}
	if config.MaxOverflowRetries != nil && *config.MaxOverflowRetries < 0 {
		return fmt.Errorf("%s.maxOverflowRetries (%d) must be a non-negative integer", name, *config.MaxOverflowRetries)
	}
	return validateSummarizationPair(config, name)
}

// validateSummarizationPair requires one scope to omit, clear, or replace the
// summarization target as a pair.
func validateSummarizationPair(config CompactionPolicyConfig, name string) error {
	provider, model := config.SummarizationProvider, config.SummarizationModel
	if provider == nil && model == nil {
		return nil
	}
	if provider == nil || model == nil || (len(*provider) == 0) != (len(*model) == 0) {
		return fmt.Errorf("%s: summarizationProvider and summarizationModel must be set together as an empty or non-empty pair", name)
	}
	return nil
}

// validateKeys rejects stale or misspelled keys before defaults can hide them.
func validateKeys(keys []string, allowed []string, name string) error {
	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)
	for _, key := range sorted {
		if !hasString(allowed, key) {
			return fmt.Errorf("%s: unknown key %q", name, key)
		}
	}
	return nil
}

// ValidateKeys rejects keys outside the complete public top-level set.
func ValidateKeys(keys []string) error {
	return validateKeys(keys, append(append([]string{}, policyConfigKeys...), "modelPolicies", "auto"), "BasicCompactionConfig")
}

// ValidateModelPolicyKeys rejects keys outside one exact-target override.
func ValidateModelPolicyKeys(keys []string) error {
	return validateKeys(keys, append([]string{"provider", "model"}, policyConfigKeys...), "BasicCompactionConfig: modelPolicies")
}

func assertPositiveInteger(name string, value int) error {
	if value <= 0 {
		return fmt.Errorf("%s (%d) must be a positive integer", name, value)
	}
	return nil
}

func assertRatio(name string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > 1 {
		return fmt.Errorf("%s (%v) must be a number in (0, 1]", name, value)
	}
	return nil
}

func ptr[T any](value T) *T { return &value }
