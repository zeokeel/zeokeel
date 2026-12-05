// Port of DSH packages/llm/llm/src/retry-policy.ts.
//
// Provider-owned request-retry policy configuration and resolution. Adapters
// expose one resolved policy per registered provider route; the optional
// dsh-llm-retry plugin executes it.

package llm

import (
	"fmt"
	"math"
	"sort"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	defaultMaxRetries     = 5
	defaultInitialDelayMs = 500
	defaultMaxDelayMs     = 10_000
	defaultJitterRatio    = 0.1
	maxTimerDelayMs       = float64(timeout.MaxTimerDelayMs)
	jsNumberMinValue      = 5e-324
	retryModeNormal       = "normal"
	retryModeAlways       = "always"
)

var defaultRetryableCodes = []string{EmptyResponseCode, "INVALID_TOOL_ARGUMENTS", "RATE_LIMIT", "SERVER", "TIMEOUT", "TRANSPORT"}

// ResolvedRetryPolicy is the immutable provider policy captured when its
// adapter route is registered (DSH `ResolvedRetryPolicy` union). Mode is
// `normal` (MaxRetries, RetryableCodes apply) or `always`.
type ResolvedRetryPolicy struct {
	Mode           string   `json:"mode"`
	MaxRetries     int      `json:"maxRetries,omitempty"`
	RetryableCodes []string `json:"retryableCodes,omitempty"`
	InitialDelayMs float64  `json:"initialDelayMs"`
	MaxDelayMs     float64  `json:"maxDelayMs"`
	JitterRatio    float64  `json:"jitterRatio"`
}

func backoffSchema() *z.Schema {
	return z.Object(
		z.Field("initialDelayMs", z.Number().Min(jsNumberMinValue).Max(maxTimerDelayMs).Default(float64(defaultInitialDelayMs))),
		z.Field("maxDelayMs", z.Number().Min(jsNumberMinValue).Max(maxTimerDelayMs).Default(float64(defaultMaxDelayMs))),
		z.Field("jitterRatio", z.Number().Min(0).Max(1).Default(defaultJitterRatio)),
	)
}

// RetryPolicySchema is the Schemastery schema each concrete provider
// configuration embeds (DSH RetryPolicySchema).
func RetryPolicySchema() *z.Schema {
	choices := make([]any, 0, len(RetryCodeChoices)+1)
	for _, code := range RetryCodeChoices {
		choices = append(choices, z.Const(code))
	}
	choices = append(choices, z.String().Min(1))
	defaults := make([]any, len(defaultRetryableCodes))
	for i, code := range defaultRetryableCodes {
		defaults[i] = code
	}
	normal := z.Object(
		z.Field("mode", z.Const(retryModeNormal).Required()),
		z.Field("maxRetries", z.Number().Step(1).Min(0).Max(maxSafeInteger).Default(float64(defaultMaxRetries))),
		z.Field("retryableCodes", z.Array(z.Union(choices...)).Min(1).Default(defaults)),
		z.Field("backoff", backoffSchema()),
	)
	always := z.Object(
		z.Field("mode", z.Const(retryModeAlways).Required()),
		z.Field("backoff", backoffSchema()),
	)
	return z.Union(normal, always)
}

var (
	normalPolicyKeys = map[string]bool{"mode": true, "maxRetries": true, "retryableCodes": true, "backoff": true}
	// Layered configuration can retain normal-only fields after switching
	// modes; always mode ignores them while still rejecting unknown keys.
	alwaysPolicyKeys = normalPolicyKeys
	backoffKeys      = map[string]bool{"initialDelayMs": true, "maxDelayMs": true, "jitterRatio": true}
)

func validateKeys(value map[string]any, allowed map[string]bool, path string) error {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !allowed[key] {
			return fmt.Errorf("%s: unknown key %q", path, key)
		}
	}
	return nil
}

