// Port of DSH packages/experimental/text-to-speech-deepseek/src/index.ts.
//
// Optional DeepSeek cloud synthesizer. Each text goes to `/v1/tools/tts`,
// authenticated through `ctx.deepseekAuth` with the DeepSeek account sign-in
// first and the API key second, and comes back as streamed 24 kHz PCM.
// Activation sends no text and contacts no service.

package texttospeechdeepseek

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "text-to-speech-deepseek"

// Inject is DSH `export const inject`.
var Inject = []string{texttospeech.ServiceName, deepseekauth.ServiceName}

// ttsPath is the path of the speech synthesis API under the origin of the
// chosen credential's deployment.
const ttsPath = "/v1/tools/tts"

// accepts are the credential kinds the speech synthesis API accepts.
var accepts = []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount, deepseekauth.KindAPIKey}

// order is the order in which the kinds are tried: the account sign-in
// first, because its deployment is the official one unless a deployment
// overrides it, while an API key often belongs to a custom endpoint.
var order = []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount, deepseekauth.KindAPIKey}

// MaxCharacters: the API bills and limits a request by 10,000 units where a
// Chinese character counts two, so 5,000 code units always fit.
const MaxCharacters = 5_000

// SampleRate is the sample rate of the API's `pcm` format.
const SampleRate = 24_000

// Voices are the `voice_id` values of the API: `stella` is its female
// default, `tide` its male voice.
var Voices = []string{"stella", "tide"}

const (
	idle   = "TTS_AUDIO_IDLE"
	logTag = "[text-to-speech-deepseek]"
)

// logError is DSH's `console.error(LOG_TAG, message)` (a test seam for the
// spec's console spy).
var logError = func(tag, message string) { fmt.Fprintln(os.Stderr, tag, message) }

// Plugin is the Loader row `@deepseek-ai/dsh-text-to-speech-deepseek`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the cloud synthesizer and re-inspects its credentials
// whenever a credential or the account service changes.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	options := ResolveOptions(config)
	tts, err := cordis.Require(ctx, texttospeech.Key)
	if err != nil {
		return err
	}
	auth, err := cordis.Require(ctx, deepseekauth.Key)
	if err != nil {
		return err
	}
	availability := NewCredentialAvailability(func() (texttospeech.SynthesisAvailability, error) { return inspect(auth) })
	if _, err := ctx.EffectLabeled("text-to-speech-deepseek: availability", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(availability.Stop)}
	}); err != nil {
		return err
	}
	refresh := func() { go availability.Refresh() }
	for _, event := range []string{credentials.EventRecordUpdated, credentials.EventReferenceUpdated} {
		if _, err := ctx.On(event, func([]cordis.Value) cordis.EventResult {
			refresh()
			return cordis.Continue()
		}); err != nil {
			return err
		}
	}
	if _, err := ctx.OnInternalService(func(_ cordis.Context, name string, _ cordis.ServiceValue, _ bool) {
		if name == "deepseekAccount" {
			refresh()
		}
	}); err != nil {
		return err
	}
	provider := &texttospeech.SynthesisProvider{
		Info: texttospeech.SynthesisProviderInfo{
			ID: options.ProviderID, Name: "DeepSeek", Location: texttospeech.LocationCloud,
			Audio:         texttospeech.SynthesisAudioFormat{Encoding: texttospeech.EncodingPCMS16LE, SampleRate: SampleRate},
			MaxCharacters: MaxCharacters, Voices: append([]string(nil), Voices...),
		},
		Availability: availability,
		Synthesize: func(caller context.Context, input texttospeech.SynthesisInput) texttospeech.AudioStream {
			return synthesize(auth, options, input, caller)
		},
	}
	withdraw, err := tts.Register(provider)
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("text-to-speech-deepseek: provider", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(withdraw)}
	}); err != nil {
		withdraw()
		return err
	}
	refresh()
	return nil
}

// candidates are the candidates of every kind in order, each bound to the
// speech synthesis endpoint of its deployment.
func candidates(auth *deepseekauth.DeepSeekAuth) []deepseekauth.DeepSeekAuthCandidate {
	var out []deepseekauth.DeepSeekAuthCandidate
	for _, billing := range order {
		out = append(out, auth.Candidates(deepseekauth.DeepSeekAuthRequest{
			Consumer: Name, Accepts: accepts, Billing: billing, Destination: deepseekauth.DeepSeekAuthDestination{Path: ttsPath},
		})...)
	}
	return out
}

func unresolvedMessage(candidate deepseekauth.DeepSeekAuthCandidate) string {
	reason := "undefined"
	if candidate.Error != nil {
		reason = candidate.Error.Error()
	}
	return fmt.Sprintf("The DeepSeek %s %s does not resolve: %s", candidate.Kind, candidate.Unresolved, reason)
}

