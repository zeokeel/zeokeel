// Port of DSH packages/experimental/speech-to-text-deepseek/src/config.ts.
//
// Deployment configuration for DeepSeek speech recognition and its one
// explicit resolve step.

package speechtotextdeepseek

import (
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config validates deployment-varying choices at plugin activation (DSH
// `Config`).
var Config = schemastery.Object(
	schemastery.Field("providerId", schemastery.String().Min(1).Default("deepseek-asr")),
	schemastery.Field("timeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(30_000)),
	schemastery.Field("maxRequestBytes", schemastery.Natural().Min(1).Default(8*1024*1024)),
	schemastery.Field("maxDurationSeconds", schemastery.Number().Min(1).Default(120)),
	schemastery.Field("maxResponseBytes", schemastery.Natural().Min(1).Default(64*1024)),
)

// PluginConfig is the registration id and the limits of one recognition
// request; `ctx.deepseekAuth` supplies the endpoint and credential.
type PluginConfig struct {
	// ProviderID is the unique registration id; `speech-to-text` selects
	// this exact id.
	ProviderID string `json:"providerId"`
	// TimeoutMs is the deadline for the request, including its response body.
	TimeoutMs float64 `json:"timeoutMs"`
	// MaxRequestBytes is the largest recording, in bytes, sent to the
	// service; the service rejects files over 8 MiB.
	MaxRequestBytes float64 `json:"maxRequestBytes"`
	// MaxDurationSeconds is the longest recording, in seconds, sent to the
	// service; the service rejects recordings over 120 seconds.
	MaxDurationSeconds float64 `json:"maxDurationSeconds"`
	// MaxResponseBytes is the maximum response body bytes read from the
	// service.
	MaxResponseBytes float64 `json:"maxResponseBytes"`
}

// ResolvedOptions is one validated configuration generation.
type ResolvedOptions struct {
	ProviderID         string
	TimeoutMs          float64
	MaxRequestBytes    int64
	MaxDurationSeconds float64
	MaxResponseBytes   int64
}

// ResolveOptions brands the provider id before registration.
func ResolveOptions(config PluginConfig) ResolvedOptions {
	return ResolvedOptions{ProviderID: config.ProviderID, TimeoutMs: config.TimeoutMs, MaxRequestBytes: int64(config.MaxRequestBytes),
		MaxDurationSeconds: config.MaxDurationSeconds, MaxResponseBytes: int64(config.MaxResponseBytes)}
}
