// Port of DSH packages/experimental/speech-to-text-sensevoice/src/index.ts.
//
// Optional local SenseVoice provider; activation performs no downloads or
// model loading.

package speechtotextsensevoice

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "experimental-speech-to-text-sensevoice"

// Plugin registers the local recognizer and inspects disk caches without
// downloading or loading models (DSH `apply`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (Plugin) Inject() []string { return []string{speechtotext.ServiceName, subprocess.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply registers the provider for a validated configuration.
func Apply(ctx cordis.Context, config PluginConfig) error {
	for _, path := range []string{config.DataRoot, config.ModelDirectory, config.VadModelPath} {
		if path != "" && !filepath.IsAbs(path) {
			return fmt.Errorf("SenseVoice paths must be absolute: %s", path)
		}
	}
	for _, origin := range config.origins() {
		if parsed, err := url.Parse(origin); err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return fmt.Errorf("Invalid URL: %s", origin)
		}
	}
	speech, err := cordis.Require(ctx, speechtotext.Key)
	if err != nil {
		return err
	}
	worker := NewSenseVoiceWorker(ctx, config)
	estimatedBytes := 2_000_000_000.0
	if config.Precision == "int8" {
		estimatedBytes = 1_000_000_000
	}
	unregister, err := speech.Register(&speechtotext.SpeechProvider{
		Info: speechtotext.SpeechProviderInfo{ID: config.ProviderID, Name: fmt.Sprintf("SenseVoiceSmall (%s)", strings.ToUpper(config.Precision)),
			Location: speechtotext.LocationHostLocal, Languages: Languages, DownloadSources: worker.DownloadSources,
			SetupEstimate: &speechtotext.SpeechSetupEstimate{RecommendedDiskBytes: estimatedBytes, ExpectedMemoryBytes: estimatedBytes,
				MinimumMinutes: 1, MaximumMinutes: 10}},
		Preparation: worker,
		Transcribe: func(input speechtotext.SpeechInput, signal context.Context) (speechtotext.Transcript, error) {
			return worker.Transcribe(input, signal)
		},
	})
	if err != nil {
		return err
	}
	// Withdrawal cancels registration-owned work while the worker joins its
	// queue and exits; both settle before the effect completes.
	cleanup := func() {
		removing := make(chan struct{})
		go func() { unregister(); close(removing) }()
		_ = worker.Dispose()
		<-removing
	}
	if _, err := ctx.EffectLabeled("speech-to-text-sensevoice: provider", func() cordis.Effect {
		return cordis.Effect{cleanup}
	}); err != nil {
		cleanup()
		return err
	}
	worker.Inspect()
	return nil
}