// inspect is ready while a kind has a credential, failed at a kind whose
// settings do not resolve, else waiting for a credential.
func inspect(auth *deepseekauth.DeepSeekAuth) (texttospeech.SynthesisAvailability, error) {
	for _, candidate := range candidates(auth) {
		if candidate.Unresolved != "" {
			return texttospeech.Failed(unresolvedMessage(candidate)), nil
		}
		configured, err := candidate.Configured()
		if err != nil {
			return texttospeech.SynthesisAvailability{}, err
		}
		if configured {
			return texttospeech.Ready(), nil
		}
	}
	return texttospeech.Unavailable(texttospeech.ReasonSignInRequired), nil
}

// authorize releases the first credential in order; it stops at a kind whose
// settings do not resolve.
func authorize(auth *deepseekauth.DeepSeekAuth, signal context.Context) (*deepseekauth.DeepSeekAuthorization, error) {
	for _, candidate := range candidates(auth) {
		if candidate.Unresolved != "" {
			return nil, texttospeech.NewSpeechSynthesisError(texttospeech.FailureServiceError, unresolvedMessage(candidate), candidate.Error)
		}
		authorization, err := candidate.Resolve(signal)
		if err != nil {
			var authError *deepseekauth.DeepSeekAuthError
			if errors.As(err, &authError) && authError.Code == deepseekauth.CodeInvalidCredential {
				return nil, texttospeech.NewSpeechSynthesisError(texttospeech.FailureAPIKeyInvalid, authError.Error(), authError)
			}
			return nil, err
		}
		if authorization != nil {
			return authorization, nil
		}
	}
	return nil, texttospeech.NewSpeechSynthesisError(texttospeech.FailureSignInRequired,
		"Cloud synthesis requires a DeepSeek account sign-in or a DeepSeek API key", nil)
}

// synthesize bounds each wait for audio and names the outcome: the idle
// deadline is `timeout`, the caller's cancellation propagates, and an
// unclassified failure is a transport failure. Nothing starts before the
// first pull.
func synthesize(auth *deepseekauth.DeepSeekAuth, options ResolvedOptions, input texttospeech.SynthesisInput, caller context.Context) texttospeech.AudioStream {
	s := &synthesis{auth: auth, options: options, input: input, caller: caller}
	return texttospeech.NewAudioStream(s.next, s.close)
}

type synthesis struct {
	auth    *deepseekauth.DeepSeekAuth
	options ResolvedOptions
	input   texttospeech.SynthesisInput
	caller  context.Context

	mu       sync.Mutex
	started  bool
	finished bool
	consumer context.CancelCauseFunc
	watchdog *timeout.IdleWatchdog
	audio    *request
}

type pulled struct {
	chunk []byte
	done  bool
}

func (s *synthesis) next() ([]byte, bool, error) {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return nil, true, nil
	}
	if !s.started {
		s.started = true
		consumer, cancel := context.WithCancelCause(s.caller)
		watchdog, err := timeout.NewIdleWatchdog(consumer, s.options.IdleTimeoutMs, idle)
		if err != nil {
			cancel(nil)
			s.finished = true
			s.mu.Unlock()
			return nil, false, err
		}
		s.consumer, s.watchdog = cancel, watchdog
		s.audio = &request{auth: s.auth, input: s.input, signal: watchdog.Signal}
	}
	watchdog, audio := s.watchdog, s.audio
	s.mu.Unlock()
	result, err := watchdog.Next(func() (pulled, error) {
		chunk, done, err := audio.next()
		return pulled{chunk, done}, err
	})
	if err == nil && !result.done {
		return result.chunk, false, nil
	}
	s.finish()
	if err == nil {
		return nil, true, nil
	}
	if timeout.TimeoutOf(watchdog.Signal, idle) != nil {
		return nil, false, texttospeech.NewSpeechSynthesisError(texttospeech.FailureTimeout,
			fmt.Sprintf("No audio arrived within %s ms", formatMs(s.options.IdleTimeoutMs)), err)
	}
	if s.caller.Err() != nil {
		return nil, false, context.Cause(s.caller)
	}
	var classified *texttospeech.SpeechSynthesisError
	if errors.As(err, &classified) && classified == err {
		return nil, false, err
	}
	return nil, false, texttospeech.NewSpeechSynthesisError(texttospeech.FailureServiceUnavailable,
		"Cloud synthesis request failed: "+DescribeTransport(err), err)
}

// finish is the generator's `finally`: the consumer abort ends the request.
// A wait the deadline abandoned keeps running until it observes the abort,
// so its return is not awaited.
func (s *synthesis) finish() {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return
	}
	s.finished = true
	consumer, watchdog, audio := s.consumer, s.watchdog, s.audio
	s.mu.Unlock()
	if consumer != nil {
		consumer(errors.New("consumer stopped"))
	}
	if watchdog != nil {
		watchdog.Dispose()
	}
	if audio != nil {
		go audio.close()
	}
}

