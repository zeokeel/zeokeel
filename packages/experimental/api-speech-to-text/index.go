// Port of DSH packages/experimental/api-speech-to-text/src/index.ts.
//
// Authenticated, cancellation-aware Client access to the speech capability.
// Speech calls never activate or submit to an Agent.

package apispeechtotext

import (
	"context"
	"encoding/base64"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.speechController`).
const ServiceName = "speechController"

// Namespace is the Remote namespace of the controller's methods.
const Namespace = "speech"

// Key resolves the controller.
var Key = cordis.NewServiceKey[*SpeechController](ServiceName)

// Config is the limits applied before decoding or calling a provider (DSH
// `SpeechController.Config`).
var Config = schemastery.Object(
	schemastery.Field("maxAudioBytes", schemastery.Natural().Min(46).Default(4*1024*1024)),
	schemastery.Field("maxDurationSeconds", schemastery.Number().Min(1).Default(120)),
)

// PluginConfig is the decoded Config.
type PluginConfig struct {
	// MaxAudioBytes is the maximum decoded WAV bytes per request.
	MaxAudioBytes float64 `json:"maxAudioBytes"`
	// MaxDurationSeconds is the maximum PCM recording duration in seconds.
	MaxDurationSeconds float64 `json:"maxDurationSeconds"`
}

// SpeechController is `ctx.speechController`.
type SpeechController struct {
	speech *speechtotext.SpeechToText
	config PluginConfig
}

// NewSpeechController builds the controller over `ctx.speechToText`.
func NewSpeechController(speech *speechtotext.SpeechToText, config PluginConfig) *SpeechController {
	return &SpeechController{speech: speech, config: config}
}

// Plugin mounts the controller and its Remote methods (DSH default export).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject implements cordis.Plugin (DSH `static inject`).
func (Plugin) Inject() []string {
	return []string{speechtotext.ServiceName, typertregistry.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	speech, err := cordis.Require(ctx, speechtotext.Key)
	if err != nil {
		return err
	}
	controller := NewSpeechController(speech, config)
	if _, err := gateway.Register(ctx, speechControllerMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, controller)
	return err
}

type providerArgs struct {
	ProviderID string `remote:"providerId"`
}

type configureArgs struct {
	Patch speechtotext.SpeechSelectionPatch `remote:"patch"`
}

type prepareArgs struct {
	ProviderID string                                 `remote:"providerId"`
	Options    *speechtotext.SpeechPreparationOptions `remote:"options,optional"`
}

type transcribeArgs struct {
	Request TranscriptionRequest `remote:"request"`
}

func (c *SpeechController) catalog(snapshot speechtotext.SpeechSnapshot) SpeechCatalog {
	return SpeechCatalog{SpeechSnapshot: snapshot, MaxAudioBytes: c.config.MaxAudioBytes, MaxDurationSeconds: c.config.MaxDurationSeconds}
}

// Catalog reads provider choices without preparing a recognizer: available
// providers, resolved default, and recording limits.
func (c *SpeechController) Catalog() SpeechCatalog { return c.catalog(c.speech.Snapshot()) }

// Follow follows provider readiness independently of Session and preparation
// lifetimes: the initial and subsequent complete readiness snapshots until
// signal (the Client observation lifetime) ends.
func (c *SpeechController) Follow(signal context.Context, yield func(SpeechCatalog) error) error {
	return c.speech.Follow(signal, func(snapshot speechtotext.SpeechSnapshot) error { return yield(c.catalog(snapshot)) })
}

// Configure persists the user's recognition preferences; it returns after
// they are saved.
func (c *SpeechController) Configure(patch speechtotext.SpeechSelectionPatch) error {
	return c.speech.Configure(patch)
}

// Prepare starts or joins one Host-owned preparation task; options are a
// task-local source selection validated by the provider.
func (c *SpeechController) Prepare(providerID string, options speechtotext.SpeechPreparationOptions) error {
	return c.speech.Prepare(providerID, options)
}

// CancelPreparation explicitly cancels resource preparation; it returns after
// the preparation task settles.
func (c *SpeechController) CancelPreparation(providerID string) error {
	return c.speech.CancelPreparation(providerID)
}

// Transcribe validates and transcribes one recording through the explicit
// provider selection, returning the final transcript without adding a
// Session event. signal is the Client cancellation or Remote contribution
// disposal.
func (c *SpeechController) Transcribe(request TranscriptionRequest, signal context.Context) (speechtotext.Transcript, error) {
	if signal.Err() != nil {
		return speechtotext.Transcript{}, context.Cause(signal)
	}
	encoded := request.AudioBase64
	if float64(len(encoded)) > ceil(c.config.MaxAudioBytes/3)*4 {
		return speechtotext.Transcript{}, gateway.NewRemoteError(CodeInvalidAudio, "Audio is invalid or exceeds the configured byte limit",
			map[string]any{"reason": "encoding-or-size"})
	}
	transcript, err := c.transcribe(request, encoded, signal)
	if err == nil {
		return transcript, nil
	}
	if signal.Err() != nil {
		return speechtotext.Transcript{}, context.Cause(signal)
	}
	reason := err.Error()
	details := map[string]any{"reason": reason}
	var failure *speechtotext.SpeechTranscriptionError
	if errors.As(err, &failure) {
		details["code"] = string(failure.Code)
	}
	return speechtotext.Transcript{}, gateway.NewRemoteError(CodeTranscriptionFailed, reason, details)
}

func (c *SpeechController) transcribe(request TranscriptionRequest, encoded string, signal context.Context) (speechtotext.Transcript, error) {
	// Buffer.from(…, 'base64') decodes leniently, so a non-canonical input
	// is caught by re-encoding; a strict decode failure is the same case.
	audio, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || base64.StdEncoding.EncodeToString(audio) != encoded {
		return speechtotext.Transcript{}, errors.New("Audio must use canonical base64 encoding")
	}
	if float64(len(audio)) > c.config.MaxAudioBytes {
		return speechtotext.Transcript{}, errors.New("Audio exceeds the configured byte limit")
	}
	if _, err := speechtotext.ValidateWave(audio, c.config.MaxDurationSeconds); err != nil {
		return speechtotext.Transcript{}, err
	}
	speechRequest := speechtotext.SpeechRequest{Audio: audio, Language: request.Language}
	if request.ProviderID != nil {
		speechRequest.ProviderID = *request.ProviderID
	}
	spec, err := c.speech.Resolve(speechRequest)
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	return c.speech.Transcribe(spec, signal)
}

// ceil is Math.ceil for the non-negative limits configuration admits.
func ceil(value float64) float64 {
	whole := float64(int64(value))
	if whole < value {
		return whole + 1
	}
	return whole
}

// speechControllerOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func speechControllerOf(inv *gateway.Invocation) *SpeechController {
	return gateway.MustReceiver[*SpeechController](inv)
}

// speechController// service is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// speechControllerMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var speechControllerMethods = []gateway.Method{
	gateway.Unary(Namespace, "catalog", func(inv *gateway.Invocation, _ struct{}) (SpeechCatalog, error) {
		return speechControllerOf(inv).Catalog(), nil
	}, service),
	gateway.Stream(Namespace, "follow", func(inv *gateway.Invocation, _ struct{}, yield func(SpeechCatalog) error) error {
		return speechControllerOf(inv).Follow(inv.Signal, yield)
	}, service, gateway.WithCancellation()),
	gateway.Unary(Namespace, "configure", func(inv *gateway.Invocation, args configureArgs) (gateway.Void, error) {
		return gateway.Void{}, speechControllerOf(inv).Configure(args.Patch)
	}, service),
	gateway.Unary(Namespace, "prepare", func(inv *gateway.Invocation, args prepareArgs) (gateway.Void, error) {
		var options speechtotext.SpeechPreparationOptions
		if args.Options != nil {
			options = *args.Options
		}
		return gateway.Void{}, speechControllerOf(inv).Prepare(args.ProviderID, options)
	}, service),
	gateway.Unary(Namespace, "cancelPreparation", func(inv *gateway.Invocation, args providerArgs) (gateway.Void, error) {
		return gateway.Void{}, speechControllerOf(inv).CancelPreparation(args.ProviderID)
	}, service),
	gateway.Unary(Namespace, "transcribe", func(inv *gateway.Invocation, args transcribeArgs) (speechtotext.Transcript, error) {
		return speechControllerOf(inv).Transcribe(args.Request, inv.Signal)
	}, service, gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, speechControllerMethods...) }