func numberField(value map[string]any, key string, fallback float64) (float64, bool) {
	raw, present := value[key]
	if !present || raw == nil {
		return fallback, true
	}
	switch number := raw.(type) {
	case float64:
		return number, true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	}
	return math.NaN(), false
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func resolveBackoff(config map[string]any, path string) (ResolvedRetryPolicy, error) {
	if config != nil {
		if err := validateKeys(config, backoffKeys, path); err != nil {
			return ResolvedRetryPolicy{}, err
		}
	}
	initialDelayMs, _ := numberField(config, "initialDelayMs", defaultInitialDelayMs)
	maxDelayMs, _ := numberField(config, "maxDelayMs", defaultMaxDelayMs)
	jitterRatio, _ := numberField(config, "jitterRatio", defaultJitterRatio)
	if !finite(initialDelayMs) || initialDelayMs <= 0 || initialDelayMs > maxTimerDelayMs {
		return ResolvedRetryPolicy{}, fmt.Errorf("%s.initialDelayMs must be a positive finite number no greater than %d", path, timeout.MaxTimerDelayMs)
	}
	if !finite(maxDelayMs) || maxDelayMs <= 0 || maxDelayMs > maxTimerDelayMs {
		return ResolvedRetryPolicy{}, fmt.Errorf("%s.maxDelayMs must be a positive finite number no greater than %d", path, timeout.MaxTimerDelayMs)
	}
	if initialDelayMs > maxDelayMs {
		return ResolvedRetryPolicy{}, fmt.Errorf("%s.initialDelayMs must be less than or equal to maxDelayMs", path)
	}
	if !finite(jitterRatio) || jitterRatio < 0 || jitterRatio > 1 {
		return ResolvedRetryPolicy{}, fmt.Errorf("%s.jitterRatio must be between 0 and 1", path)
	}
	return ResolvedRetryPolicy{InitialDelayMs: initialDelayMs, MaxDelayMs: maxDelayMs, JitterRatio: jitterRatio}, nil
}

// ResolveRetryPolicy validates, defaults, and detaches one provider-owned
// retry policy given as decoded JSON (nil = omitted, selecting normal
// defaults). path names the provider config owning the value.
func ResolveRetryPolicy(config map[string]any, path string) (ResolvedRetryPolicy, error) {
	if config == nil {
		policy, err := resolveBackoff(nil, path+".backoff")
		policy.Mode, policy.MaxRetries = retryModeNormal, defaultMaxRetries
		policy.RetryableCodes = append([]string(nil), defaultRetryableCodes...)
		return policy, err
	}
	backoff, _ := config["backoff"].(map[string]any)
	if raw, present := config["backoff"]; present && raw != nil && backoff == nil {
		return ResolvedRetryPolicy{}, fmt.Errorf("%s.backoff must be an object", path)
	}
	switch config["mode"] {
	case retryModeNormal:
		if err := validateKeys(config, normalPolicyKeys, path); err != nil {
			return ResolvedRetryPolicy{}, err
		}
		maxRetries, ok := numberField(config, "maxRetries", defaultMaxRetries)
		if !ok || !finite(maxRetries) || maxRetries != math.Trunc(maxRetries) || maxRetries < 0 || maxRetries > maxSafeInteger {
			return ResolvedRetryPolicy{}, fmt.Errorf("%s.maxRetries must be a non-negative safe integer", path)
		}
		codes := append([]string(nil), defaultRetryableCodes...)
		if raw, present := config["retryableCodes"]; present && raw != nil {
			list, isList := raw.([]any)
			if strings, isStrings := raw.([]string); isStrings {
				list = make([]any, len(strings))
				for i, code := range strings {
					list[i] = code
				}
				isList = true
			}
			if !isList {
				return ResolvedRetryPolicy{}, fmt.Errorf("%s.retryableCodes must contain only non-empty strings", path)
			}
			codes = make([]string, 0, len(list))
			for _, entry := range list {
				code, isString := entry.(string)
				if !isString || code == "" {
					if len(list) == 0 {
						break
					}
					return ResolvedRetryPolicy{}, fmt.Errorf("%s.retryableCodes must contain only non-empty strings", path)
				}
				codes = append(codes, code)
			}
		}
		if len(codes) == 0 {
			return ResolvedRetryPolicy{}, fmt.Errorf("%s.retryableCodes must not be empty", path)
		}
		seen := map[string]bool{}
		for _, code := range codes {
			if seen[code] {
				return ResolvedRetryPolicy{}, fmt.Errorf("%s.retryableCodes must not contain duplicates", path)
			}
			seen[code] = true
		}
		policy, err := resolveBackoff(backoff, path+".backoff")
		policy.Mode, policy.MaxRetries, policy.RetryableCodes = retryModeNormal, int(maxRetries), codes
		return policy, err
	case retryModeAlways:
		if err := validateKeys(config, alwaysPolicyKeys, path); err != nil {
			return ResolvedRetryPolicy{}, err
		}
		policy, err := resolveBackoff(backoff, path+".backoff")
		policy.Mode = retryModeAlways
		return policy, err
	default:
		return ResolvedRetryPolicy{}, fmt.Errorf("%s.mode must be \"normal\" or \"always\"", path)
	}
}

// Clone returns a detached copy.
func (p ResolvedRetryPolicy) Clone() ResolvedRetryPolicy {
	if p.RetryableCodes != nil {
		p.RetryableCodes = append([]string(nil), p.RetryableCodes...)
	}
	return p
}

// MarshalJSON writes the resolved policy of its mode, in DSH field order.
func (p ResolvedRetryPolicy) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("mode", p.Mode)
	if p.Mode == retryModeNormal {
		w.field("maxRetries", p.MaxRetries)
		codes := p.RetryableCodes
		if codes == nil {
			codes = []string{}
		}
		w.field("retryableCodes", codes)
	}
	w.field("initialDelayMs", p.InitialDelayMs)
	w.field("maxDelayMs", p.MaxDelayMs)
	w.field("jitterRatio", p.JitterRatio)
	return w.bytes()
}
