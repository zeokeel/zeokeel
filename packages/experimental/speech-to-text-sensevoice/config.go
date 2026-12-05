// Port of DSH packages/experimental/speech-to-text-sensevoice/src/config.ts.
//
// Deployment configuration for the managed local SenseVoice recognizer.

package speechtotextsensevoice

import (
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// originPattern is a Hugging Face-compatible origin: scheme and host only.
const originPattern = `^https?:\/\/[^/\s?#@]+\/?$`

// Config validates deployment-varying runtime choices at plugin activation
// (DSH `Config`).
var Config = schemastery.Object(
	schemastery.Field("providerId", schemastery.String().Min(1).Default("sensevoice-local")),
	schemastery.Field("dataRoot", schemastery.String().Min(1).Required()),
	schemastery.Field("modelDirectory", schemastery.Union(schemastery.String().Min(1), schemastery.Const(nil))),
	schemastery.Field("vadModelPath", schemastery.Union(schemastery.String().Min(1), schemastery.Const(nil))),
	schemastery.Field("precision", schemastery.Union("int8", "fp32").Default("int8")),
	schemastery.Field("modelOrigin", schemastery.Union(schemastery.String().Pattern(originPattern), schemastery.Const(nil))),
	schemastery.Field("modelOrigins", schemastery.Array(schemastery.String().Pattern(originPattern)).Min(1).
		Default([]any{"https://huggingface.co", "https://hf-mirror.com"})),
	schemastery.Field("modelProbeTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(3000)),
	schemastery.Field("threads", schemastery.Natural().Min(1).Default(2)),
	schemastery.Field("segmentSeconds", schemastery.Number().Min(1).Max(120).Default(30)),
	schemastery.Field("vadThreshold", schemastery.Number().Min(0).Max(1).Default(0.5)),
	schemastery.Field("minSpeechSeconds", schemastery.Number().Min(0).Default(0.25)),
	schemastery.Field("minSilenceSeconds", schemastery.Number().Min(0.01).Default(0.5)),
	schemastery.Field("vadOnsetPaddingSeconds", schemastery.Number().Min(0).Max(1).Default(0.3)),
	schemastery.Field("maxAudioBytes", schemastery.Natural().Min(46).Default(4*1024*1024)),
	schemastery.Field("prepareTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(3_600_000)),
	schemastery.Field("inferenceTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(120_000)),
	schemastery.Field("idleTimeoutMs", schemastery.Natural().Max(timeout.MaxTimerDelayMs).Default(300_000)),
	schemastery.Field("maxPending", schemastery.Natural().Min(1).Default(4)),
	schemastery.Field("graceMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(1000)),
	schemastery.Field("maxLogBytes", schemastery.Natural().Min(1).Default(64*1024)),
	schemastery.Field("maxResponseBytes", schemastery.Natural().Min(1).Default(128*1024)),
	schemastery.Field("progressIntervalMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(100)),
)

// PluginConfig is the local runtime, inference, and retention settings.
type PluginConfig struct {
	// ProviderID is the unique registration id; consumers select this exact id.
	ProviderID string `json:"providerId"`
	// DataRoot is the absolute directory for verified ONNX models.
	DataRoot string `json:"dataRoot"`
	// ModelDirectory is an existing directory containing the selected ONNX
	// model and tokens.txt; empty downloads verified files.
	ModelDirectory string `json:"modelDirectory,omitempty"`
	// VadModelPath is an existing Silero VAD ONNX file; empty downloads the
	// verified model.
	VadModelPath string `json:"vadModelPath,omitempty"`
	// Precision is the weight precision (`int8` | `fp32`); INT8 minimizes
	// first-use download and model storage.
	Precision string `json:"precision"`
	// ModelOrigin is an explicit Hugging Face-compatible origin; it bypasses
	// automatic selection and public fallback.
	ModelOrigin string `json:"modelOrigin,omitempty"`
	// ModelOrigins are the Hugging Face-compatible origins compared before
	// downloading each missing asset.
	ModelOrigins []string `json:"modelOrigins"`
	// ModelProbeTimeoutMs is the deadline for concurrent HEAD probes,
	// including redirects to the actual asset.
	ModelProbeTimeoutMs float64 `json:"modelProbeTimeoutMs"`
	// Threads is the CPU intra-operation thread count.
	Threads float64 `json:"threads"`
	// SegmentSeconds is the maximum speech segment length passed to the
	// recognizer.
	SegmentSeconds float64 `json:"segmentSeconds"`
	// VadThreshold is the Silero speech probability threshold.
	VadThreshold float64 `json:"vadThreshold"`
	// MinSpeechSeconds is the minimum speech duration retained by VAD.
	MinSpeechSeconds float64 `json:"minSpeechSeconds"`
	// MinSilenceSeconds is the silence separating two speech segments.
	MinSilenceSeconds float64 `json:"minSilenceSeconds"`
	// VadOnsetPaddingSeconds is the recording audio restored ahead of the
	// first VAD segment, which cold start reports late; zero disables it.
	VadOnsetPaddingSeconds float64 `json:"vadOnsetPaddingSeconds"`
	// MaxAudioBytes is the maximum decoded WAV bytes accepted by the private
	// worker.
	MaxAudioBytes float64 `json:"maxAudioBytes"`
	// PrepareTimeoutMs is the deadline for runtime preparation and cold
	// model loading.
	PrepareTimeoutMs float64 `json:"prepareTimeoutMs"`
	// InferenceTimeoutMs is the deadline for one inference after the worker
	// is ready.
	InferenceTimeoutMs float64 `json:"inferenceTimeoutMs"`
	// IdleTimeoutMs is the idle period before stopping the worker; zero
	// keeps it warm.
	IdleTimeoutMs float64 `json:"idleTimeoutMs"`
	// MaxPending is the maximum accepted running and waiting transcriptions.
	MaxPending float64 `json:"maxPending"`
	// GraceMs is the managed process termination grace period.
	GraceMs float64 `json:"graceMs"`
	// MaxLogBytes is the maximum retained worker diagnostic bytes.
	MaxLogBytes float64 `json:"maxLogBytes"`
	// MaxResponseBytes is the maximum transcript response bytes.
	MaxResponseBytes float64 `json:"maxResponseBytes"`
	// ProgressIntervalMs is the minimum interval between intermediate
	// download progress notifications.
	ProgressIntervalMs float64 `json:"progressIntervalMs"`
}

// ParseConfig validates raw configuration and decodes it (DSH
// `Config(value)`).
func ParseConfig(value any) (PluginConfig, error) {
	parsed, err := Config.Parse(value)
	if err != nil {
		return PluginConfig{}, err
	}
	var config PluginConfig
	err = schemastery.Decode(parsed, &config)
	return config, err
}

// origins are the explicit origin, else the configured origins.
func (c PluginConfig) origins() []string {
	if c.ModelOrigin != "" {
		return []string{c.ModelOrigin}
	}
	return c.ModelOrigins
}
