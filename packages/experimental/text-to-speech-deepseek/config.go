// Port of DSH packages/experimental/text-to-speech-deepseek/src/config.ts.
//
// Deployment configuration for DeepSeek speech synthesis and its one explicit
// resolve step.

package texttospeechdeepseek

import (
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the registration id and the wait bound of one synthesis request;
// `ctx.deepseekAuth` supplies the endpoint and credential.
type Config struct {
	// ProviderID is the unique registration id; `text-to-speech` selects
	// this exact id.
	ProviderID string `json:"providerId"`
	// IdleTimeoutMs is the longest wait, in milliseconds, for the next audio
	// bytes while a consumer is asking, the first bytes included.
	IdleTimeoutMs float64 `json:"idleTimeoutMs"`
}

// ConfigSchema validates deployment-varying choices at plugin activation.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerId", schemastery.String().Min(1).Default("deepseek-tts")),
	schemastery.Field("idleTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(30_000)),
)

// ResolvedOptions is one validated configuration generation.
type ResolvedOptions struct {
	ProviderID    texttospeech.SynthesisProviderID
	IdleTimeoutMs float64
}

// ResolveOptions brands the provider id before registration.
func ResolveOptions(config Config) ResolvedOptions {
	return ResolvedOptions{ProviderID: texttospeech.SynthesisProviderID(config.ProviderID), IdleTimeoutMs: config.IdleTimeoutMs}
}
