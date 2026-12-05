// Port of DSH packages/experimental/speech-to-text-deepseek/src/index.ts.
//
// Optional DeepSeek cloud recognizer. Each recording goes to `/v1/tools/asr`,
// authenticated through `ctx.deepseekAuth` with the DeepSeek account sign-in
// first and the API key second. Activation sends no audio and contacts no
// service.

package speechtotextdeepseek

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "speech-to-text-deepseek"

// asrPath is the path of the speech recognition API under the origin of the
// chosen credential's deployment.
const asrPath = "/v1/tools/asr"

// accepts are the credential kinds the speech recognition API accepts.
var accepts = []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount, deepseekauth.KindAPIKey}

// order is the order in which the kinds are tried: the account sign-in first,
// because its deployment is the official one unless a deployment overrides
// it, while an API key often belongs to a custom endpoint.
var order = []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount, deepseekauth.KindAPIKey}

const logTag = "[speech-to-text-deepseek]"

// consoleError is DSH `console.error(...args)`.
var consoleError = func(args ...string) { fmt.Fprintln(os.Stderr, strings.Join(args, " ")) }

// Plugin registers the cloud recognizer (DSH `apply`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (Plugin) Inject() []string {
	return []string{speechtotext.ServiceName, deepseekauth.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate registers the cloud recognizer and re-inspects its credentials
// whenever a credential or the account service changes.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	options := ResolveOptions(config)
	speech, err := cordis.Require(ctx, speechtotext.Key)
	if err != nil {
		return err
	}
	auth, err := cordis.Require(ctx, deepseekauth.Key)
	if err != nil {
		return err
	}
	readiness := NewCloudReadiness(func() (speechtotext.SpeechPreparationState, error) { return inspect(auth) })
	if _, err := ctx.EffectLabeled("speech-to-text-deepseek: readiness", func() cordis.Effect {
		return cordis.Effect{readiness.Dispose}
	}); err != nil {
		return err
	}
	refresh := func() { go readiness.Refresh() }
	for _, event := range []string{credentials.EventRecordUpdated, credentials.EventReferenceUpdated} {
		if _, err := ctx.On(event, func([]cordis.Value) cordis.EventResult { refresh(); return cordis.Continue() }); err != nil {
			return err
		}
	}
	if _, err := ctx.OnInternalService(func(_ cordis.Context, service string, _ cordis.ServiceValue, _ bool) {
		if service == deepseekaccount.ServiceName {
			refresh()
		}
	}); err != nil {
		return err
	}
	dispose, err := speech.Register(&speechtotext.SpeechProvider{
		Info:        speechtotext.SpeechProviderInfo{ID: options.ProviderID, Name: "DeepSeek", Location: speechtotext.LocationCloud, Languages: []string{"auto"}},
		Preparation: readiness,
		Transcribe: func(input speechtotext.SpeechInput, signal context.Context) (speechtotext.Transcript, error) {
			return transcribe(auth, options, input, signal)
		},
	})
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("speech-to-text-deepseek: provider", func() cordis.Effect {
		return cordis.Effect{dispose}
	}); err != nil {
		dispose()
		return err
	}
	refresh()
	return nil
}

// candidates are the candidates of every kind in order, each bound to the
// speech recognition endpoint of its deployment.
func candidates(auth *deepseekauth.DeepSeekAuth) []deepseekauth.DeepSeekAuthCandidate {
	var out []deepseekauth.DeepSeekAuthCandidate
	for _, billing := range order {
		out = append(out, auth.Candidates(deepseekauth.DeepSeekAuthRequest{
			Consumer: Name, Accepts: accepts, Billing: billing, Destination: deepseekauth.DeepSeekAuthDestination{Path: asrPath},
		})...)
	}
	return out
}

// inspect is ready while a kind has a credential, failed at a kind whose
// settings do not resolve, else waiting for a credential.
func inspect(auth *deepseekauth.DeepSeekAuth) (speechtotext.SpeechPreparationState, error) {
	for _, candidate := range candidates(auth) {
		if candidate.Unresolved != "" {
			return speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseFailed, Message: unresolvedMessage(candidate)}, nil
		}
		configured, err := candidate.Configured()
		if err != nil {
			return speechtotext.SpeechPreparationState{}, err
		}
		if configured {
			return speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseReady}, nil
		}
	}
	return speechtotext.SpeechPreparationState{Phase: speechtotext.PhaseUnavailable, Reason: speechtotext.ReasonSignInRequired}, nil
}