func (s *synthesis) close() error {
	s.finish()
	return nil
}

func formatMs(ms float64) string { return fmt.Sprint(ms) }

// request is one authorized request: its classified head, then the audio
// body. The request ends with its credential.
type request struct {
	auth   *deepseekauth.DeepSeekAuth
	input  texttospeech.SynthesisInput
	signal context.Context

	opened        bool
	authorization *deepseekauth.DeepSeekAuthorization
	stopRevoked   func() bool
	path          string
	body          interface {
		Read([]byte) (int, error)
		Close() error
	}
	received int
	buffer   []byte

	mu     sync.Mutex
	closed bool
}

// signedOut names a failure that the account's sign-out caused.
func (r *request) signedOut(err error) error {
	if r.signal.Err() == nil && r.authorization.Revoked != nil && r.authorization.Revoked.Err() != nil {
		return texttospeech.NewSpeechSynthesisError(texttospeech.FailureSignInRequired, "The DeepSeek account signed out during synthesis", err)
	}
	return err
}

func (r *request) open() error {
	authorization, err := authorize(r.auth, r.signal)
	if err != nil {
		return err
	}
	r.authorization = authorization
	live := r.signal
	if authorization.Revoked != nil {
		merged, cancel := context.WithCancelCause(r.signal)
		stop := context.AfterFunc(authorization.Revoked, func() { cancel(context.Cause(authorization.Revoked)) })
		r.mu.Lock()
		r.stopRevoked = stop
		r.mu.Unlock()
		live = merged
	}
	opened, err := OpenSynthesis(live, SynthesisCall{
		Endpoint: authorization.Endpoint, Headers: authorization.Headers, Text: r.input.Text, Voice: r.input.Voice,
	})
	if err != nil {
		return r.signedOut(err)
	}
	if parsed, err := url.Parse(authorization.Endpoint); err == nil {
		r.path = parsed.EscapedPath()
	}
	switch opened.Kind {
	case OpenedAudio:
		r.mu.Lock()
		closed := r.closed
		r.body = opened.Body
		r.mu.Unlock()
		if closed {
			_ = opened.Body.Close()
		}
		return nil
	case OpenedCredentialsRejected:
		logError(logTag, fmt.Sprintf("%s rejected the %s credential: %s", r.path, authorization.Kind, opened.Diagnostic))
		if authorization.Kind == deepseekauth.KindAPIKey {
			return texttospeech.NewSpeechSynthesisError(texttospeech.FailureAPIKeyInvalid,
				fmt.Sprintf("The DeepSeek API key was rejected (%s)", opened.Diagnostic), nil)
		}
		// The account service contains its own storage failures, so the
		// rejection below is always the reported failure.
		if authorization.Reject != nil {
			authorization.Reject()
		}
		return texttospeech.NewSpeechSynthesisError(texttospeech.FailureSignInRequired,
			fmt.Sprintf("The DeepSeek account sign-in was rejected (%s)", opened.Diagnostic), nil)
	default:
		logError(logTag, fmt.Sprintf("%s failed (%s): %s", r.path, opened.Code, opened.Diagnostic))
		return texttospeech.NewSpeechSynthesisError(opened.Code, "Cloud synthesis failed: "+opened.Diagnostic, nil)
	}
}

func (r *request) next() ([]byte, bool, error) {
	if !r.opened {
		r.opened = true
		if err := r.open(); err != nil {
			return nil, false, err
		}
	}
	if r.buffer == nil {
		r.buffer = make([]byte, 32*1024)
	}
	n, err := r.body.Read(r.buffer)
	if n > 0 {
		r.received += n
		return append([]byte(nil), r.buffer[:n]...), false, nil
	}
	if err == nil {
		return r.next()
	}
	if errors.Is(err, io.EOF) {
		if r.received == 0 {
			return nil, false, texttospeech.NewSpeechSynthesisError(texttospeech.FailureServiceError, "Cloud synthesis returned no audio", nil)
		}
		return nil, true, nil
	}
	if r.signal.Err() != nil {
		return nil, false, err
	}
	if r.authorization.Revoked != nil && r.authorization.Revoked.Err() != nil {
		return nil, false, r.signedOut(err)
	}
	logError(logTag, fmt.Sprintf("%s audio ended early after %d bytes: %s", r.path, r.received, DescribeTransport(err)))
	return nil, false, texttospeech.NewSpeechSynthesisError(texttospeech.FailureServiceError,
		fmt.Sprintf("Cloud synthesis audio ended early after %d bytes", r.received), err)
}

// close releases the body and the revocation link; a request still opening
// closes its body as soon as it arrives.
func (r *request) close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	body, stopRevoked := r.body, r.stopRevoked
	r.mu.Unlock()
	if body != nil {
		_ = body.Close()
	}
	if stopRevoked != nil {
		stopRevoked()
	}
}