func unresolvedMessage(candidate deepseekauth.DeepSeekAuthCandidate) string {
	message := "undefined"
	if candidate.Error != nil {
		message = candidate.Error.Error()
	}
	return fmt.Sprintf("The DeepSeek %s %s does not resolve: %s", candidate.Kind, candidate.Unresolved, message)
}

// authorize releases the first credential in order; it stops at a kind whose
// settings do not resolve.
func authorize(auth *deepseekauth.DeepSeekAuth, signal context.Context) (*deepseekauth.DeepSeekAuthorization, error) {
	for _, candidate := range candidates(auth) {
		if candidate.Unresolved != "" {
			return nil, speechtotext.NewSpeechTranscriptionError("service-error", unresolvedMessage(candidate), candidate.Error)
		}
		authorization, err := candidate.Resolve(signal)
		if err != nil {
			var authError *deepseekauth.DeepSeekAuthError
			if errors.As(err, &authError) && authError.Code == deepseekauth.CodeInvalidCredential {
				return nil, speechtotext.NewSpeechTranscriptionError("api-key-invalid", authError.Message, err)
			}
			return nil, err
		}
		if authorization != nil {
			return authorization, nil
		}
	}
	return nil, speechtotext.NewSpeechTranscriptionError("sign-in-required", "Cloud recognition requires a DeepSeek account sign-in or a DeepSeek API key", nil)
}

func transcribe(auth *deepseekauth.DeepSeekAuth, options ResolvedOptions, input speechtotext.SpeechInput, signal context.Context) (speechtotext.Transcript, error) {
	started := time.Now()
	seconds, err := RecordingSeconds(input.Audio, options.MaxDurationSeconds, options.MaxRequestBytes)
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	body := EncodeMultipart(input.Audio)
	authorization, err := authorize(auth, signal)
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	outcome, err := AttemptTranscription(AttemptRequest{Endpoint: authorization.Endpoint, Body: body.Body, ContentType: body.ContentType,
		Headers: authorization.Headers, TimeoutMs: options.TimeoutMs, MaxResponseBytes: options.MaxResponseBytes}, signal, authorization.Revoked)
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	path := authorization.Endpoint
	if parsed, err := url.Parse(authorization.Endpoint); err == nil {
		path = parsed.Path
	}
	switch outcome.Kind {
	case OutcomeText:
		audioSeconds := seconds
		if outcome.DurationMs != nil {
			audioSeconds = *outcome.DurationMs / 1000
		}
		return speechtotext.Transcript{Text: outcome.Text, AudioSeconds: audioSeconds, InferenceSeconds: time.Since(started).Seconds()}, nil
	case OutcomeCredentialsRejected:
		consoleError(logTag, fmt.Sprintf("%s rejected the %s credential: %s", path, authorization.Kind, outcome.Diagnostic))
		if authorization.Kind == deepseekauth.KindAPIKey {
			return speechtotext.Transcript{}, speechtotext.NewSpeechTranscriptionError("api-key-invalid",
				fmt.Sprintf("The DeepSeek API key was rejected (%s)", outcome.Diagnostic), nil)
		}
		// The account service contains its own storage failures, so the
		// rejection below is always the reported failure.
		if authorization.Reject != nil {
			authorization.Reject()
		}
		return speechtotext.Transcript{}, speechtotext.NewSpeechTranscriptionError("sign-in-required",
			fmt.Sprintf("The DeepSeek account sign-in was rejected (%s)", outcome.Diagnostic), nil)
	case OutcomeRevoked:
		return speechtotext.Transcript{}, speechtotext.NewSpeechTranscriptionError("sign-in-required", "The DeepSeek account signed out during recognition", nil)
	default:
		consoleError(logTag, fmt.Sprintf("%s failed (%s): %s", path, outcome.Code, outcome.Diagnostic))
		return speechtotext.Transcript{}, speechtotext.NewSpeechTranscriptionError(outcome.Code, "Cloud recognition failed: "+outcome.Diagnostic, nil)
	}
}
